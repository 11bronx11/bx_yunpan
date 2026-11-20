"""Audit failed v3 canonical intents and all private keys under their exact prefixes."""
import json
import os
from pathlib import Path
import subprocess
import sys
import boto3
from botocore.config import Config

os.umask(0o077)
out = Path(sys.argv[1])
fixture = json.loads((out / 'private-fixture.json').read_text())
owners = ','.join("'" + u['id'] + "'" for u in fixture['users'])


def rows(role, query):
    return json.loads(subprocess.check_output(['docker', 'exec', 'bx-yunpan-' + role + '-1',
        'sh', '-c', 'exec psql -XAt -v ON_ERROR_STOP=1 -U "$POSTGRES_USER" -d "$POSTGRES_DB" -c "$1"',
        'audit', "SELECT coalesce(json_agg(q),'[]'::json) FROM (" + query + ') q']))


operations = rows('postgres', f"""SELECT o.id,o.state,o.last_error,o.completed_at,o.target_bucket,
    o.target_key,s.status AS session_status,s.reserved_bytes FROM storage_operations o
    JOIN upload_sessions s ON s.id=o.upload_session_id WHERE s.user_id IN ({owners})
    AND o.operation_type='canonical.ensure' AND s.status='failed'
    AND o.created_at>='{fixture['protocol_since']}'::timestamptz ORDER BY o.id""")
assert len(operations) >= 3, 'must exercise failed private canonical copies'
env = dict(x.split('=', 1) for x in json.loads(subprocess.check_output([
    'docker', 'inspect', '--format', '{{json .Config.Env}}', 'bx-yunpan-api-1'])))
client = boto3.client('s3', endpoint_url='http://127.0.0.1:9000', aws_access_key_id=env['S3_ACCESS_KEY'],
    aws_secret_access_key=env['S3_SECRET_KEY'], region_name=env.get('S3_REGION', 'us-east-1'),
    config=Config(signature_version='s3v4', connect_timeout=5, read_timeout=15))
for op in operations:
    assert op['state'] == 'failed' and op['completed_at'] and op['last_error'] == 'upload.commit_precondition_failed' and op['reserved_bytes'] == 0
    prefix = 'objects/compute/' + op['id'] + '/'
    assert op['target_key'] == prefix
    cleanup = rows('postgres', f"SELECT id,state,source_key FROM storage_operations WHERE operation_type='staging.delete' AND source_key LIKE '{prefix}%'")
    assert cleanup and all(c['state'] == 'succeeded' for c in cleanup), 'cleanup not complete'
    for page in client.get_paginator('list_objects_v2').paginate(Bucket=op['target_bucket'], Prefix=prefix):
        assert not page.get('Contents'), 'failed private output remains'
    tasks = rows('async-postgres', f"SELECT id,protocol_version,result_id,state,outcome FROM tasks WHERE kind='canonical.ensure' AND input->>'operation_id'='{op['id']}'")
    assert len(tasks) == 1 and tasks[0]['protocol_version'] == 3 and tasks[0]['result_id'] is None and tasks[0]['state'] == 'done' and tasks[0]['outcome'] == 'failed'
    op.update(cleanup=cleanup, private_objects=0, tasks=tasks)
report = {'status': 'PASS', 'failed_canonical_intents': len(operations), 'operations': operations}
(out / 'v3-failed-output-audit.json').write_text(json.dumps(report, indent=2) + '\n')
print(json.dumps({'status': 'PASS', 'failed_canonical_intents': len(operations), 'private_objects': 0}))
