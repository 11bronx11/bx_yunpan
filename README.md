# BX YunPan

React 18 + Go（Gin）的私有云盘：目录、分片直传、断点续传、SHA-256 秒传、分享、缩略图，以及可选的全文/语义检索和 RAG 问答。

当前入口见 [代码入口](#代码入口)。

## 当前架构

```text
浏览器 -- /api --> API -- gRPC + etcd --> ai-query -- core RPC --> core-internal
   |               |                       |                        |
   +-- /storage --> MinIO                AI PG（只读）           业务 PG（只读）
                   ^                       ^
业务 PG / outbox --> core-outbox-relay --> 控制 PG
AI PG / outbox ----> ai-outbox-relay -----^
                                            +--> async-control --> RabbitMQ
                          |               |
                    核心计算角色       AI 计算角色 / 独立 ES、QD projector
                          |               |
                       业务 PG           AI PG
```

业务 PG 保存用户、目录、文件、权限、配额和对象世代。控制 PG 保存任务链、依赖、任务状态、投递、预算和租约。AI PG 保存用户 AI 作业、规范源块、父子文本、向量、概览和发布版本。AI 在线角色没有业务 SQL 连接。Elasticsearch、Qdrant、Redis 都是可重建的加速层。Redis 不承担异步调度或选主。

`core-outbox-relay` 扫描 Core 的 `outbox_events`，独立进程 `ai-outbox-relay` 扫描 AI 的 `ai_task_outbox`。两个 Relay 共用计划解析和接管代码。控制库一次登记 inbox、任务链、节点、依赖与扫描位点，单节点也使用任务链。缓存更新通过本域 Outbox 提交单节点计划，回执写入本域的通用任务回执表。

上传字节通过同源 `/storage` 直接进入 MinIO。worker 领取后先查目标库回执，再按需要计算。在业务库或 AI 库提交成果与回执后，worker 向控制库登记完成，控制库放行已登记的后继，随后 worker 确认 RabbitMQ 通知。MinIO 与外部索引调用在领域事务外执行。

`ai-command` 在 AI PG 提交首建、重建、退役及对应任务计划，`ai-query` 从 AI PG 查询作业。Core 在上传提交和对象回收的业务事务里分别登记 AI 首建和退役的单节点计划，由 `core-rpc-worker` 执行。

全文准备、向量、概览、ES 和 Qdrant 独立执行。文本就绪即可全文检索和问答；向量/概览失败不挡文本。全文请求不调用 embedding，外部投影不可用或版本不完整时回退 AI PG。文件名搜索由 core 处理，AI 关闭时仍可用。

问答支持全盘、单文件和最多 50 个指定文件。权限范围先于召回，父子片按 token 预算组装；reranker 和回答使用证据前回验权限，返回引用前再次回验。引用带真实 source/content/parent/child 版本。普通 RAG 的相关片段召回不代表全文穷尽分析；概览使用完整规范源块分段归并。

支持现有文本、代码/配置、文本 PDF、DOCX、CSV、XLSX 解析。PPTX 完整解析、旧 DOC/PPT、扫描件 OCR 不属于已实现的文本能力。图片沿用独立缩略图链路；不支持在线预览的文件可查看信息并下载。

## 启动

要求 Docker Compose v2；宿主机开发要求 Go 1.25.13+、Node.js 22+。受限主机使用串行构建，后端可设 `GOMAXPROCS=2` 和 `go build -p=1`。

```bash
./deploy/init-env.sh              # 已有 deploy/.env 只补缺键，保留现值
./deploy/up.sh                    # 默认显式核心角色和独立 AI 角色
./deploy/status.sh
./deploy/config-check.sh
```

现有 v3 环境由 `up.sh` 停止写入角色后执行三库迁移。迁移保留任务 ID、预算、回执及 Core 和 AI 任务位点。业务旧作业表有数据时移至 `public_legacy_jobs`，空表直接删除。仍在使用旧异步协议的环境须先用对应发行版完成交接。

全新无 AI 安装使用 `./deploy/init-env.sh --no-ai`。已有配置切换时编辑 `deploy/.env` 中的 `AI_ENABLED=false`、`AI_PROVIDER=disabled`，再运行 `up.sh`。AI 内容搜索、问答和重建返回 `503 ai.unavailable`；文件名搜索、登录、列表、上传下载、分享和配额不依赖 AI。

配置唯一来源是 `deploy/.env`，不要提交。两个模板的键保持一致：[`deploy/.env.example`](deploy/.env.example)、[`deploy/.env.no-ai.example`](deploy/.env.no-ai.example)。默认 fake provider 可验证链路；真实 provider 的凭据仅由需要模型的角色使用。`AI_VECTORS_ENABLED`、`AI_SUMMARY_ENABLED`、`AI_ASK_ENABLED` 可独立关闭；全文准备不要求模型凭据。

启用 AI 时启动 `ai-outbox-relay`、`core-internal`、`core-rpc-worker`、`ai-command`、`ai-query`、`ai-content-worker`、`ai-embedding-worker`、`ai-summary-worker` 和 `parser-svc`。核心角色为 `async-control`、`core-outbox-relay`、`upload-worker`、`object-worker`、`media-worker`、`gc-worker` 和 `cache-worker`。`--ai-split` 和 `--distributed-workers` 是兼容参数。`aisvc combined` 已退出；`--aisvc-replicas N` 只扩容 `ai-query`。

```bash
./deploy/up.sh --search-backends --search-indexer # 独立 ES/QD 投影
./deploy/up.sh --no-build                        # 使用已构建镜像
./deploy/up.sh --observability
./deploy/logs.sh api ai-query ai-summary-worker
./deploy/down.sh                                # 保留数据卷
```

只配置 ES 或 Qdrant endpoint 时可单独启动对应 projector。投影 epoch 分别由 `AI_TEXT_INDEX_EPOCH`、`AI_VECTOR_INDEX_EPOCH` 控制。`AI_PROJECTION_NAMESPACE` 用于隔离目标，不能在多个环境间共用目标名。每个已发布版本的覆盖证明决定是否切换，AI PG 始终参与版本校验。

默认 Web 为 `http://127.0.0.1:3000`；API 由 Web 代理，`/docs` 提供随二进制发布的 OpenAPI。MinIO Console 为 `:9001`，RabbitMQ 管理界面为 `:15672`。AI gRPC 与数据库仅供内部访问。部署脚本不会自动归档旧表，也不删除旧数据或 purge 队列。

## 数据库迁移

业务、控制和 AI 库分别执行 `migrate up`、`migrate control up` 和 `migrate ai up`。基线都从 1 开始，分别为 8、4、6 组。空库完成迁移后即可启动服务。

用上一版基线初始化的库也要执行相应的 `up`，移除旧的异步协议字段和触发器，保留任务、AI 对象和回执。这也适用于原业务库 39 和已完成直接执行切换的控制库 7、AI 库 13。更早的库需使用对应发行版处理。基线的 `down-one` 适用于用当前迁移初始化的库。

历史业务库 AI 作业保留在原表。在线作业接口查询 AI PG 接单的作业。

## 宿主机开发

```bash
./deploy/init-env.sh
./deploy/infra-up.sh
./deploy/local-run.sh migrate up
./deploy/local-run.sh migrate control up
./deploy/local-run.sh migrate ai up
./deploy/local-run.sh reader-init
./deploy/local-run.sh ai-reader-init
```

每个进程在独立终端运行 `./deploy/local-run.sh ROLE`，角色见上文；前端运行 `./deploy/local-frontend.sh`。所有宿主机端点从同一份 `.env` 派生，metrics 端口按角色分配 `18083–18102`，可用调用环境 `WORKER_METRICS_ADDR` 覆盖。不要与 Docker 应用进程争用端口。


## 验证

```bash
cd backend
go build ./cmd/...
go vet ./...
go test -p=1 ./...
make proto
go generate ./api
python3 -m unittest parser_worker.test_parsers -v
cd ../web
npm run lint
CI=true npm test -- --runInBand
npm run build
```

集成测试必须使用跑过迁移的专用测试库。`TEST_POSTGRES_DSN`、`TEST_CONTROL_POSTGRES_DSN`、`TEST_AI_POSTGRES_DSN` 指向三个不同数据库；附加依赖变量与隔离边界见 AGENTS 和实现说明。未配置环境而 skip 不属于真实链路通过。不得将整个测试套件指向开发库。

`TestAISplitRealDependencies` 使用真实三库连接、MQ、MinIO、etcd、Go/Python parser、ES/QD 和 fake 模型；`deploy/tests/ai-browser.cjs` 配合该夹具验证真实浏览器交互。当前实际结果见实现说明，不代表真实模型效果、容量或跨主机 HA。

## 代码入口

- `backend/internal/aisystem`：源/文本/向量/概览、查询、发布、投影、清理、迁移。
- `backend/internal/core`、`internal/aigateway`：内部权限 RPC、AI 命令调用和公共 HTTP 适配。
- `backend/internal/asynccontrol`、`asyncjobs`：唯一执行权威、核心提交、后继与旧消息交接。
- `backend/internal/ai/rag`：父子切片；`backend/parser_worker`：Python 解析器。
- `backend/api/proto`、`api/openapi.yaml`：契约及生成入口。
- `backend/{migrations,control-migrations,ai-migrations}` 分别保存业务库、控制库与 AI 库的迁移。
- `web/src`：React/Ant Design 工作台；`deploy`：配置、Compose、启动、迁移与验证工具。
