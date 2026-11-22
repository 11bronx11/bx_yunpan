# 异步验证入口

## 前端缓存浏览器回归

`frontend-cache-browser.cjs` 只验证当前前端生产构建。脚本在随机本地端口启动确定性的 HTTP 协议夹具，使用 Chromium 的真实 IndexedDB、CacheStorage、BroadcastChannel 和 Web Worker；不会连接开发或部署中的 API、PG、Redis、MQ 或 MinIO。15 个场景覆盖分页/304、刷新持久缓存、跨标签变化、独立路径与世代、离线恢复、404 撤下缓存、未知写回执恢复、秒传通知、目录/问答选择器、分享自然到期、退出及账号隔离。

```bash
cd web
npm run build
cd ..
CLIENT_CACHE_PLAYWRIGHT_MODULE=/absolute/path/to/node_modules/playwright \
  node deploy/tests/frontend-cache-browser.cjs artifacts/frontend-cache-browser-<唯一标识>
```

可用 `CLIENT_CACHE_CHROMIUM` 指定浏览器，`FRONTEND_CACHE_WEB_ROOT` 指定构建目录。输出含构建标识、浏览器版本、各场景结果及脱敏请求状态；失败时保存该轮截图和页面文本。使用独立的新输出目录保留失败证据。这里证明前端的协议处理和同步行为，真实后端依赖的集成验证另见 `client-cache-browser.cjs`。

## 已部署服务的最终黑盒验收

`final-acceptance.mjs` 对实际 `http://127.0.0.1:3000` 发送用户 HTTP 请求，创建带 `final_` 前缀的专属用户，执行上传/下载/分享/AI/竞态、32 并发尖刺与 600 秒浸泡，然后只读核对业务、控制和 AI 数据库。它使用现有 `bx-yunpan` Docker 服务；不创建隔离部署，不切换协议或修改配置，不清理测试数据。请只在允许测试账号、有限并发和模型调用的环境运行。

```bash
FINAL_OUTPUT=artifacts/final-acceptance-<唯一标识> node deploy/tests/final-acceptance.mjs
# private-fixture.json 出现后，可在另一个终端执行真实浏览器验收
node deploy/tests/final-browser.mjs artifacts/final-acceptance-<唯一标识>

# 独立重跑完整浸泡：重新登录，期间两次轮换 refresh cookie；覆盖输出前先保留旧证据
FINAL_OUTPUT=artifacts/final-acceptance-<标识> node deploy/tests/final-soak.mjs
# 所有写入停止后，核对该批用户拥有过的全部领域数据
FINAL_OUTPUT=artifacts/final-acceptance-<标识> node deploy/tests/final-supplement.mjs --reconcile
python3 deploy/tests/final-storage-audit.py artifacts/final-acceptance-<标识>
python3 deploy/tests/final-index-audit.py artifacts/final-acceptance-<标识>
python3 deploy/tests/final-broker-audit.py artifacts/final-acceptance-<标识>
python3 deploy/tests/final-intent-audit.py artifacts/final-acceptance-<标识>
```

Node 22+；Python 审计使用 boto3、requests。浏览器可用 `FINAL_PLAYWRIGHT_MODULE` 和 `FINAL_CHROMIUM_EXECUTABLE` 覆盖本机运行器。fixture 含专属测试登录凭据，输出目录权限 0700。`final-summarize.py` 专用于本次保留的分阶段证据，执行严格检查后生成根目录验收报告；不会把原始失败改写成成功。源码对应报告为 `FINAL_BLACKBOX_ACCEPTANCE_2026-11-20.md`。

### canonical.ensure 失败意图回归与定点修复

`intent-fix-e2e.mjs` 创建独立测试用户，通过真实 HTTP 做 4 轮 × 4 个同 owner、同内容并发上传。每轮要求一个成功、三个失败，并核对操作终态、失败码、完成时间、配额、引用及领域回执，下载成功文件校验 SHA-256。至少三个失败必须实际经过 canonical copy 提交，以免只覆盖复制之前的去重分支。

```bash
FINAL_OUTPUT=artifacts/intent-fix-<唯一标识> node deploy/tests/intent-fix-e2e.mjs
python3 deploy/tests/final-storage-audit.py artifacts/intent-fix-<唯一标识>
```

`repair-canonical-intents-20261120.py` 仅处理代码内固定的三条历史验收意图，不做全表修复。先验证控制任务 done/failed、result ID 和双摘要与领域回执一致、会话失败且预留为零、私有清理成功且 MinIO HEAD 返回 404，再在锁定操作/会话/回执的业务事务内补齐 failed、错误码和完成时间。完成时间取既有回执时间。默认只读；`--apply` 才写入，重复运行不重复更新。它不重开任务、不重新计算、不改配额或引用，也不删除字节。证据以每次运行的独立文件保留。

```bash
python3 deploy/tests/repair-canonical-intents-20261120.py --output artifacts/intent-repair-<标识>
python3 deploy/tests/repair-canonical-intents-20261120.py --apply --output artifacts/intent-repair-<标识>
```

### v3 切换后验收

先按 `PG_SIMPLIFICATION_EXECUTION_2026-11-19.md` 完成停旧写者、备份、控制任务交接、摘要节点交接、AI 激活及控制激活。实际配置必须同时设置协议 3、新队列前缀和真实旧前缀。`ai-direct-admin` 的 Compose 角色必须取得显式 AI 迁移 DSN；本次实际交接发现并补齐该接线。切换协议与执行 contract 归档是两个独立动作，以下脚本不归档或删除历史表。

```bash
FINAL_OUTPUT=artifacts/v3-<标识> node deploy/tests/v3-acceptance.mjs
# 留存运行状态基线后执行完整 600 秒浸泡；fixture 的第一个用户为新 v3 owner
FINAL_STATS_MODE=oneshot FINAL_OUTPUT=artifacts/v3-<标识> node deploy/tests/final-soak.mjs
FINAL_OUTPUT=artifacts/v3-<标识> node deploy/tests/v3-reconcile.mjs
python3 deploy/tests/final-storage-audit.py artifacts/v3-<标识>
python3 deploy/tests/final-index-audit.py artifacts/v3-<标识>
python3 deploy/tests/final-broker-audit.py artifacts/v3-<标识>
python3 deploy/tests/v3-failed-output-audit.py artifacts/v3-<标识>
```

`v3-acceptance.mjs` 重点验证旧文件/AI 可读性、新直接上传/缩略图、hash/abort/同内容竞态、AI 后继和摘要专用节点、作业 completion_refs，以及较小尖刺。旧 fixture 默认读取本次保留的 v2 验收账号，可用 `V3_LEGACY_FIXTURE` 指定。它会停启当前栈的 upload-worker，在停止期间提交 4 个真实上传，再用 `v3-broker-probe.py` 添加 12 条相同任务通知和 4 条旧协议通知；最终要求每个 create 仅执行一次、旧通知有隔离证据。请只在允许这些运行探针的栈执行。

`v3-snapshot.mjs` 按 owner、会话、文件、对象及 AI 复合对象身份收集新任务，对照稳定 task/input/effect/outcome 回执，并要求新任务不写旧 results/executions/task_deliveries/task_continuations，也不写 AI 通用 artifact。`v3-reconcile.mjs` 进一步检查旧表总行数无增长、终态意图和预留收敛、AI 作业引用、无到期工作、浸泡期间容器未重启。运行时创建的 fixture 含凭据，目录与文件权限沿用最终验收工具约定。

`FINAL_STATS_MODE=oneshot` 通过本机 Docker socket 对当前项目的运行容器读取单次资源统计，以 6 路有界请求采集 CPU 累计、内存、网络和 PID，避免全容器 `docker stats` CLI 等待第二帧。采样失败仍使浸泡失败；没有通过忽略监控错误改变通过条件。`v3-failed-output-audit.py` 则按失败操作的准确私有前缀列举字节，要求已清理、意图终结且控制任务不存在 result 指针。

## 专用资源验证

以下工具只用于专用测试资源，不读取 `deploy/.env`，不部署业务栈，也不删除已有数据库、bucket 或卷。

### 客户端缓存验证

`client-cache-browser.cjs` 使用专用账号和当前生产前端构建，验证跨标签页提交通知、IndexedDB 恢复和 304、离线恢复、响应丢失后的原操作确认、分页、真实上传下载、独立 AI 概览、缩略图字节复用、分享到期、删除及退出/切账号。输出目录必须已有权限为 0600 的 `browser-fixture.json`（`base`、`username`、`password`、`token`、`root`、`userId`）；`base` 仅接受 localhost 地址。报告不保存密码、token 或签名 URL。

```bash
CLIENT_CACHE_PLAYWRIGHT_MODULE=<独立运行器>/node_modules/playwright \
CLIENT_CACHE_CHROMIUM=<Chromium可执行文件> \
node deploy/tests/client-cache-browser.cjs <专用证据目录>/runtime
```

`client-cache-faults.py` 是 2026-11-22 隔离进程夹具的故障入口，读取其 `runtime/stage-env.json`、进程 PID 和端口记录，验证任务进程/容器身份后才注入故障。它会暂停专用 Redis/cache-worker、锁住专用 PG 的 folders 表、停止/启动 broker 应用，并在专用 core 域执行 disable/rotate/enable；不要用于开发或生产配置。结束或失败时恢复已暂停的进程及 broker 应用。原始日志和实际执行边界见根目录 `CLIENT_CACHE_VALIDATION_2026-11-22.md`。

```bash
PYTHONDONTWRITEBYTECODE=1 python3 deploy/tests/client-cache-faults.py artifacts/client-cache-validation-20261122
```

`async-check.py` 接收一个权限为 0600 的 JSON 对象，键为仓库测试实际使用的 `TEST_*` 环境变量。它核对真实数据库身份、业务 34/控制 2 的迁移历史，并在关闭会话只读设置后验证 reader 的 INSERT/UPDATE/DELETE/DDL 均被数据库权限拒绝。关键测试缺失、跳过、失败或命令超时均不能通过。原始退出码、JSON 测试事件、skip 和文件摘要写入输出目录。

业务库/控制库名必须明确包含 `test`、`async_` 或 `validation`。主机需提供 Go 1.25.13、Node 22、Docker、psql、Nginx；Go 由 `GOTOOLCHAIN=go1.25.13` 选择。Python 解析依赖来自 `backend/requirements-parser.txt`。进程验证额外使用 `minio==7.2.20`；浏览器使用独立 runner 的 `playwright@1.61.1`，不改前端依赖。

```bash
python3 -m venv artifacts/async-validation/venv
artifacts/async-validation/venv/bin/pip install -r backend/requirements-parser.txt minio==7.2.20
export PATH="$PWD/artifacts/async-validation/venv/bin:$PATH"

python3 deploy/tests/async-check.py --config /private/test-env.json --output artifacts/async-validation/my-run/regression --suite regression
python3 deploy/tests/async-check.py --config /private/test-env.json --output artifacts/async-validation/my-run/race --suite race
python3 deploy/tests/async-check.py --config /private/test-env.json --output artifacts/async-validation/my-run/web --suite web
python3 deploy/tests/async-check.py --config /private/test-env.json --output artifacts/async-validation/my-run/parser --suite parser
python3 deploy/tests/async-check.py --config /private/test-env.json --output artifacts/async-validation/my-run/static --suite static
```

用不同输出目录保留每次失败。后端套件和进程验证通过同一文件锁串行使用资源：同一 PG 实例的 xmin 跨数据库，暂停的事务会干扰另一个数据库中的 Relay。不要同时启动绕过此锁的故障测试。Redis 的 `CLIENT PAUSE` 只能对专用 Redis 开启；broker 重启/限额/网络故障也必须使用专用 broker，不能只凭 vhost 隔离判断安全。

当前四个已退役的旧执行链用例由名称精确排除；新的核心协议/核心冒烟必须实际通过。旧 taskqueue 传输兼容用例继续运行。子进程 helper、需要独立容器授权的旧稳定性/重启用例单列 skip，不计为通过。启用真实搜索和 parser 时，其关键测试同样必须实际出现并通过。

独立进程验证使用新数据库、新 bucket、独立队列前缀，启动双 API、双 control、双 committer 及四个计算角色，经过 Nginx 的 `/api` 和 `/storage`，输入全部走公开 HTTP。测试会暂停/强杀自己启动的进程，退出时恢复信号状态并停止这些进程；数据库、bucket 和队列现场保留。

```bash
# 在 backend 下；目录使用绝对路径，构建串行。
GOTOOLCHAIN=go1.25.13 go build -p=1 -o /absolute/test-binaries/ ./cmd/...

# 在仓库根目录；web-root 必须是本轮 npm run build 的生产构建。
python3 deploy/tests/async-process.py --config /private/test-env.json \
  --output artifacts/async-validation/my-run/process \
  --binaries /absolute/test-binaries --web-root "$PWD/web/build" --browser-wait 600
```

进程验证输出 `BROWSER_READY` 后，在另一个终端执行：

```bash
npm install --prefix artifacts/async-validation/browser-runner --no-audit --no-fund --ignore-scripts playwright@1.61.1
node artifacts/async-validation/browser-runner/node_modules/playwright/cli.js install chromium
ASYNC_PLAYWRIGHT_MODULE="$PWD/artifacts/async-validation/browser-runner/node_modules/playwright" \
  node deploy/tests/async-browser.cjs artifacts/async-validation/my-run/process
```

浏览器执行三次独立 context，包含 1440/390 视口、实际表单登录、新建目录、选文件上传、`/storage` PUT、下载 SHA、刷新和第二标签页；截图、trace 和结果保存在进程输出目录。trace、`private-env.json` 和 `browser-fixture.json` 包含测试登录/连接信息，不应公开发布。

这套入口覆盖有限的单机场景；不代表完整测试计划已通过，也不提供跨主机、基础设施集群、跨库 PITR 或容量认证。完整范围和首轮失败原因见本轮验证报告。


上传窗口核心冒烟：

`upload-smoke.py` 只执行上传相关的核心链路并等待浏览器，不运行现有 async-process.py 的故障演练。需要先启动专用 PG、MinIO、RabbitMQ 和 Redis，并提供已有 TEST_* 私有配置；会创建并保留新的业务/控制数据库、bucket 和测试账号，退出时只停止自己启动的应用与 Nginx 进程。输出中的 private-env.json、browser-fixture.json 和浏览器 trace 为私有验收材料。

```bash
# backend 下，串行构建本次实际使用的角色
GOTOOLCHAIN=go1.25.13 go build -p=1 -o /absolute/upload-smoke/binaries/ \
  ./cmd/api ./cmd/async-control ./cmd/committer ./cmd/upload-worker ./cmd/object-worker ./cmd/migrate

# 仓库根目录，web/build 应为当前源码的 npm run build 输出
PYTHONDONTWRITEBYTECODE=1 python3 deploy/tests/upload-smoke.py \
  --config /private/test-env.json --output /absolute/upload-smoke/run \
  --binaries /absolute/upload-smoke/binaries --web-root "$PWD/web/build"

# 输出 BROWSER_READY 后另一个终端运行
ASYNC_PLAYWRIGHT_MODULE=/absolute/browser-runner/node_modules/playwright \
  node deploy/tests/upload-browser.cjs /absolute/upload-smoke/run
```

浏览器覆盖单文件 4 片并发、暂停收尾批量确认、刷新后选择原文件只传缺失片、最终下载 SHA-256，以及 1440/390 视口截图。PUT 的短延迟仅用于稳定观察暂停操作。此入口不构成性能或深度故障验证。
