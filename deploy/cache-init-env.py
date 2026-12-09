#!/usr/bin/env python3
"""Fill only missing cache role passwords; never change existing DSNs or keys."""
import os
from pathlib import Path
import re
import secrets
import sys

path = Path(sys.argv[1])
content = path.read_text()
values = dict(re.findall(r"^([A-Z][A-Z0-9_]*)=(.*)$", content, re.M))
for key in ("CACHE_RECEIPT_PASSWORD", "AI_CACHE_SOURCE_PASSWORD", "AI_CACHE_RECEIPT_PASSWORD", "CORE_OUTBOX_PASSWORD", "AI_OUTBOX_PASSWORD", "CORE_CACHE_CONTROL_PASSWORD", "AI_CACHE_CONTROL_PASSWORD"):
    if values.get(key):
        continue
    value = secrets.token_hex(32)
    if re.search(r"^" + key + r"=", content, re.M):
        content = re.sub(r"^" + key + r"=.*$", key + "=" + value, content, flags=re.M)
    else:
        content += "\n" + key + "=" + value + "\n"
path.write_text(content)
os.chmod(path, 0o600)
print("Cache receipt/source identities initialized; existing values preserved.")
