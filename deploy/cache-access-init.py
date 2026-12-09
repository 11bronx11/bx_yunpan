#!/usr/bin/env python3
"""Initialize cache-only roles from the deployment's existing DSNs.

Run via local-run.sh cache-reader-init after core/AI migrations. Credentials
are passed to psql through stdin and never logged. This does not activate 304.
"""
import os
import subprocess
import sys
from urllib.parse import unquote, urlparse


def initialize(admin_key, role_key, grants):
    admin = os.environ.get(admin_key, "")
    dsn = os.environ.get(role_key, "")
    if not admin or not dsn:
        raise RuntimeError(f"{admin_key} and {role_key} are required")
    parsed = urlparse(dsn)
    role, password = unquote(parsed.username or ""), unquote(parsed.password or "")
    if not role or not password or any(c in role + password for c in "\x00\n\r"):
        raise RuntimeError(f"{role_key} requires a separate login and password")
    # psql variables are deliberately avoided: safe SQL literals are built
    # without shell interpolation, then sent over stdin to an admin connection.
    literal = lambda value: "'" + value.replace("'", "''") + "'"
    identifier = '"' + role.replace('"', '""') + '"'
    sql = (
        "SELECT format('CREATE ROLE %I LOGIN', " + literal(role) + ") "
        "WHERE NOT EXISTS(SELECT 1 FROM pg_roles WHERE rolname=" + literal(role) + ") \\gexec\n"
        "ALTER ROLE " + identifier + " LOGIN PASSWORD " + literal(password) + ";\n"
        "GRANT USAGE ON SCHEMA public TO " + identifier + ";\n"
        + "\n".join(statement.replace("{role}", identifier) for statement in grants)
    )
    result = subprocess.run(["psql", admin, "-X", "-v", "ON_ERROR_STOP=1"], input=sql, text=True, capture_output=True)
    if result.returncode:
        raise RuntimeError(f"{role_key} initialization failed; inspect database permissions without printing credentials")


try:
    initialize("POSTGRES_PRIMARY_DSN", "CACHE_RECEIPT_DSN", [
        "GRANT SELECT ON cache_domains,folder_read_versions,owner_read_versions,media_read_versions,file_entries,file_objects,object_variants,shares TO {role};",
        "GRANT SELECT,INSERT ON cache_projection_receipts TO {role};",
        "REVOKE UPDATE,DELETE ON cache_projection_receipts FROM {role};",
    ])
    initialize("POSTGRES_PRIMARY_DSN", "CORE_OUTBOX_DSN", [
        "GRANT SELECT ON outbox_events TO {role};",
        "ALTER ROLE {role} SET default_transaction_read_only=on;",
    ])
    if os.environ.get("AI_ENABLED", "false") == "true":
        initialize("AI_MIGRATION_DSN", "AI_OUTBOX_DSN", [
            "GRANT SELECT ON ai_task_outbox,ai_cache_projection_outbox TO {role};",
            "ALTER ROLE {role} SET default_transaction_read_only=on;",
        ])
        initialize("AI_MIGRATION_DSN", "AI_CACHE_SOURCE_DSN", [
            "GRANT SELECT ON ai_published_read_versions,cache_domains,cache_projection_receipts TO {role};",
            "REVOKE SELECT ON ai_task_outbox,ai_cache_projection_outbox FROM {role};",
            "ALTER ROLE {role} SET default_transaction_read_only=on;",
        ])
        initialize("AI_MIGRATION_DSN", "AI_CACHE_RECEIPT_DSN", [
            "GRANT SELECT,INSERT ON cache_projection_receipts TO {role};",
            "REVOKE UPDATE,DELETE ON cache_projection_receipts FROM {role};",
            "GRANT SELECT,DELETE ON ai_cache_projection_outbox TO {role};",
        ])
    print("Cache source/receipt role grants initialized; conditional reads remain under cache_domains control.")
except RuntimeError as error:
    print(str(error), file=sys.stderr)
    sys.exit(1)
