#!/usr/bin/env python3
"""Disable, rotate or enable a read-cache domain after explicit operator gates.

Input configuration is loaded by local-run.sh. This script never clears Redis.
Disabling waits out the API control lease plus in-flight request budget.
"""
import json
import os
import re
import subprocess
import sys
import time


def duration(value):
    match = re.fullmatch(r"([0-9]+)(ms|s|m)", value)
    if not match:
        raise RuntimeError("admin duration must be an integer ms/s/m value")
    return int(match[1]) * {"ms": .001, "s": 1, "m": 60}[match[2]]


def sql(dsn, statement):
    result = subprocess.run(["psql", dsn, "-X", "-At", "-v", "ON_ERROR_STOP=1", "-c", statement], capture_output=True, text=True)
    if result.returncode:
        raise RuntimeError("cache administration SQL failed; no domain activation was confirmed")
    return result.stdout.strip()


try:
    if len(sys.argv) != 3 or sys.argv[1] not in {"core", "ai"} or sys.argv[2] not in {"inspect", "disable", "rotate", "enable"}:
        raise RuntimeError("usage: cache-domain-admin {core|ai} {inspect|disable|rotate|enable}")
    domain, action = sys.argv[1:]
    dsn = os.environ.get("POSTGRES_PRIMARY_DSN" if domain == "core" else "AI_MIGRATION_DSN")
    if not dsn:
        raise RuntimeError("explicit authoritative domain DSN required")
    if action in {"disable", "rotate"}:
        sql(dsn, f"UPDATE cache_domains SET conditional_enabled=false,configuration_revision=configuration_revision+1 WHERE name='{domain}'")
        wait = duration(os.environ.get("READ_CACHE_CONTROL_LEASE", "20s")) + 3
        print(f"Conditional confirmations disabled in {domain}; waiting {wait:g}s for old control leases and in-flight requests.", flush=True)
        time.sleep(wait)
    if action == "rotate":
        sql(dsn, f"UPDATE cache_domains SET epoch=gen_random_uuid(),configuration_revision=configuration_revision+1,updated_at=clock_timestamp() WHERE name='{domain}' AND conditional_enabled=false")
    if action == "enable":
        if os.environ.get("CACHE_WRITERS_VERIFIED") != "true" or os.environ.get("CACHE_V3_VERIFIED") != "true":
            raise RuntimeError("CACHE_WRITERS_VERIFIED=true and CACHE_V3_VERIFIED=true required after writer/protocol/backfill audit")
        if domain == "core":
            missing = sql(dsn, "SELECT count(*) FROM folders f LEFT JOIN folder_read_versions r ON r.folder_id=f.id WHERE r.folder_id IS NULL OR r.owner_id<>f.owner_id OR (f.deleted_at IS NULL)<>(r.state='readable')")
            if missing != "0":
                raise RuntimeError("folder read-version audit failed")
            if sql(dsn, "SELECT count(*) FROM users u LEFT JOIN owner_read_versions r ON r.owner_id=u.id WHERE r.owner_id IS NULL") != "0":
                raise RuntimeError("owner read-version audit failed")
            if sql(dsn, "SELECT count(*) FROM file_entries e JOIN file_objects o ON o.id=e.object_id LEFT JOIN media_read_versions r ON r.object_id=o.id WHERE e.deleted_at IS NULL AND o.status='ready' AND r.object_id IS NULL") != "0":
                raise RuntimeError("media read-version audit failed")
        elif sql(dsn, "SELECT count(*) FROM ai_objects o LEFT JOIN ai_read_versions r ON r.object_id=o.object_id WHERE r.object_id IS NULL") != "0":
            raise RuntimeError("AI read-version audit failed")
        sql(dsn, f"UPDATE cache_domains SET conditional_enabled=true,configuration_revision=configuration_revision+1 WHERE name='{domain}'")
    print(sql(dsn, f"SELECT row_to_json(d) FROM (SELECT name,epoch,conditional_enabled,configuration_revision FROM cache_domains WHERE name='{domain}') d"))
except RuntimeError as error:
    print(str(error), file=sys.stderr)
    sys.exit(1)
