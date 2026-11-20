"""Publish bounded duplicates of real v3 HTTP-created tasks; no business SQL writes."""
import json
import os
from pathlib import Path
import subprocess
import sys
import requests

os.umask(0o077)
output = Path(sys.argv[1])
session_ids = json.loads(sys.argv[2])
quoted = ','.join("'" + str(x).replace("'", "''") + "'" for x in session_ids)
query = f"SELECT * FROM tasks WHERE kind='multipart.create' AND input->>'session_id' IN ({quoted}) ORDER BY id"
tasks = json.loads(subprocess.check_output(['docker', 'exec', 'bx-yunpan-async-postgres-1',
    'sh', '-c', 'exec psql -XAt -v ON_ERROR_STOP=1 -U "$POSTGRES_USER" -d "$POSTGRES_DB" -c "$1"',
    'probe', "SELECT coalesce(json_agg(q),'[]'::json) FROM (" + query + ') q']))
assert len(tasks) == len(session_ids)
env = dict(x.split('=', 1) for x in json.loads(subprocess.check_output([
    'docker', 'inspect', '--format', '{{json .Config.Env}}', 'bx-yunpan-rabbitmq-1'])))
http = requests.Session()
http.trust_env = False
http.auth = (env['RABBITMQ_DEFAULT_USER'], env['RABBITMQ_DEFAULT_PASS'])
published = []
for task in tasks:
    assert task['protocol_version'] == 3 and task['state'] == 'pending' and task['dispatch_generation'] > 0
    notice = {k: task[k] for k in ['contract_version', 'effect_target', 'semantic_key', 'input_digest', 'dispatch_generation']}
    notice.update(task_id=task['id'], version=3)
    queue = 'bx.async.v3.work.' + task['queue']
    for _ in range(3):
        response = http.post('http://127.0.0.1:15672/api/exchanges/%2F/amq.default/publish',
            json={'properties': {'delivery_mode': 2, 'content_type': 'application/json'}, 'routing_key': queue,
                  'payload': json.dumps(notice, separators=(',', ':')), 'payload_encoding': 'string'}, timeout=10)
        response.raise_for_status()
        assert response.json()['routed']
    # A stale v2 notice in the new queue must be isolated without claiming work.
    notice['version'] = 2
    response = http.post('http://127.0.0.1:15672/api/exchanges/%2F/amq.default/publish',
        json={'properties': {'delivery_mode': 2}, 'routing_key': queue,
              'payload': json.dumps(notice, separators=(',', ':')), 'payload_encoding': 'string'}, timeout=10)
    response.raise_for_status()
    assert response.json()['routed']
    published.append({'task_id': task['id'], 'duplicates': 3, 'wrong_protocol': 1, 'queue': queue})
(output / 'broker-probe.json').write_text(json.dumps({'published': published}, indent=2) + '\n')
print(json.dumps({'tasks': len(tasks), 'duplicates': len(tasks) * 3, 'wrong_protocol': len(tasks)}))
