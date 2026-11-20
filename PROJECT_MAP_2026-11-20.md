# BX YunPan 项目地图 · 2026-11-20

> 源码基线：`34e6fdfbec7380a227b99459c6b9a535f9dbe62c`，核对日期为 2026-11-20 UTC，开始核对时 Git 工作区干净。本文件为本次新建的地图，原有 `CODEBASE_MAP.md` 保留。
>
> 结论主要来自可执行入口、bootstrap 装配、具体函数、SQL、路由注册及部署脚本。旧地图、README、设计书、验收报告和源码注释都不单独作为实现证据。本文描述当前源码；“源码支持”“默认选择”“本地配置选择”“运行中已生效”是不同状态。
>
> 配套的 [源码清单](PROJECT_SOURCE_INDEX_2026-11-20.md) 给出所有 29 个 Go 可执行入口、46 条 HTTP 方法/路径、RPC、全部迁移序列、后端与前端文件、269 个模板配置键，以及测试文件。清单中的数量是文件或接口数量，不是测试通过数。

## 导航

- [1. 当前状态与系统全景](#map-1)
- [2. 目录和模块地图](#map-2)
- [3. 进程、队列与依赖](#map-3)
- [4. 数据归属、模型与迁移](#map-4)
- [5. HTTP、RPC 与鉴权](#map-5)
- [6. 身份、网盘、缓存与配额](#map-6)
- [7. 上传完整链路](#map-7)
- [8. 对象生命周期、GC 与缩略图](#map-8)
- [9. 分享、公开读取与导入](#map-9)
- [10. 异步系统：默认 v2 与可选 v3](#map-10)
- [11. AI 离线处理与版本发布](#map-11)
- [12. 解析器、分块、摘要与模型](#map-12)
- [13. AI 在线检索、问答与证据](#map-13)
- [14. 前端页面、状态和上传调度](#map-14)
- [15. 配置、构建、启动与交接](#map-15)
- [16. 健康检查、监控和当前覆盖缺口](#map-16)
- [17. 测试地图与本次核对边界](#map-17)
- [18. 修改入口、故障定位与阅读路线](#map-18)

<a id="map-1"></a>
## 1. 当前状态与系统全景

### 1.1 当前实现是什么

这是一个 React 浏览器应用和一个 Go module 组成的多进程私有云盘。用户面对的是目录、文件、上传、分享、搜索和问答；后端把在线事务、任务控制、外部计算、AI 内容发布分开处理。

最重要的四条数据边界是：

| 问题 | 权威来源 | 对应实现 |
| --- | --- | --- |
| 文件属于谁、目录在哪、配额是否够、分享是否有效 | 业务 PostgreSQL | identity / drive / upload / objectstore / sharing |
| 某任务能否开始、谁持有租约、还剩多少预算、是否结束 | 独立控制 PostgreSQL | asynccontrol |
| 哪个 source/text/vector/summary 版本已发布、可参与查询 | 独立 AI PostgreSQL | aisystem |
| 原文件、临时上传、正式对象和缩略图的字节 | MinIO | 浏览器 S3 请求、核心 worker、授权后的 AI 读取 |

RabbitMQ 传送工作通知；Redis 缓存派生读结果并限流；Elasticsearch 和 Qdrant 加速召回；etcd 发现内部服务。它们不接管上述三个数据库各自的权威。

### 1.2 源码中已经存在的状态

| 能力或结构 | 当前源码状态 | 需要区分的条件 |
| --- | --- | --- |
| 核心按角色运行 | 默认启动 API、control、upload/object/media/gc worker | `--distributed-workers` 已是兼容参数 |
| 三套 PG | 业务、控制、AI 有独立 DSN、迁移和角色权限 | 三个数据库不自动等于三个物理实例或 HA |
| worker 自行提交领域效果 | 默认 v2 已走计算、checkpoint、领域提交、报告控制库 | `committer` 和 `ai-committer` 已拒绝启动 |
| v3 直接执行 | 有核心/AI 直接 worker、稳定 receipt、交接和 contract 归档实现 | 默认协议仍为 2；升级和激活有单独条件 |
| AI 按能力分进程 | query、content、embedding、summary、projector 分开装配 | combined AI 入口已退役 |
| AI 发布与权限分离 | AI 只接独立 AI PG；权限和对象授权经 core RPC | query 账号只读发布视图；不直接读业务 SQL |
| 父子片与中文检索 | `parent-child-v4`、标题上下文、PG/ES 共用词项协议 | 老版本仍可为已接纳任务保留 |
| PG 向量召回 | HNSW 友好查询、事务内 iterative scan、候选不足时精确回退 | 实际能否用上索引仍受部署版本、数据和执行计划影响 |
| 浏览器上传并发预算 | 文件、分片、确认积压、hash、控制请求分别有门控 | 是每个浏览器运行实例的预算 |
| 搜索外部索引 | ES/QD 独立投影、coverage 证明、PG 回退、shadow 对照 | 默认 Go 配置仍读 PG；外部依赖要额外配置 |
| workflow、旧 dispatcher/recovery | 文件和兼容测试仍在 | 当前默认 bootstrap 没有启动旧执行链 |

依据：[API 装配](backend/internal/bootstrap/api.go)、[核心异步装配](backend/internal/bootstrap/async.go)、[AI 装配](backend/internal/bootstrap/ai_split.go)、[默认启动脚本](deploy/up.sh)、[向量查询](backend/internal/aisystem/query_vector.go)。

### 1.3 总体连接图

```mermaid
flowchart TB
  Browser["React 浏览器"] --> Web["Nginx / 开发代理"]
  Web -->|"JSON /api"| API["api"]
  Web -->|"分片 PUT /storage、普通文件读取"| S3[("MinIO")]
  API --> BPG[("业务 PG")]
  API -.-> Redis[("Redis / 进程 L1")]
  API -->|"ai/v2 查询"| Query["ai-query"]
  API -->|"公开分享：校验后代理字节"| S3
  Query -->|"发布视图"| APG[("AI PG")]
  Query --> Core["core-internal"]
  Core -->|"只读权限、对象、epoch"| BPG
  Query -.-> ES[("Elasticsearch")]
  Query -.-> QD[("Qdrant")]
  Control["async-control"] -->|"只读接管 Outbox"| BPG
  Control <--> CPG[("控制 PG")]
  Control --> MQ["RabbitMQ 工作通知"]
  MQ --> CW["upload / object / media / gc workers"]
  CW <--> CPG
  CW -->|"效果 + receipt"| BPG
  CW --> S3
  MQ --> AW["AI workers / projectors"]
  AW <--> CPG
  AW -->|"发布 + receipt"| APG
  AW --> Core
  AW --> Parser["parser-svc → Python"]
  AW -.-> Model["模型 provider"]
  AW -.-> ES
  AW -.-> QD
```

这里画的是当前角色关系，v2/v3 的执行差别见第 10 节。API 不打开控制 PG 或 RabbitMQ；一次 AI 在线查询也不依靠 MQ 来返回结果。图中省略了 etcd、监控、独立只读连接池和部分授权令牌。

### 1.4 先分清这些对象

| 名词 | 含义 |
| --- | --- |
| entry / 逻辑文件 | 用户目录下的名字、owner、folder、版本，引用一个 object |
| object / 物理对象 | SHA-256 + 大小识别的对象记录，带字节位置、引用计数、内容世代 |
| storage operation | 业务事务记录的存储意图及领域完成结论；新链路不把它作为另一套调度权威 |
| event | 业务事务追加的事实或命令意图；不表示订阅处理已经完成 |
| task | 控制库中具有稳定语义身份、输入摘要、预算和生命周期的执行单元 |
| result / checkpoint | v2 已接纳的计算结果，重试可以恢复提交；不等于领域效果已提交 |
| receipt | 与业务效果或 AI 发布同一事务写入的持久证明 |
| job | 用户看到的 AI 重建请求，可关联多个 task 与多个能力结论 |
| content generation | 同一个物理对象记录重新启用时区分字节生命周期的世代 |
| desired seq / active pointer | 某能力希望达到的请求序号 / 当前已正式发布的可用版本 |

协调协议 v2/v3、AI RPC 的 ai/v2、core/v1、事件名的 `.v1/.v2`、分块器版本是不同维度。切换协调协议不要求把所有契约名字改成 v3。

<a id="map-2"></a>
## 2. 目录和模块地图

### 2.1 仓库外形

```text
bx_yunpan/
├── backend/
│   ├── cmd/                         可执行入口
│   ├── internal/bootstrap/          进程装配与运行循环
│   ├── internal/                    业务、异步、AI、平台模块
│   ├── api/openapi.yaml             嵌入二进制的 HTTP 契约
│   ├── api/proto/                   ai/v1、ai/v2、core/v1
│   ├── migrations/                  业务迁移 1—37
│   ├── control-migrations/          控制迁移 1—6
│   ├── ai-migrations/               AI 迁移 1—12
│   ├── control-contract-migrations/ 显式 v3 控制归档
│   ├── ai-contract-migrations/      显式 v3 AI 归档
│   ├── archive-migrations/          旧业务库 AI/search 归档
│   ├── parser_worker/               Python 原生文档解析
│   └── Dockerfile / Dockerfile.parser
├── web/
│   ├── src/pages/                   六个产品页面
│   ├── src/contexts/                登录、上传、问答状态
│   ├── src/services/                HTTP、上传调度、hash、轮询
│   ├── src/components/              操作弹窗与视觉组件
│   ├── src/styles/                  样式和 token
│   └── nginx-app.conf               同源 API / storage 代理
├── deploy/                          配置模板、Compose、脚本、可观测性
├── docs/                            当前与历史说明混存，按白名单跟踪
├── artifacts/                       被忽略的本地验证产物
├── logs/、backend/logs/              运行日志
└── 根目录地图、计划、施工书、验收报告
```

`backend/bin`、`web/build`、`web/node_modules`、日志和 artifacts 是本地或构建产物，不是阅读当前源码的主入口。目录存在也不表示其中有实现，例如当前 `internal/eventstream/`、`cmd/tokenprobe/` 没有相应 Go 实现入口。

### 2.2 后端模块的责任

| 模块 | 输入与输出、主要责任 | 当前状态与阅读入口 |
| --- | --- | --- |
| bootstrap | 配置 → 连接池、服务、HTTP/RPC、worker 循环 | [api.go](backend/internal/bootstrap/api.go)、[async.go](backend/internal/bootstrap/async.go)、[ai_split.go](backend/internal/bootstrap/ai_split.go) |
| identity | 注册/登录/刷新、用户信息、配额占用 | [service.go](backend/internal/identity/service.go)、[token.go](backend/internal/identity/token.go) |
| drive | owner + folder/file + 操作 → 目录/entry 事务、分页、读取 URL | [service.go](backend/internal/drive/service.go)、[files.go](backend/internal/drive/files.go) |
| upload | 上传请求/分片确认 → 会话、存储意图、异步领域落账 | [service.go](backend/internal/upload/service.go)、[parts.go](backend/internal/upload/parts.go)、[async_commit.go](backend/internal/upload/async_commit.go) |
| objectstore | 内容身份/引用变化/删除结果 → 对象状态与 GC 意图 | [service.go](backend/internal/objectstore/service.go)、[async_commit.go](backend/internal/objectstore/async_commit.go) |
| media | 已就绪图片 → 缩略图字节、变体记录、预览 URL | [async.go](backend/internal/media/async.go)、[service.go](backend/internal/media/service.go) |
| sharing | 分享管理、Key 解析、短期访问、事务导入 | [service.go](backend/internal/sharing/service.go)、[management.go](backend/internal/sharing/management.go)、[http.go](backend/internal/sharing/http.go) |
| ownerepoch | owner 事务变化 → 内容/ACL epoch | [epoch.go](backend/internal/ownerepoch/epoch.go) |
| outbox | 领域事务 → 类型化事实事件、AI 意图 | [compat.go](backend/internal/outbox/compat.go)、[ai_intent.go](backend/internal/outbox/ai_intent.go)；旧 dispatcher 仍保留 |
| storageops | S3 操作业务意图 → 幂等记录和事实事件 | [operations.go](backend/internal/storageops/operations.go)；旧执行租约方法仍保留 |
| eventcontract | 类型化 payload → 版本信封与输入校验 | [registry.go](backend/internal/eventcontract/registry.go)、[envelope.go](backend/internal/eventcontract/envelope.go) |
| asyncprotocol | 核心 task 的冻结输入、计算输出、领域决策 | [contract.go](backend/internal/asyncprotocol/contract.go) |
| asynccontrol | 事件接管、任务权威、预算、租约、MQ、终态、维护 | [model.go](backend/internal/asynccontrol/model.go)、[store.go](backend/internal/asynccontrol/store.go)、[runtime.go](backend/internal/asynccontrol/runtime.go)、[direct.go](backend/internal/asynccontrol/direct.go) |
| asyncjobs | 业务事件 → 核心任务；外部 I/O → 领域提交 | [planner.go](backend/internal/asyncjobs/planner.go)、[compute.go](backend/internal/asyncjobs/compute.go)、[committer.go](backend/internal/asyncjobs/committer.go)、[direct.go](backend/internal/asyncjobs/direct.go) |
| aigateway | 已鉴权 HTTP → 业务本地命令或 AI v2 查询 | [http.go](backend/internal/aigateway/http.go)、[status.go](backend/internal/aigateway/status.go) |
| core | scope/processing grant → 权限内文件、对象读取授权、证据回验 | [service.go](backend/internal/core/service.go)；[command.go](backend/internal/core/command.go)由 API 写用户作业 |
| aiprotocol | AI 意图、profile、scope、发布引用、稳定身份 | [model.go](backend/internal/aiprotocol/model.go) |
| aisystem | AI task → source/text/vector/summary/投影；发布数据 → 查询回答 | [planner.go](backend/internal/aisystem/planner.go)、[compute.go](backend/internal/aisystem/compute.go)、[publish.go](backend/internal/aisystem/publish.go)、[query.go](backend/internal/aisystem/query.go) |
| ai | 当前链复用 provider、reranker、parser、RAG；同时保留旧 AI service | [provider.go](backend/internal/ai/provider.go)、[reranker.go](backend/internal/ai/reranker.go)、[rag/](backend/internal/ai/rag/)；不能把整个包判为退役 |
| textsearch | 原始文本 → PG/ES 一致的中文、混合文字词项 | [lexical.go](backend/internal/textsearch/lexical.go) |
| search | 旧业务库投影、回填、外部索引适配 | [backfill.go](backend/internal/search/backfill.go)、[external.go](backend/internal/search/external.go)；当前独立 AI 投影主要在 aisystem |
| taskqueue | 旧 RabbitMQ 执行层及导入兼容 | 不在当前默认控制执行链；新 broker 在 asynccontrol |
| recovery | 旧业务表和消息丢失巡检 | 默认 bootstrap 未启动旧 reconciler |
| workflow | workflow/step/command 去重实现 | 未接入当前启动链 |
| contract | OpenAPI 生成代码 | 当前 Gin handler 没由它驱动 |
| testdb / testfault | 专用 schema 夹具、故障注入 | 测试支撑，不是线上权威 |

### 2.3 platform 层

| 子模块 | 职责 |
| --- | --- |
| config | 读环境变量、按角色校验、构造 AI profile |
| dependencies | 明确打开业务/控制/AI 池；只读与协议标记；启动时检查权限 |
| httpapi | Gin 基础路由、request ID、错误 envelope、日志、恢复、限流门控、metrics |
| grpcx | RPC 超时、有限读取重试、熔断、metrics、request ID、trace |
| serviceauth | 服务 Bearer 身份、Ed25519 grant、可选 TLS/mTLS |
| registry | etcd TTL 注册、watch resolver、地址更新 |
| storageurl | S3 预签名与浏览器同源路径 |
| cache | L1 LRU、Redis L2、singleflight、防回源击穿、embedding cache |
| dblock | PG 事务 advisory lock；同时保留旧 RedisLock 实现 |
| dbmetrics / health / tracing / logging | 连接池、健康探针、OTel、结构化日志 |
| worker | 旧 taskqueue 的角色、middleware、metrics 辅助；新 async runtime 自有执行循环 |

<a id="map-3"></a>
## 3. 进程、队列与依赖

### 3.1 默认长期运行角色

`cmd` 数量不等于需要启动的服务数量。当前核心默认为 6 个 Go 角色，另有 Web；启用 AI 再增加 core-internal、query 和 3 个能力 worker，解析器及外部投影按配置选择。

| 进程 | 主循环/入口 | 实际连接和能力 |
| --- | --- | --- |
| api | `RunAPI` | 业务 PG 写池、S3 client/presigner、Redis；可选 ai-query gRPC；没有控制 PG/MQ 连接 |
| async-control | `RunAsync` | 控制普通池 + 保留池、业务主库只读池、MQ；relay、scheduler、dead letter、控制维护；无业务写池/S3 client |
| upload-worker | `RunAsync` | 控制两池、业务只读池、独立业务写池、S3；消费 upload |
| object-worker | 同上 | 校验字节、SHA-256/大小，提交上传验证决策；消费 object |
| media-worker | 同上 | 计算并提交缩略图；消费 media |
| gc-worker | 同上 | 消费 gc 和 core-command；存储生命周期、Outbox 留存、上传到期扫描 |
| core-internal | `RunAISplit` | 业务只读 PG、S3 presigner；提供 core/v1；无控制库/MQ/AI PG |
| ai-query | `RunAISplit` | AI 只读 PG、core RPC、provider/reranker、可选 Redis embedding cache、ES/QD；无控制池/MQ |
| ai-content-worker | `RunAISplit` | AI 写池、控制普通池 + 保留池、MQ、core RPC、parser；消费 ai-content 和单并发 ai-maintenance |
| ai-embedding-worker | 同上 | 消费 ai-embedding；embedding provider 与 AI 发布 |
| ai-summary-worker | 同上 | 消费 ai-summary；summary provider、私有摘要节点/检查点与发布 |
| ai-text-projector | 同上 | 消费 ai-project-text；ES 物理投影与 AI PG 证明 |
| ai-vector-projector | 同上 | 消费 ai-project-vector；QD 物理投影与 AI PG 证明 |
| parser-svc | `RunParserSvc` | gRPC front、受控 Python 子进程、本机 HTTP；可选 etcd 注册；不打开上述 PG |

AI 后台角色目前通过相同函数建立 core/parser 客户端对象；这不表示每类任务都会调用所有下游。实际远程调用由对应 compute 分支决定。

依据：[核心依赖打开](backend/internal/platform/dependencies/async.go)、[AI 依赖打开](backend/internal/platform/dependencies/ai.go)、[角色装配](backend/internal/bootstrap/ai_split.go)。

### 3.2 队列与消费者

| 逻辑队列 | 主要任务 | 当前消费者 |
| --- | --- | --- |
| upload | multipart.create、multipart.complete、canonical.ensure | upload-worker |
| object | upload.verify | object-worker |
| media | thumbnail | media-worker |
| gc | multipart.abort/sweep、staging/object/variant/output.delete | gc-worker |
| core-command | upload.expire、object.authorize_delete、failure.converge、ai.job.finish | gc-worker 的独立单并发消费者 |
| ai-content | intent.apply、source.prepare、text.build、object.tombstone、capability.finish | ai-content-worker |
| ai-embedding | embedding.generate | ai-embedding-worker |
| ai-summary | summary.generate | ai-summary-worker |
| ai-project-text / ai-project-vector | project.text / project.vector | 对应 projector |
| ai-maintenance | artifact.gc | ai-content-worker 的独立单并发消费者 |

默认工作通知路径为 `bx.async.v2.work.<queue>`，还有 `<prefix>.dead`。当前 broker 使用 durable direct exchange 和 quorum queues，工作队列有长度上限、delivery limit、dead letter 和 publisher confirm。应用级重试时间在控制 PG，不由 RabbitMQ TTL 队列计时；没有新链路结果队列。

`CoreRegistry` 还保留 `ai.index`、`ai.reprocess`、`search.project` 等旧任务定义，导入工具仍需识别它们；不能据定义存在就启动旧 AI/search 消费者。

依据：[核心任务定义](backend/internal/asynccontrol/model.go)、[AI 定义](backend/internal/aisystem/planner.go)、[broker](backend/internal/asynccontrol/broker.go)。

### 3.3 旧入口、管理入口

| 入口 | 当前行为 |
| --- | --- |
| worker、outbox-relay | 只映射 async-control |
| maintenance-worker | 只映射 gc-worker |
| aisvc | `AI_SERVICE_ROLE=query` → ai-query；`indexer` → ai-embedding-worker；combined 退出 |
| search-indexer | 要求 `AI_PROJECTION_ROLE=text\|vector`，映射显式 projector；未指定则退出 |
| committer、ai-committer | 直接打印退役信息并退出 1 |
| migrate | 业务/控制/AI/旧业务 AI 归档/控制 v3 contract 迁移 |
| async-import | 首次从旧业务执行系统导入；不是已有控制库的日常重建命令 |
| async-handover | inspect / transfer / activate，协议决定交接方向 |
| async-admin | inspect、校验前提后创建 redo 子任务 |
| ai-migrate / ai-upgrade.sh | 旧业务 AI 向独立 AI PG 的保留数据交接与归档 |
| ai-direct-admin | 独立 AI PG 的 v3 transfer / activate / archive |
| migrate-asynq | 旧 Redis/Asynq 输入的离线导入工具 |
| search-backfill | 操作旧业务库 search 投影；不是独立 AI 发布链的默认启动步骤 |

完整入口及源码见 [入口清单](PROJECT_SOURCE_INDEX_2026-11-20.md#commands)。

<a id="map-4"></a>
## 4. 数据归属、模型与迁移

### 4.1 业务库

| 数据组 | 主要关系 | 用途与当前边界 |
| --- | --- | --- |
| 身份 | users、refresh_sessions | 身份、配额上限、refresh family；日常占用热行已拆出 |
| 目录 | folders | owner 目录树、名字、parent、版本、软删除 |
| 逻辑文件 | file_entries | owner/folder/name/object/version/软删除；不保存文件字节 |
| 物理对象 | file_objects | hash、大小、MIME、bucket/key、引用数、状态、内容/GC 世代 |
| 上传 | upload_sessions、upload_parts | 预留配额、multipart 信息、确认的分片、状态与幂等键 |
| 配额 | user_quota_usage | occupied_bytes = 已占用逻辑量 + 尚未结算预留量 |
| 分享 | shares、share_imports | Key 摘要、有效性、源文件快照、版本、导入幂等结果 |
| 媒体 | object_variants | 缩略图的物理位置、尺寸、pipeline、ready 状态 |
| 版本 | owner_content_epochs、owner_async_epochs | 前台/后台内容计数；ACL epoch 在前者 |
| 事实和意图 | outbox_events、storage_operations | 事务事实事件、存储业务意图；任务租约归控制库 |
| 效果证明 | async_commit_receipts | 领域幂等与崩溃恢复；37 追加 v3 身份字段 |
| AI 命令/作业 | ai_resource_intents、ai_job_requests、async_tasks | 用户请求、每能力 seq、job 返回状态；不是执行权威 |
| AI 切换标记 | ai_split_cutovers | 表示旧 AI 切换流程的标记，不自动移动数据 |

业务迁移还定义过 `ai_documents/ai_chunks/ai_document_versions`、旧 `search_*`、`outbox_deliveries/outbox_recoveries`、`task_results/task_failures/task_executions`、`workflow_*` 等。它们可能被保留、用于导入或在专门归档阶段移动；不能把它们视作当前在线 AI/控制表。

### 4.2 控制库

| 数据 | 含义 |
| --- | --- |
| tasks | 执行权威：语义身份、冻结输入、协议、生命周期、预算、租约、终态 |
| task_sources | 任务由哪些事件/扫描/管理动作产生 |
| event_inbox | 接管后的事件身份、摘要、冻结计划与隔离结论 |
| relay_positions | 业务 Outbox 安全接管位置 `(xid, seq)` |
| module_leases | relay、维护、到期扫描等模块租约 |
| scan_positions | 有界业务扫描游标 |
| quarantines | 非法输入、身份冲突、传输证据等隔离记录 |
| ai_job_task_links、ai_job_aggregates | 用户作业与底层 task 的关联、汇总与结束任务 |
| control_settings | 当前激活协议等设置 |
| results、executions、task_deliveries、task_continuations | 默认 v2 的结果、执行/输出线索、投递、冻结后继；v3 不写这些执行详情 |
| ai_job_observers、coordination_handover/messages | 兼容交接、旧观察者和消息证据 |

`queue_budgets`、`write_budget/write_permits`、`committer_members` 等表仍可在普通迁移后的库中存在，但当前 v2 不再走旧全局写许可/结果分片/owner 公平调度。存在的表结构不能替代运行调用链。

v3 将投递状态、publish token/lease、receipt 检查状态内嵌到 tasks。完成控制事务登记后继与作业引用；显式 contract 迁移才归档旧表和删去旧 task 详情字段。

### 4.3 AI 库

| 数据组 | 主要关系 | 作用 |
| --- | --- | --- |
| 对象头 | ai_objects | 内容身份、writer protocol、desired seq、active 指针、墓碑 |
| source | ai_sources、ai_source_blocks | 不可变解析版本、原始结构块、位置与质量/coverage |
| text | ai_content_versions、ai_parent_chunks、ai_child_chunks | 文本版本、父上下文、子召回片 |
| vector | ai_embedding_sets、ai_chunk_vectors | 模型/profile 兼容身份、子片向量；维度 1024 |
| summary | ai_summaries | 正式摘要、标签、语言及覆盖信息 |
| capability | ai_capability_status | 每能力最近构建状态、错误和已发布版本 |
| publication | ai_commit_receipts | AI 发布事务的持久效果证明 |
| staging | ai_artifact_manifests | v2 计算产物和摘要私有 checkpoint；v3 不再把通用 manifest 作为计算发布通道 |
| v3 摘要节点 | ai_summary_nodes | 多级摘要的可恢复私有节点 |
| projection | ai_projection_targets、ai_projection_states、ai_orphan_projections | 外部物理目标、coverage/active 证明、未接纳输出清理线索 |
| migration | ai_migration_runs/items/legacy_tasks | 旧数据交接、批次证明与隔离保留 |
| query views | ai_published_*、ai_projection_catalog | query 可读范围；不等于所有 staging 数据可见 |

`ai-query` 只读发布视图，启动时检查它不能写对象/receipt、不能读 staging/private summary。后台实际使用 `AI_COMMIT_DSN`；`AI_COMPUTE_DSN` 是历史兼容账号，不是当前在线计算连接池。

### 4.4 逻辑关系图

```mermaid
flowchart LR
  U["用户"] --> F["folders"]
  U --> E["file_entries"]
  F --> E
  E --> O["file_objects"]
  O --> Bytes["MinIO bucket/key"]
  O --> V["object_variants"]
  E --> S["shares"]
  U --> Upload["upload_sessions / upload_parts"]
  Upload --> O
  Upload --> E
  O -.-> AI["AI PG object + content_generation"]
  AI --> Source["source / blocks"]
  Source --> Text["content / parents / children"]
  Text --> Vec["embedding set / vectors"]
  Source --> Summary["summary"]
```

跨数据库虚线是协议身份关联，不是跨库外键或 JOIN。分享导入和秒传新增逻辑 entry/引用，不额外复制相同物理字节。同一 owner 对同一 object 只允许一条未删除 entry，受部分唯一索引保护，因此不是任意位置都能重复放同内容文件。

### 4.5 迁移的六个独立序列

| 目录 | 源码最大版本 | 如何选择 | 代表性变化 |
| --- | --- | --- | --- |
| migrations | 37 | `migrate up` | 33 拆控制边界/配额/epoch；35 AI intent/job；36 切换标记；37 direct receipt |
| control-migrations | 6 | `migrate control up` | 5 worker 自提交与交接；6 direct 执行字段/协议 |
| ai-migrations | 12 | `migrate ai up` | 8 中文词项；9 标题；10 摘要 checkpoint；11 向量查询；12 direct 发布/节点 |
| archive-migrations | 1 | `migrate archive up`，由 ai-upgrade 组织 | 旧业务 AI/search 表归档，需切换证明 |
| control-contract-migrations | 1 | 显式 `migrate control-contract up` | v3 激活且旧结果/租约/observer 核清后，归档 v2 控制详情 |
| ai-contract-migrations | 1 | `ai-direct-admin archive` | 先跨控制/AI 库核验，再归档旧 manifest/migration 关系 |

本次没有连接数据库检查 `schema_migrations`，以上是源码文件版本。业务 36 不是自动搬表操作；普通 `up` 不会顺便执行两个 contract 序列。

依据：[所有迁移索引](PROJECT_SOURCE_INDEX_2026-11-20.md#sql)、[migrate 入口](backend/cmd/migrate/main.go)、[AI 权限检查](backend/internal/platform/dependencies/ai.go)。

<a id="map-5"></a>
## 5. HTTP、RPC 与鉴权

### 5.1 请求进入系统后的顺序

`浏览器 → Nginx/CRA proxy → Gin 中间件 → Authenticate → handler → service → 业务事务 → JSON 返回`。

API 的全局中间件包括 OTel、request ID、Outbox 上下文、HTTP metrics、访问日志、panic recovery、请求体大小限制。业务路由注册在 `/api/v1` 下。API 不等待异步 worker 完成整条链路才返回上传会话或 AI job。

| API 组 | 能力 | 主要源码 |
| --- | --- | --- |
| `/auth/*`、`/users/me*` | 注册、登录、refresh、logout、用户和配额 | [identity/http.go](backend/internal/identity/http.go) |
| `/folders/*` | root、children、breadcrumb、创建、改名、移动、删除 | [drive/http.go](backend/internal/drive/http.go) |
| `/files/*` | 元数据、改名、移动、删除、download-url、preview | [drive/file_http.go](backend/internal/drive/file_http.go) |
| `/uploads/*` | 创建、列出活跃、读取、中止、批量签名、确认、完成 | [upload/http.go](backend/internal/upload/http.go) |
| `/shares/*` | 管理、有效期更新、撤销、导入 | [sharing/http.go](backend/internal/sharing/http.go) |
| `/public/shares/*` | resolve、content、file 字节读取 | 同上；公开路径仍需 Key 或短期分享凭证 |
| `/search` | name/fulltext/semantic/hybrid | [aigateway/http.go](backend/internal/aigateway/http.go) |
| `/ai/ask`、`/ai/files`、`/files/:id/ai*`、`/ai/jobs/:id` | 问答、选文件、能力/摘要、重建、job 查询 | 同上 |
| `/health/live`、`/health/ready`、`/metrics` | 存活、依赖就绪、Prometheus | [router.go](backend/internal/platform/httpapi/router.go) |
| `/openapi.yaml`、`/docs` | 内嵌 YAML 和 ReDoc 页面 | 同上 |

完整的 46 条方法/路径和鉴权要求见 [HTTP 清单](PROJECT_SOURCE_INDEX_2026-11-20.md#http)。OpenAPI 被 embed 到二进制，handler 不依赖 `internal/contract` 的生成接口实现；改 HTTP 行为时还要同步 YAML。

### 5.2 身份与权限是三层

| 层 | 凭证 | 校验方与用途 |
| --- | --- | --- |
| 用户会话 | EdDSA JWT access token；refresh Cookie | API 校验用户身份，业务 service 再按 owner/状态读取事实 |
| 内部服务身份 | gRPC metadata 中的 Bearer service token | core/query/parser 拦截器校验调用服务及允许的方法前缀 |
| 具体数据授权 | Ed25519 签名 scope grant / processing grant | core 校验用户范围、epoch 或冻结任务对象身份，再授权读取 |

服务 token 不自动代表拥有某个用户的文件权限。AI query 拿到 scope grant 后仍要向 core 枚举范围并回验证据。处理 worker 拿到 processing grant 后才能取得特定 object/generation 的短期读取地址。

内部 TLS 是可选配置：没有 CA 时走明文 gRPC；配置 CA、证书和私钥后，服务端要求并验证客户端证书。不能仅因源码有 TLS 支持就写成当前环境已启用 mTLS。

依据：[用户 token](backend/internal/identity/token.go)、[服务与 grant](backend/internal/platform/serviceauth/auth.go)、[TLS transport](backend/internal/platform/serviceauth/transport.go)、[core 校验](backend/internal/core/service.go)。

### 5.3 当前 RPC 边界

| 服务 | 方法 | 用途 |
| --- | --- | --- |
| ai/v2 AIQueryService | Search、Ask、BatchCapabilities、GetOverview | API→AI 在线查询 |
| core/v1 CoreReadService | OpenRetrievalScope、StreamScopeMembers、BatchGetFileRefs | 授权、分页范围、文件事实 |
| core/v1 CoreReadService | ValidateEvidence、GetObjectForProcessing | 模型前/返回前权限回验，处理对象读取授权 |
| ai/v1 DocumentParserService | ParseDocument | AI content→Go parser→Python |
| ai/v1 AIService | Search、Ask、Reprocess | 兼容契约及旧生成代码；不是当前 API 在线装配 |

etcd 开启时，当前 core/query 通过 `/services/core-internal-v1`、`/services/ai-query-v2` 注册发现，parser 使用独立 prefix。客户端使用 resolver 和 round_robin；关闭 etcd 时使用直接 target。注册 TTL 和 query 执行权威互不相干。

<a id="map-6"></a>
## 6. 身份、网盘、缓存与配额

### 6.1 登录和 refresh

注册先规范化用户名/邮箱，检查冲突，用 Argon2id 保存密码摘要，在事务内建立用户、配额记录、根目录、owner epoch 和 refresh session。登录支持用户名或邮箱，检查 active 状态后签发会话。

access token 由 Ed25519/EdDSA 签名，包含 issuer、API audience、subject、expiry 等。refresh token 是随机值，数据库保存其 SHA-256 摘要及 family，原值经 Cookie 返回。

refresh 的关键顺序是：找到 token → 按 family 取得 PG advisory lock → 锁当前 refresh 行 → 撤销当前 token → 生成后继。检测到已经撤销的 token 被再次使用时，提交整个 family 的撤销后返回未授权，避免回滚掉撤销结论。

refresh/logout 的 Cookie 请求经过 `http.CrossOriginProtection`。API access 鉴权中间件主要验证 JWT，本身不对每次请求做用户状态 SQL 查询；细粒度业务授权由 service 的 owner、目录、文件状态和 grant 检查完成。

前端 access token 保存在模块内存中，启动时调用 refresh 恢复。并发 401 共享一个 refresh Promise；session revision 防止切换用户后旧请求写回会话。此处的浏览器持久化上传信息与 access token 的存储不是同一机制。

依据：[identity/service.go](backend/internal/identity/service.go)、[password.go](backend/internal/identity/password.go)、[前端 API](web/src/services/api.js)、[AuthContext](web/src/contexts/AuthContext.js)。

### 6.2 网盘目录和文件

目录和文件操作始终带 owner 条件。改名、移动、删除通过版本字段和 HTTP `If-Match` 避免覆盖已经变化的对象；目录移动要保护树结构，删除非空目录返回冲突。文件删除为 entry 软删除，再结算逻辑配额、对象引用、epoch 和事实事件。

列表默认 50 条，接受 1—100，支持 `name_asc/name_desc`，把 folder/file 合并为稳定的排序空间。cursor 绑定 owner/folder、排序、内容/ACL epoch 和最后一项身份；非法 cursor 返回 422，版本过期返回 409，让客户端重新分页。

普通下载路径：校验 owner/file/object → 生成短期预签名 URL → 浏览器经 `/storage` 读取 MinIO。预览按 MIME 与可用变体选择图片/PDF/文本等响应；图片可用缩略图时使用变体。这里的短期对象 URL 与公开分享的 API 代理模式不同。

依据：[drive/service.go](backend/internal/drive/service.go)、[drive/files.go](backend/internal/drive/files.go)、[storageurl](backend/internal/platform/storageurl/presigner.go)。

### 6.3 缓存一致性

读缓存是 `L1 有界 LRU + Redis L2 + singleflight`，Redis 业务读预算 50 ms，另有 TTL 抖动、短期回源 lease 和熔断。缓存失败可以回 PG；缓存不承载配额和权限事实。

缓存 key 包含 owner、资源、读类型和已提交 epoch。`ownerepoch.Current` 在同一条 SQL 中读取：

```text
有效 content epoch = owner_content_epochs.content_epoch
                    + owner_async_epochs.content_epoch
ACL epoch           = owner_content_epochs.acl_epoch
```

API 写路径推进前台 content epoch；后台领域提交通过 `ownerepoch.Background` 推进独立的 async epoch。跨进程读到新 epoch 后自然使用新 key；本进程 Delete key 是补充。不能把跨副本一致性解释成“Redis Pub/Sub 广播删缓存”。

AI 能力状态由 gateway 批量补充到文件列表；业务元数据缓存命中不代表 AI 状态从此冻结。

依据：[cache/json.go](backend/internal/platform/cache/json.go)、[ownerepoch](backend/internal/ownerepoch/epoch.go)、[gateway/status.go](backend/internal/aigateway/status.go)。

### 6.4 配额的真实含义

准入热行是 `user_quota_usage.occupied_bytes`，更新时连到 users 检查 active 和 quota 上限，并用条件更新保证不能占成负值、不能超额。普通上传创建时预留全部大小；完成时把预留转换为逻辑占用；失败/中止/到期释放预留；删除 entry 释放逻辑量。

API 返回 reserved 来自 upload_sessions 中尚未结算的预留之和，used logical 由 occupied 减 reserved 得出。不能继续依赖 users 旧计数字段描述日常配额写热点。

配额按逻辑文件大小计算。多个用户通过分享引用同一物理对象，仍分别占自己的逻辑配额。物理存储去重和逻辑配额是两套计量。

依据：[quota 方法](backend/internal/identity/service.go)、[迁移 33](backend/migrations/000033_async_business_boundary.up.sql)、[quota batch](backend/internal/identity/quota_batch.go)。

<a id="map-7"></a>
## 7. 上传完整链路

### 7.1 从选择文件到可见

```mermaid
sequenceDiagram
  participant B as 浏览器
  participant A as API / 业务PG
  participant C as Control / MQ
  participant U as upload-worker
  participant O as object-worker
  participant S as MinIO
  B->>B: Web Worker 计算 SHA-256
  B->>A: Create + 幂等键 + hash/size/folder/name
  A->>A: 预留配额、initializing、multipart.create 意图
  A-->>B: multipart 会话
  C->>U: multipart.create
  U->>S: 创建 multipart
  U->>A: created + upload ID + receipt
  B->>A: 批量请求分片 URL
  B->>S: 经 /storage PUT 分片
  B->>A: 批量确认 ETag/size
  B->>A: Complete
  A->>A: completing + multipart.complete 意图
  C->>U: multipart.complete
  U->>S: 合并 multipart
  U->>A: verifying + verify 事件 + receipt
  C->>O: upload.verify
  O->>S: 读取并计算 SHA-256/大小
  O->>A: 验证提交；必要时登记 canonical.ensure
  C->>U: canonical.ensure（需要新字节世代时）
  U->>S: 复制到专属 compute key
  U->>A: 建 object/entry、引用、配额、completed、receipt、事件
  B->>A: 轮询取得 completed
```

API 的 Create、Complete、Abort 主事务只写 PG，不在事务中调用 MinIO。浏览器 PUT 成功、分片确认成功、multipart 合并成功、完整性验证成功、entry 已创建，是不同阶段。

### 7.2 会话状态

```text
initializing → created → uploading → completing → verifying → completed
       └────────── 可按当前阶段转 failed / aborted / expired ──────────┘
```

具体转换条件由 service 和 `CommitAsync` 约束；并非每个终态都能从任意阶段任意切换。例如到期命令只处理 initializing/created/uploading，已经完成的会话不能被迟到失败回写覆盖。

| 阶段 | 谁负责 | 业务效果 |
| --- | --- | --- |
| Create | API | 验证目标目录、hash/大小、名称和幂等输入；锁内容/目标名字；预留配额；写初始化会话/创建和到期意图 |
| multipart.create | upload worker | S3 创建或恢复操作专属 multipart，提交 upload ID 和 created |
| Presign/Confirm | API + 浏览器 | 限量签名；直接 PUT；在会话行锁下确认分片 |
| Complete | API | 冻结确认集合，检查分片齐全，进入 completing 并登记合并意图 |
| multipart.complete | upload worker | S3 合并；领域提交进入 verifying 并发验证事件 |
| upload.verify | object worker | 读取字节校验 hash/size；只提交决策，不负责复制字节 |
| canonical.ensure | upload worker | 需要时复制安全私有输出，最终落账 entry/object/reference/quota/events |
| Abort/Expire/失败收敛 | API / gc 命令 / worker 提交 | 结束会话、释放预留、登记 abort/删除/sweep 意图 |

### 7.3 秒传和去重

Create 的快速路径通过 `FindOwnedWith` 查找当前用户已经有权限引用的 ready object。符合条件时，在同一业务事务内建 entry、加引用、加逻辑占用和事件，保存 completed 会话用于幂等重放，返回 `mode=instant`。

同一 owner 对同一 object 的未删除 entry 有唯一约束，因此重复内容可能得到 `upload.file_exists`；秒传不是允许同一用户无限新增相同 object 的入口。仅知道别人的 hash 不构成秒传授权。

新字节上传经过完整验证后，最终提交可复用已有 ready 物理对象；否则登记 canonical copy。并发相同内容由内容 advisory lock 和最终事务决定胜者，失败竞争者的私有输出登记清理。

### 7.4 分片 API 的有界行为

| 项目 | 当前源码行为 |
| --- | --- |
| 分片规划 | 初始 10 MiB；若超过 10,000 片则逐次翻倍 part size |
| 批量签名 | 每请求 1—20 个 part number |
| 批量确认 | 每请求 1—100 个输入；检查 part number、预期大小、ETag/checksum 一致性 |
| 幂等重放 | 已确认的完全相同分片可重放；不同 ETag/大小冲突 |
| 完成后的确认 | 冻结阶段只允许已存在确认的相同重放，不接受新 part |
| delta 确认 | `?view=delta` 只返回本次确认片，避免每次返回整个分片历史 |
| 串行化点 | session 行锁协调 Confirm/Complete/Abort |

### 7.5 字节安全和恢复

上传先写 `staging/<owner>/<session>`；正式复制和缩略图使用带 task/generation 的 compute key。最终事务确认字节被采用后，正式记录可以直接引用该安全输出 key，不能假设“正式对象必在一个固定 hash 路径”。

迟到的旧 worker 可以完成外部 I/O，但不能随意覆盖新业务结论。控制租约、任务身份、receipt、领域前提与对象世代共同限制提交；未采用的输出有延迟清理意图。MinIO I/O 不放进持有业务行锁的事务。

关键源码：[upload/service.go](backend/internal/upload/service.go)、[parts.go](backend/internal/upload/parts.go)、[async_commit.go](backend/internal/upload/async_commit.go)、[compute.go](backend/internal/asyncjobs/compute.go)、[committer.go](backend/internal/asyncjobs/committer.go)。

<a id="map-8"></a>
## 8. 对象生命周期、GC 与缩略图

### 8.1 删除 entry 不立即删除字节

文件删除事务软删除 entry、释放逻辑配额、减少 object reference_count，并在归零时记录 GC 候选/事件。GC 默认延迟来自 `OBJECT_GC_DELAY=24h`。

回收分两次领域授权/提交，中间执行外部 I/O：

1. `object.authorize_delete` 锁对象，确认 ready、内容世代/GC 世代匹配、引用数为零、延迟已到，并复核实际未删除 entry 数；改成 deleting，写 AI 墓碑和 object.delete 意图。
2. gc worker 按已授权的 bucket/key 删除对应对象及变体字节。
3. `object.delete` 的领域提交重新检查 deleting/世代/引用前提，删除变体元数据、标记对象 deleted，并写 receipt。

新引用会改变 GC 条件，迟到的旧删除结果不能直接宣称新对象世代已删除。对象重启用保留内容身份，同时推进 content_generation，使 AI 和媒体结果可区分旧生命周期。

依据：[objectstore/async_commit.go](backend/internal/objectstore/async_commit.go)、[objectstore/service.go](backend/internal/objectstore/service.go)、[gc compute](backend/internal/asyncjobs/compute.go)。

### 8.2 临时输出清理

gc worker 启动时安装/验证受管 lifecycle：只给 `staging/` 设置较长过期时间，窗口必须覆盖上传 TTL、任务 lifetime、commit window 和 output safety。代码默认 staging 为 14 天。

`objects/compute/` 与 `variants/compute/` 可以被正式元数据采用，不能统一配置自动过期。它们的未采用世代通过持久清理任务处理。MinIO 没保留 incomplete multipart lifecycle 时，还有操作专属 sweep 和原生 stale-upload 兜底；sweep 的延迟也受 output safety 保护。

业务 Outbox 留存不能只按 created_at 删除；gc worker 使用控制库已持久接管位置、PG 安全事务水位和保留窗口共同裁剪。AI 版本清理由控制 task 调度，见第 11 节。

依据：[lifecycle.go](backend/internal/asyncjobs/lifecycle.go)、[outputs.go](backend/internal/asynccontrol/outputs.go)、[direct 输出清理](backend/internal/asyncjobs/direct.go)、[Outbox 留存](backend/internal/asyncjobs/maintenance.go)。

### 8.3 缩略图

object.ready/thumbnail requested 经过 planner 形成 thumbnail task。media worker 对图片读取尺寸并检查资源上限，解码、缩放到最大 512×512、JPEG quality 82，写安全变体 key。非图片或不支持的解码格式可以返回 no-op。

发布前检查 object 仍 ready、content_generation 和 source key 匹配，再插入 ready variant；重复结果复用已存在胜者，未采用输出登记删除。缩略图失败不自动否定已经完成的原文件。

这里是图片缩略图链。PDF 文本解析、文档摘要和图片 vision 是另外的 AI 链路；不能因网页能预览 PDF 就推导已有 PDF 页缩略图、视频转码或 Office 预览转换服务。

依据：[media/async.go](backend/internal/media/async.go)、[media/service.go](backend/internal/media/service.go)。

<a id="map-9"></a>
## 9. 分享、公开读取与导入

### 9.1 分享的四种身份

| 身份 | 用途 |
| --- | --- |
| share ID | 管理接口的资源身份 |
| 原始 Key | 用户交换的分享凭据；数据库保存基于 secret 的 HMAC 摘要 |
| 短期 access token | resolve 成功后返回，用于 content、file 和 import |
| source entry | 分享指向的源逻辑文件；其删除状态影响分享可用性 |

管理列表保留源名字/MIME/大小等快照，使源文件删除后仍能解释历史分享。更新有效期使用版本检查；已失效分享有只读限制。授权通过数据库当前时间判断过期，区分不存在、源删除、撤销、分享过期、访问凭证过期。

### 9.2 公开读取走 API 字节门控

```text
Key → POST public/shares/resolve → 短期 token
    → GET public/shares/content → 元数据、预览/下载 API URL
    → GET public/shares/file → 每次重验分享 → MinIO GetObject → ServeContent
```

此处不把可复用的 S3 预签名下载 URL 发给公开访问者；请求开始时经 API 检查源文件、撤销和时间，再代理字节，支持 `ServeContent` 的读取行为。已经开始的流式传输不等于每个字节都会重新校验，撤销不能被解释为即时收回已经传出的内容。

公开 file 响应设置 no-store、no-referrer、nosniff、sandbox CSP；Nginx 与 API tracing/log 过滤避免把该 token 路径作为普通请求内容记录。普通 owner 下载仍使用短期 S3 URL。

### 9.3 导入的原子效果

Import 先校验 access token 和目标目录，再在事务内取得导入幂等锁、内容锁、源 entry/share 共享行锁，重验撤销/过期/source/目标前提，然后：

`新 entry + object 引用 + 目标用户逻辑配额 + owner epoch + share_imports + share.imported/file.created 事件`。

同一个用户/share/Idempotency-Key 的同参数重放返回同一个 imported entry；参数变更冲突。撤销和导入通过锁与事务前提串行化，不能只在事务外检查一次。导入不复制字节，导入后的 entry 属于目标用户，后续源分享撤销并不直接删除这条已提交 entry。

依据：[sharing/service.go](backend/internal/sharing/service.go)、[management.go](backend/internal/sharing/management.go)、[http.go](backend/internal/sharing/http.go)、[源快照迁移](backend/migrations/000032_share_source_snapshot.up.sql)。

<a id="map-10"></a>
## 10. 异步系统：默认 v2 与可选 v3

### 10.1 共同骨架

业务事务调用 `outbox.AddTyped` 追加事实事件。当前写入路径不会因为旧 `OUTBOX_V2_EVENTS_ENABLED` / search context 标记关闭，就静默跳过事实事件；旧注释仍有“跳过事件”的表述，阅读时应跟到实际函数。

Relay 从业务主库只读池按下列条件读取：

```sql
event_xid < pg_snapshot_xmin(pg_current_snapshot())
AND (event_xid, seq) > (last_xid, last_seq)
ORDER BY event_xid, seq
```

这处理了事务先拿到自增号、却后提交的窗口。只用一个自增 event ID/seq 推进，会把尚未提交的低号事务漏掉。规划失败按错误类别重试或持久隔离，不能静默跳过。

在控制事务中，relay 检查模块租约和原位点版本，把 inbox、冻结计划、task/source 和位点一起提交。业务读取/规划在取得控制行锁之前完成，不在持有控制锁时跨库查业务或调用远程服务。

之后 scheduler 持久预约投递、向 MQ 发通知、记录 confirm；consumer 收到通知还要按 task 身份、协议、摘要和 dispatch generation 条件领取。MQ 的重复、迟到、旧 generation 通知不重新授予执行权。

当前核心 planner 对事实事件的主要订阅如下：

| 事件/意图 | 派生工作 |
| --- | --- |
| storage.operation_recover.v1 | 读取 operation 和相关领域状态，冻结对应存储任务输入 |
| upload.expiry_requested.v1 | 按 expires_at 定时 upload.expire |
| object.verify_requested.v1 | upload.verify |
| object.ready.v1 / media.thumbnail_requested.v1 | ready 前提下建立 thumbnail |
| object.gc_requested.v1 | ready 且引用为零时，延迟 object.authorize_delete |
| ai.intent_requested.v2 | AI 开启时建立 ai.intent.apply |
| ai.object_tombstoned.v2 | AI 开启时建立 ai.object.tombstone |
| file/folder/share 的其他已知事实事件 | 可被持久接管，但当前 planner 不为每一条都派生独立计算任务 |

AI 的新处理来自单独追加的 AI intent，不是恢复旧 dispatcher 对 object.ready 的 AI 扇出。未知事件类型会被校验/隔离，已知但无订阅的事实也不等于没有记录。

依据：[outbox/compat.go](backend/internal/outbox/compat.go)、[outbox 写入](backend/internal/outbox/outbox.go)、[relay.go](backend/internal/asynccontrol/relay.go)、[scheduler.go](backend/internal/asynccontrol/scheduler.go)。

### 10.2 默认 v2：worker 内计算并提交

```text
工作通知 → Claim → 续租
              ├─ 有已接纳结果 → 读取 checkpoint
              ├─ 纯命令 → 构造稳定 command receipt 身份
              └─ 新计算 → Compute → SaveResult → BeginCommit
                    ↓
              worker 执行领域事务：效果 + receipt
                    ↓
              Report 控制库：结论 + 后继释放/作业汇总
                    ↓
              ACK 工作通知
```

核心领域事务由 `asyncjobs.Committer.Apply` 组织，调用 upload/objectstore/media 的 CommitAsync；AI 由同一个 worker 的 `Publisher.Publish` 发布。名字叫 Committer 的结构体仍是现用代码，它不等于一个需要单独部署的 committer 进程。

已接纳结果不可变，接受 checkpoint 后保留执行 token，后续失败恢复提交而不重做昂贵计算。计算次数、提交次数、投递次数、总期限、commit window 分开限制；最后一次恢复只查询 receipt，无法证明完成时保留结果并停下等待处置。

生命周期是 `pending/running/done/stopped`，领域结论存 outcome，例如 succeeded、superseded、rejected、failed、needs_attention。不要把源码保留的旧状态常量逐一当作当前四态生命周期。

依据：[runtime.execute](backend/internal/asynccontrol/runtime.go)、[execution.go](backend/internal/asynccontrol/execution.go)、[领域事务](backend/internal/asyncjobs/committer.go)、[AI 发布](backend/internal/aisystem/publish.go)。

### 10.3 可选 v3：直接效果与稳定回执

```text
工作通知 → Claim → Lookup 稳定领域 receipt
                         ├─ 已有 → 读出持久结论
                         └─ 没有且仍可执行 → Compute / Execute
                                               ↓
                                       领域事务：效果 + receipt
                                               ↓
                            Store.Complete：结论 + 后继 + 作业引用
                                               ↓
                                         ACK 工作通知
```

| 比较项 | 默认 v2 | 可选 v3 |
| --- | --- | --- |
| 控制计算结果 | 保存 results/checkpoint | 不保存通用计算结果 |
| 控制执行详情 | executions、task_deliveries、task_continuations 等 | 不写这些新执行详情；投递字段在 tasks |
| 领域提交身份 | 已接纳 result 与 receipt 对应 | 稳定 task/input/semantic identity 的 receipt |
| AI 发布 | staging artifact → 验证发布 → receipt | 进程内类型化 ComputedValue → 直接发布 → receipt |
| 摘要中间结果 | 私有 artifact checkpoint | 专用 ai_summary_nodes |
| 控制完成 | Report，处理已冻结后继 | Complete，同事务登记后继和作业引用 |
| 最后恢复 | 读 receipt，不重复计算 | phase=reconcile，仅 Lookup；无证明则 needs_attention |
| 效果前崩溃 | checkpoint 可以恢复提交 | 无 receipt 且仍在执行预算内时允许重新计算 |

v3 减少通用 staging/result 镜像，也意味着不能假设每次外部模型调用都只发生一次。预算内、效果尚未提交的崩溃可能重做计算；效果已提交而控制库未确认时，receipt 避免再次提交领域效果。

v3 通过协议配置、控制库激活标记、每条数据库连接的协议 GUC、对象 writer protocol 和隔离 broker prefix 一起切换。仅把 `ASYNC_PROTOCOL_VERSION` 改成 3 或换队列名不够。

依据：[direct runtime](backend/internal/asynccontrol/direct_runtime.go)、[direct.go](backend/internal/asynccontrol/direct.go)、[核心 DirectWorker](backend/internal/asyncjobs/direct.go)、[AI DirectWorker](backend/internal/aisystem/direct.go)、[连接协议标记](backend/internal/platform/dependencies/async.go)。

### 10.4 故障窗口如何解释

| 窗口 | 持久依据与恢复 |
| --- | --- |
| 业务提交后，relay 尚未读取 | Outbox 仍在业务库，安全位点继续接管 |
| 控制接管事务未提交 | 位点和 task 不会部分前进，重新接管 |
| MQ 发布成功但 confirm 记录失败 | 持久投递状态会恢复；重复通知需再 Claim |
| 旧 worker 租约过期后才返回 | token/generation 与领域前提限制迟到提交；输出用独立 key 与延迟清理 |
| v2 计算已接纳，领域提交前崩溃 | 已接纳结果恢复提交，不丢弃结果重算 |
| 领域事务已提交，控制报告前崩溃 | 稳定 receipt 证明效果，恢复控制结论 |
| 控制已完成，ACK 前崩溃 | 重投通知看到终态，不重新执行效果 |
| 预算/期限耗尽且 receipt 无法确认 | 停止并保留证据，needs_attention/隔离；不无限重试 |
| 用户人工 redo | 检查当前业务前提，创建可追踪子任务，不重开原停止任务 |

这是本地事务 + 至少一次通知 + 幂等回执的组合，不是业务/控制/AI 三库两阶段提交。故障恢复可有中间状态，必须沿 receipt 与 task 分别判断。

### 10.5 有界维护与默认预算

以下是 Go 代码默认值，部署可以覆盖：

| 项目 | 默认 |
| --- | --- |
| 控制普通池 / 保留池 | 8 / 2 连接 |
| 每 worker 并发 | 2，`ASYNC_WORKER_CONCURRENCY` |
| 执行预算 / 投递预算 | 12 / 20 |
| task lifetime / commit window | 各 24h |
| lease | 30s，运行期按约三分之一间隔续租 |
| relay batch | 200 行 / 1 MiB |
| relay poll | 100ms—2s |
| retry base / cap | 5s / 5min，带抖动 |
| output safety | 1h |
| detail retention | 7 天 |
| 上传过期扫描 | 每 5min，100 条 keyset |

并发和 prefetch 是每消费者限制，不是全系统全局并发许可。当前 runtime 不走旧 owner 公平、结果分片、全局写 token 或 TTL retry 拓扑。terminal 语义屏障、已耗尽预算、未提交历史结果不能被普通详情清理抹掉。

gc-worker 只保留有界上传到期业务扫描和安全 Outbox 留存；旧 storage operation/recovery 全表巡检没有由默认启动链重新启动。

依据：[async 配置](backend/internal/platform/config/async.go)、[scan.go](backend/internal/asynccontrol/scan.go)、[store 维护](backend/internal/asynccontrol/store.go)、[bootstrap](backend/internal/bootstrap/async.go)。

<a id="map-11"></a>
## 11. AI 离线处理与版本发布

### 11.1 AI 的起点是业务意图

首次文件就绪通过 Outbox 写 AI intent，用户 reprocess 通过业务本地 `core.RequestReprocess` 写用户 job、能力请求和 Outbox。控制 relay 只读取业务意图，冻结 profile、对象身份、能力 seq、目标 epoch、处理 grant 等输入，建立 AI task。

AI worker 没有业务 SQL 池，也不直接修改用户 job。AI task 完成由控制库汇总，生成 `ai.job.finish` 到 core-command，最后由 gc-worker 在业务库更新用户 job/引用/receipt。用户 job、控制 task、AI 发布对象是三层不同记录。

依据：[outbox/ai_intent.go](backend/internal/outbox/ai_intent.go)、[core/command.go](backend/internal/core/command.go)、[aisystem/jobs.go](backend/internal/aisystem/jobs.go)、[核心 job 提交](backend/internal/asyncjobs/committer.go)。

### 11.2 能力 DAG

```mermaid
flowchart TD
  Intent["业务 AI intent"] --> Apply["ai.intent.apply"]
  Apply --> Source["ai.source.prepare"]
  Source --> Text["ai.text.build"]
  Source --> Summary["ai.summary.generate"]
  Text --> Vector["ai.embedding.generate"]
  Text --> ES["ai.project.text"]
  Vector --> QD["ai.project.vector"]
  Apply -.-> Target["定向重建可复用已发布前提"]
  Target -.-> Text
  Target -.-> Vector
  Target -.-> Summary
  ES --> Finish["控制作业汇总"]
  QD --> Finish
  Summary --> Finish
  Finish --> Core["ai.job.finish → 业务 job"]
```

这不是所有请求固定重跑全 DAG。targets 决定 source/text/vectors/summary/projection 的重建范围；已发布前提可被冻结复用。vectors 和 summary 的开关独立，全文文本链不要求调用 embedding/chat 模型。

| 阶段 | 读取 | 计算/发布 |
| --- | --- | --- |
| intent.apply | 冻结 intent、当前对象头/兼容指针 | 推进各能力 desired seq；记录 pending；决定后继 |
| source.prepare | core processing grant → 短期对象 URL | 按大小读取、验证 SHA-256、调用 parser 或 vision；发布 source/blocks |
| text.build | 指定 source blocks | 构建独立 parent/child；发布 content version，保留 coverage |
| embedding.generate | 指定 content version 的 children/heading | 批量 embedding、验证数量/维度/数值、归一化；发布 embedding set |
| summary.generate | 指定 source 的结构文本 | 多级摘要、私有节点恢复；发布 summary/标签/语言/覆盖信息 |
| project.text/vector | 已发布 content/set 与冻结 epoch | 写外部不可变物理目标，再提交 AI PG projection 证明 |
| capability.finish | 失败 task 的能力/seq | 有版本条件地发布失败状态，保留已有成功版本 |
| object.tombstone | 内容世代、lifecycle revision | 屏蔽对象和旧结果，并派生外部删除/维护任务 |
| artifact.gc | 稳定对象/日维护身份 | 有界裁剪退休版本、未采用 staging/投影；保留活跃和证明 |

依据：[planner.go](backend/internal/aisystem/planner.go)、[compute.go](backend/internal/aisystem/compute.go)、[publish.go](backend/internal/aisystem/publish.go)、[direct.go](backend/internal/aisystem/direct.go)。

### 11.3 为什么有 desired 和 active 两套状态

同一 object/generation 可以同时有 source、text、vector、summary 的不同构建进度。新的摘要失败，不应把旧的成功全文文本清掉；旧任务迟到，也不能把新成功向量指针改回去。

发布事务检查冻结对象身份、内容世代、profile、输入摘要、desired seq、前提版本、墓碑及 receipt。满足条件才插入不可变版本并切换对应 active pointer；过时结果可判 superseded，失败状态按该能力自己的 seq 更新。

因此 UI 的“最近重建失败”与“仍有可用摘要/文本”可能同时成立。不能把一个总 index_status 当成所有能力状态的唯一真相。

v2 的计算结果先成为不可变 staging artifact，只有经控制接纳且 worker 本地发布后才进入可读发布面。v3 直接传递进程内 `ComputedValue` 给发布事务，持久 receipt 保存供控制恢复使用的版本引用。

### 11.4 外部投影

当前独立 AI 投影实现在 aisystem，主要身份包括 namespace、backend、content/set、epoch、schema/profile。文本写入带标题上下文，并使用与 PG 相同的词项协议；向量必须与 embedding set 的模型/维度/版本相容。

物理目标写成功不代表已经被查询采用。AI PG 发布 projection target/state 的覆盖证明后，query 才允许使用对应外部目标；外部召回再按 AI PG 当前 active/允许版本筛选。外部索引不能单独决定文件权限。

v3 的 `ProjectDirect` 在写外部输出之前登记 orphan cleanup 线索，防止物理写成功、发布前崩溃留下无法识别的目标。旧目标和无证明输出经安全宽限清理，查询失败或覆盖不完整时按分支回 PG。

依据：[projection.go](backend/internal/aisystem/projection.go)、[direct_projection.go](backend/internal/aisystem/direct_projection.go)、[projection_schema.go](backend/internal/aisystem/projection_schema.go)、[cleanup.go](backend/internal/aisystem/cleanup.go)。

### 11.5 清理和迁移边界

活跃指针所引用的 source/content/set/summary、receipt、墓碑，以及未核清历史计算结果不能作为普通过期缓存删除。退休版本和 staging 有安全宽限；维护由控制 task 驱动，不能另起一个不受控制预算约束的 AI 扫描权威。

旧业务 AI→独立 AI PG 的交接会保留迁移批次、旧任务预算、observer 和无法证明发布的结果。无证明的 computed 被隔离保留，不通过丢弃结果来强制重算。它与 v2→v3 direct 交接是两种迁移，工具不能混用。

依据：[migration.go](backend/internal/aisystem/migration.go)、[direct_migration.go](backend/internal/aisystem/direct_migration.go)、[cleanup.go](backend/internal/aisystem/cleanup.go)。

<a id="map-12"></a>
## 12. 解析器、分块、摘要与模型

### 12.1 原文件怎样变成 source

content worker 请求 core 的 `GetObjectForProcessing`，core 验证任务授权和对象身份，给出短期 read URL。worker 下载并验证声明大小及 SHA-256，然后把文档字节作为 parser RPC 的受限载荷，或交给图片 vision 分支。

```text
AI content worker
 → core/v1 对象授权
 → MinIO 短期 GET
 → Go parser-svc gRPC
 → parserengine 管理的 Python 本机 HTTP 服务
 → Python parsers
 → sections / 位置 / quality / warnings
 → AI source publication
```

Python 不拥有任务执行权威。parser-svc 负责子进程生命周期、warmup、健康检查、并发门控、gRPC 编解码与服务注册。HTTP engine 是 parser 容器/进程内部边界，不是浏览器直接调用入口。

依据：[bootstrap/parser.go](backend/internal/bootstrap/parser.go)、[parserengine/worker.go](backend/internal/ai/parserengine/worker.go)、[parserrpc](backend/internal/ai/parserrpc/server.go)、[server.py](backend/parser_worker/server.py)。

### 12.2 当前格式边界

| 格式 | 当前路径 | 需要注意 |
| --- | --- | --- |
| 文本、CSV | Python 文本解码、csv | 受输入/输出/表格规模上限约束 |
| PDF | pypdf | 提取可解析文本；加密/坏文件/空页/资源超限有明确失败或 coverage |
| DOCX | python-docx + XML 防护 | 原生结构文本/表格；不代表支持旧 DOC |
| XLSX | openpyxl | 表格、sheet/行列等位置；有行列/单元格上限 |
| JPEG/PNG/WebP 等允许图片 | AI vision provider 分支 | 不是 Python 通用 OCR；能力还取决于模型、像素和字节预算 |
| PPTX、旧 DOC/PPT、扫描 PDF OCR | 没有完整通用实现保证 | 格式识别不等于已有成功解析实现；不能从旧计划推导支持 |

Python 关键默认上限：输入 40 MiB、返回 6 MiB、提取文本 4 MiB、PDF 1000 页、ZIP 10,000 项/256 MiB 解压量、表格 200,000 行/2048 列/2,000,000 单元格。content worker 还受 `AI_MAX_OBJECT_MIB`（Go 默认 32 MiB）限制，实际有效边界取整条链更严格的值。

只有包含非空 section 的解析结果才可作为可用 source；空文档/质量失败/unsupported/resource limit 有分类错误。部分覆盖会传入后续 text/summary，不包装成完整解析成功。

### 12.3 当前父子片

`parent-child-v4` 是当前 AI profile 使用的独立文本分块实现。source.prepare 会丢弃 parser 侧 chunks，保留 source sections；text.build 再按自己的版本构建父子片。因此 parser 的 `document-chunker-v3` 配置和最终 AI parent-child 版本不能混为一谈。

| 结构 | 目的与边界 |
| --- | --- |
| source block | 保留解析结构、页/段/sheet/行等位置 |
| parent | 较大上下文，用于组织回答证据；普通文本目标约 1600、硬边界约 2400 个估算 token |
| child | 较小召回单元，普通文本目标约 400、硬边界约 600 个估算 token |
| overlap | v4 相邻 parent 及 child 都保留约 50 token 的连续重叠 |
| table | 按结构表格切分并带头部/位置，避免只留下脱离表头的单元格 |
| heading path | 写入上下文和 embedding 输入，帮助不同章节同名术语消歧 |
| location | child 在 parent 内是精确 rune 范围；解析来源常为 block 精度，不能伪造字符级原文坐标 |

v1/v2/v3 兼容分块仍可用于历史冻结任务，不能为了统一版本把旧已接纳产物全部重新解释。token 数是估算，不是模型 tokenizer 的精确账单。

依据：[parent_child.go](backend/internal/ai/rag/parent_child.go)、[typed_chunk.go](backend/internal/ai/rag/typed_chunk.go)、[compute.go](backend/internal/aisystem/compute.go)。

### 12.4 摘要

摘要读取 source 结构文本，按约 6000 token 的部分生成叶子摘要，再递归聚合前一层全部摘要，直到得到最终 insight。每层覆盖前一层，调用次数受 `AI_SUMMARY_MAX_CALLS`（默认 128）限制；超预算会显式失败，不静默丢掉文档尾部。

v2 在私有 artifact 中保存 checkpoint；v3 使用 `ai_summary_nodes`。节点绑定稳定输入身份/层/位置，重试可读取已完成部分。query 账号不能读这些私有中间节点。最终 ai_summaries 保存 summary、tags、language、coverage 和处理块信息。

摘要是一种压缩概览，不等同于全文穷尽问答。源码中 provider 对单条 summary 还有长度限制，页面看到的概览长度与 Ask 回答预算不同。

依据：[summary.go](backend/internal/aisystem/summary.go)、[summary_checkpoint.go](backend/internal/aisystem/summary_checkpoint.go)、[summary_nodes.go](backend/internal/aisystem/summary_nodes.go)、[provider.go](backend/internal/ai/provider.go)。

### 12.5 provider、reranker、错误和重试

| 角色 | 当前实现 |
| --- | --- |
| Provider | fake 和 DashScope；Embeddings、Enrich、ExtractImage、Answer |
| fake | 确定性本地结果，用于流程/测试；不能据此评价真实语义质量 |
| DashScope | 配置化 chat、embedding、vision endpoint/model；HTTP 有 timeout 和响应体大小上限 |
| Embedding | 当前维度固定 1024；每批 10；校验响应数量和向量有效性 |
| Reranker | 默认 opt-in；fake 或 HTTP；Qwen3 `/reranks` 与常见 `/rerank` 适配 |
| 摘要调用 | 模型输出解析为 insight，限制 tags/summary/language 长度 |
| Ask | 模型输出 JSON 的 answer/grounded/citations；只接受输入证据 ID |

provider 不自己建立无限重试循环。离线任务重试归控制预算；全文 Search 和 core 等只读 RPC 可有限重试/熔断，semantic/hybrid Search 与 Ask 固定单次，避免重做模型调用，parser RPC 也不额外重试昂贵解析。

provider 的普通不可恢复 4xx 会分类为 permanent；408/409/429 等不统一按永久错误处理。`AllocationQuota.FreeTierOnly` 同时被识别为 quota/permanent。摘要和 embedding 的永久错误会进入任务失败/能力结论；hybrid 向量失败、rerank 失败可以降级；回答模型失败返回明确不可用，不编造成功答案。

当前 HTTP v2 gateway 有自己的映射，不能只看旧 `ai.HTTPStatus` 表：scope 非法 400、范围变化/失效 409、scope 太大 422、请求限流/已识别 provider quota 429、query timeout 504、semantic/answer unavailable 503。

依据：[provider.go](backend/internal/ai/provider.go)、[reranker.go](backend/internal/ai/reranker.go)、[grpcx/client.go](backend/internal/platform/grpcx/client.go)、[gateway.fail](backend/internal/aigateway/http.go)。

<a id="map-13"></a>
## 13. AI 在线检索、问答与证据

### 13.1 scope 是先验权限范围

用户请求先由 API 的 JWT 得到 owner，gateway 读取已提交 content/ACL epoch，签发短期 scope grant。scope 支持 all、folder（可含子目录）、selected；selected 规范化后为 1—50 个指定文件。

ai-query 调 core 的 OpenRetrievalScope，再按每页 200 个文件枚举范围，检查最大文件预算（`AI_SCOPE_MAX_FILES`，默认 10,000）。core 会复核 owner、目录、文件、对象 ready、epoch 与 grant 有效期。AI 本地再匹配 object/content_generation 和 active 文本版本。

此“snapshot ID”表示绑定范围和 epoch 的逻辑身份，不是一个跨 RPC 长期持有的数据库 snapshot 事务。文件移动/删除或权限版本变化，后续调用可能得到 scope_changed，需要客户端重新选择/查询。

### 13.2 四种搜索模式

| 模式 | 路径 | 模型依赖 |
| --- | --- | --- |
| name | gateway 在业务库调用 core.NameSearch | 无；AI_ENABLED=false 时仍可用 |
| fulltext | AI scope → active children → PG 或 ES 文本召回 | 不调用 embedding/chat 模型 |
| semantic | AI scope → 兼容 embedding set → query embedding → PG/QD | 要有可用 query embedding 与兼容向量 |
| hybrid | 文本和向量分支召回、合并排名 | 向量不可用可文本降级，并返回 degraded/reasons |

name 的文字匹配是文件名搜索；全文匹配是 AI 派生正文检索，二者后端和可用条件不同。内容 Search 默认 limit 20、上限 100，按文件聚合，每个命中文件最多返回 5 条 citation；这与 Ask 的证据选择预算不同。

中文/混合文字通过 `textsearch` 的 NFKC/小写、汉字单字/相邻双字和词项编码协议，在 PG 与 ES 保持一致。索引词项不替换原始正文，回答证据仍使用原文本与位置。

依据：[gateway.search](backend/internal/aigateway/http.go)、[query.go](backend/internal/aisystem/query.go)、[textsearch](backend/internal/textsearch/lexical.go)、[中文 SQL](backend/ai-migrations/000008_chinese_lexical_parity.up.sql)。

### 13.3 PG、ES/QD 与回退

文本查询只访问允许 active content versions；向量查询只访问允许且兼容的 embedding sets。外部读每批核验 AI PG 的 active/coverage 证明，任何批次缺少证明，整个相应分支回退 PG，避免部分覆盖漏掉合法文件。

PG 向量路径保留 distance `ORDER BY ... LIMIT`，允许使用 HNSW；在只读 repeatable-read 事务中设置 iterative scan/ef_search，并外层稳定排序。ANN 取到不足 k 条时，对允许集合做精确距离回退；事务局部设置不泄漏给连接池下一次请求。

`SEARCH_READ_BACKEND=shadow` 仍返回 PG 结果，按采样调用外部索引比较，记录数量、重合、摘要和耗时。当前 recorder 不记录原始 query/source 正文。shadow 有额外请求成本，但没有把外部结果直接替换进响应。

依据：[query_vector.go](backend/internal/aisystem/query_vector.go)、[projection.external](backend/internal/aisystem/projection.go)、[shadow.go](backend/internal/aisystem/shadow.go)。

### 13.4 RAG Ask 的完整顺序

```text
JWT → scope grant → core 范围枚举 → AI active 版本
 → hybrid recall → 候选池
 → core 回验候选（文本发给 reranker 之前）
 → 可选 rerank → 再回验
 → child 命中展开 parent → 去重、文件代表性与 token 预算
 → core 回验将使用的证据
 → provider.Answer
 → core 再回验 → 过滤真实引用 ID → HTTP 返回
```

多文件 selected 时，召回给每文件独立机会，再合并候选；证据第一轮尽量给不同文件留位置，第二轮按相关性补充。同一个 parent 只放一份正文，可能支持多个当前授权的逻辑文件 alias。没有“每文件固定最多两片”的规则。

问答不会把用户整个网盘直接交给模型，也不会以外部 index 中的 owner 字段代替 core 授权。候选在进入 reranker/回答 provider 前都需回验；调用期间源文件变化，最终回验可以拒绝整次结果。

### 13.5 证据、覆盖和预算

| 项目 | 普通 Ask 基础预算 | selected 基础预算 |
| --- | --- | --- |
| recall | 40 | 80 |
| candidate pool | 60 | 单文件 100；多文件 240 |
| parent 数 | 12 | 24 |
| evidence tokens | 8000 | 12000 |
| 回答 max tokens | 4096 | 4096 × selected multiplier，受模型输出配置上限约束 |

这些不是最终固定值：`AI_RERANK_CANDIDATES` 会影响候选/recall，`AI_RERANK_TOP_K` 会进一步限制 parent，selected multiplier 再整体放大预算。Go 默认 rerank candidates=30、top-k=8，因此不能把表中基础数值直接称为默认最终证据数。

selected multiplier：1 文件 5 倍，2—3 文件 4 倍，4—5 文件 3 倍，6—9 文件 2 倍，10—50 文件 1 倍。gateway 为 selected 请求保留较长 deadline/grant；Nginx 对 Ask 设置独立 600s 读超时。模型 request timeout 与 RPC、HTTP 超时各有自己的边界。

citation 带 file/object、source/content/parent/child 身份、位置/版本引用。模型返回的 citation ID 只在输入证据集合内有效；格式不规范的输出不会因此获得可信引用。

响应 `coverage.mode=retrieved`、`exhaustive=false`。selected 缺少任一文本前提会报 scope invalid；有文本但最终证据未覆盖某文件时，通过 missing_evidence_file_ids 说明。无相关证据直接返回“当前范围内没有找到相关文本证据”，不继续调用回答模型。

所以“选择一个文件提问”仍是扩大预算的检索式问答，不是保证把全文每一段逐项分析完。source coverage、summary coverage、retrieval coverage 也分别表示不同处理阶段。

依据：[ask_budget.go](backend/internal/aisystem/ask_budget.go)、[selected multiplier](backend/internal/aiprotocol/ask_budget.go)、[Query.Ask](backend/internal/aisystem/query.go)、[引用 proto](backend/api/proto/ai/v2/query.proto)。

### 13.6 开关和可用性

`AI_ENABLED=false` 时，内容搜索/Ask/重建不可用，core 文件名搜索继续可用。vectors、summary、Ask 各自有配置开关；关闭模型能力不自动关闭文本准备。

query embedding cache 在 AI query 的 L1/Redis 中按兼容输入身份缓存 query 向量，只能减少重复模型调用，不能把不兼容 embedding set 变成可查询结果。Redis 限流异常的当前 gateway 路径允许继续请求，需和“限流命中返回 429”区分。

依据：[embedding_cache.go](backend/internal/aisystem/embedding_cache.go)、[rate_limit.go](backend/internal/ai/rate_limit.go)、[gateway.http](backend/internal/aigateway/http.go)。

<a id="map-14"></a>
## 14. 前端页面、状态和上传调度

### 14.1 页面和组件

| 路由 | 页面 | 主职责 |
| --- | --- | --- |
| /login | Login | 注册、登录，已登录跳 drive |
| /drive | Drive | 目录、分页、文件操作、上传入口、预览、分享、AI 能力与摘要 |
| /transfers | Transfers | 上传/校验/恢复、暂停、取消、重试与速度 |
| /shares | Shares | 按状态分页、有效期修改、撤销、失效展示 |
| /ai | AIWorkspace | name/fulltext/semantic/hybrid 搜索，结果和引用预览 |
| /ask | AIAsk | 文件选择、问答、覆盖/降级/引用与错误展示 |

BrowserRouter 用 PrivateRoute 保护产品页；未知路径跳 drive，匿名用户跳 login。NavBar、ProductUI、tokens/theme/product.css 构成界面公共层，功能弹窗包括 MoveFileModal、ShareModal、ImportShareModal、AIIndexModal、FileSummaryModal、SearchResultModal 和 AskFilePicker。

这是 React 18 + CRA + JavaScript + Ant Design 5，另用 Emotion 和部分 GSAP。没有独立 Next.js 服务端或 TypeScript 应用入口。

依据：[App.js](web/src/App.js)、[前端文件清单](PROJECT_SOURCE_INDEX_2026-11-20.md#frontend)。

### 14.2 三个 Context

| Context | 生命周期与数据 |
| --- | --- |
| AuthContext | refresh 恢复、当前用户、登录/退出；会话过期通知 |
| TransferContext | 跨页面上传队列、controls、活跃 slot、取消意图、服务端会话恢复 |
| AskContext | 当前用户的提问、选择文件、结果、进行中请求、未读和范围错误 |

TransferProvider 包在产品路由之外，可以在页面切换时继续上传；切换用户会取消旧 controls、释放 pending permit、清空内存状态。AskProvider 按 user.id 挂载；问答状态是当前浏览器会话内状态，没有据此推导服务端持久会话聊天记录。

### 14.3 上传调度的具体预算

| 预算 | 当前值 | 含义 |
| --- | --- | --- |
| 单批选文件 | 10 | TransferContext 的 MAX_BATCH_FILES |
| 活跃文件 | 4 | 同浏览器上传 file slots |
| 单文件 PUT / 全局 PUT | 4 / 8 | 片上传并发 |
| hash | 2 | Web Worker hash 门控 |
| presign 窗口 | 20 | 成批取 URL，临近过期重新签名 |
| confirm 阈值 / 等待 | 8 / 250ms | 满批或最早积压到期即确认 |
| 单文件/全局未确认片上限 | 16 / 32 | PUT 后等 PG ack 的反压预算 |
| control / poll | 各 4 | 元数据请求、后台轮询门控 |
| 后台观察任务 | 16 | TransferContext 调度预算 |
| 重试次数 | 4 | 可重试网络/408/429/5xx，指数退避和抖动 |
| control timeout / part timeout | 15s / 120s | 不同操作单独限制 |

成功 PUT 的 ETag 先留在内存 pending map，直到 PG 确认才释放 pending permit。确认请求比普通控制请求优先，取消优先级更高，避免大量预签名占满门控导致无法确认或取消。

不确定的 PUT 重试前先查询服务端已确认状态；同页重试先重放保留 ETag，再发送缺片。ETag 丢失或确认响应不符合会话/片大小要求会显式报错，不把网络已发送字节当成上传已完成。

### 14.4 刷新恢复与进度

本地 localStorage 按 user ID 保存上传元信息、session、幂等键和取消意图，不保存浏览器 File 字节对象。刷新后读取服务端 active sessions，并单独回查本地可能已经终态的会话。

未完成字节需要用户重新选择同一文件并校验一致性；它不是浏览器关闭后仍能凭 localStorage 自动上传的后台客户端。completing/verifying 可以继续轮询而无需重传；取消在请求/网络不确定时保留 cancel_pending，不能提前显示服务端已中止。

进度分别跟踪 confirmedBytes、uploadedBytes、transferred、wireBytes。客户端传完先到 99%，服务器完成最终领域提交才显示 100%。速度计算和确认落账分开，重试产生的流量不能重复计为逻辑完成量。

依据：[TransferContext](web/src/contexts/TransferContext.js)、[drive service](web/src/services/drive.js)、[multipartUpload](web/src/services/multipartUpload.js)、[uploadPolicy](web/src/services/uploadPolicy.js)、[uploadScheduler](web/src/services/uploadScheduler.js)、[uploadSpeed](web/src/services/uploadSpeed.js)。

<a id="map-15"></a>
## 15. 配置、构建、启动与交接

### 15.1 配置的四个层次

```text
Go config 默认值
  → deploy/.env.example 或 .env.no-ai.example 的初始化值
  → deploy/.env 保留的用户配置
  → compose/local-env 按运行环境派生的角色配置
```

`LoadForRole` 按角色校验依赖；Compose 的 `x-app-environment` 共享变量不代表各进程都打开所有连接。API 不要求控制 PG/MQ 健康；AI query 不要求控制 PG/MQ；core-internal 只打开业务只读池。

新增配置一般需要同步 config、Compose 锚点、两个模板。当前两个模板各 269 个键且集合一致。并非每个旧配置都继续控制新链：例如 `WORKER_CONCURRENCY/WORKER_QUEUE_*`、旧 outbox leader/shard/retry 项仍供兼容代码使用，当前核心/AI 新 worker 并发看 `ASYNC_WORKER_CONCURRENCY`。

| 配置组 | 主要变量 | 归属 |
| --- | --- | --- |
| 业务连接 | POSTGRES_PRIMARY_DSN、POSTGRES_READONLY_DSN、POSTGRES_MAX_* | API/领域写池与业务只读池 |
| 控制执行 | ASYNC_CONTROL_DSN、ASYNC_PROTOCOL_VERSION、ASYNC_BROKER_PREFIX、ASYNC_* | 控制池、任务预算、时间窗、恢复 |
| AI 连接 | AI_QUERY_DSN、AI_COMMIT_DSN、AI_MIGRATION_DSN | 发布只读、后台写、管理迁移；compute DSN 为兼容 |
| 对象存储 | S3_ENDPOINT、S3_PUBLIC_ENDPOINT、S3_PUBLIC_PATH_PREFIX、S3_* | 容器内部 I/O 与浏览器签名域分别配置 |
| 缓存/限流 | CACHE_*、REDIS_CACHE_*、REDIS_COORDINATION_*、AI_RATE_LIMIT_* | 两类 Redis 可同实例或拆开；不控制异步执行权 |
| 模型/能力 | AI_ENABLED、AI_VECTORS_ENABLED、AI_SUMMARY_ENABLED、AI_ASK_ENABLED、AI_*MODEL* | 能力、模型兼容性、预算 |
| 搜索 | SEARCH_READ_BACKEND、SEARCH_WRITE_BACKENDS、SEARCH_*ENDPOINT、AI_*INDEX_EPOCH | 读路由、外部投影和切换 |
| 解析 | PARSER_* | RPC target、engine、解析/并发/字节限制 |
| 身份/授权 | AUTH_*、SHARE_SECRET、内部 SERVICE_TOKEN、scope/processing keys | 用户会话、分享、服务与数据授权 |
| 发现/监控 | ETCD_*、OTEL_*、WORKER_METRICS_ADDR | 地址发现、trace、指标 |

详细键名与读取位置见 [配置清单](PROJECT_SOURCE_INDEX_2026-11-20.md#config)。

### 15.2 必须区分的几个默认值

| 项目 | 纯 Go config 默认 | 启动脚本/Compose 相关行为 |
| --- | --- | --- |
| async protocol | 2 | 不自动把已有 .env 升为 3 |
| AI provider | fake | 实际 provider 看 .env，不能据 fake 测试判断真实模型 |
| search read/write | postgres / postgres | 外部后端要配置；`--search-backends` 可拉起 ES/QD 并设置本次调用变量 |
| etcd | false | Compose/app 模板常启用，关闭时走直接 target |
| parser remote | false | up.sh 按开关决定是否启动 parser；当前 RunAISplit 的文档内容计算仍使用 parser RPC，没有借此自动切换旧 builtin parser |
| core/query RPC | 51053 / 51054 | 当前显式服务端口；旧 aisvc 8082 不是当前 query 默认端口 |
| API HTTP | 8081 | Compose 中 API 使用 expose；默认只发布 Web 入口，宿主运行才直接监听本机 API_PORT |

配置变量保留不等于其旧语义仍有效。修改某个开关时应沿当前 bootstrap 的读取和调用分支检查，而不是从变量名推断行为。

### 15.3 本次本地配置观察

只读查看当前 `deploy/.env` 的非敏感开关，得到以下配置选择；这不是容器配置一致性检查，也不证明对应角色已在线或迁移已应用：

| 开关 | 文件中的值 |
| --- | --- |
| ASYNC_PROTOCOL_VERSION | 2 |
| AI_ENABLED / AI_VECTORS_ENABLED / AI_SUMMARY_ENABLED / AI_ASK_ENABLED | 均为 true |
| PARSER_REMOTE_ENABLED / ETCD_ENABLED / CACHE_ENABLED | 均为 true |
| SEARCH_INDEX_ENABLED | true |
| SEARCH_READ_BACKEND | es_qdrant |
| SEARCH_WRITE_BACKENDS | postgres,es_qdrant |
| INTERNAL_GRPC_TLS_CA | 未配置 |

未将 DSN、token、密码、签名种子、模型 API key 或 .env 原文复制进地图。本段只是一份 2026-11-20 的本地配置快照；以后的运行判断需再查实际进程及 config-check。

### 15.4 构建

Go module 声明 `go 1.25.0`，Docker 构建镜像指定 Go 1.25.13，仓库操作约定也要求 1.25.13+；本次宿主 `go version` 为 1.25.7，因此不能把宿主工具版本说成已符合仓库要求。Node 宿主为 22.23.0，与 Web Dockerfile 的 Node 22.23.0 相符。

backend Docker build 一次编译全部 cmd，`-p=1`、`GOMAXPROCS=2` 为默认资源限制；各角色镜像选不同 TARGET 复用结果。运行镜像为非 root Alpine。parser 镜像另用 Ubuntu/Python、固定 requirements，构建阶段有 Python 单元测试命令；这不表示本次地图任务执行过这些构建或测试。

Web 用 `npm ci → npm run build → Nginx 静态文件`。`deploy/build.sh` 控制串行、内存/磁盘预算；它的镜像清理与保留功能属于部署工具，不应在做源码地图时顺带执行。

依据：[Go module](backend/go.mod)、[backend Dockerfile](backend/Dockerfile)、[parser Dockerfile](backend/Dockerfile.parser)、[Web Dockerfile](web/Dockerfile)、[build.sh](deploy/build.sh)。

### 15.5 默认整栈启动的实际顺序

下面是 `up.sh` 的源码行为说明，本次没有执行：

1. 初始化/补齐 .env，保留已有配置，检查 Compose 模型和协议前提。
2. 按选择串行构建目标镜像。
3. 停旧 API、核心/AI/投影写者和遗留 committer 容器，保留容器/队列/数据。
4. 完成业务/控制迁移与业务只读角色初始化；启用 AI 时完成 AI 迁移与角色初始化。
5. 确保 broker 就绪，执行控制 handover transfer；v3 时另外做 AI direct transfer/activate。
6. 激活控制协议，再启动显式应用角色和所需基础设施，等待健康。

API 代码不依赖控制库启动，不等于部署可以在控制交接尚未完成时随意恢复所有写者；上述顺序是部署为保留历史执行证据施加的约束。

| 参数 | 实际含义 |
| --- | --- |
| --no-build | 使用现有镜像 |
| --distributed-workers、--ai-split | 当前默认形态的兼容参数 |
| --redis-split | 增加 coordination/cache Redis，并派生本次地址 |
| --search-indexer | 请求显式投影角色，仍取决于配置的 endpoint |
| --search-backends | 拉起 ES/QD，补本次 endpoint/write backend 变量 |
| --observability | Prometheus/Grafana/OTel；Jaeger 由依赖拉起 |
| --api-replicas | API 副本数 |
| --aisvc-replicas | 兼容参数名，实际扩 ai-query |
| --parser-replicas | parser-svc 副本数 |

当前 Compose 仍是单个 postgres、async-postgres、ai-postgres、RabbitMQ 等服务定义，没有在此文件中构造数据库复制/自动故障转移集群。quorum queue 类型和可扩的应用副本，不单独证明整栈 HA。

依据：[up.sh](deploy/up.sh)、[compose.yaml](deploy/compose.yaml)、[common.sh](deploy/common.sh)。

### 15.6 宿主开发入口与端口

`infra-up.sh` 选择启动业务/控制/AI PG、Redis、MinIO、RabbitMQ、etcd；`local-run.sh` 与 `local-frontend.sh` 使用 `local-env.sh` 从同一个 deploy/.env 派生宿主地址，不需要再维护一份手工环境文件。

| 服务 | 源码默认地址/端口 | 范围 |
| --- | --- | --- |
| Web | 127.0.0.1:3000 | Compose 对外 Web 入口/CRA 开发入口 |
| API | :8081 | Compose 内部 expose；local-run 默认本机监听 |
| 业务/控制/AI PG | 5432 / 5433 / 5434 | 默认基础设施端口，各自可覆盖 |
| Redis | 6379 | 默认本机绑定；拆分服务另有容器地址 |
| MinIO API/console | 9000 / 9001 | 文件字节与管理界面 |
| RabbitMQ AMQP/management | 5672 / 15672 | 工作通知与管理 |
| core/query RPC | 51053 / 51054 | 内部 RPC |
| parser RPC/engine | 8084 / 8090 | Go 对外内部 RPC / Python 本机 HTTP |
| worker metrics | 容器通常 8083 | 宿主按角色分配 18083—18100 的若干端口 |
| Prometheus/Grafana/Jaeger | 9090 / 3001 / 16686 | 可选观察栈 |
| OTLP | 4317 / 4318 | 可选 collector |

宿主 metrics 映射：control 18083、upload 18085、object 18086、media 18087、gc 18088、parser 18090、core 18092、query 18093、content 18095、embedding 18096、summary 18097、text projector 18098、vector projector 18099。调用环境可用 WORKER_METRICS_ADDR 覆盖。

Web Nginx 动态解析 api/minio 服务地址，`/api` 转发 API，`/storage` 去前缀转 MinIO 并关闭请求缓冲。普通 `/api` 有 1 MiB body 上限，storage 直传没有这个同样的大小限制；AI gateway 另对部分 JSON 请求施加 64 KiB 限制。

### 15.7 四类历史交接不能互换

| 需要处理什么 | 工具 | 保留什么 |
| --- | --- | --- |
| 最早业务库/旧消息执行状态→独立控制 | async-import | 原事件/operation、预算、成功/停止、消息证据 |
| 已有控制协议 v1→v2 或 v2→v3 | async-handover | 租约到期、任务身份、checkpoint/预算、冻结计划、逐条旧消息 |
| 旧业务 AI→独立 AI PG | ai-upgrade + ai-migrate | 迁移批次、旧计算结果、observer、重建与发布证明 |
| 独立 AI v2→v3 | ai-direct-admin | 摘要节点、writer protocol、旧结果/observer 证明、显式归档 |

这些操作要求停止相应旧写者，先处理已接纳结果，再逐条持久接管消息后 ACK，不用 purge。协议升级由数据库 fence 拒绝旧写者；不能把旧镜像重启或 down migration 当作无损回滚方案。

本次只阅读了这些入口，没有执行交接、迁移、激活、归档、部署或数据清理。

<a id="map-16"></a>
## 16. 健康检查、监控和当前覆盖缺口

### 16.1 健康检查分别证明什么

| 角色/入口 | 检查 | 能证明与不能证明 |
| --- | --- | --- |
| API /health/live | HTTP 进程能响应 | 不证明业务依赖全部就绪 |
| API /health/ready | 业务 PG、对象存储探针；Redis 作为 advisory/degraded | 不依赖控制 PG/MQ/AI；不证明后台任务正在推进 |
| 核心异步 /health/ready | 控制保留池、业务只读池、MQ | 不等于完整验证业务写池、MinIO、当前任务无积压 |
| core-internal monitor | 业务只读 DB 的 SELECT 1 | 不等于所有 RPC 授权/签名操作都已成功 |
| AI query monitor | AI DB SELECT 1 | 不主动验证 core、provider、ES/QD 或 query 质量 |
| AI worker monitor | AI DB、MQ | 不逐一验证控制池、core、parser、模型和投影后端 |
| parser healthcheck | parser 服务的 gRPC HealthCheck；engine 启动就绪后设 SERVING | 不持续探测 Python engine，也不等于所有格式都能成功解析 |
| Web /healthz | Nginx | 静态入口存活 |
| Web /readyz | 代理 API readiness | Web→API 依赖路径 |
| Web /storage-healthz | 代理 MinIO live | Web→存储网络链路 |

API 对象存储 probe 调用 BucketExists，但实现主要按返回 error 判定，没有额外用 bool 强化“bucket 已存在”的结论。默认 API 容器 healthcheck 选择 live，Web 容器才组合检查自身/ready/storage；排障应看具体探针，不能只看一个 healthy 标签。

依据：[dependencies.Probes](backend/internal/platform/dependencies/dependencies.go)、[router.go](backend/internal/platform/httpapi/router.go)、[control monitor](backend/internal/asynccontrol/monitor.go)、[AI splitMonitor](backend/internal/bootstrap/ai_split.go)、[Nginx](web/nginx-app.conf)。

### 16.2 指标和 trace

| 类型 | 观察内容 |
| --- | --- |
| HTTP | 请求数、状态、耗时、路由和实例 |
| DB pool | API 连接池使用/等待等 |
| control | 各 queue/state 数量、最老任务年龄、执行/提交次数、relay 位点/年龄、模块持有者 |
| v3 | direct executions、recomputes、completion reports/errors、receipt checks |
| cache | L1/L2 命中、回源、Redis 错误、熔断 |
| gRPC | client/server 方法、状态、耗时；request ID/trace 传播 |
| AI | query capability 状态、检索/回答/计算耗时与降级元信息 |
| MQ | RabbitMQ per-object metrics |
| traces | API→RPC→DB/provider/task 链，collector→Jaeger |

控制 standby 的模块可以健康，谁拥有 module lease 由独立指标表达。不能要求所有 control 副本同时持有 relay lease 才认为健康。

### 16.3 当前配套配置的静态缺口

下面是从配置/实现直接核对到的边界，本次没有扩大范围修复：

| 位置 | 当前情况 | 阅读/运行上的影响 |
| --- | --- | --- |
| Prometheus AI targets | 列了 aisvc、ai-query、ai-indexer；未列 core-internal、新 content/embedding/summary workers 和两类 projector | 启动新角色不等于 Prometheus 自动采集齐全 |
| 告警测试夹具 | high-concurrency.rules.yaml 已使用 bx_async_*，测试 YAML 仍构造旧 storage/recovery 指标 | 夹具与现行规则不一致；这里未运行 promtool，不声称告警测试通过 |
| parser remote 开关 | up.sh 用它决定启动 parser；RunAISplit 文档内容仍走远程 parser client | 关闭开关不能据此认定有自动 builtin 回退 |
| 旧入口说明 | 某些报错/注释仍提到 compute/committer 旧结构 | 判断现行行为应看入口是否退出和实际 worker 调用 |
| .env/模板/Compose | 默认值可不同，许多兼容键仍存在 | 不能把键名或模板当作实际启用证据 |
| AI dependency readiness | 当前 monitor 覆盖 DB/MQ 子集 | provider/parser/core/外部索引异常需要真实请求或专门检查 |
| parser readiness | gRPC SERVING 在启动 engine 成功后设置，运行 select 未持续监听 Python 退出/探测其 HTTP | Python 后续异常不能只依赖 gRPC healthy 标签识别 |
| 部署状态 | 本图没有核验镜像、数据库实际版本或完整线上请求 | 不能用源码“支持”替代环境“已运行” |

依据：[prometheus.yaml](deploy/prometheus/prometheus.yaml)、[规则](deploy/prometheus/high-concurrency.rules.yaml)、[规则夹具](deploy/prometheus/high-concurrency.rules.test.yaml)、[AI 装配](backend/internal/bootstrap/ai_split.go)。

<a id="map-17"></a>
## 17. 测试地图与本次核对边界

### 17.1 仓库测试入口

| 范围 | 主要验证内容 | 源码入口示例 |
| --- | --- | --- |
| identity/drive/sharing | refresh replay、权限/配额、游标、版本、撤销/导入并发 | 对应包 *_test.go |
| upload/object/media | 分片确认、最终落账、世代/引用、失败收敛、缩略图/清理 | upload、objectstore、media |
| asynccontrol/asyncjobs | relay 安全位点、预算、token fencing、MQ、v2/v3 崩溃窗口、交接 | [asynccontrol 测试](PROJECT_SOURCE_INDEX_2026-11-20.md#tests) |
| aisystem | 发布、前提/seq、查询权限、PG/外部 parity、direct、summary nodes、projection/orphan、进程崩溃 | 同上 |
| bootstrap | 核心 HTTP/MQ/MinIO、三库 AI、在线 gateway、扩副本、白盒链 | bootstrap/*integration_test.go |
| ai/rag/parser/provider | 分块边界、位置、真实/模拟 provider、rerank、错误映射 | ai 及子目录 |
| Python | 原生格式解析、质量/资源限制 | [test_parsers.py](backend/parser_worker/test_parsers.py) |
| 前端 | API/session、页面、上传/速度、Context、弹窗、IME、下载 | 23 个 *.test.js |
| deploy 专项 | fullchain、sharing、staging、fault、规模/预算、规则夹具 | 专项脚本/overlay；需先核对是否适用于当前拓扑 |

当前 internal 内有 384 个 Go 文件，其中 176 个是测试文件；数量只用于导航。生成 protobuf/OpenAPI 文件计入 Go 文件，不代表同等规模手写实现。

常用命令：

```bash
# backend/；需符合仓库 Go 版本要求
go build ./cmd/...
go vet ./...
go test -p=1 ./...
make proto-check

# web/
npm run lint
CI=true npm test -- --runInBand
npm run build

# backend/ 的 parser
python3 -m unittest parser_worker.test_parsers -v
```

`make proto-check` 会先重新生成并比较；修改 proto 后生成物要一并提交。OpenAPI 修改后用 `go generate ./api` 生成 contract，但 handler 仍须手动同步。

### 17.2 集成开关

| 变量/开关 | 用途 |
| --- | --- |
| TEST_POSTGRES_DSN | 迁移过的专用业务测试库 |
| TEST_POSTGRES_READONLY_DSN | 无业务写权限的读取角色 |
| TEST_CONTROL_POSTGRES_DSN | 专用独立控制测试库 |
| TEST_AI_POSTGRES_DSN | 专用独立 AI 测试库 |
| TEST_RABBITMQ_URL / MANAGEMENT_URL | 测试 broker/vhost、消息与管理检查 |
| TEST_MINIO_* | 测试桶/对象操作 |
| TEST_REDIS_ADDR | 缓存/限流与故障验证 |
| TEST_SEARCH_ES_ENDPOINT / QDRANT_ENDPOINT | 真正外部检索/投影 |
| TEST_ETCD_ENDPOINT | 注册发现 |
| TEST_ASYNC_CORE=true | 核心真实链路 |
| TEST_AI_SPLIT=true | 三库 AI 链路 |
| TEST_ASYNC_PROTOCOL_VERSION / TEST_AI_PROTOCOL_VERSION | 对应集成夹具的 v3 选择；不是生产 ASYNC_PROTOCOL_VERSION 的替代键 |
| TEST_CHAIN_WHITEBOX / TEST_AI_ASYNC_FAULTS / TEST_AI_SCALE / TEST_AI_ONLINE | 额外白盒、故障、规模、在线场景 |
| TEST_PG_DIRECT_COMPARE=true | 独占 PG/pg_stat_statements 比较 |
| TEST_REAL_AI_CONFIG | 显式真实模型配置；可能产生模型费用，不属于普通离线单测 |

缺环境变量的集成测试会 skip，因此 `go test` 退出 0 不能单独证明真实链路通过。夹具隔离程度不同，有些会操作目标库 public，有些从 public 克隆结构；不要把整个测试套件指向开发/运行库。

### 17.3 本次实际做了什么

- 从 main、bootstrap 和依赖打开函数确认默认进程及数据库边界。
- 沿上传、引用/GC、分享、控制 v2/v3、AI 发布/查询、前端状态阅读关键实现。
- 从源码提取路由、RPC、迁移、配置、非测试文件和测试文件清单。
- 对照 OpenAPI 的方法/路径，检查两模板键集合、地图源码链接、章节锚点、Markdown 结构及 Git 变更范围。
- 只读查看本地非敏感配置开关和工具版本；保留旧地图及全部业务代码、运行数据和用户配置。

本次没有执行全量/集成/真实模型测试、构建镜像、迁移、交接、部署或容量测试。本图中的“已实现”是源码结论；没有把旧验收报告中的通过数或环境状态搬来当成本次结果。

<a id="map-18"></a>
## 18. 修改入口、故障定位与阅读路线

### 18.1 按需求找修改位置

| 要改什么 | 先看 | 通常还要同步 |
| --- | --- | --- |
| HTTP 字段/错误/路径 | 模块 http.go、bootstrap/api.go | openapi.yaml、前端 service、契约/接口测试 |
| 用户会话 | identity service/token/http、AuthContext/api.js | Cookie/跨站保护、refresh 并发/replay 测试 |
| 目录/文件一致性 | drive service/files、ownerepoch | If-Match、cursor、缓存 key、事实事件 |
| 上传分片/窗口 | upload parts/service、前端 multipart/scheduler | 冻结确认/重试/恢复、HTTP YAML、并发预算 |
| 新核心异步任务 | asynccontrol Registry、asyncprotocol | planner、compute、领域 CommitAsync、v2/v3 worker、receipt、清理与导入 |
| GC/对象字节 | objectstore CommitAsync、asyncjobs compute | 引用/世代、清理延迟、AI 墓碑、staging lifecycle |
| 新 AI 能力/任务 | aiprotocol、aisystem planner/compute | publish/direct、capability、后继/作业、权限/私有数据、清理 |
| parser 格式 | Python parsers、Go parser/rpc | MIME allowlist、资源/quality 错误、source coverage、前端能力展示 |
| 分块 | ai/rag parent_child/typed_chunk | profile/版本、heading/位置、embedding/query 兼容、边界测试 |
| 模型 | ai provider/reranker、AI profile config | 模型 revision、维度、预算、provider 错误与降级 |
| 检索/Ask | aisystem query/retrieval/query_vector | scope、回验、兼容向量、证据预算、引用、degraded/coverage |
| ES/QD | aisystem projection/schema/direct_projection | namespace/epoch、coverage、查询回退、orphan 清理 |
| 配置项 | config 三文件 | compose 锚点、两个模板、角色校验、local-env 和 config-check |
| 启动/扩容 | up.sh、compose、bootstrap、dependencies | 连接池总预算、健康检查、etcd、监控 targets、历史交接 |

新增任务不能只加消息 handler：必须给出可信 kind/queue、稳定语义身份、冻结输入、有限预算、领域前提/receipt、崩溃后如何恢复，以及外部输出未被采用时如何清理。

### 18.2 按现象排查

| 现象 | 应沿哪条链查 |
| --- | --- |
| initializing 一直不动 | session/创建 operation → Outbox → relay inbox/task → upload queue/consumer → MinIO multipart → 领域 receipt |
| 字节传完但还是 99% | completing/verifying → complete/verify/canonical task → PG 最终提交前提、配额、receipt；不能只看 PUT |
| 暂停/刷新后无法继续 | 本地是否仍有 File、服务端 confirmed parts、幂等会话、文件 hash/大小、pending ETag 恢复 |
| 取消后仍显示处理中 | cancel_pending、本次 DELETE 是否确认、session 终态、后台 cleanup operation |
| 目录数据跨副本不刷新 | 同事务 epoch bump、Current 的前后台 epoch、cache key、cursor stale；再查 Redis |
| 配额长期占用 | user_quota_usage、session reserved、终态结算/失败收敛 receipt；不要先改 users 旧计数 |
| 分享撤销仍能读 | 是否用 public file API、share 当前状态/DB time、旧流是否已开始；与 owner S3 URL 分开判断 |
| 对象引用归零但未删 | GC delay、gc_generation、authorize_delete、deleting、实际 entry、object.delete、receipt |
| 文件上传成功但 AI 没结果 | AI intent → 控制任务 → source/text 等 capability → desired/active → 具体失败 code |
| AI job 挂起但已有文本 | 控制 task links/aggregate → 后继终态 → ai.job.finish → core-command/gc-worker → 业务 job |
| 全文可搜、语义不可用 | text active、embedding set profile/revision/维度、query embedding/provider、QD/PG fallback |
| 外部索引有数据却搜不到 | 当前 active content/set、projection target/epoch/schema/coverage、core scope、实际 read backend |
| Ask 漏了所选文件 | 文本前提、selected 范围、候选/parent/token 预算、missing_evidence_file_ids；普通 RAG 不穷尽 |
| v3 无法启动或激活 | 协议 GUC、broker prefix、control_settings、旧 checkpoint/租约/observer、AI writer_protocol |
| metrics 健康但功能失败 | 看该角色 readiness 覆盖的依赖子集，再实际验证 parser/core/provider/外部索引 |

### 18.3 建议阅读路线

1. **建立业务主线**：`cmd/api → bootstrap/api → drive/upload/sharing`。先能解释一个用户文件对应哪些数据。
2. **吃透一次上传**：前端 uploadFile/multipart → session/parts → async planner/compute → CommitAsync → object/reference/quota。
3. **理解持久恢复**：relay 位点 → task Claim/lease → v2 checkpoint/receipt → v3 Lookup/Complete → 交接与清理。
4. **理解 AI 离线**：业务 intent → source → 独立 text → vector/summary → publication/active → projector。
5. **理解 AI 在线**：scope grant/core → active versions → text/vector recall → evidence 回验 → provider → citation/coverage。
6. **核对运行方式**：config → local-env/compose/up → 数据库权限与迁移 → readiness/metrics → 专用环境测试。

### 18.4 以后怎样更新这张地图

先记录新的 Git 基线和脏工作区范围，再核对 `cmd → bootstrap → dependencies`；角色、数据写入和协议变化优先。然后更新任务 registry/planner、HTTP/RPC、迁移序列、配置键和测试入口。

保持四类结论分开：源码当前行为、默认选择、实际配置、实测运行结果。涉及环境结论时记录检查时间和实际命令；历史报告只作线索。旧文件/表/配置仍存在时，继续标明它属于默认链、可选链、兼容入口、迁移工具还是未接入实现。

本地图是 2026-11-20 的新快照；完整路径反查见 [PROJECT_SOURCE_INDEX_2026-11-20.md](PROJECT_SOURCE_INDEX_2026-11-20.md)。
