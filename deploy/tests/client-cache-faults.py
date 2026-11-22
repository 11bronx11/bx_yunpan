"""Task-owned localhost cache fault injection. Run with the staging artifact directory.

Requires runtime/stage-env.json, runtime/stage-pids.json, runtime/redis.pid and
stage-ports.json. Refuses processes/containers outside this validation harness.
Secrets stay in local fixtures and subprocess arguments; reports contain proofs.
"""
import concurrent.futures
import json
import os
import signal
import subprocess
import sys
import time
import urllib.error
import urllib.request
import uuid
from collections import Counter
from pathlib import Path
from urllib.parse import urlsplit

task = Path(sys.argv[1]).resolve()
runtime = task / "runtime"
env = json.loads((runtime / "stage-env.json").read_text())
for name, database in [("POSTGRES_PRIMARY_DSN", "cache_stage_core"), ("ASYNC_CONTROL_DSN", "cache_stage_control"), ("AI_MIGRATION_DSN", "cache_stage_ai")]:
    connection = urlsplit(env[name])
    assert connection.hostname == "127.0.0.1" and connection.path == "/" + database, "dedicated cache staging databases required"
ports = json.loads((task / "stage-ports.json").read_text())
pids = json.loads((runtime / "stage-pids.json").read_text())
redis_pid = int((runtime / "redis.pid").read_text())
assert Path(f"/proc/{redis_pid}/comm").read_text().strip().startswith("redis-server")
assert Path(os.readlink(f"/proc/{pids['cache-worker']}/exe")) == task / "bins/cache-worker"
broker = "bx-cache-validation-mq-20261122"
assert subprocess.check_output(["docker", "inspect", broker, "--format", "{{.Name}}"], text=True).strip() == "/" + broker
report = {"checks": [], "started": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime())}
token = ""


def save():
    (runtime / "fault-results.json").write_text(json.dumps(report, indent=2))


def passed(name, **evidence):
    report["checks"].append({"name": name, **evidence})
    save()
    print("PASS " + name, flush=True)


def call(path, method="GET", body=None, headers=None, replica="api"):
    request = urllib.request.Request(
        f"http://127.0.0.1:{ports[replica]}" + path,
        data=json.dumps(body).encode() if body is not None else None,
        method=method,
        headers={"Content-Type": "application/json", "Authorization": "Bearer " + token, "X-Client-Cache-Protocol": "1", **(headers or {})},
    )
    start = time.monotonic()
    try:
        response = urllib.request.urlopen(request, timeout=8)
    except urllib.error.HTTPError as error:
        response = error
    with response:
        payload = response.read()
        return response.status, payload, {k.lower(): v for k, v in response.headers.items()}, round((time.monotonic() - start) * 1000, 2)


def sql(key, statement):
    result = subprocess.run(["psql", env[key], "-X", "-At", "-v", "ON_ERROR_STOP=1"], input=statement, text=True, capture_output=True)
    assert result.returncode == 0, "task database query failed"
    return result.stdout.strip()


def redis(*args, data=None):
    host, port = env["REDIS_CACHE_ADDR"].rsplit(":", 1)
    result = subprocess.run(["redis-cli", "-h", host, "-p", port, "--raw", *(str(arg) for arg in args)], input=data, capture_output=True, text=True)
    assert result.returncode == 0, "task Redis query failed"
    return result.stdout.strip()


def create(parent, name):
    status, body, _, _ = call("/api/v1/folders", "POST", {"parent_id": parent, "name": name}, {"Idempotency-Key": str(uuid.uuid4())})
    assert status == 201, (status, body)
    return json.loads(body)


def warm(path):
    for _ in range(100):
        current = call(path)
        assert current[0] == 200, current[:2]
        result = call(path, headers={"If-None-Match": current[2]["etag"]})
        if result[0] == 304:
            return current
        time.sleep(.1)
    raise AssertionError("conditional path did not warm")


def route_sql(replica):
    body = call("/metrics", replica=replica)[1].decode()
    return sum(float(line.rsplit(" ", 1)[1]) for line in body.splitlines() if line.startswith("bx_http_business_sql_total{") and 'route="/api/v1/folders/:folderId/children"' in line)


paused = set()
broker_stopped = False
try:
    username = "cache-fault-" + uuid.uuid4().hex[:12]
    registered = call("/api/v1/auth/register", "POST", {"username": username, "password": uuid.uuid4().hex + "!23"})
    assert registered[0] == 201
    session = json.loads(registered[1]); token = session["access_token"]; owner = session["user"]["id"]
    root = json.loads(call("/api/v1/folders/root")[1])["id"]
    folder = create(root, "fault-directory")["result"]["id"]
    path = f"/api/v1/folders/{folder}/children?limit=100"
    first = warm(path)
    epoch = first[2]["x-cache-epoch"]
    key = f"bx:read:v1:{epoch}:directory:{{{owner}:{folder}}}"

    before = {role: route_sql(role) for role in ["api", "api2"]}
    results = [call(path, headers={"If-None-Match": first[2]["etag"]}, replica="api" if i % 2 else "api2") for i in range(20)]
    delta = {role: route_sql(role) - before[role] for role in before}
    assert all(row[0] == 304 and row[1] == b"" for row in results), [row[0] for row in results]
    assert all(value == 0 for value in delta.values()), delta
    passed("two API replicas confirm warm bodies with zero request SQL", requests=20, sql_delta=delta)

    for mode in ["delete", "corrupt"]:
        if mode == "delete":
            redis("DEL", key)
        else:
            redis("SET", key, "{broken-json", "PX", "60000")
        cold = call(path, headers={"If-None-Match": first[2]["etag"]})
        assert cold[0] == 200 and json.loads(cold[1])["items"] == []
        first = warm(path)
        passed("Redis " + mode + " forces an authoritative 200 and recovers 304", status=cold[0], revision=cold[2]["x-scope-revision"])

    os.kill(pids["cache-worker"], signal.SIGSTOP); paused.add(pids["cache-worker"])
    old_record = redis("GET", key)
    os.kill(redis_pid, signal.SIGSTOP); paused.add(redis_pid)
    write = create(folder, "redis-down-write")
    floor = next(scope["revision"] for scope in write["affected_scopes"] if scope["type"] == "directory" and scope["resource_id"] == folder)
    results = [call(path, headers={"If-None-Match": first[2]["etag"], "X-Cache-Epoch": epoch, "X-Min-Scope-Revision": floor}) for _ in range(3)]
    assert all(row[0] == 200 and b"redis-down-write" in row[1] for row in results)
    durable = sql("POSTGRES_PRIMARY_DSN", f"SELECT count(*) FROM client_mutation_receipts WHERE operation_id='{write['operation_id']}';")
    assert durable == "1"
    os.kill(redis_pid, signal.SIGCONT); paused.remove(redis_pid)
    redis("SET", key, old_record, "PX", "60000")
    bounded = call(path, headers={"If-None-Match": first[2]["etag"], "X-Cache-Epoch": epoch, "X-Min-Scope-Revision": floor})
    assert bounded[0] == 200 and b"redis-down-write" in bounded[1]
    passed("Redis outage commits once; a restored stale proof cannot violate the mutation floor", outage_statuses=[row[0] for row in results], recovered_status=bounded[0], floor=floor, durable_receipts=int(durable))

    os.kill(pids["cache-worker"], signal.SIGCONT); paused.remove(pids["cache-worker"])
    operation = write["operation_id"]
    query = f"SELECT id::text||'|'||state||'|'||COALESCE(outcome,'') FROM tasks WHERE kind='cache.version.publish' AND input->>'operation_id'='{operation}';"
    for _ in range(200):
        status = sql("ASYNC_CONTROL_DSN", query)
        if "|done|succeeded" in status:
            break
        time.sleep(.1)
    else:
        raise AssertionError("cache projection did not recover after resume")
    task_id = status.split("|")[0]
    receipt = sql("POSTGRES_PRIMARY_DSN", f"SELECT source||'|'||outcome FROM cache_projection_receipts WHERE task_id='{task_id}';")
    assert receipt == "core|succeeded", receipt
    pg_revision = sql("POSTGRES_PRIMARY_DSN", f"SELECT children_revision FROM folder_read_versions WHERE folder_id='{folder}';")
    current = warm(path); projected = json.loads(redis("GET", key))
    assert projected["revision"] == pg_revision == current[2]["x-scope-revision"]
    passed("paused cache worker resumes through durable task and source receipt", task=task_id, state="done:succeeded", receipt=receipt, pg_revision=pg_revision, redis_revision=projected["revision"])

    # Hold only this dedicated clone's folders relation. With Redis stopped,
    # the first fallback waits; excess requests must consume the bounded 503 path.
    os.kill(redis_pid, signal.SIGSTOP); paused.add(redis_pid)
    lock = subprocess.Popen(["psql", env["POSTGRES_PRIMARY_DSN"], "-X", "-At", "-v", "ON_ERROR_STOP=1"], stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
    try:
        lock.stdin.write("BEGIN; LOCK TABLE folders IN ACCESS EXCLUSIVE MODE; SELECT 'locked';\n"); lock.stdin.flush()
        while lock.stdout.readline().strip() != "locked":
            assert lock.poll() is None, "test lock failed"
        with concurrent.futures.ThreadPoolExecutor(max_workers=8) as pool:
            pending = [pool.submit(call, path.replace("limit=100", f"limit={90+i}"), headers={"If-None-Match": current[2]["etag"]}, replica="api") for i in range(8)]
            time.sleep(.3)
            lock.stdin.write("COMMIT;\n"); lock.stdin.flush(); lock.stdin.close()
            overloaded = [future.result() for future in pending]
        lock.wait(timeout=5)
    finally:
        if lock.poll() is None:
            lock.terminate(); lock.wait(timeout=5)
    assert all(row[0] in [200, 503] for row in overloaded)
    assert any(row[0] == 503 for row in overloaded), "fallback budget did not reject excess distinct reads"
    assert all(row[2].get("retry-after") == "1" for row in overloaded if row[0] == 503)
    os.kill(redis_pid, signal.SIGCONT); paused.remove(redis_pid)
    warm(path)
    passed("concurrent fallback remains bounded while PG is blocked and Redis is unavailable", statuses=dict(Counter(row[0] for row in overloaded)), false_304=False)

    # Stop the broker application, retaining the container's fixed network
    # mapping and its data. Docker-assigned ephemeral host ports can change
    # across container restarts and would test a different endpoint instead.
    subprocess.run(["docker", "exec", broker, "rabbitmqctl", "stop_app"], check=True, stdout=subprocess.DEVNULL); broker_stopped = True
    write = create(folder, "mq-down-write")
    assert call("/health/ready")[0] == 200
    assert sql("POSTGRES_PRIMARY_DSN", f"SELECT count(*) FROM outbox_events WHERE payload->>'operation_id'='{write['operation_id']}';") == "1"
    subprocess.run(["docker", "exec", broker, "rabbitmqctl", "start_app"], check=True, stdout=subprocess.DEVNULL); broker_stopped = False
    for _ in range(300):
        status = sql("ASYNC_CONTROL_DSN", f"SELECT state||':'||COALESCE(outcome,'') FROM tasks WHERE kind='cache.version.publish' AND input->>'operation_id'='{write['operation_id']}';")
        if status == "done:succeeded":
            break
        time.sleep(.2)
    else:
        raise AssertionError("MQ application restart projection did not recover")
    passed("MQ application outage preserves the business write, Outbox and API readiness; reconnect completes projection", recovered_task=status)

    admin_env = os.environ.copy(); admin_env.update(env); admin_env.update({"CACHE_WRITERS_VERIFIED": "true", "CACHE_V3_VERIFIED": "true"})
    prior = warm(path)
    with (runtime / "cache-admin.log").open("w") as log:
        for action in ["disable", "rotate", "enable"]:
            result = subprocess.run(["python3", "deploy/cache-domain-admin.py", "core", action], env=admin_env, stdout=log, stderr=subprocess.STDOUT)
            assert result.returncode == 0, "task cache admin failed: " + action
            if action != "enable":
                read = call(path, headers={"If-None-Match": prior[2]["etag"], "X-Cache-Epoch": epoch, "X-Min-Scope-Revision": "9223372036854775807"} if action == "rotate" else {"If-None-Match": prior[2]["etag"]})
                assert read[0] == 200, read[:2]
                if action == "rotate":
                    assert read[2]["x-cache-epoch"] != epoch
                    passed("epoch rotation ignores an old epoch's maximal numeric floor", old_epoch=epoch, new_epoch=read[2]["x-cache-epoch"])
    warm(path)
    passed("operator disable/rotate/enable drains old control leases and restores conditional reads")
    report["status"] = "PASS"
except BaseException as error:
    report["status"] = "FAIL"; report["error"] = str(error); raise
finally:
    for pid in paused:
        os.kill(pid, signal.SIGCONT)
    if broker_stopped:
        subprocess.run(["docker", "exec", broker, "rabbitmqctl", "start_app"], check=True, stdout=subprocess.DEVNULL)
    save()
