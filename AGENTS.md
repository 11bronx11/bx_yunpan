# AGENTS.md

BX YunPan：React 18 + Go（Gin）的私有云盘，带分片上传、秒传、分享、缩略图和可选的 AI 检索与 RAG 问答。本文件给在这个仓库里工作的 coding agent 用，只写要跨多个文件才能看明白的东西，细节以源码为准。

## 先知道这几件事

- 异步执行使用独立控制 PG、RabbitMQ 和 worker。空库迁移完成后即可启动。2026-11-16 的异步与 AI 施工说明记录旧版本。
- **`docs/` 默认被 `.gitignore` 忽略**，只有白名单里的文件入库；`artifacts/` 整个忽略。新文档要入库，得在 `.gitignore` 加一行 `!docs/<文件名>`。
- **仓库里没有 CI 配置**（无 `.github/`），格式化、vet、测试都靠本地跑。
- 写验证报告的惯例：只写实际执行过的结果。单机 smoke、fake provider、静态检查不写成容量或高可用结论。

## 常用命令

后端，在 `backend/` 下，要求 Go 1.25.13+：

```bash
go build ./cmd/...
go vet ./...
go test -p=1 ./...                                   # 全量；集成用例缺环境变量时自动 skip
go test ./internal/outbox -run 'TestName' -count=1   # 单个测试
make fmt             # gofumpt + goimports
make lint            # golangci-lint，仓库里没有配置文件，用默认规则
make proto           # 改了 api/proto 后重新生成 internal/ai/pb、pbv2 和 internal/core/pb（生成物入库）
make proto-check     # 校验生成物没有漏提交
go generate ./api    # 改了 api/openapi.yaml 后重新生成 internal/contract/api.gen.go
```

HTTP handler 不依赖 `internal/contract` 的生成代码，改接口时要同时手改 `backend/api/openapi.yaml`（它被嵌入二进制，由 API 的 `/docs` 展示）。

集成测试靠环境变量开启，没设就 skip：

- `TEST_POSTGRES_DSN`：专用业务测试库；绝大多数集成用例
- `TEST_LEGACY_POSTGRES_DSN` 用于旧 Outbox、任务队列、workflow、AI、搜索和交接兼容用例，指向使用旧迁移建到 000039 的专用库。使用迁移建独立 schema 的兼容夹具同时读取 `TEST_LEGACY_MIGRATIONS_DIR` 中的原版 SQL。
- `TEST_LEGACY_SCHEMA_DIR` 可指向包含原控制、AI 及归档 SQL 的发行版 `backend` 目录，为历史协议用例提供夹具。
- `TEST_CONTROL_POSTGRES_DSN`：专用独立控制测试库
- `TEST_AI_POSTGRES_DSN`：专用独立 AI 测试库；`TEST_AI_SPLIT=true` 与真实 parser/etcd/ES/QD 等变量开启新三库链路
- `TEST_ASYNC_CORE=true` + `TEST_POSTGRES_READONLY_DSN`：开启真实 HTTP/MQ/MinIO 核心冒烟，读角色必须无业务写权限
- `TEST_RABBITMQ_URL` + `TEST_RABBITMQ_MANAGEMENT_URL`
- `TEST_MINIO_ENDPOINT` / `TEST_MINIO_ACCESS_KEY` / `TEST_MINIO_SECRET_KEY`
- `TEST_REDIS_ADDR`
- `TEST_SEARCH_ES_ENDPOINT` / `TEST_SEARCH_QDRANT_ENDPOINT`

夹具的隔离程度不一样：identity、outbox 等包在目标库里建独立 schema（RabbitMQ 用独立 vhost），结束时删除；storageops、recovery、upload 并发、sharing、search 等夹具使用独立迁移 schema；仍有兼容用例读写目标库 `public`，不能据此把整个测试套件指向开发库。outbox 的夹具还用 `CREATE TABLE ... LIKE public.<表>` 克隆表结构。所以要用一个跑过迁移的专用测试库，不要指向开发库。

初始迁移分为业务库 `backend/migrations`（1–11）、控制库 `backend/control-migrations`（1–7）和 AI 库 `backend/ai-migrations`（1–8）。空库直接执行相应的 `up`。既有库使用相应的 `up` 移除旧异步协议字段和触发器，保留任务、AI 对象及回执。支持的既有版本见 README。

```bash
./deploy/local-run.sh migrate up        # 业务库；还支持 down-one、version
./deploy/local-run.sh migrate control up # 独立控制库
./deploy/local-run.sh migrate ai up      # 独立 AI 库
./deploy/local-run.sh ai-reader-init     # query / commit / outbox 独立账号
```

前端，在 `web/` 下，要求 Node.js 22+：

```bash
npm run lint
CI=true npm test -- --runInBand                    # 全量
CI=true npm test -- --runInBand src/App.test.js    # 单个文件
npm run build
```

解析器（Python），在 `backend/` 下，依赖见 `requirements-parser.txt`：

```bash
python3 -m unittest parser_worker.test_parsers -v
```

整套 Docker 栈：

```bash
./deploy/up.sh [--no-build] [--distributed-workers] [--ai-split] [--redis-split] \
               [--search-indexer] [--search-backends] [--observability]
./deploy/status.sh          # 容器状态，并检查 Web、API、对象存储代理链路
./deploy/config-check.sh    # 运行中的容器与 deploy/.env 是否一致
./deploy/logs.sh [服务...]
./deploy/down.sh            # 保留数据；加 --volumes 会删掉数据库和对象
```

入口：Web `http://127.0.0.1:3000`，API `http://127.0.0.1:8081`（`/docs` 是接口文档），MinIO Console `:9001`，RabbitMQ 管理界面 `:15672`。

只用 Docker 跑基础设施、Go 和 React 跑在宿主机：

```bash
./deploy/init-env.sh [--no-ai]    # 生成 deploy/.env；已有文件只补缺键，保留现值
./deploy/infra-up.sh              # postgres、async-postgres、redis、minio、rabbitmq
./deploy/local-run.sh migrate up
./deploy/local-run.sh migrate control up
./deploy/local-run.sh reader-init
./deploy/local-run.sh api         # 各角色在独立终端运行，详见当前启动说明
./deploy/local-frontend.sh        # :3000
```

`local-run.sh` 和 `local-frontend.sh` 从 `deploy/.env` 派生宿主机地址，包括 RabbitMQ、业务只读 PG 和控制 PG；不要另外维护配置。默认宿主机 metrics 端口由角色分配为 18083–18104，可用调用环境中的 `WORKER_METRICS_ADDR` 覆盖。`worker` 只是 `async-control` 的兼容别名，不再启动计算角色。

## 架构

### 进程与部署形态

`backend/` 是一个 Go module。`cmd/*` 的入口装配在 `internal/bootstrap`。业务 PG 是唯一业务事实源；独立控制 PG 是唯一任务执行权威。MinIO 保存字节；Redis、Elasticsearch、Qdrant 是可重建的加速层。控制库可以位于独立 PG 实例，测试使用同一实例的两个数据库不等于实例资源隔离。

核心默认进程是 `api`、`async-control`、`core-outbox-relay`、`upload-worker`、`object-worker`、`media-worker`、`gc-worker`。核心部署启动 `cache-worker` 消费 Core 缓存队列，启用 AI 时另启 `ai-cache-worker` 消费 AI 缓存队列。两个角色各持本域 PG 和对应控制队列权限，共用缓存 Redis。AI 缓存任务和其他 AI 任务共用 `ai_task_outbox` 与 `ai-task-primary` 位点。`--distributed-workers` 现为默认形态的兼容参数。启用 AI 时启动 `ai-outbox-relay`、`core-internal`、`core-rpc-worker`、`ai-command`、`ai-query`、`ai-content-worker`、`ai-embedding-worker`、`ai-summary-worker` 和 parser，`--ai-split` 是兼容参数；ES/QD projector 分开启动。旧 `worker` 和 `outbox-relay` 分别映射控制和 Core Relay 角色，`maintenance-worker` 只映射 GC；不要与对应新角色一起启动。

核心 worker 通过 `dependencies.OpenAsync` 取得控制池、保留控制池、业务只读池及独立业务写池；`async-control` 连接控制 PG 和 RabbitMQ，负责调度、恢复及留存。独立的 `core-outbox-relay` 和 `ai-outbox-relay` 各持本域 Outbox 只读连接和控制 PG 连接，共用计划解析和接管代码。管理角色仍无业务写池。业务只读角色必须无写权限。API 不打开控制 PG 或 broker；其配置校验和 HTTP readiness 不要求二者健康。AI 命令和查询访问 AI PG，AI worker 和 projector 另使用控制 PG 和 RabbitMQ 执行任务。AI 通过 core RPC 获取权限、对象和短期授权。query 仅读发布视图。AI 命令、worker（含缓存）和 projector 使用 `AI_COMMIT_DSN` 提交结果与回执。两个 committer 入口明确拒绝启动。

### 异步链路与修改入口

Core 在 `outbox_events.task_plan` 保存任务计划，AI 在 `ai_task_outbox.payload` 保存同一 `TaskPlan` 契约。Relay 按可信来源校验任务域，单节点任务走同一接管事务。`asynccontrol/chains.go` 负责一次接收整链、依赖和等待节点。控制 PG 确认成功后放行已登记后继。AI worker 从本库回执解析前置版本，AI PG 汇总用户作业。

1. `outbox.AddTyped` 在事实事务内写 `outbox_events`。`asynccontrol.Relay` 用同语句快照的 `xmin` 和 `(event_xid, seq)` 索引读取。inbox、任务、来源及读取位点在控制库同事务接管。
2. 任务契约和预算在 `asynccontrol/model.go`，Core 在线任务计划由写入 Outbox 的业务事务生成，AI 计划在 `aisystem/task_plan.go` 生成。旧导入的业务表查询在 `asyncjobs/planner.go`，计算在 `asyncjobs/compute.go`，共享载荷在 `asyncprotocol`。新增类型还要同步领域提交函数。
3. 控制库在 `tasks` 内保存投递状态、计算预算、总期限和执行租约。调度器共用 `scheduler` 主租约并分开运行投递和恢复。MQ 的工作通知使用 `bx.async.v3.work.<queue>`，发到 worker 的并发和 prefetch 按消费者限制。
4. worker 领取后查稳定领域回执。查不到时计算并提交领域事务。查到回执或首次提交之后，调用 `Store.Complete` 登记结论，控制库放行已登记的后继，再 ACK。最后一次只读恢复无法确认提交时停止为 `needs_attention`。
5. 核心提交入口在 upload/objectstore/media 的 `async_commit.go` 或 `async.go`。AI 在本地事务发布类型化计算值和回执。事务内的对象存储和外部搜索请求由 worker 在领域事务外执行。
6. gc-worker 的命令消费者负责核心命令，后台循环提供上传到期补发和业务 Outbox 留存。到期补发和正常创建共用同一个本地 Outbox 入口。业务 `storage_operations` 保存意图与提交结论。控制库维护限制历史明细体量，保留终态屏障和预算。
7. `async-admin inspect` 定位任务。`redo` 校验当前前提并创建留痕子任务。领域回执与已有停止结论持续保留。

### 上传与对象模型

文件字节不经过 Go API：API 只签发预签名 URL，浏览器经同源的 `/storage` 直传 MinIO。逻辑文件（`file_entries`）和物理对象（`file_objects`，按 SHA-256 加大小内容寻址，带 `reference_count`）是分开的。秒传和分享导入都只是新增 entry 并给对象加引用。

创建、完成、中止这几个请求只改 PostgreSQL 状态，对 MinIO 的调用都由 worker 完成，所以一次分片上传是被异步任务一步步推进的：

`Create`（会话 `initializing`，登记 `multipart.create` 操作）→ upload 队列建好 multipart → 客户端传分片并确认 → `Complete`（`completing`，登记 `multipart.complete` 操作）→ `verifying`，发出 `object.verify_requested` → object 队列只校验 SHA-256/大小 → object worker 提交时校验前提，必要时登记安全世代复制 → upload 队列复制字节 → upload worker 建 entry、加引用、结算配额，并发出 `file.created` 和 `object.ready` → media worker 计算并发布缩略图。上传提交时登记单节点通知计划，`core-rpc-worker` 调用 `ai-command EnsureIndex`，AI 从自己的任务 Outbox 启动索引链。

引用归零的对象由 `object.gc_requested` 延迟回收，延迟由 `OBJECT_GC_DELAY` 控制，默认 24h。先由 gc-worker 的命令消费者授权进入 deleting，GC 删除对应世代字节后，再由 gc-worker 提交 deleted。暂存仅对 `staging/` 配过期规则；MinIO 省略 multipart lifecycle 时，使用操作专属 key 的延迟 sweep 和原生 stale-upload 兜底，不给正式 compute 输出设置自动过期。

### AI、解析与搜索

- API 的 `aigateway` 走 ai/v2 gRPC + etcd resolver；`core-internal` 提供带服务身份和 scope/processing grant 的 core/v1 RPC。AI 无业务 SQL、跨库 JOIN 或业务作业写连接。
- `AI_ENABLED=false` 时内容搜索/问答/重建返回 503，core 文件名搜索仍可用。文本准备不要求模型；`AI_VECTORS_ENABLED`、`AI_SUMMARY_ENABLED`、`AI_ASK_ENABLED` 各自开关。
- 控制 effect target 分 core / AI；AI worker 在 AI 库发布成果并写回执，控制确认时放行已登记的后继。
- `aisystem/task_plan.go`、`compute.go`、`direct.go`、`direct_projection.go`、`query.go` 分别负责计划、计算、发布、独立 ES/QD 投影、检索问答。source、text、vectors、summary 的 desired seq 和 active pointer 分开，失败快照不能覆盖新成功。
- 独立父子片由 `ai/rag/parent_child.go` 生成，子文本不要求向量。全文请求不调用模型；semantic 需要兼容 query embedding，hybrid 可文本降级。外部投影读必须有 AI PG active/coverage 证明，失败回退 PG。
- scope 先由 core 校验、分页后参与召回；reranker/模型之前及返回证据前回验。最多 50 个指定文件，不设每文件最多两片；引用含 source/content/parent/child 版本。普通 RAG 不代表全文穷尽分析。
- `parser-svc` 拉起 Python `parser_worker.server`；保留文本、PDF、DOCX、CSV、XLSX 等现有能力，不宣称 PPTX、旧 DOC/PPT 或 OCR 已完整支持。图片缩略图仍走原 media 链。
- 使用对应旧发行版的 `ai-upgrade.sh prepare/verify` 交接旧 AI 协议数据，再升级到当前版本。旧 computed 无证明时隔离，保留结果、预算和消息证据。新业务库直接初始化。
- AI staging、退休版本及未接纳外部物理输出按安全宽限清理；active、未提交结果、墓碑和 receipt 保留。维护任务只由控制库调度。

### 缓存与锁

- drive 使用客户端内存 + IndexedDB 保存稳定页面，普通目录不再使用服务端 JSONStore/L1 列表缓存。新协议 `X-Client-Cache-Protocol: 1` 的可信 Redis 命中可直接 304，不查业务 SQL 或调用 AI。版本/内容只在需取新内容时从同一 PG repeatable-read 快照获得；分页游标绑定账号、scope、epoch、revision、query。目录直接子项版本不递归传播祖先；tree、shares、media、AI 独立校验。
- 所有 writer 必须在领域事务末端通过 `readversions.Transaction` / `Mark` 统一排序推进受影响 scope，同时写 Outbox；HTTP `mutation` 协调器把 owner+Key 幂等回执纳入同一事务。分享创建回执 AEAD 加密，轮换时通过 `MUTATION_RECEIPT_PREVIOUS_SECRETS` 保留未过期回执解密能力；payload 到期后仍保留 Key 屏障。上传只在实际 entry 最终提交时返回持久目录 revision+epoch。
- Redis Lua 只单调投影已提交版本，不分配版本。冷回填必须先拿 nonce；可信截止固定，重复/旧事件不续期。API 的后台控制租约到期停止 304，Redis 故障走有预算的 PG 回源，满额503。`cache-worker` 在 SQL 事务外访问 Redis，再到各源域写通用任务回执；任务权威、预算与最后只读恢复仍在控制 PG。AI Outbox 清理由其独立安全位点约束。
- `CLIENT_CACHE_ENABLED` 和各源域 `cache_domains.conditional_enabled` 分开控制；新增迁移默认不开304。先迁移、运行 `cache-reader-init`、审计所有 writer 和回填，再用 `cache-domain-admin {core|ai} enable` 激活。故障回退用 disable，失信换代用 rotate，工具等旧租约退出且不清 Redis，不降级 writer 或删除版本/回执。详见根目录 `CLIENT_CACHE_REDIS_ETAG_EXECUTION_2026-11-21.md`。
- 原 owner content/ACL epoch 仍供 core/AI 授权使用，不能随旧 drive 读缓存删除。权限、配额、对象引用、新签发访问能力始终核对事实；公开分享下载仍经每次授权的代理。embedding 等独立缓存保留。
- 事务内互斥用 PG advisory lock（`platform/dblock`）。新异步模块/扫描租约位于控制 PG；Redis 不参与异步执行权威。配额热行是 `user_quota_usage.occupied_bytes`，身份行不再承接日常占用更新。

### 配置

环境变量在 `platform/config/config.go` / `async.go` 读取，入口调用 `LoadForRole`，按角色校验。`deploy/.env` 是唯一的配置来源，`deploy/compose.yaml` 用 `x-app-environment` 锚点把同一组变量传给各 Go 服务。新增一个变量要改四处：`config.go`、`compose.yaml` 的锚点、`deploy/.env.example`、`deploy/.env.no-ai.example`。两个模板的键必须保持一致。

### 前端

`web/` 是 Create React App 项目（React 18、Ant Design 5、JavaScript）。开发时 `src/setupProxy.js` 把 `/api` 代理到 API、把 `/storage` 代理到 MinIO，和线上 Nginx 的同源布局一致。

客户端读缓存实现位于 `web/src/cache/`，页面/弹窗通过共享 services 使用同一个读取仓库。缓存按账号及 core/AI 独立 epoch 隔离；logout/切账号同步中止旧会话并用 IndexedDB fence 拒绝晚写。媒体描述仅按可见需求批量请求，缩略图字节放 CacheStorage，签名 URL 仅内存按用途/节点身份短期复用；AI 状态独立受限轮询，不再嵌入目录主响应。
