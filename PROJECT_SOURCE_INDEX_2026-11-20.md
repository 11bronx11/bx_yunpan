# BX YunPan 源码清单 · 2026-11-20

> 与 [项目地图](PROJECT_MAP_2026-11-20.md) 配套。基线提交：`34e6fdfbec7380a227b99459c6b9a535f9dbe62c`。本清单从源码路径、路由注册、proto、SQL 和配置模板提取；不从旧地图或设计文档提取。
> SQL 的 CREATE 清单只表示迁移曾定义这些关系，后续迁移可能改名、归档或修改它们；角色的实际装配以项目地图和 bootstrap 为准。测试文件存在不表示本次已经执行或通过。未收录本地 `.env` 内容、日志、构建产物、密钥或数据库数据。

- [1. 扫描范围与数量](#counts)
- [2. 可执行入口](#commands)
- [3. HTTP 接口](#http)
- [4. RPC 契约](#rpc)
- [5. 迁移与关系定义](#sql)
- [6. 后端源文件](#code)
- [7. 前端源文件](#frontend)
- [8. 部署与解析器文件](#deploy)
- [9. 配置键](#config)
- [10. 测试文件与开关](#tests)

<a id="counts"></a>
## 1. 扫描范围与数量

| 对象 | 数量 | 口径 |
| --- | --- | --- |
| Go internal 源文件 | 384 | 含生成代码和测试 |
| 其中 Go 测试文件 | 176 | 文件数，不是测试用例数 |
| Go cmd 可执行入口 | 29 | 有 main.go 的目录；空目录不计 |
| 前端 JS/CSS 源文件 | 68 | 含测试 |
| 其中前端测试文件 | 23 | *.test.js |
| Proto 文件 | 3 | 含旧 AI v1 契约和现用 parser 契约 |

<a id="commands"></a>
## 2. 可执行入口

| 入口 | 当前定位 | 装配符号 |
| --- | --- | --- |
| [ai-committer](backend/cmd/ai-committer/main.go) | 已退役，main 退出 1 | main 自行装配 |
| [ai-content-worker](backend/cmd/ai-content-worker/main.go) | 启用 AI 的默认角色 | RunAIRole |
| [ai-direct-admin](backend/cmd/ai-direct-admin/main.go) | AI v3 transfer / activate / archive | config.LoadForRole("async-admin") |
| [ai-embedding-worker](backend/cmd/ai-embedding-worker/main.go) | 启用 AI 的默认角色 | RunAIRole |
| [ai-migrate](backend/cmd/ai-migrate/main.go) | 旧业务 AI→独立 AI PG 保留数据交接 | config.LoadForRole("api") |
| [ai-query](backend/cmd/ai-query/main.go) | 启用 AI 的默认角色 | RunAIRole |
| [ai-summary-worker](backend/cmd/ai-summary-worker/main.go) | 启用 AI 的默认角色 | RunAIRole |
| [ai-text-projector](backend/cmd/ai-text-projector/main.go) | 可选外部投影角色 | RunAIRole |
| [ai-vector-projector](backend/cmd/ai-vector-projector/main.go) | 可选外部投影角色 | RunAIRole |
| [aisvc](backend/cmd/aisvc/main.go) | 仅 query/indexer 映射；combined 拒绝启动 | RunAIRole |
| [api](backend/cmd/api/main.go) | 核心默认角色 | RunAPI, config.LoadForRole("api") |
| [async-admin](backend/cmd/async-admin/main.go) | inspect / redo 管理工具 | config.LoadForRole("async-admin") |
| [async-control](backend/cmd/async-control/main.go) | 核心默认角色 | RunAsync, config.LoadForRole("async-control") |
| [async-handover](backend/cmd/async-handover/main.go) | v1→v2 或 v2→v3 控制交接 | config.LoadForRole("async-admin") |
| [async-import](backend/cmd/async-import/main.go) | 旧业务执行系统首次导入工具 | config.LoadForRole("async-import") |
| [committer](backend/cmd/committer/main.go) | 已退役，main 退出 1 | main 自行装配 |
| [core-internal](backend/cmd/core-internal/main.go) | 启用 AI 的默认角色 | RunAIRole |
| [gc-worker](backend/cmd/gc-worker/main.go) | 核心默认角色 | RunAsync, config.LoadForRole("gc-worker") |
| [maintenance-worker](backend/cmd/maintenance-worker/main.go) | 兼容别名 → gc-worker | RunRole, config.LoadForRole("maintenance-worker") |
| [media-worker](backend/cmd/media-worker/main.go) | 核心默认角色 | RunRole, config.LoadForRole("media-worker") |
| [migrate](backend/cmd/migrate/main.go) | 业务/控制/AI/业务 AI 归档/控制 contract 迁移 | main 自行装配 |
| [migrate-asynq](backend/cmd/migrate-asynq/main.go) | 历史 Redis/Asynq 工作的离线导入 | main 自行装配 |
| [object-worker](backend/cmd/object-worker/main.go) | 核心默认角色 | RunRole, config.LoadForRole("object-worker") |
| [outbox-relay](backend/cmd/outbox-relay/main.go) | 兼容别名 → async-control | RunRole, config.LoadForRole("outbox-relay") |
| [parser-svc](backend/cmd/parser-svc/main.go) | 独立 Go + Python 解析角色 | RunParserSvc, config.LoadForRole("parser-svc") |
| [search-backfill](backend/cmd/search-backfill/main.go) | 旧业务库搜索投影回填/版本管理工具 | main 自行装配 |
| [search-indexer](backend/cmd/search-indexer/main.go) | 须 AI_PROJECTION_ROLE=text/vector；映射显式 projector | RunAIRole |
| [upload-worker](backend/cmd/upload-worker/main.go) | 核心默认角色 | RunRole, config.LoadForRole("upload-worker") |
| [worker](backend/cmd/worker/main.go) | 兼容别名 → async-control | RunWorker, config.LoadForRole("worker") |

<a id="http"></a>
## 3. HTTP 接口

下表依据运行中 API 会注册的源码提取。`JWT` 指 Bearer access token；分享公开读取另外校验短期分享凭证；refresh 使用 Cookie 与跨站检查。目录 children 在源码的两个条件分支注册同一条路由，计一次。

| 方法 | 路由 | 鉴权 | 注册源码 |
| --- | --- | --- | --- |
| GET | `/health/live` | 无用户 JWT | [httpapi/router.go:54](backend/internal/platform/httpapi/router.go#L54) |
| GET | `/health/ready` | 无用户 JWT | [httpapi/router.go:57](backend/internal/platform/httpapi/router.go#L57) |
| GET | `/metrics` | 无用户 JWT | [httpapi/router.go:76](backend/internal/platform/httpapi/router.go#L76) |
| GET | `/openapi.yaml` | 无用户 JWT | [httpapi/router.go:77](backend/internal/platform/httpapi/router.go#L77) |
| GET | `/docs` | 无用户 JWT | [httpapi/router.go:80](backend/internal/platform/httpapi/router.go#L80) |
| POST | `/api/v1/auth/register` | 无需登录 | [identity/http.go:30](backend/internal/identity/http.go#L30) |
| POST | `/api/v1/auth/login` | 无需登录 | [identity/http.go:31](backend/internal/identity/http.go#L31) |
| POST | `/api/v1/auth/refresh` | refresh Cookie + 跨站检查 | [identity/http.go:32](backend/internal/identity/http.go#L32) |
| POST | `/api/v1/auth/logout` | JWT + refresh Cookie + 跨站检查 | [identity/http.go:33](backend/internal/identity/http.go#L33) |
| GET | `/api/v1/users/me` | JWT | [identity/http.go:36](backend/internal/identity/http.go#L36) |
| GET | `/api/v1/users/me/quota` | JWT | [identity/http.go:37](backend/internal/identity/http.go#L37) |
| GET | `/api/v1/folders/root` | JWT | [drive/http.go:39](backend/internal/drive/http.go#L39) |
| GET | `/api/v1/folders/:folderId/children` | JWT | [drive/http.go:43](backend/internal/drive/http.go#L43) |
| GET | `/api/v1/folders/:folderId/breadcrumb` | JWT | [drive/http.go:45](backend/internal/drive/http.go#L45) |
| POST | `/api/v1/folders` | JWT | [drive/http.go:46](backend/internal/drive/http.go#L46) |
| PATCH | `/api/v1/folders/:folderId` | JWT | [drive/http.go:47](backend/internal/drive/http.go#L47) |
| POST | `/api/v1/folders/:folderId/move` | JWT | [drive/http.go:48](backend/internal/drive/http.go#L48) |
| DELETE | `/api/v1/folders/:folderId` | JWT | [drive/http.go:49](backend/internal/drive/http.go#L49) |
| GET | `/api/v1/files/:fileId` | JWT | [drive/file_http.go:31](backend/internal/drive/file_http.go#L31) |
| PATCH | `/api/v1/files/:fileId` | JWT | [drive/file_http.go:32](backend/internal/drive/file_http.go#L32) |
| POST | `/api/v1/files/:fileId/move` | JWT | [drive/file_http.go:33](backend/internal/drive/file_http.go#L33) |
| DELETE | `/api/v1/files/:fileId` | JWT | [drive/file_http.go:34](backend/internal/drive/file_http.go#L34) |
| GET | `/api/v1/files/:fileId/download-url` | JWT | [drive/file_http.go:35](backend/internal/drive/file_http.go#L35) |
| GET | `/api/v1/files/:fileId/preview` | JWT | [drive/file_http.go:36](backend/internal/drive/file_http.go#L36) |
| POST | `/api/v1/uploads` | JWT | [upload/http.go:25](backend/internal/upload/http.go#L25) |
| GET | `/api/v1/uploads` | JWT | [upload/http.go:26](backend/internal/upload/http.go#L26) |
| GET | `/api/v1/uploads/:uploadId` | JWT | [upload/http.go:27](backend/internal/upload/http.go#L27) |
| DELETE | `/api/v1/uploads/:uploadId` | JWT | [upload/http.go:28](backend/internal/upload/http.go#L28) |
| POST | `/api/v1/uploads/:uploadId/parts/presign` | JWT | [upload/http.go:29](backend/internal/upload/http.go#L29) |
| POST | `/api/v1/uploads/:uploadId/parts/confirm` | JWT | [upload/http.go:30](backend/internal/upload/http.go#L30) |
| POST | `/api/v1/uploads/:uploadId/complete` | JWT | [upload/http.go:31](backend/internal/upload/http.go#L31) |
| GET | `/api/v1/shares` | JWT | [sharing/http.go:41](backend/internal/sharing/http.go#L41) |
| POST | `/api/v1/shares` | JWT | [sharing/http.go:42](backend/internal/sharing/http.go#L42) |
| GET | `/api/v1/shares/:shareId` | JWT | [sharing/http.go:43](backend/internal/sharing/http.go#L43) |
| PATCH | `/api/v1/shares/:shareId` | JWT | [sharing/http.go:44](backend/internal/sharing/http.go#L44) |
| DELETE | `/api/v1/shares/:shareId` | JWT | [sharing/http.go:45](backend/internal/sharing/http.go#L45) |
| POST | `/api/v1/shares/:shareId/import` | JWT | [sharing/http.go:46](backend/internal/sharing/http.go#L46) |
| POST | `/api/v1/public/shares/resolve` | 分享 Key/短期 access token | [sharing/http.go:49](backend/internal/sharing/http.go#L49) |
| GET | `/api/v1/public/shares/content` | 分享 Key/短期 access token | [sharing/http.go:50](backend/internal/sharing/http.go#L50) |
| GET | `/api/v1/public/shares/file` | 分享 Key/短期 access token | [sharing/http.go:51](backend/internal/sharing/http.go#L51) |
| POST | `/api/v1/search` | JWT | [aigateway/http.go:50](backend/internal/aigateway/http.go#L50) |
| POST | `/api/v1/ai/ask` | JWT | [aigateway/http.go:51](backend/internal/aigateway/http.go#L51) |
| GET | `/api/v1/ai/files` | JWT | [aigateway/http.go:52](backend/internal/aigateway/http.go#L52) |
| GET | `/api/v1/files/:fileId/ai` | JWT | [aigateway/http.go:53](backend/internal/aigateway/http.go#L53) |
| POST | `/api/v1/files/:fileId/ai/reprocess` | JWT | [aigateway/http.go:54](backend/internal/aigateway/http.go#L54) |
| GET | `/api/v1/ai/jobs/:taskId` | JWT | [aigateway/http.go:55](backend/internal/aigateway/http.go#L55) |

合计 **46 条**不同方法/路径组合，含 5 条健康、监控和文档路由。路径与方法清单不代替 handler 的请求/返回字段。

<a id="rpc"></a>
## 4. RPC 契约

### [backend/api/proto/ai/v1/ai.proto](backend/api/proto/ai/v1/ai.proto)

| Service | RPC | Request | Response | 行 |
| --- | --- | --- | --- | --- |
| AIService | Search | SearchRequest | stream SearchHit | 14 |
| AIService | Ask | AskRequest | AskResponse | 16 |
| AIService | Reprocess | ReprocessRequest | ReprocessResponse | 18 |
| DocumentParserService | ParseDocument | ParseDocumentRequest | ParseDocumentResponse | 24 |

### [backend/api/proto/ai/v2/query.proto](backend/api/proto/ai/v2/query.proto)

| Service | RPC | Request | Response | 行 |
| --- | --- | --- | --- | --- |
| AIQueryService | Search | SearchRequest | SearchResponse | 6 |
| AIQueryService | Ask | AskRequest | AskResponse | 7 |
| AIQueryService | BatchCapabilities | BatchCapabilitiesRequest | BatchCapabilitiesResponse | 8 |
| AIQueryService | GetOverview | GetOverviewRequest | OverviewResponse | 9 |

### [backend/api/proto/core/v1/core.proto](backend/api/proto/core/v1/core.proto)

| Service | RPC | Request | Response | 行 |
| --- | --- | --- | --- | --- |
| CoreReadService | OpenRetrievalScope | OpenScopeRequest | ScopeResponse | 5 |
| CoreReadService | StreamScopeMembers | ScopeMembersRequest | ScopeMembersResponse | 6 |
| CoreReadService | ValidateEvidence | ValidateEvidenceRequest | ValidateEvidenceResponse | 7 |
| CoreReadService | GetObjectForProcessing | ProcessingRequest | ProcessingResponse | 8 |
| CoreReadService | BatchGetFileRefs | FileRefsRequest | FileRefsResponse | 9 |

ai/v1 的 AIService 保留兼容生成代码；当前 API→AI 在线链使用 ai/v2。DocumentParserService 虽在 v1 proto 中，仍是现用解析契约。

<a id="sql"></a>
## 5. 迁移与关系定义

### migrations

| up 迁移 | 直接出现的 CREATE 关系 |
| --- | --- |
| [000001_extensions.up.sql](backend/migrations/000001_extensions.up.sql) | 字段、索引、函数、约束或交接变更；打开 SQL 查看 |
| [000002_identity.up.sql](backend/migrations/000002_identity.up.sql) | `users` (table), `refresh_sessions` (table) |
| [000003_drive.up.sql](backend/migrations/000003_drive.up.sql) | `folders` (table) |
| [000004_object_upload_outbox.up.sql](backend/migrations/000004_object_upload_outbox.up.sql) | `file_objects` (table), `file_entries` (table), `upload_sessions` (table), `upload_parts` (table), `outbox_events` (table), `event_consumptions` (table), `async_tasks` (table) |
| [000005_sharing_media.up.sql](backend/migrations/000005_sharing_media.up.sql) | `shares` (table), `share_imports` (table), `object_variants` (table) |
| [000006_ai_search.up.sql](backend/migrations/000006_ai_search.up.sql) | `ai_documents` (table), `ai_chunks` (table) |
| [000007_single_user_file_object.up.sql](backend/migrations/000007_single_user_file_object.up.sql) | 字段、索引、函数、约束或交接变更；打开 SQL 查看 |
| [000008_outbox_trace.up.sql](backend/migrations/000008_outbox_trace.up.sql) | 字段、索引、函数、约束或交接变更；打开 SQL 查看 |
| [000009_outbox_delivery.up.sql](backend/migrations/000009_outbox_delivery.up.sql) | `outbox_deliveries` (table) |
| [000010_aggregate_versions.up.sql](backend/migrations/000010_aggregate_versions.up.sql) | 字段、索引、函数、约束或交接变更；打开 SQL 查看 |
| [000011_storage_operations.up.sql](backend/migrations/000011_storage_operations.up.sql) | `storage_operations` (table) |
| [000012_upload_state_operations.up.sql](backend/migrations/000012_upload_state_operations.up.sql) | 字段、索引、函数、约束或交接变更；打开 SQL 查看 |
| [000013_storage_operation_lease_token.up.sql](backend/migrations/000013_storage_operation_lease_token.up.sql) | 字段、索引、函数、约束或交接变更；打开 SQL 查看 |
| [000014_outbox_recovery.up.sql](backend/migrations/000014_outbox_recovery.up.sql) | `outbox_recoveries` (table) |
| [000015_ai_document_versions.up.sql](backend/migrations/000015_ai_document_versions.up.sql) | `ai_document_versions` (table) |
| [000016_owner_content_epochs.up.sql](backend/migrations/000016_owner_content_epochs.up.sql) | `owner_content_epochs` (table) |
| [000017_search_projections.up.sql](backend/migrations/000017_search_projections.up.sql) | `search_index_versions` (table), `search_content_projections` (table), `search_file_projections` (table) |
| [000018_workflows.up.sql](backend/migrations/000018_workflows.up.sql) | `workflow_instances` (table), `workflow_steps` (table), `command_deduplications` (table) |
| [000019_search_workflow_metadata.up.sql](backend/migrations/000019_search_workflow_metadata.up.sql) | 字段、索引、函数、约束或交接变更；打开 SQL 查看 |
| [000020_search_projection_checkpoints.up.sql](backend/migrations/000020_search_projection_checkpoints.up.sql) | `search_projection_checkpoints` (table) |
| [000021_search_backfill_metadata.up.sql](backend/migrations/000021_search_backfill_metadata.up.sql) | 字段、索引、函数、约束或交接变更；打开 SQL 查看 |
| [000022_hot_path_indexes.up.sql](backend/migrations/000022_hot_path_indexes.up.sql) | 字段、索引、函数、约束或交接变更；打开 SQL 查看 |
| [000023_rabbitmq_tasks.up.sql](backend/migrations/000023_rabbitmq_tasks.up.sql) | `legacy_task_imports` (table), `task_results` (table), `task_failures` (table) |
| [000024_task_execution_leases.up.sql](backend/migrations/000024_task_execution_leases.up.sql) | `task_executions` (table) |
| [000025_outbox_notifications.up.sql](backend/migrations/000025_outbox_notifications.up.sql) | 字段、索引、函数、约束或交接变更；打开 SQL 查看 |
| [000026_ai_parser_metadata.up.sql](backend/migrations/000026_ai_parser_metadata.up.sql) | 字段、索引、函数、约束或交接变更；打开 SQL 查看 |
| [000027_ai_chunk_source_metadata.up.sql](backend/migrations/000027_ai_chunk_source_metadata.up.sql) | 字段、索引、函数、约束或交接变更；打开 SQL 查看 |
| [000028_ai_chunk_source_kind.up.sql](backend/migrations/000028_ai_chunk_source_kind.up.sql) | 字段、索引、函数、约束或交接变更；打开 SQL 查看 |
| [000029_ai_vision_model_version.up.sql](backend/migrations/000029_ai_vision_model_version.up.sql) | 字段、索引、函数、约束或交接变更；打开 SQL 查看 |
| [000030_async_retry_bounds.up.sql](backend/migrations/000030_async_retry_bounds.up.sql) | 字段、索引、函数、约束或交接变更；打开 SQL 查看 |
| [000031_ai_chinese_fulltext.up.sql](backend/migrations/000031_ai_chinese_fulltext.up.sql) | 字段、索引、函数、约束或交接变更；打开 SQL 查看 |
| [000032_share_source_snapshot.up.sql](backend/migrations/000032_share_source_snapshot.up.sql) | 字段、索引、函数、约束或交接变更；打开 SQL 查看 |
| [000033_async_business_boundary.up.sql](backend/migrations/000033_async_business_boundary.up.sql) | `async_commit_receipts` (table), `user_quota_usage` (table), `owner_async_epochs` (table) |
| [000034_multipart_sweep.up.sql](backend/migrations/000034_multipart_sweep.up.sql) | 字段、索引、函数、约束或交接变更；打开 SQL 查看 |
| [000035_ai_split_intents.up.sql](backend/migrations/000035_ai_split_intents.up.sql) | `ai_resource_intents` (table), `ai_job_requests` (table) |
| [000036_ai_split_cutover_marker.up.sql](backend/migrations/000036_ai_split_cutover_marker.up.sql) | `ai_split_cutovers` (table) |
| [000037_direct_receipts.up.sql](backend/migrations/000037_direct_receipts.up.sql) | 字段、索引、函数、约束或交接变更；打开 SQL 查看 |

### control-migrations

| up 迁移 | 直接出现的 CREATE 关系 |
| --- | --- |
| [000001_control.up.sql](backend/control-migrations/000001_control.up.sql) | `module_leases` (table), `relay_positions` (table), `event_inbox` (table), `tasks` (table), `task_sources` (table), `executions` (table), `results` (table), `quarantines` (table), `queue_budgets` (table), `committer_members` (table), `write_budget` (table), `write_permits` (table), `scan_positions` (table), `control_settings` (table) |
| [000002_retention_pressure.up.sql](backend/control-migrations/000002_retention_pressure.up.sql) | 字段、索引、函数、约束或交接变更；打开 SQL 查看 |
| [000003_ai_effects_continuations.up.sql](backend/control-migrations/000003_ai_effects_continuations.up.sql) | `task_continuations` (table), `ai_job_task_links` (table), `ai_job_aggregates` (table) |
| [000004_ai_job_observers.up.sql](backend/control-migrations/000004_ai_job_observers.up.sql) | `ai_job_observers` (table) |
| [000005_worker_commit.up.sql](backend/control-migrations/000005_worker_commit.up.sql) | `task_deliveries` (table), `coordination_handover` (table), `coordination_messages` (table) |
| [000006_direct_execution.up.sql](backend/control-migrations/000006_direct_execution.up.sql) | 字段、索引、函数、约束或交接变更；打开 SQL 查看 |

### ai-migrations

| up 迁移 | 直接出现的 CREATE 关系 |
| --- | --- |
| [000001_ai_content_schema.up.sql](backend/ai-migrations/000001_ai_content_schema.up.sql) | `ai_objects` (table), `ai_sources` (table), `ai_source_blocks` (table), `ai_content_versions` (table), `ai_parent_chunks` (table), `ai_child_chunks` (table), `ai_embedding_sets` (table), `ai_chunk_vectors` (table), `ai_summaries` (table), `ai_artifact_manifests` (table), `ai_commit_receipts` (table), `ai_capability_status` (table), `ai_projection_targets` (table), `ai_projection_states` (table), `ai_migration_runs` (table), `ai_migration_items` (table), `ai_published_objects` (view), `ai_published_sources` (view), `ai_published_blocks` (view), `ai_published_content` (view), `ai_published_parents` (view), `ai_published_children` (view), `ai_published_sets` (view), `ai_published_vectors` (view), `ai_published_summaries` (view), `ai_published_capabilities` (view), `ai_published_targets` (view), `ai_published_projections` (view) |
| [000002_ai_search_indexes.up.sql](backend/ai-migrations/000002_ai_search_indexes.up.sql) | 字段、索引、函数、约束或交接变更；打开 SQL 查看 |
| [000003_coverage_migration_barriers.up.sql](backend/ai-migrations/000003_coverage_migration_barriers.up.sql) | `ai_published_sources` (view), `ai_migration_legacy_tasks` (table) |
| [000004_projection_catalog.up.sql](backend/ai-migrations/000004_projection_catalog.up.sql) | `ai_projection_catalog` (view) |
| [000005_artifact_gc_scope.up.sql](backend/ai-migrations/000005_artifact_gc_scope.up.sql) | 字段、索引、函数、约束或交接变更；打开 SQL 查看 |
| [000006_legacy_job_observers.up.sql](backend/ai-migrations/000006_legacy_job_observers.up.sql) | 字段、索引、函数、约束或交接变更；打开 SQL 查看 |
| [000007_orphan_projection_cleanup.up.sql](backend/ai-migrations/000007_orphan_projection_cleanup.up.sql) | `ai_orphan_projections` (table), `ai_published_orphan_projections` (view) |
| [000008_chinese_lexical_parity.up.sql](backend/ai-migrations/000008_chinese_lexical_parity.up.sql) | 字段、索引、函数、约束或交接变更；打开 SQL 查看 |
| [000009_heading_context.up.sql](backend/ai-migrations/000009_heading_context.up.sql) | 字段、索引、函数、约束或交接变更；打开 SQL 查看 |
| [000010_summary_checkpoints.up.sql](backend/ai-migrations/000010_summary_checkpoints.up.sql) | `ai_summary_checkpoints` (view) |
| [000011_vector_index_scan.up.sql](backend/ai-migrations/000011_vector_index_scan.up.sql) | `ai_published_vectors` (view) |
| [000012_direct_publication.up.sql](backend/ai-migrations/000012_direct_publication.up.sql) | `ai_summary_nodes` (table), `ai_direct_summary_checkpoints` (view) |

### control-contract-migrations

| up 迁移 | 直接出现的 CREATE 关系 |
| --- | --- |
| [000001_archive_v2.up.sql](backend/control-contract-migrations/000001_archive_v2.up.sql) | `async_v2_archive.task_details` (table) |

### ai-contract-migrations

| up 迁移 | 直接出现的 CREATE 关系 |
| --- | --- |
| [000001_archive_artifacts.up.sql](backend/ai-contract-migrations/000001_archive_artifacts.up.sql) | `ai_summary_checkpoints` (view) |

### archive-migrations

| up 迁移 | 直接出现的 CREATE 关系 |
| --- | --- |
| [000001_archive_legacy_ai_search.up.sql](backend/archive-migrations/000001_archive_legacy_ai_search.up.sql) | 字段、索引、函数、约束或交接变更；打开 SQL 查看 |

每个 up 文件有相应 down 文件。普通迁移、旧业务 AI 归档、控制 v3 contract 和 AI v3 contract 是四类不同操作；不得用最高文件编号推断任何运行库的版本。

<a id="code"></a>
## 6. 后端源文件

下面覆盖 internal 中全部非测试 Go 文件；每个文件给出前几个声明符号帮助定位，生成代码单列。包是否在默认启动链中使用，见项目地图的模块状态。空的 eventstream 目录没有 Go 实现。

### ai

| 文件 | 行数 | 符号导航 |
| --- | --- | --- |
| [async.go](backend/internal/ai/async.go) | 20 | ComputeReprocess |
| [backend.go](backend/internal/ai/backend.go) | 74 | Search, Ask, RequestReprocess, NewReader, GetDocument, GetTask |
| [errmap.go](backend/internal/ai/errmap.go) | 107 | ErrorMappings, GRPCStatus, statusWithAppCode, FromGRPCError, appCodeFromDetails, HTTPStatus |
| [extract.go](backend/internal/ai/extract.go) | 409 | extract, extractWithLimits, extractVisionSummary, decodeText, decodeTextWithPolicy, isLikelyText 等，共 19 个函数声明 |
| [http.go](backend/internal/ai/http.go) | 169 | NewHTTP, RegisterRoutes, limitBody, search, getDocument, reprocess 等，共 11 个函数声明 |
| [model.go](backend/internal/ai/model.go) | 111 | TableName, BeforeCreate |
| [parser.go](backend/internal/ai/parser.go) | 233 | NewChunkingParser, Parse, NewFallbackParser, Error, Unwrap 等，共 12 个函数声明 |
| [parser_builtin.go](backend/internal/ai/parser_builtin.go) | 96 | NewBuiltinParser, Parse, qualityOf, sectionTexts, countPages, validParsedText |
| [provider.go](backend/internal/ai/provider.go) | 456 | IsProviderPermanent, IsProviderQuota, Error, Unwrap, NewProvider, ModelVersion 等，共 24 个函数声明 |
| [rate_limit.go](backend/internal/ai/rate_limit.go) | 70 | NewRequestLimiter, Allow, limit |
| [reranker.go](backend/internal/ai/reranker.go) | 220 | NewReranker, Rerank, post, orderByRerank |
| [search.go](backend/internal/ai/search.go) | 620 | Search, search, Ask, ask, loadFullChunks, queryCandidates 等，共 12 个函数声明 |
| [service.go](backend/internal/ai/service.go) | 698 | NewService, NewServiceWithCache, WithRetrieval, WithParser, WithParserProfileVersion, WithPipelineVersion 等，共 33 个函数声明 |
| [shadow.go](backend/internal/ai/shadow.go) | 107 | NewMemoryShadowRecorder, Record, Snapshot, shadowObservation, candidateIDs, digestIDs |
| [tasks.go](backend/internal/ai/tasks.go) | 55 | ObjectReadyHandler, ReprocessHandler |
| [tracing.go](backend/internal/ai/tracing.go) | 290 | startSpan, endSpan, extractSections, makeChunksTraced, embedTexts, embedBatch 等，共 14 个函数声明 |

### ai/grpcclient

| 文件 | 行数 | 符号导航 |
| --- | --- | --- |
| [client.go](backend/internal/ai/grpcclient/client.go) | 167 | New, Close, Search, Ask, RequestReprocess, call |
| [convert.go](backend/internal/ai/grpcclient/convert.go) | 101 | hitFromProto, fileFromProto, citationsFromProto, taskFromProto, parseUUID, parseTime |
| [retry.go](backend/internal/ai/grpcclient/retry.go) | 129 | attempts, retryable, backoffFor, call, countsAsFailure, isStreamEnd 等，共 7 个函数声明 |

### ai/grpcserver

| 文件 | 行数 | 符号导航 |
| --- | --- | --- |
| [convert.go](backend/internal/ai/grpcserver/convert.go) | 101 | hitToProto, fileToProto, citationsToProto, taskToProto, uuidField, stringField 等，共 8 个函数声明 |
| [server.go](backend/internal/ai/grpcserver/server.go) | 128 | New, Search, Ask, Reprocess, allow, optionalUUID |

### ai/parserengine

| 文件 | 行数 | 符号导航 |
| --- | --- | --- |
| [worker.go](backend/internal/ai/parserengine/worker.go) | 202 | Start, findWorkerDir, waitReady, Close, Parse, workerError |

### ai/parserrpc

| 文件 | 行数 | 符号导航 |
| --- | --- | --- |
| [client.go](backend/internal/ai/parserrpc/client.go) | 142 | NewClient, Close, Parse, parserError, ParseResultFromProto |
| [server.go](backend/internal/ai/parserrpc/server.go) | 144 | NewServer, ParseDocument, parserStatus, ParseRequestFromProto, ParseResultToProto, parseOptionalUUID |

### ai/pb

| 文件 | 行数 | 符号导航 |
| --- | --- | --- |
| [ai.pb.go](backend/internal/ai/pb/ai.pb.go) | 1745 | 生成代码 |
| [ai_grpc.pb.go](backend/internal/ai/pb/ai_grpc.pb.go) | 323 | 生成代码 |

### ai/pbv2

| 文件 | 行数 | 符号导航 |
| --- | --- | --- |
| [query.pb.go](backend/internal/ai/pbv2/query.pb.go) | 1700 | 生成代码 |
| [query_grpc.pb.go](backend/internal/ai/pbv2/query_grpc.pb.go) | 235 | 生成代码 |

### ai/rag

| 文件 | 行数 | 符号导航 |
| --- | --- | --- |
| [chunk.go](backend/internal/ai/rag/chunk.go) | 563 | MakeChunks, appendBounded, blocksFor, parseBlocks, splitStructuredBlock, splitTable 等，共 31 个函数声明 |
| [parent_child.go](backend/internal/ai/rag/parent_child.go) | 235 | BuildParentChild, BuildParentChildVersion, IsParentChildVersion, ContextualText, boundedEnd, SummaryParts 等，共 7 个函数声明 |
| [typed_chunk.go](backend/internal/ai/rag/typed_chunk.go) | 539 | MakeTypedChunks, coalesceTypedSections, canCoalesceTypedSections, typedSectionKind, samePageRange, pageNumber 等，共 23 个函数声明 |

### aigateway

| 文件 | 行数 | 符号导航 |
| --- | --- | --- |
| [http.go](backend/internal/aigateway/http.go) | 570 | RegisterRoutes, rate, limit, grant, askTimeout, scopeGrantTTL 等，共 18 个函数声明 |
| [status.go](backend/internal/aigateway/status.go) | 103 | indexStatus, FileStatuses |

### aiprotocol

| 文件 | 行数 | 符号导航 |
| --- | --- | --- |
| [ask_budget.go](backend/internal/aiprotocol/ask_budget.go) | 20 | SelectedAskMultiplier |
| [completion.go](backend/internal/aiprotocol/completion.go) | 23 | Validate |
| [job.go](backend/internal/aiprotocol/job.go) | 14 | 类型、常量、别名或包定义 |
| [model.go](backend/internal/aiprotocol/model.go) | 256 | Digest, Validate, Hash, HashJSON 等，共 10 个函数声明 |
| [text.go](backend/internal/aiprotocol/text.go) | 26 | BinaryMediaType, SupportedText, VisionImage, SupportedSource |

### aisystem

| 文件 | 行数 | 符号导航 |
| --- | --- | --- |
| [aliases.go](backend/internal/aisystem/aliases.go) | 10 | candidateFiles |
| [ask_budget.go](backend/internal/aisystem/ask_budget.go) | 30 | askLimits |
| [cleanup.go](backend/internal/aisystem/cleanup.go) | 300 | collectableArtifacts, collectableArtifactBatch, cleanArtifacts, projectDelete, deleteProjectionTarget, publishDelete 等，共 7 个函数声明 |
| [compute.go](backend/internal/aisystem/compute.go) | 363 | Error, Unwrap, IsPermanentComputeError, ComputeValue, Compute, readBlocks 等，共 7 个函数声明 |
| [direct.go](backend/internal/aisystem/direct.go) | 300 | Lookup, Execute, receiptCompletion, ApplyDirect, typedValueHash 等，共 8 个函数声明 |
| [direct_migration.go](backend/internal/aisystem/direct_migration.go) | 144 | stopped, TransferNodes, ActivateObjects, Archive |
| [direct_projection.go](backend/internal/aisystem/direct_projection.go) | 58 | publishTypedProjection, ProjectDirect |
| [embedding_cache.go](backend/internal/aisystem/embedding_cache.go) | 75 | embeddingText, validVector, normalizedVector, embedQuery |
| [grant.go](backend/internal/aisystem/grant.go) | 29 | scopeBody |
| [jobs.go](backend/internal/aisystem/jobs.go) | 188 | Observe, jobObservers, requestObservers, observeJob, Finish, finishJob 等，共 8 个函数声明 |
| [migration.go](backend/internal/aisystem/migration.go) | 619 | legacyStopped, Inspect, Manifest, Plan, Enqueue, attachJobs 等，共 12 个函数声明 |
| [model.go](backend/internal/aisystem/model.go) | 79 | TableName |
| [planner.go](backend/internal/aisystem/planner.go) | 257 | Register, Intent, spec, Continuations, Completed, successors 等，共 8 个函数声明 |
| [projection.go](backend/internal/aisystem/projection.go) | 435 | projectionRowsHash, request, Project, publishProjection, publishProjectionData, digest 等，共 10 个函数声明 |
| [projection_schema.go](backend/internal/aisystem/projection_schema.go) | 103 | writeTextChild, writeVectorPoints, ensureVectorCollection, ensureTextIndex |
| [publish.go](backend/internal/aisystem/publish.go) | 407 | Publish, jsonValue, stringInt, capability, insert, publishContent 等，共 9 个函数声明 |
| [query.go](backend/internal/aisystem/query.go) | 794 | scope, capabilities, supportedText, BatchCapabilities, GetOverview, evidenceRef 等，共 16 个函数声明 |
| [query_vector.go](backend/internal/aisystem/query_vector.go) | 64 | pgVector |
| [retrieval.go](backend/internal/aisystem/retrieval.go) | 46 | candidatePool |
| [shadow.go](backend/internal/aisystem/shadow.go) | 73 | sampleShadow, shadowBranch, recordShadow, hashIDs |
| [summary.go](backend/internal/aisystem/summary.go) | 55 | summarize, summarizeParts |
| [summary_checkpoint.go](backend/internal/aisystem/summary_checkpoint.go) | 77 | summarizeTask |
| [summary_nodes.go](backend/internal/aisystem/summary_nodes.go) | 77 | TableName, summarizeDirect |
| [tracing.go](backend/internal/aisystem/tracing.go) | 19 | stageTrace |

### asynccontrol

| 文件 | 行数 | 符号导航 |
| --- | --- | --- |
| [broker.go](backend/internal/asynccontrol/broker.go) | 269 | NewBroker, WorkQueue, dial, declare, reset, publisher 等，共 11 个函数声明 |
| [continuations.go](backend/internal/asynccontrol/continuations.go) | 120 | Target, WorkQueues, TableName, freezeContinuations, releaseContinuations |
| [direct.go](backend/internal/asynccontrol/direct.go) | 385 | Validate, claimDirect, reserveDirect, publishedDirect, Complete, refsOrEmpty 等，共 13 个函数声明 |
| [direct_handover.go](backend/internal/asynccontrol/direct_handover.go) | 156 | HandoverDirectBatch, abandonLegacyOutputRows, ActivateDirect |
| [direct_maintenance.go](backend/internal/asynccontrol/direct_maintenance.go) | 29 | RecoverLegacyOutputs, maintainDirect |
| [direct_runtime.go](backend/internal/asynccontrol/direct_runtime.go) | 78 | RunDirectWorker |
| [execution.go](backend/internal/asynccontrol/execution.go) | 425 | delivery, Claim, minTime, Renew, SaveResult, BeginCommit 等，共 17 个函数声明 |
| [handover.go](backend/internal/asynccontrol/handover.go) | 277 | HandoverBatch, TransferMessage, LegacyQueues, DrainLegacy, drainLegacyMessages, errorsAsAMQP 等，共 7 个函数声明 |
| [model.go](backend/internal/asynccontrol/model.go) | 252 | Terminal, CoreRegistry, TableName, Notice, validWire 等，共 13 个函数声明 |
| [monitor.go](backend/internal/asynccontrol/monitor.go) | 119 | Monitor |
| [outputs.go](backend/internal/asynccontrol/outputs.go) | 60 | RecordOutput, RecoverOutputs |
| [relay.go](backend/internal/asynccontrol/relay.go) | 190 | Read, Step |
| [runtime.go](backend/internal/asynccontrol/runtime.go) | 315 | Pause, RunModule, Run, RunScheduler, RunWorker, execute 等，共 11 个函数声明 |
| [scan.go](backend/internal/asynccontrol/scan.go) | 108 | ScanExpiry, Maintain, CheckProtocol |
| [scheduler.go](backend/internal/asynccontrol/scheduler.go) | 139 | Reserve, Published, errorText, Recover, commandResult |
| [store.go](backend/internal/asynccontrol/store.go) | 300 | New, Ensure, ensure, ImportBudget, maxTime, quarantine 等，共 14 个函数声明 |
| [tracing.go](backend/internal/asynccontrol/tracing.go) | 18 | BeginTrace |

### asyncjobs

| 文件 | 行数 | 符号导航 |
| --- | --- | --- |
| [admin.go](backend/internal/asyncjobs/admin.go) | 77 | Redo, validateRedo |
| [ai_admin.go](backend/internal/asyncjobs/ai_admin.go) | 64 | redoAI |
| [committer.go](backend/internal/asyncjobs/committer.go) | 191 | TableName, Apply, timeout, commitTx, commitDomain |
| [compute.go](backend/internal/asyncjobs/compute.go) | 192 | Compute, recordOutput |
| [direct.go](backend/internal/asyncjobs/direct.go) | 151 | Lookup, Execute, coreCompletion, ApplyDirect, AbandonedOutputs 等，共 7 个函数声明 |
| [import.go](backend/internal/asyncjobs/import.go) | 303 | CheckImport, ImportLegacy, legacyTaskIDs |
| [legacy_mq.go](backend/internal/asyncjobs/legacy_mq.go) | 142 | TransferLegacyMessages, TransferLegacyAIMessages, transferLegacyMessages |
| [lifecycle.go](backend/internal/asyncjobs/lifecycle.go) | 55 | EnsureLifecycle |
| [maintenance.go](backend/internal/asyncjobs/maintenance.go) | 29 | MaintainEvents |
| [planner.go](backend/internal/asyncjobs/planner.go) | 237 | pack, Plan, searchPayload, missingResource, legacyAIPlan |

### asyncprotocol

| 文件 | 行数 | 符号导航 |
| --- | --- | --- |
| [contract.go](backend/internal/asyncprotocol/contract.go) | 53 | 类型、常量、别名或包定义 |

### bootstrap

| 文件 | 行数 | 符号导航 |
| --- | --- | --- |
| [ai_split.go](backend/internal/bootstrap/ai_split.go) | 398 | internalClient, serveInternal, RunAISplit, RunAIRole, splitMonitor, splitRegistry 等，共 8 个函数声明 |
| [aisvc.go](backend/internal/bootstrap/aisvc.go) | 142 | RunAISvc, runCombinedAISvc, RunAIQuery, RunAIIndexer, newQueryEmbeddingCache, configureAISearch 等，共 10 个函数声明 |
| [api.go](backend/internal/bootstrap/api.go) | 213 | RunAPI, Search, Ask, RequestReprocess, newAIClient |
| [async.go](backend/internal/bootstrap/async.go) | 237 | asyncStore, RunAsync, runAsyncGroup, commitAuxiliary |
| [async_aux.go](backend/internal/bootstrap/async_aux.go) | 50 | runAsyncAux, runAsyncAI |
| [lifecycle.go](backend/internal/bootstrap/lifecycle.go) | 19 | newBackgroundGroup, Go, Close |
| [outbox_wakeup.go](backend/internal/bootstrap/outbox_wakeup.go) | 25 | configureOutboxWakeups |
| [parser.go](backend/internal/bootstrap/parser.go) | 210 | indexPipelineVersion, newParserGateway, RunParserSvc, registerEtcdInstance |
| [roles.go](backend/internal/bootstrap/roles.go) | 115 | RunRole, RunSearchIndexer, searchBackendConfigured, RunOutboxRelay, RunObjectWorker, RunMediaWorker 等，共 11 个函数声明 |
| [worker.go](backend/internal/bootstrap/worker.go) | 153 | runRecoveryReconciler, runStorageReconciler, runObjectDeleteReconciler, runUploadCleanup, runCanonicalOrphanReconciler, workerHandlers 等，共 8 个函数声明 |
| [worker_metrics.go](backend/internal/bootstrap/worker_metrics.go) | 43 | serveWorkerMetrics |

### contract

| 文件 | 行数 | 符号导航 |
| --- | --- | --- |
| [api.gen.go](backend/internal/contract/api.gen.go) | 1948 | 生成代码 |

### core

| 文件 | 行数 | 符号导航 |
| --- | --- | --- |
| [command.go](backend/internal/core/command.go) | 142 | TableName, jsonData, RequestReprocess, supportedMIME |
| [service.go](backend/internal/core/service.go) | 321 | fileProto, invalidScope, grant, snapshot, OpenRetrievalScope, query 等，共 12 个函数声明 |

### core/pb

| 文件 | 行数 | 符号导航 |
| --- | --- | --- |
| [core.pb.go](backend/internal/core/pb/core.pb.go) | 991 | 生成代码 |
| [core_grpc.pb.go](backend/internal/core/pb/core_grpc.pb.go) | 273 | 生成代码 |

### drive

| 文件 | 行数 | 符号导航 |
| --- | --- | --- |
| [file_http.go](backend/internal/drive/file_http.go) | 163 | WithFileStatuses, NewFileHTTP, RegisterRoutes, get, rename, move 等，共 10 个函数声明 |
| [files.go](backend/internal/drive/files.go) | 224 | NewFileManager, Get, Rename, RenameWithContext, Move, MoveWithContext 等，共 10 个函数声明 |
| [http.go](backend/internal/drive/http.go) | 246 | WithFileStatuses, NewHTTP, RegisterRoutes, root, children, breadcrumb 等，共 15 个函数声明 |
| [model.go](backend/internal/drive/model.go) | 44 | TableName |
| [service.go](backend/internal/drive/service.go) | 821 | NewService, NewServiceWithCache, ProvisionUser, Root, Folder, Children 等，共 37 个函数声明 |

### eventcontract

| 文件 | 行数 | 符号导航 |
| --- | --- | --- |
| [envelope.go](backend/internal/eventcontract/envelope.go) | 239 | New, NewEnvelope, Validate, MarshalJSON, Decode, DecodePayload 等，共 7 个函数声明 |
| [payloads.go](backend/internal/eventcontract/payloads.go) | 353 | requireUUID, requireTime, requireNames, Validate 等，共 23 个函数声明 |
| [registry.go](backend/internal/eventcontract/registry.go) | 90 | Lookup, Definitions, EventTypes |

### identity

| 文件 | 行数 | 符号导航 |
| --- | --- | --- |
| [http.go](backend/internal/identity/http.go) | 200 | NewHTTP, RegisterRoutes, Authenticate, protectRefreshCookie, register, login 等，共 15 个函数声明 |
| [model.go](backend/internal/identity/model.go) | 49 | TableName, AfterCreate |
| [password.go](backend/internal/identity/password.go) | 64 | HashPassword, VerifyPassword |
| [quota_batch.go](backend/internal/identity/quota_batch.go) | 39 | BatchQuota, FlushQuota, deferQuota |
| [service.go](backend/internal/identity/service.go) | 305 | NewService, Register, Login, Rotate, Logout, User 等，共 14 个函数声明 |
| [token.go](backend/internal/identity/token.go) | 81 | NewTokenManager, AccessToken, VerifyAccess, RefreshToken, RefreshHash |

### media

| 文件 | 行数 | 符号导航 |
| --- | --- | --- |
| [async.go](backend/internal/media/async.go) | 118 | ComputeThumbnail, CommitAsync, cleanupVariant |
| [service.go](backend/internal/media/service.go) | 199 | TableName, Read, NewService, Process, validSourceDimensions, fit 等，共 9 个函数声明 |
| [variant_write.go](backend/internal/media/variant_write.go) | 90 | writeVariant |

### objectstore

| 文件 | 行数 | 符号导航 |
| --- | --- | --- |
| [async_commit.go](backend/internal/objectstore/async_commit.go) | 86 | CommitAsync |
| [service.go](backend/internal/objectstore/service.go) | 392 | TableName, GarbageCollect, ReconcileObjectDeletes, ReconcileObjectDeleteOperation, reconcileObjectDelete, performObjectDelete 等，共 20 个函数声明 |
| [tasks.go](backend/internal/objectstore/tasks.go) | 29 | GCHandler |
| [variant_cleanup.go](backend/internal/objectstore/variant_cleanup.go) | 29 | performVariantDelete |

### outbox

| 文件 | 行数 | 符号导航 |
| --- | --- | --- |
| [ai_intent.go](backend/internal/outbox/ai_intent.go) | 67 | WithAIProfile, ReadyAIIntent, AIResourceMediaType, TombstoneAI |
| [compat.go](backend/internal/outbox/compat.go) | 99 | WithSearchEnabled, SearchEnabled, WithV2EventsEnabled, V2EventsEnabled, IsV2Event, AddTyped 等，共 7 个函数声明 |
| [consumption.go](backend/internal/outbox/consumption.go) | 59 | TableName, ConsumeOnce |
| [dispatcher.go](backend/internal/outbox/dispatcher.go) | 780 | NewDispatcher, newDispatcher, WithPublishTimeout, WithMetrics, WithWakeups, WithAIEnabled 等，共 42 个函数声明 |
| [execution_recovery.go](backend/internal/outbox/execution_recovery.go) | 196 | deliveryTaskID, RecoverDelivery, RecoverDeliverySince, RecoverDeliveryForRetryableWork, recoverDelivery, recoverPublished 等，共 7 个函数声明 |
| [legacy_import.go](backend/internal/outbox/legacy_import.go) | 72 | StageLegacyTask |
| [metrics.go](backend/internal/outbox/metrics.go) | 100 | NewMetrics, ObserveUnrouted, ObserveUnroutedCounts |
| [notify.go](backend/internal/outbox/notify.go) | 79 | NewPostgresWakeupListener, Notifications, Close |
| [outbox.go](backend/internal/outbox/outbox.go) | 375 | EventTypes, TableName, EnsureRecovery, HasActiveDelivery 等，共 15 个函数声明 |
| [routes.go](backend/internal/outbox/routes.go) | 146 | target, SearchRoutes, Routes, targetFromDelivery, canonicalTaskType, targetAllowedForEvent 等，共 7 个函数声明 |

### ownerepoch

| 文件 | 行数 | 符号导航 |
| --- | --- | --- |
| [epoch.go](backend/internal/ownerepoch/epoch.go) | 104 | TableName, Background, Batch, Ensure, Current, BumpContent 等，共 7 个函数声明 |

### platform/breaker

| 文件 | 行数 | 符号导航 |
| --- | --- | --- |
| [breaker.go](backend/internal/platform/breaker/breaker.go) | 224 | String, withDefaults, New, State, Allow, record 等，共 10 个函数声明 |

### platform/cache

| 文件 | 行数 | 符号导航 |
| --- | --- | --- |
| [embedding.go](backend/internal/platform/cache/embedding.go) | 119 | NewEmbeddingStore, Get, Set, putLocal |
| [json.go](backend/internal/platform/cache/json.go) | 390 | NewJSONStore, Get, Load, loadSource, Delete, getRaw 等，共 16 个函数声明 |
| [metrics.go](backend/internal/platform/cache/metrics.go) | 79 | NewMetrics, lookup, source, redisError, setBreakerState, breakerRejectedCall |
| [redis.go](backend/internal/platform/cache/redis.go) | 14 | NewRedisClient |
| [source_error.go](backend/internal/platform/cache/source_error.go) | 20 | Error, Unwrap, SourceLoadCause |

### platform/config

| 文件 | 行数 | 符号导航 |
| --- | --- | --- |
| [ai_split.go](backend/internal/platform/config/ai_split.go) | 144 | loadAISplit, AIProfile, isSplitRole, validateAISplit, AIProjectionEpoch, AITextEpoch 等，共 7 个函数声明 |
| [async.go](backend/internal/platform/config/async.go) | 100 | loadAsync, validateAsync, validateRuntime |
| [config.go](backend/internal/platform/config/config.go) | 820 | Load, LoadForRole, Validate, serviceInstanceID, envList, env 等，共 12 个函数声明 |

### platform/dblock

| 文件 | 行数 | 符号导航 |
| --- | --- | --- |
| [lock.go](backend/internal/platform/dblock/lock.go) | 7 | Transaction |
| [redis.go](backend/internal/platform/dblock/redis.go) | 151 | NewRedisLock, Acquire, Renew, Release, Held, Watchdog 等，共 7 个函数声明 |

### platform/dbmetrics

| 文件 | 行数 | 符号导航 |
| --- | --- | --- |
| [backlog.go](backend/internal/platform/dbmetrics/backlog.go) | 83 | RegisterPool, NewOutboxCollector, NewStorageCollector, NewRecoveryCollector, newBacklogCollector, Describe 等，共 7 个函数声明 |

### platform/dependencies

| 文件 | 行数 | 符号导航 |
| --- | --- | --- |
| [ai.go](backend/internal/platform/dependencies/ai.go) | 77 | OpenRoleDB, OpenAI |
| [async.go](backend/internal/platform/dependencies/async.go) | 129 | Close, OpenAsync, readOnlyDSN, ControlDSN, ProtocolDSN |
| [dependencies.go](backend/internal/platform/dependencies/dependencies.go) | 143 | Open, openPostgres, Close, Probes, AdvisoryProbes, newRedisClient |

### platform/grpcx

| 文件 | 行数 | 符号导航 |
| --- | --- | --- |
| [client.go](backend/internal/platform/grpcx/client.go) | 120 | WithAskTimeout, ClientInterceptors |
| [errors.go](backend/internal/platform/grpcx/errors.go) | 32 | RequestUnavailable, isRequestUnavailable |
| [metadata.go](backend/internal/platform/grpcx/metadata.go) | 50 | WithRequestID, RequestID, requestIDFromIncoming, InjectRequestID |
| [metrics.go](backend/internal/platform/grpcx/metrics.go) | 41 | NewMetrics, observe |
| [server.go](backend/internal/platform/grpcx/server.go) | 125 | ServerInterceptors, unaryServerInterceptor, streamServerInterceptor, mapError, logCall, Context |

### platform/health

| 文件 | 行数 | 符号导航 |
| --- | --- | --- |
| [health.go](backend/internal/platform/health/health.go) | 70 | Name, Check, Run |

### platform/httpapi

| 文件 | 行数 | 符号导航 |
| --- | --- | --- |
| [metrics.go](backend/internal/platform/httpapi/metrics.go) | 66 | NewMetrics, Middleware |
| [middleware.go](backend/internal/platform/httpapi/middleware.go) | 114 | RequestID, AccessLog, Recovery, LimitRequestBody, LimitConcurrentRequests, RequestIDValue 等，共 9 个函数声明 |
| [readiness.go](backend/internal/platform/httpapi/readiness.go) | 21 | NewReadiness, SetReady, Ready |
| [router.go](backend/internal/platform/httpapi/router.go) | 115 | tracedRequest, NewRouter, outboxContext |

### platform/logging

| 文件 | 行数 | 符号导航 |
| --- | --- | --- |
| [logging.go](backend/internal/platform/logging/logging.go) | 26 | New |

### platform/registry

| 文件 | 行数 | 符号导航 |
| --- | --- | --- |
| [registrar.go](backend/internal/platform/registry/registrar.go) | 134 | Open, NewRegistrar, Register, keepAlive, reregister, Deregister |
| [resolver.go](backend/internal/platform/registry/resolver.go) | 294 | NewMetrics, NewBuilder, Scheme, Build, targetPrefix, ResolveNow 等，共 19 个函数声明 |

### platform/serviceauth

| 文件 | 行数 | 符号导航 |
| --- | --- | --- |
| [auth.go](backend/internal/platform/serviceauth/auth.go) | 99 | Private, Public, Sign, Verify, UnaryServer, UnaryClient |
| [transport.go](backend/internal/platform/serviceauth/transport.go) | 68 | Validate, tlsConfig, ClientTransport, ServerTransport |

### platform/storageurl

| 文件 | 行数 | 符号导航 |
| --- | --- | --- |
| [presigner.go](backend/internal/platform/storageurl/presigner.go) | 50 | New, Presign, PresignedGetObject, publicURL |

### platform/tracing

| 文件 | 行数 | 符号导航 |
| --- | --- | --- |
| [tracing.go](backend/internal/platform/tracing/tracing.go) | 78 | Tracer, Setup |

### platform/worker

| 文件 | 行数 | 符号导航 |
| --- | --- | --- |
| [metrics.go](backend/internal/platform/worker/metrics.go) | 75 | NewMetrics, Middleware |
| [role.go](backend/internal/platform/worker/role.go) | 56 | QueuesForRole |
| [server.go](backend/internal/platform/worker/server.go) | 55 | BrokerConfig, Run, RunWithMetrics, RunQueues, RunQueuesWithMetrics |
| [tracing.go](backend/internal/platform/worker/tracing.go) | 73 | TracingMiddleware, carrierFromPayload |

### recovery

| 文件 | 行数 | 符号导航 |
| --- | --- | --- |
| [reconciler.go](backend/internal/recovery/reconciler.go) | 507 | New, WithStaleAfter, WithOperationStaleAfter, WithClock, RunOnce, recoveryID 等，共 19 个函数声明 |

### search

| 文件 | 行数 | 符号导航 |
| --- | --- | --- |
| [backfill.go](backend/internal/search/backfill.go) | 457 | ActivateVersion, RollbackVersion, Backfill, ensureBackfillVersions, persistBackfillProgress, finishBackfillProgress 等，共 15 个函数声明 |
| [external.go](backend/internal/search/external.go) | 677 | NewElasticsearchIndex, Health, PrepareEpoch, isExistingIndexError, UpsertContent, UpsertFile 等，共 43 个函数声明 |
| [external_fencing.go](backend/internal/search/external_fencing.go) | 112 | esUpdate, esContentDocument, esFileDocument, objectTombstoneID, writeObjectTombstone, visibleCandidates 等，共 7 个函数声明 |
| [index.go](backend/internal/search/index.go) | 386 | TableName, NewPostgresIndex, UpsertContent, upsertContent 等，共 21 个函数声明 |
| [lexical.go](backend/internal/search/lexical.go) | 67 | esTextQuery, esLegacyTextQuery |
| [projector.go](backend/internal/search/projector.go) | 631 | TableName, WithExternalIndex, NewProjector, NewProjectorWithEpoch, Handler, consumerName 等，共 24 个函数声明 |
| [qdrant_fencing.go](backend/internal/search/qdrant_fencing.go) | 138 | qdrantContentID, writeTombstone, maskDeletedPoints, maskTombstone, qdrantContentPoint, visibleCandidates |
| [retrieval.go](backend/internal/search/retrieval.go) | 114 | NewRetrievalRouter, SearchText, SearchVector, Health, Error, Unwrap |

### sharing

| 文件 | 行数 | 符号导航 |
| --- | --- | --- |
| [http.go](backend/internal/sharing/http.go) | 349 | WithStorage, NewHTTP, RegisterRoutes, create, list, get 等，共 16 个函数声明 |
| [management.go](backend/internal/sharing/management.go) | 190 | lookupError, lockSource, viewQuery, lockShareForMutation, GetView, ListPage 等，共 7 个函数声明 |
| [service.go](backend/internal/sharing/service.go) | 424 | TableName, NewService, Create, CreateWithContext, List 等，共 20 个函数声明 |

### storageops

| 文件 | 行数 | 符号导航 |
| --- | --- | --- |
| [execution.go](backend/internal/storageops/execution.go) | 84 | RunOwned, RecordError |
| [operations.go](backend/internal/storageops/operations.go) | 337 | LastErrorValue, errorMessage, TableName, Enqueue, MarkSucceeded, MarkSucceededOwned 等，共 18 个函数声明 |

### taskqueue

| 文件 | 行数 | 符号导航 |
| --- | --- | --- |
| [execution.go](backend/internal/taskqueue/execution.go) | 231 | leaseDuration, renew, TableName, fingerprint, claim, ptrTime 等，共 8 个函数声明 |
| [handlers.go](backend/internal/taskqueue/handlers.go) | 21 | WithMetadata, GetRetryCount, GetMaxRetry, GetTaskID |
| [legacy.go](backend/internal/taskqueue/legacy.go) | 72 | DecodeLegacyTask |
| [scheduler.go](backend/internal/taskqueue/scheduler.go) | 94 | newDeliveryScheduler, put, take |
| [store.go](backend/internal/taskqueue/store.go) | 116 | TableName, NewStore, WithStopTimeout, insertSuccess, recordFailure 等，共 8 个函数声明 |
| [taskqueue.go](backend/internal/taskqueue/taskqueue.go) | 531 | NewTask, Type, Payload, ProcessTask, QueueNames, validQueue 等，共 22 个函数声明 |
| [timeout.go](backend/internal/taskqueue/timeout.go) | 43 | invokeBounded |

### testdb

| 文件 | 行数 | 符号导航 |
| --- | --- | --- |
| [business.go](backend/internal/testdb/business.go) | 76 | Business, AI, Control, database |

### testfault

| 文件 | 行数 | 符号导航 |
| --- | --- | --- |
| [tcp.go](backend/internal/testfault/tcp.go) | 91 | NewTCP, forward, Cut, Restore |

### textsearch

| 文件 | 行数 | 符号导航 |
| --- | --- | --- |
| [lexical.go](backend/internal/textsearch/lexical.go) | 81 | Normalize, IndexText, QueryText, analyze, hanRune, termKey |

### upload

| 文件 | 行数 | 符号导航 |
| --- | --- | --- |
| [async_commit.go](backend/internal/upload/async_commit.go) | 318 | CommitAsync, contentLock, markIntent, markFailedIntent, finishAsync, uploadFailureCode 等，共 11 个函数声明 |
| [canonical_cleanup.go](backend/internal/upload/canonical_cleanup.go) | 106 | registerCanonicalCleanup, ReconcileCanonicalOrphans |
| [http.go](backend/internal/upload/http.go) | 255 | NewHTTP, RegisterRoutes, list, create, get, presign 等，共 12 个函数声明 |
| [maintenance_scan.go](backend/internal/upload/maintenance_scan.go) | 44 | maintenancePage |
| [model.go](backend/internal/upload/model.go) | 59 | TableName |
| [parts.go](backend/internal/upload/parts.go) | 112 | expectedPartSize, samePart, ConfirmParts, ConfirmPartsContext |
| [retry_cleanup.go](backend/internal/upload/retry_cleanup.go) | 125 | RetireStoppedSessions, retireStoppedVerifications |
| [service.go](backend/internal/upload/service.go) | 1194 | GetObject, StatObject, CopyObject, RemoveObject, NewService, NewRecoveryService 等，共 37 个函数声明 |
| [tasks.go](backend/internal/upload/tasks.go) | 47 | VerifyHandler, verificationFailureCode |

### workflow

| 文件 | 行数 | 符号导航 |
| --- | --- | --- |
| [service.go](backend/internal/workflow/service.go) | 365 | TableName, New, HashRequest, Begin 等，共 15 个函数声明 |

<a id="frontend"></a>
## 7. 前端源文件

| 文件 | 行数 |
| --- | --- |
| [web/src/App.js](web/src/App.js) | 45 |
| [web/src/components/AIIndexModal.js](web/src/components/AIIndexModal.js) | 260 |
| [web/src/components/AskFilePicker.css](web/src/components/AskFilePicker.css) | 44 |
| [web/src/components/AskFilePicker.js](web/src/components/AskFilePicker.js) | 149 |
| [web/src/components/FileSummaryModal.js](web/src/components/FileSummaryModal.js) | 161 |
| [web/src/components/IMEInput.js](web/src/components/IMEInput.js) | 25 |
| [web/src/components/ImportShareModal.js](web/src/components/ImportShareModal.js) | 52 |
| [web/src/components/MoveFileModal.js](web/src/components/MoveFileModal.js) | 234 |
| [web/src/components/NavBar.js](web/src/components/NavBar.js) | 44 |
| [web/src/components/SearchResultModal.js](web/src/components/SearchResultModal.js) | 224 |
| [web/src/components/ShareModal.js](web/src/components/ShareModal.js) | 80 |
| [web/src/components/design/ProductUI.js](web/src/components/design/ProductUI.js) | 454 |
| [web/src/contexts/AskContext.js](web/src/contexts/AskContext.js) | 144 |
| [web/src/contexts/AuthContext.js](web/src/contexts/AuthContext.js) | 32 |
| [web/src/contexts/TransferContext.js](web/src/contexts/TransferContext.js) | 444 |
| [web/src/index.css](web/src/index.css) | 32 |
| [web/src/index.js](web/src/index.js) | 16 |
| [web/src/pages/AIAsk.js](web/src/pages/AIAsk.js) | 105 |
| [web/src/pages/AIWorkspace.js](web/src/pages/AIWorkspace.js) | 74 |
| [web/src/pages/Drive.js](web/src/pages/Drive.js) | 400 |
| [web/src/pages/Login.js](web/src/pages/Login.js) | 710 |
| [web/src/pages/Shares.js](web/src/pages/Shares.js) | 117 |
| [web/src/pages/Transfers.js](web/src/pages/Transfers.js) | 171 |
| [web/src/services/ai.js](web/src/services/ai.js) | 16 |
| [web/src/services/api.js](web/src/services/api.js) | 181 |
| [web/src/services/auth.js](web/src/services/auth.js) | 33 |
| [web/src/services/drive.js](web/src/services/drive.js) | 129 |
| [web/src/services/fileHash.js](web/src/services/fileHash.js) | 17 |
| [web/src/services/multipartUpload.js](web/src/services/multipartUpload.js) | 169 |
| [web/src/services/polling.js](web/src/services/polling.js) | 28 |
| [web/src/services/share.js](web/src/services/share.js) | 16 |
| [web/src/services/uploadPart.js](web/src/services/uploadPart.js) | 36 |
| [web/src/services/uploadPolicy.js](web/src/services/uploadPolicy.js) | 8 |
| [web/src/services/uploadRequest.js](web/src/services/uploadRequest.js) | 40 |
| [web/src/services/uploadScheduler.js](web/src/services/uploadScheduler.js) | 46 |
| [web/src/services/uploadSpeed.js](web/src/services/uploadSpeed.js) | 22 |
| [web/src/setupProxy.js](web/src/setupProxy.js) | 13 |
| [web/src/setupTests.js](web/src/setupTests.js) | 22 |
| [web/src/styles/product.css](web/src/styles/product.css) | 187 |
| [web/src/styles/tokens.js](web/src/styles/tokens.js) | 16 |
| [web/src/theme.js](web/src/theme.js) | 61 |
| [web/src/utils/download.js](web/src/utils/download.js) | 9 |
| [web/src/utils/fileCapabilities.js](web/src/utils/fileCapabilities.js) | 52 |
| [web/src/utils/useIMEGuard.js](web/src/utils/useIMEGuard.js) | 30 |
| [web/src/workers/hash.worker.js](web/src/workers/hash.worker.js) | 19 |

<a id="deploy"></a>
## 8. 部署与解析器文件

| 文件 | 行数 |
| --- | --- |
| [deploy/ai-init-env.py](deploy/ai-init-env.py) | 37 |
| [deploy/ai-role-init.sql](deploy/ai-role-init.sql) | 30 |
| [deploy/ai-upgrade.sh](deploy/ai-upgrade.sh) | 47 |
| [deploy/airag-fault-matrix.sh](deploy/airag-fault-matrix.sh) | 94 |
| [deploy/async-reader-init.sql](deploy/async-reader-init.sql) | 8 |
| [deploy/build-sharing-lifecycle.sh](deploy/build-sharing-lifecycle.sh) | 49 |
| [deploy/build-sharing.sh](deploy/build-sharing.sh) | 35 |
| [deploy/build.sh](deploy/build.sh) | 150 |
| [deploy/canonical-inventory-check.mjs](deploy/canonical-inventory-check.mjs) | 77 |
| [deploy/common.sh](deploy/common.sh) | 47 |
| [deploy/compose.audit.yaml](deploy/compose.audit.yaml) | 41 |
| [deploy/compose.fullchain.yaml](deploy/compose.fullchain.yaml) | 39 |
| [deploy/compose.high-concurrency.yaml](deploy/compose.high-concurrency.yaml) | 51 |
| [deploy/compose.sharing-lifecycle.yaml](deploy/compose.sharing-lifecycle.yaml) | 9 |
| [deploy/compose.sharing.yaml](deploy/compose.sharing.yaml) | 11 |
| [deploy/compose.staging.yaml](deploy/compose.staging.yaml) | 98 |
| [deploy/compose.yaml](deploy/compose.yaml) | 1403 |
| [deploy/config-check.sh](deploy/config-check.sh) | 52 |
| [deploy/down.sh](deploy/down.sh) | 29 |
| [deploy/fullchain-browser.mjs](deploy/fullchain-browser.mjs) | 162 |
| [deploy/fullchain-go-check.py](deploy/fullchain-go-check.py) | 132 |
| [deploy/fullchain-index-check.py](deploy/fullchain-index-check.py) | 103 |
| [deploy/fullchain-scale-test.mjs](deploy/fullchain-scale-test.mjs) | 316 |
| [deploy/fullchain-test.mjs](deploy/fullchain-test.mjs) | 656 |
| [deploy/fullchain.sh](deploy/fullchain.sh) | 20 |
| [deploy/global-audit-test.mjs](deploy/global-audit-test.mjs) | 300 |
| [deploy/grafana/provisioning/datasources/prometheus.yaml](deploy/grafana/provisioning/datasources/prometheus.yaml) | 9 |
| [deploy/high-concurrency-cache-smoke.mjs](deploy/high-concurrency-cache-smoke.mjs) | 46 |
| [deploy/high-concurrency-check.sh](deploy/high-concurrency-check.sh) | 124 |
| [deploy/high-concurrency-explain.sql](deploy/high-concurrency-explain.sql) | 119 |
| [deploy/image_cleanup.py](deploy/image_cleanup.py) | 208 |
| [deploy/infra-up.sh](deploy/infra-up.sh) | 29 |
| [deploy/init-env.sh](deploy/init-env.sh) | 74 |
| [deploy/local-env.sh](deploy/local-env.sh) | 103 |
| [deploy/local-frontend.sh](deploy/local-frontend.sh) | 12 |
| [deploy/local-run.sh](deploy/local-run.sh) | 49 |
| [deploy/local-staging-check.sh](deploy/local-staging-check.sh) | 148 |
| [deploy/logs.sh](deploy/logs.sh) | 37 |
| [deploy/migration-000022-lock-check.mjs](deploy/migration-000022-lock-check.mjs) | 67 |
| [deploy/otel/config.yaml](deploy/otel/config.yaml) | 35 |
| [deploy/prometheus/high-concurrency.rules.test.yaml](deploy/prometheus/high-concurrency.rules.test.yaml) | 55 |
| [deploy/prometheus/high-concurrency.rules.yaml](deploy/prometheus/high-concurrency.rules.yaml) | 31 |
| [deploy/prometheus/prometheus.yaml](deploy/prometheus/prometheus.yaml) | 52 |
| [deploy/rabbitmq-core-test.mjs](deploy/rabbitmq-core-test.mjs) | 82 |
| [deploy/rabbitmq-legacy-inventory.sh](deploy/rabbitmq-legacy-inventory.sh) | 18 |
| [deploy/search-backfill.sh](deploy/search-backfill.sh) | 19 |
| [deploy/sharing-lifecycle-up.sh](deploy/sharing-lifecycle-up.sh) | 15 |
| [deploy/sharing-up.sh](deploy/sharing-up.sh) | 12 |
| [deploy/staging-budget-check.mjs](deploy/staging-budget-check.mjs) | 71 |
| [deploy/staging-ha-check.sh](deploy/staging-ha-check.sh) | 21 |
| [deploy/staging-p9-check.sh](deploy/staging-p9-check.sh) | 44 |
| [deploy/staging-search-check.sh](deploy/staging-search-check.sh) | 18 |
| [deploy/status.sh](deploy/status.sh) | 126 |
| [deploy/tests/ai-deep-concurrency.py](deploy/tests/ai-deep-concurrency.py) | 64 |
| [deploy/tests/ai-deep-http.py](deploy/tests/ai-deep-http.py) | 50 |
| [deploy/tests/ai-deep-process.py](deploy/tests/ai-deep-process.py) | 179 |
| [deploy/tests/ai-deep-roles.py](deploy/tests/ai-deep-roles.py) | 94 |
| [deploy/tests/ai-deep-validation.py](deploy/tests/ai-deep-validation.py) | 186 |
| [deploy/tests/ai-parity-validation.py](deploy/tests/ai-parity-validation.py) | 72 |
| [deploy/tests/async-check.py](deploy/tests/async-check.py) | 239 |
| [deploy/tests/async-process.py](deploy/tests/async-process.py) | 400 |
| [deploy/tests/final-acceptance.mjs](deploy/tests/final-acceptance.mjs) | 322 |
| [deploy/tests/final-broker-audit.py](deploy/tests/final-broker-audit.py) | 41 |
| [deploy/tests/final-browser.mjs](deploy/tests/final-browser.mjs) | 53 |
| [deploy/tests/final-edges.mjs](deploy/tests/final-edges.mjs) | 52 |
| [deploy/tests/final-index-audit.py](deploy/tests/final-index-audit.py) | 82 |
| [deploy/tests/final-intent-audit.py](deploy/tests/final-intent-audit.py) | 42 |
| [deploy/tests/final-soak.mjs](deploy/tests/final-soak.mjs) | 55 |
| [deploy/tests/final-storage-audit.py](deploy/tests/final-storage-audit.py) | 65 |
| [deploy/tests/final-summarize.py](deploy/tests/final-summarize.py) | 152 |
| [deploy/tests/final-supplement.mjs](deploy/tests/final-supplement.mjs) | 56 |
| [deploy/tests/intent-fix-e2e.mjs](deploy/tests/intent-fix-e2e.mjs) | 49 |
| [deploy/tests/repair-canonical-intents-20261120.py](deploy/tests/repair-canonical-intents-20261120.py) | 150 |
| [deploy/tests/test_image_cleanup.py](deploy/tests/test_image_cleanup.py) | 248 |
| [deploy/tests/upload-smoke.py](deploy/tests/upload-smoke.py) | 161 |
| [deploy/up.sh](deploy/up.sh) | 131 |
| [backend/parser_worker/__init__.py](backend/parser_worker/__init__.py) | 1 |
| [backend/parser_worker/parsers.py](backend/parser_worker/parsers.py) | 624 |
| [backend/parser_worker/server.py](backend/parser_worker/server.py) | 162 |
| [backend/parser_worker/test_parsers.py](backend/parser_worker/test_parsers.py) | 212 |
| [backend/Dockerfile](backend/Dockerfile) | 40 |
| [backend/Dockerfile.parser](backend/Dockerfile.parser) | 49 |
| [backend/requirements-parser.txt](backend/requirements-parser.txt) | 4 |
| [backend/Makefile](backend/Makefile) | 43 |
| [web/Dockerfile](web/Dockerfile) | 21 |
| [web/nginx-app.conf](web/nginx-app.conf) | 111 |
| [web/package.json](web/package.json) | 50 |

Compose 的 audit/staging/sharing/fullchain 等 overlay 和验证脚本是专用环境入口，不能将它们的旧角色列表直接替代 deploy/up.sh 的现行启动列表。

<a id="config"></a>
## 9. 配置键

两个模板各有 **269 / 269 个键**；键集合差异：**无**。这里只列键名和源码位置，不复制配置值。默认值、按角色校验和真实 .env 实值需要分别判断。

| 键名 | Go config 的读取位置 | 模板行 |
| --- | --- | --- |
| `AISVC_ADVERTISE_ADDR` | [config.go:465](backend/internal/platform/config/config.go#L465) | [214](deploy/.env.example#L214) |
| `AISVC_BREAKER_FAILURE_RATE` | [config.go:429](backend/internal/platform/config/config.go#L429) | [173](deploy/.env.example#L173) |
| `AISVC_BREAKER_HALF_OPEN_PROBES` | [config.go:431](backend/internal/platform/config/config.go#L431) | [175](deploy/.env.example#L175) |
| `AISVC_BREAKER_MIN_REQUESTS` | [config.go:428](backend/internal/platform/config/config.go#L428) | [172](deploy/.env.example#L172) |
| `AISVC_BREAKER_OPEN_TIMEOUT` | [config.go:430](backend/internal/platform/config/config.go#L430) | [174](deploy/.env.example#L174) |
| `AISVC_BREAKER_WINDOW` | [config.go:427](backend/internal/platform/config/config.go#L427) | [171](deploy/.env.example#L171) |
| `AISVC_CALL_TIMEOUT` | [config.go:422](backend/internal/platform/config/config.go#L422) | [166](deploy/.env.example#L166) |
| `AISVC_GRPC_ADDR` | [config.go:420](backend/internal/platform/config/config.go#L420) | [162](deploy/.env.example#L162) |
| `AISVC_GRPC_TARGET` | [config.go:421](backend/internal/platform/config/config.go#L421) | [163](deploy/.env.example#L163) |
| `AISVC_REPLICAS` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [161](deploy/.env.example#L161) |
| `AISVC_REPROCESS_MAX_ATTEMPTS` | [config.go:424](backend/internal/platform/config/config.go#L424) | [168](deploy/.env.example#L168) |
| `AISVC_RETRY_BASE_BACKOFF` | [config.go:425](backend/internal/platform/config/config.go#L425) | [169](deploy/.env.example#L169) |
| `AISVC_RETRY_MAX_BACKOFF` | [config.go:426](backend/internal/platform/config/config.go#L426) | [170](deploy/.env.example#L170) |
| `AISVC_SEARCH_MAX_ATTEMPTS` | [config.go:423](backend/internal/platform/config/config.go#L423) | [167](deploy/.env.example#L167) |
| `AI_ASK_ENABLED` | [ai_split.go:30](backend/internal/platform/config/ai_split.go#L30) | [326](deploy/.env.example#L326) |
| `AI_ASK_TIMEOUT` | [ai_split.go:39](backend/internal/platform/config/ai_split.go#L39) | [307](deploy/.env.example#L307) |
| `AI_BASE_URL` | [config.go:399](backend/internal/platform/config/config.go#L399) | [133](deploy/.env.example#L133) |
| `AI_CHAT_MAX_OUTPUT_TOKENS` | [config.go:401](backend/internal/platform/config/config.go#L401) | [138](deploy/.env.example#L138) |
| `AI_CHAT_MODEL` | [config.go:400](backend/internal/platform/config/config.go#L400) | [134](deploy/.env.example#L134) |
| `AI_COMMIT_DSN` | [ai_split.go:33](backend/internal/platform/config/ai_split.go#L33) | [284](deploy/.env.example#L284) |
| `AI_COMMIT_PASSWORD` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [281](deploy/.env.example#L281) |
| `AI_COMPUTE_DSN` | [ai_split.go:33](backend/internal/platform/config/ai_split.go#L33) | [283](deploy/.env.example#L283) |
| `AI_COMPUTE_PASSWORD` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [280](deploy/.env.example#L280) |
| `AI_CONTROL_MIGRATION_DSN` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [311](deploy/.env.example#L311) |
| `AI_EMBEDDING_DIMENSION` | [config.go:410](backend/internal/platform/config/config.go#L410) | [152](deploy/.env.example#L152) |
| `AI_EMBEDDING_MODEL` | [config.go:402](backend/internal/platform/config/config.go#L402) | [139](deploy/.env.example#L139) |
| `AI_EMBEDDING_REVISION` | [ai_split.go:38](backend/internal/platform/config/ai_split.go#L38) | [301](deploy/.env.example#L301) |
| `AI_ENABLED` | [config.go:396](backend/internal/platform/config/config.go#L396) | [129](deploy/.env.example#L129) |
| `AI_INTENT_MIGRATION_DSN` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [312](deploy/.env.example#L312) |
| `AI_LEGACY_WRITERS_STOPPED` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [313](deploy/.env.example#L313) |
| `AI_MAX_OBJECT_MIB` | [config.go:411](backend/internal/platform/config/config.go#L411) | [153](deploy/.env.example#L153) |
| `AI_MIGRATION_DSN` | [ai_split.go:33](backend/internal/platform/config/ai_split.go#L33) | [285](deploy/.env.example#L285) |
| `AI_POSTGRES_DB` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [277](deploy/.env.example#L277) |
| `AI_POSTGRES_PASSWORD` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [276](deploy/.env.example#L276) |
| `AI_POSTGRES_PORT` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [278](deploy/.env.example#L278) |
| `AI_POSTGRES_USER` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [275](deploy/.env.example#L275) |
| `AI_PROCESSING_PUBLIC_KEY` | [ai_split.go:37](backend/internal/platform/config/ai_split.go#L37) | [298](deploy/.env.example#L298) |
| `AI_PROCESSING_SIGNING_SEED` | [ai_split.go:37](backend/internal/platform/config/ai_split.go#L37) | [297](deploy/.env.example#L297) |
| `AI_PROFILE_ID` | [ai_split.go:38](backend/internal/platform/config/ai_split.go#L38) | [299](deploy/.env.example#L299) |
| `AI_PROFILE_REVISION` | [ai_split.go:38](backend/internal/platform/config/ai_split.go#L38) | [300](deploy/.env.example#L300) |
| `AI_PROJECTION_NAMESPACE` | [ai_split.go:31](backend/internal/platform/config/ai_split.go#L31) | [322](deploy/.env.example#L322) |
| `AI_PROVIDER` | [config.go:397](backend/internal/platform/config/config.go#L397) | [131](deploy/.env.example#L131) |
| `AI_QUERY_ADVERTISE_ADDR` | [ai_split.go:35](backend/internal/platform/config/ai_split.go#L35) | [290](deploy/.env.example#L290) |
| `AI_QUERY_DSN` | [ai_split.go:33](backend/internal/platform/config/ai_split.go#L33) | [282](deploy/.env.example#L282) |
| `AI_QUERY_GRPC_ADDR` | [ai_split.go:35](backend/internal/platform/config/ai_split.go#L35) | [289](deploy/.env.example#L289) |
| `AI_QUERY_PASSWORD` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [279](deploy/.env.example#L279) |
| `AI_QUERY_SERVICE_TOKEN` | [ai_split.go:36](backend/internal/platform/config/ai_split.go#L36) | [293](deploy/.env.example#L293) |
| `AI_QUERY_TARGET` | [ai_split.go:35](backend/internal/platform/config/ai_split.go#L35) | [291](deploy/.env.example#L291) |
| `AI_QUERY_TIMEOUT` | [ai_split.go:39](backend/internal/platform/config/ai_split.go#L39) | [306](deploy/.env.example#L306) |
| `AI_RATE_LIMIT_ASK_PER_MINUTE` | [config.go:415](backend/internal/platform/config/config.go#L415) | [157](deploy/.env.example#L157) |
| `AI_RATE_LIMIT_ENABLED` | [config.go:413](backend/internal/platform/config/config.go#L413) | [155](deploy/.env.example#L155) |
| `AI_RATE_LIMIT_REPROCESS_PER_MINUTE` | [config.go:416](backend/internal/platform/config/config.go#L416) | [158](deploy/.env.example#L158) |
| `AI_RATE_LIMIT_SEARCH_PER_MINUTE` | [config.go:414](backend/internal/platform/config/config.go#L414) | [156](deploy/.env.example#L156) |
| `AI_REQUEST_TIMEOUT` | [config.go:412](backend/internal/platform/config/config.go#L412) | [154](deploy/.env.example#L154) |
| `AI_RERANK_BASE_URL` | [config.go:405](backend/internal/platform/config/config.go#L405) | [146](deploy/.env.example#L146) |
| `AI_RERANK_CANDIDATES` | [config.go:407](backend/internal/platform/config/config.go#L407) | [148](deploy/.env.example#L148) |
| `AI_RERANK_ENABLED` | [config.go:404](backend/internal/platform/config/config.go#L404) | [142](deploy/.env.example#L142) |
| `AI_RERANK_MODEL` | [config.go:406](backend/internal/platform/config/config.go#L406) | [147](deploy/.env.example#L147) |
| `AI_RERANK_TIMEOUT` | [config.go:409](backend/internal/platform/config/config.go#L409) | [150](deploy/.env.example#L150) |
| `AI_RERANK_TOP_K` | [config.go:408](backend/internal/platform/config/config.go#L408) | [149](deploy/.env.example#L149) |
| `AI_SCOPE_MAX_FILES` | [ai_split.go:39](backend/internal/platform/config/ai_split.go#L39) | [309](deploy/.env.example#L309) |
| `AI_SCOPE_PUBLIC_KEY` | [ai_split.go:37](backend/internal/platform/config/ai_split.go#L37) | [296](deploy/.env.example#L296) |
| `AI_SCOPE_SIGNING_SEED` | [ai_split.go:37](backend/internal/platform/config/ai_split.go#L37) | [295](deploy/.env.example#L295) |
| `AI_SERVICE_ROLE` | [config.go:419](backend/internal/platform/config/config.go#L419) | [164](deploy/.env.example#L164) |
| `AI_SUMMARY_ENABLED` | [ai_split.go:39](backend/internal/platform/config/ai_split.go#L39) | [305](deploy/.env.example#L305) |
| `AI_SUMMARY_MAX_CALLS` | [ai_split.go:39](backend/internal/platform/config/ai_split.go#L39) | [310](deploy/.env.example#L310) |
| `AI_SUMMARY_PROMPT_VERSION` | [ai_split.go:38](backend/internal/platform/config/ai_split.go#L38) | [303](deploy/.env.example#L303) |
| `AI_SUMMARY_REVISION` | [ai_split.go:38](backend/internal/platform/config/ai_split.go#L38) | [302](deploy/.env.example#L302) |
| `AI_TEXT_INDEX_EPOCH` | [ai_split.go:31](backend/internal/platform/config/ai_split.go#L31) | [323](deploy/.env.example#L323) |
| `AI_VECTORS_ENABLED` | [ai_split.go:39](backend/internal/platform/config/ai_split.go#L39) | [304](deploy/.env.example#L304) |
| `AI_VECTOR_INDEX_EPOCH` | [ai_split.go:31](backend/internal/platform/config/ai_split.go#L31) | [324](deploy/.env.example#L324) |
| `AI_VISION_MODEL` | [config.go:403](backend/internal/platform/config/config.go#L403) | [140](deploy/.env.example#L140) |
| `API_PORT` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [26](deploy/.env.example#L26) |
| `APP_BIND_IP` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [23](deploy/.env.example#L23) |
| `APP_ENV` | [config.go:281](backend/internal/platform/config/config.go#L281), [config.go:454](backend/internal/platform/config/config.go#L454) | [1](deploy/.env.example#L1) |
| `APP_IMAGE_TAG` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [3](deploy/.env.example#L3) |
| `ASYNC_BROKER_PREFIX` | [async.go:27](backend/internal/platform/config/async.go#L27) | [271](deploy/.env.example#L271) |
| `ASYNC_COMMIT_WINDOW` | [async.go:34](backend/internal/platform/config/async.go#L34) | [258](deploy/.env.example#L258) |
| `ASYNC_CONTROL_CRITICAL_CONNS` | [async.go:31](backend/internal/platform/config/async.go#L31) | [247](deploy/.env.example#L247) |
| `ASYNC_CONTROL_DSN` | [async.go:30](backend/internal/platform/config/async.go#L30) | [240](deploy/.env.example#L240) |
| `ASYNC_CONTROL_MAX_IDLE_CONNS` | [async.go:31](backend/internal/platform/config/async.go#L31) | [246](deploy/.env.example#L246) |
| `ASYNC_CONTROL_MAX_OPEN_CONNS` | [async.go:31](backend/internal/platform/config/async.go#L31) | [245](deploy/.env.example#L245) |
| `ASYNC_DETAIL_RETENTION` | [async.go:34](backend/internal/platform/config/async.go#L34) | [260](deploy/.env.example#L260) |
| `ASYNC_GC_SCAN_BATCH` | [async.go:34](backend/internal/platform/config/async.go#L34) | [255](deploy/.env.example#L255) |
| `ASYNC_GC_SCAN_INTERVAL` | [async.go:34](backend/internal/platform/config/async.go#L34) | [254](deploy/.env.example#L254) |
| `ASYNC_LEASE` | [async.go:32](backend/internal/platform/config/async.go#L32) | [252](deploy/.env.example#L252) |
| `ASYNC_LEGACY_BROKER_PREFIX` | [async.go:28](backend/internal/platform/config/async.go#L28) | [272](deploy/.env.example#L272) |
| `ASYNC_MAX_ATTEMPTS` | [async.go:29](backend/internal/platform/config/async.go#L29) | [262](deploy/.env.example#L262) |
| `ASYNC_MAX_DISPATCHES` | [async.go:29](backend/internal/platform/config/async.go#L29) | [263](deploy/.env.example#L263) |
| `ASYNC_OUTPUT_SAFETY` | [async.go:34](backend/internal/platform/config/async.go#L34) | [259](deploy/.env.example#L259) |
| `ASYNC_POLL_MAX` | [async.go:32](backend/internal/platform/config/async.go#L32) | [251](deploy/.env.example#L251) |
| `ASYNC_POLL_MIN` | [async.go:32](backend/internal/platform/config/async.go#L32) | [250](deploy/.env.example#L250) |
| `ASYNC_POSTGRES_DB` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [243](deploy/.env.example#L243) |
| `ASYNC_POSTGRES_PASSWORD` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [242](deploy/.env.example#L242) |
| `ASYNC_POSTGRES_PORT` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [244](deploy/.env.example#L244) |
| `ASYNC_POSTGRES_USER` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [241](deploy/.env.example#L241) |
| `ASYNC_PROTOCOL_VERSION` | [async.go:26](backend/internal/platform/config/async.go#L26) | [270](deploy/.env.example#L270) |
| `ASYNC_RELAY_BYTES` | [async.go:32](backend/internal/platform/config/async.go#L32) | [249](deploy/.env.example#L249) |
| `ASYNC_RELAY_ROWS` | [async.go:32](backend/internal/platform/config/async.go#L32) | [248](deploy/.env.example#L248) |
| `ASYNC_RETRY_BASE` | [async.go:34](backend/internal/platform/config/async.go#L34) | [256](deploy/.env.example#L256) |
| `ASYNC_RETRY_CAP` | [async.go:34](backend/internal/platform/config/async.go#L34) | [257](deploy/.env.example#L257) |
| `ASYNC_STAGING_DAYS` | [async.go:29](backend/internal/platform/config/async.go#L29) | [265](deploy/.env.example#L265) |
| `ASYNC_TASK_LIFETIME` | [async.go:29](backend/internal/platform/config/async.go#L29) | [264](deploy/.env.example#L264) |
| `ASYNC_WORKER_CONCURRENCY` | [async.go:33](backend/internal/platform/config/async.go#L33) | [253](deploy/.env.example#L253) |
| `AUTH_ACCESS_TTL` | [config.go:342](backend/internal/platform/config/config.go#L342) | [78](deploy/.env.example#L78) |
| `AUTH_COOKIE_DOMAIN` | [config.go:345](backend/internal/platform/config/config.go#L345) | [81](deploy/.env.example#L81) |
| `AUTH_COOKIE_SECURE` | [config.go:344](backend/internal/platform/config/config.go#L344) | [80](deploy/.env.example#L80) |
| `AUTH_ISSUER` | [config.go:340](backend/internal/platform/config/config.go#L340) | [76](deploy/.env.example#L76) |
| `AUTH_REFRESH_TTL` | [config.go:343](backend/internal/platform/config/config.go#L343) | [79](deploy/.env.example#L79) |
| `AUTH_SIGNING_SEED` | [config.go:341](backend/internal/platform/config/config.go#L341) | [77](deploy/.env.example#L77) |
| `BUILD_CPU_PERIOD` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [16](deploy/.env.example#L16) |
| `BUILD_CPU_QUOTA` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [17](deploy/.env.example#L17) |
| `BUILD_MEMORY_LIMIT` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [14](deploy/.env.example#L14) |
| `BUILD_MEMORY_SWAP_LIMIT` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [15](deploy/.env.example#L15) |
| `BUILD_MIN_AVAILABLE_MB` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [18](deploy/.env.example#L18) |
| `CACHE_ENABLED` | [config.go:312](backend/internal/platform/config/config.go#L312) | [60](deploy/.env.example#L60) |
| `CACHE_L1_MAX_ITEMS` | [config.go:314](backend/internal/platform/config/config.go#L314) | [62](deploy/.env.example#L62) |
| `CACHE_TTL` | [config.go:313](backend/internal/platform/config/config.go#L313) | [61](deploy/.env.example#L61) |
| `COMPOSE_PARALLEL_LIMIT` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [13](deploy/.env.example#L13) |
| `CORE_INTERNAL_ADVERTISE_ADDR` | [ai_split.go:34](backend/internal/platform/config/ai_split.go#L34) | [287](deploy/.env.example#L287) |
| `CORE_INTERNAL_GRPC_ADDR` | [ai_split.go:34](backend/internal/platform/config/ai_split.go#L34) | [286](deploy/.env.example#L286) |
| `CORE_INTERNAL_SERVICE_TOKEN` | [ai_split.go:36](backend/internal/platform/config/ai_split.go#L36) | [292](deploy/.env.example#L292) |
| `CORE_INTERNAL_TARGET` | [ai_split.go:34](backend/internal/platform/config/ai_split.go#L34) | [288](deploy/.env.example#L288) |
| `CORE_INTERNAL_TIMEOUT` | [ai_split.go:39](backend/internal/platform/config/ai_split.go#L39) | [308](deploy/.env.example#L308) |
| `DASHSCOPE_API_KEY` | [config.go:398](backend/internal/platform/config/config.go#L398) | [132](deploy/.env.example#L132) |
| `DOCKER_REGISTRY` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [4](deploy/.env.example#L4) |
| `ETCD_DIAL_TIMEOUT` | [config.go:462](backend/internal/platform/config/config.go#L462) | [209](deploy/.env.example#L209) |
| `ETCD_ENABLED` | [config.go:458](backend/internal/platform/config/config.go#L458) | [204](deploy/.env.example#L204) |
| `ETCD_ENDPOINTS` | [config.go:459](backend/internal/platform/config/config.go#L459) | [206](deploy/.env.example#L206) |
| `ETCD_IMAGE` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [205](deploy/.env.example#L205) |
| `ETCD_LEASE_TTL` | [config.go:464](backend/internal/platform/config/config.go#L464) | [212](deploy/.env.example#L212) |
| `ETCD_PASSWORD` | [config.go:461](backend/internal/platform/config/config.go#L461) | [208](deploy/.env.example#L208) |
| `ETCD_SERVICE_PREFIX` | [config.go:463](backend/internal/platform/config/config.go#L463) | [210](deploy/.env.example#L210) |
| `ETCD_USERNAME` | [config.go:460](backend/internal/platform/config/config.go#L460) | [207](deploy/.env.example#L207) |
| `GO_BUILD_MAX_PROCS` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [12](deploy/.env.example#L12) |
| `GO_BUILD_PARALLELISM` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [11](deploy/.env.example#L11) |
| `GO_PROXY` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [9](deploy/.env.example#L9) |
| `GO_VERSION` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [5](deploy/.env.example#L5) |
| `GRAFANA_ADMIN_PASSWORD` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [222](deploy/.env.example#L222) |
| `GRAFANA_ADMIN_USER` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [221](deploy/.env.example#L221) |
| `HTTP_IDLE_TIMEOUT` | [config.go:290](backend/internal/platform/config/config.go#L290) | [33](deploy/.env.example#L33) |
| `HTTP_MAX_BODY_BYTES` | [config.go:291](backend/internal/platform/config/config.go#L291) | [28](deploy/.env.example#L28) |
| `HTTP_MAX_HEADER_BYTES` | [config.go:292](backend/internal/platform/config/config.go#L292) | [29](deploy/.env.example#L29) |
| `HTTP_PROBE_TIMEOUT` | [config.go:288](backend/internal/platform/config/config.go#L288) | [31](deploy/.env.example#L31) |
| `HTTP_READ_HEADER_TIMEOUT` | [config.go:289](backend/internal/platform/config/config.go#L289) | [32](deploy/.env.example#L32) |
| `HTTP_SHUTDOWN_TIMEOUT` | [config.go:287](backend/internal/platform/config/config.go#L287) | [30](deploy/.env.example#L30) |
| `INFRA_BIND_IP` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [24](deploy/.env.example#L24) |
| `INTERNAL_GRPC_TLS_CA` | [ai_split.go:32](backend/internal/platform/config/ai_split.go#L32) | [316](deploy/.env.example#L316) |
| `INTERNAL_GRPC_TLS_CERT` | [ai_split.go:32](backend/internal/platform/config/ai_split.go#L32) | [317](deploy/.env.example#L317) |
| `INTERNAL_GRPC_TLS_KEY` | [ai_split.go:32](backend/internal/platform/config/ai_split.go#L32) | [318](deploy/.env.example#L318) |
| `INTERNAL_GRPC_TLS_SERVER_NAME` | [ai_split.go:32](backend/internal/platform/config/ai_split.go#L32) | [319](deploy/.env.example#L319) |
| `JAEGER_UI_PORT` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [223](deploy/.env.example#L223) |
| `LOG_LEVEL` | [config.go:282](backend/internal/platform/config/config.go#L282) | [2](deploy/.env.example#L2) |
| `MINIO_API_STALE_UPLOADS_CLEANUP_INTERVAL` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [268](deploy/.env.example#L268) |
| `MINIO_API_STALE_UPLOADS_EXPIRY` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [267](deploy/.env.example#L267) |
| `MINIO_CONSOLE_PORT` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [67](deploy/.env.example#L67) |
| `MINIO_PORT` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [66](deploy/.env.example#L66) |
| `MINIO_ROOT_PASSWORD` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [65](deploy/.env.example#L65) |
| `MINIO_ROOT_USER` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [64](deploy/.env.example#L64) |
| `NODE_VERSION` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [21](deploy/.env.example#L21) |
| `OBJECT_GC_DELAY` | [config.go:364](backend/internal/platform/config/config.go#L364) | [126](deploy/.env.example#L126) |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | [config.go:452](backend/internal/platform/config/config.go#L452) | [200](deploy/.env.example#L200) |
| `OTEL_TRACES_ENABLED` | [config.go:451](backend/internal/platform/config/config.go#L451) | [199](deploy/.env.example#L199) |
| `OTEL_TRACES_SAMPLER_ARG` | [config.go:453](backend/internal/platform/config/config.go#L453) | [201](deploy/.env.example#L201) |
| `OUTBOX_BATCH_SIZE` | [config.go:361](backend/internal/platform/config/config.go#L361) | [106](deploy/.env.example#L106) |
| `OUTBOX_LEADER_LOCK_ENABLED` | [config.go:468](backend/internal/platform/config/config.go#L468) | [217](deploy/.env.example#L217) |
| `OUTBOX_LEADER_LOCK_KEY` | [config.go:469](backend/internal/platform/config/config.go#L469) | [218](deploy/.env.example#L218) |
| `OUTBOX_LEADER_LOCK_TTL` | [config.go:470](backend/internal/platform/config/config.go#L470) | [219](deploy/.env.example#L219) |
| `OUTBOX_NOTIFY_ENABLED` | [config.go:360](backend/internal/platform/config/config.go#L360) | [105](deploy/.env.example#L105) |
| `OUTBOX_POLL_INTERVAL` | [config.go:357](backend/internal/platform/config/config.go#L357) | [102](deploy/.env.example#L102) |
| `OUTBOX_POLL_MAX_INTERVAL` | [config.go:358](backend/internal/platform/config/config.go#L358) | [103](deploy/.env.example#L103) |
| `OUTBOX_SCAN_TIMEOUT` | [config.go:359](backend/internal/platform/config/config.go#L359) | [104](deploy/.env.example#L104) |
| `OUTBOX_TASK_MAX_RETRY` | [config.go:362](backend/internal/platform/config/config.go#L362) | [107](deploy/.env.example#L107) |
| `OUTBOX_TASK_TIMEOUT` | [config.go:363](backend/internal/platform/config/config.go#L363) | [108](deploy/.env.example#L108) |
| `OUTBOX_V2_EVENTS_ENABLED` | [config.go:365](backend/internal/platform/config/config.go#L365) | [110](deploy/.env.example#L110) |
| `PARSER_ADVERTISE_ADDR` | [config.go:438](backend/internal/platform/config/config.go#L438) | [183](deploy/.env.example#L183) |
| `PARSER_CALL_TIMEOUT` | [config.go:439](backend/internal/platform/config/config.go#L439) | [184](deploy/.env.example#L184) |
| `PARSER_CHUNKER_VERSION` | [config.go:447](backend/internal/platform/config/config.go#L447) | [194](deploy/.env.example#L194) |
| `PARSER_CHUNK_OVERLAP_TOKENS` | [config.go:445](backend/internal/platform/config/config.go#L445) | [192](deploy/.env.example#L192) |
| `PARSER_CHUNK_TOKEN_BUDGET` | [config.go:444](backend/internal/platform/config/config.go#L444) | [191](deploy/.env.example#L191) |
| `PARSER_CPUS` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [190](deploy/.env.example#L190) |
| `PARSER_ENGINE_ADDR` | [config.go:441](backend/internal/platform/config/config.go#L441) | [186](deploy/.env.example#L186) |
| `PARSER_ETCD_SERVICE_PREFIX` | [config.go:437](backend/internal/platform/config/config.go#L437) | [182](deploy/.env.example#L182) |
| `PARSER_GO_PROXY` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [10](deploy/.env.example#L10) |
| `PARSER_GRPC_ADDR` | [config.go:435](backend/internal/platform/config/config.go#L435) | [180](deploy/.env.example#L180) |
| `PARSER_GRPC_TARGET` | [config.go:436](backend/internal/platform/config/config.go#L436) | [181](deploy/.env.example#L181) |
| `PARSER_MAX_CHUNKS` | [config.go:446](backend/internal/platform/config/config.go#L446) | [193](deploy/.env.example#L193) |
| `PARSER_MAX_CONCURRENT` | [config.go:440](backend/internal/platform/config/config.go#L440) | [185](deploy/.env.example#L185) |
| `PARSER_MEMORY_LIMIT` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [189](deploy/.env.example#L189) |
| `PARSER_PROFILE_VERSION` | [config.go:443](backend/internal/platform/config/config.go#L443) | [188](deploy/.env.example#L188) |
| `PARSER_PYTHON_INDEX` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [8](deploy/.env.example#L8) |
| `PARSER_REMOTE_ENABLED` | [config.go:434](backend/internal/platform/config/config.go#L434) | [178](deploy/.env.example#L178) |
| `PARSER_REPLICAS` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [179](deploy/.env.example#L179) |
| `PARSER_SERVICE_TOKEN` | [ai_split.go:36](backend/internal/platform/config/ai_split.go#L36) | [294](deploy/.env.example#L294) |
| `PARSER_TOKENIZER_ID` | [config.go:448](backend/internal/platform/config/config.go#L448) | [195](deploy/.env.example#L195) |
| `PARSER_WORKER_DIR` | [config.go:442](backend/internal/platform/config/config.go#L442) | [187](deploy/.env.example#L187) |
| `POSTGRES_CONN_MAX_IDLE_TIME` | [config.go:300](backend/internal/platform/config/config.go#L300) | [46](deploy/.env.example#L46) |
| `POSTGRES_CONN_MAX_LIFETIME` | [config.go:299](backend/internal/platform/config/config.go#L299) | [45](deploy/.env.example#L45) |
| `POSTGRES_DB` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [35](deploy/.env.example#L35) |
| `POSTGRES_DSN` | [config.go:276](backend/internal/platform/config/config.go#L276) | [42](deploy/.env.example#L42) |
| `POSTGRES_MAX_IDLE_CONNS` | [config.go:298](backend/internal/platform/config/config.go#L298) | [44](deploy/.env.example#L44) |
| `POSTGRES_MAX_OPEN_CONNS` | [config.go:297](backend/internal/platform/config/config.go#L297) | [43](deploy/.env.example#L43) |
| `POSTGRES_PASSWORD` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [37](deploy/.env.example#L37) |
| `POSTGRES_PORT` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [38](deploy/.env.example#L38) |
| `POSTGRES_PRIMARY_DSN` | [config.go:274](backend/internal/platform/config/config.go#L274) | [40](deploy/.env.example#L40) |
| `POSTGRES_READER_PASSWORD` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [239](deploy/.env.example#L239) |
| `POSTGRES_READER_USER` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [238](deploy/.env.example#L238) |
| `POSTGRES_READONLY_DSN` | [async.go:30](backend/internal/platform/config/async.go#L30) | [237](deploy/.env.example#L237) |
| `POSTGRES_USER` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [36](deploy/.env.example#L36) |
| `RABBITMQ_EXCHANGE` | [config.go:369](backend/internal/platform/config/config.go#L369) | [229](deploy/.env.example#L229) |
| `RABBITMQ_MANAGEMENT_PORT` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [234](deploy/.env.example#L234) |
| `RABBITMQ_PASSWORD` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [227](deploy/.env.example#L227) |
| `RABBITMQ_PORT` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [233](deploy/.env.example#L233) |
| `RABBITMQ_PREFETCH` | [config.go:370](backend/internal/platform/config/config.go#L370) | [230](deploy/.env.example#L230) |
| `RABBITMQ_PUBLISH_TIMEOUT` | [config.go:371](backend/internal/platform/config/config.go#L371) | [231](deploy/.env.example#L231) |
| `RABBITMQ_URL` | [config.go:368](backend/internal/platform/config/config.go#L368) | [228](deploy/.env.example#L228) |
| `RABBITMQ_USER` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [226](deploy/.env.example#L226) |
| `REDIS_CACHE_ADDR` | [config.go:307](backend/internal/platform/config/config.go#L307) | [54](deploy/.env.example#L54) |
| `REDIS_CACHE_DB` | [config.go:309](backend/internal/platform/config/config.go#L309) | [56](deploy/.env.example#L56) |
| `REDIS_CACHE_PASSWORD` | [config.go:308](backend/internal/platform/config/config.go#L308) | [55](deploy/.env.example#L55) |
| `REDIS_COORDINATION_ADDR` | [config.go:304](backend/internal/platform/config/config.go#L304) | [51](deploy/.env.example#L51) |
| `REDIS_COORDINATION_DB` | [config.go:306](backend/internal/platform/config/config.go#L306) | [53](deploy/.env.example#L53) |
| `REDIS_COORDINATION_PASSWORD` | [config.go:305](backend/internal/platform/config/config.go#L305) | [52](deploy/.env.example#L52) |
| `REDIS_DB` | [config.go:273](backend/internal/platform/config/config.go#L273) | [49](deploy/.env.example#L49) |
| `REDIS_PASSWORD` | [config.go:272](backend/internal/platform/config/config.go#L272) | [48](deploy/.env.example#L48) |
| `REDIS_PORT` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [57](deploy/.env.example#L57) |
| `S3_BUCKET` | [config.go:322](backend/internal/platform/config/config.go#L322) | [68](deploy/.env.example#L68) |
| `S3_PUBLIC_ENDPOINT` | [config.go:318](backend/internal/platform/config/config.go#L318) | [71](deploy/.env.example#L71) |
| `S3_PUBLIC_PATH_PREFIX` | [config.go:319](backend/internal/platform/config/config.go#L319) | [72](deploy/.env.example#L72) |
| `S3_PUBLIC_SECURE` | [config.go:325](backend/internal/platform/config/config.go#L325) | [73](deploy/.env.example#L73) |
| `S3_READ_URL_TTL` | [config.go:326](backend/internal/platform/config/config.go#L326) | [74](deploy/.env.example#L74) |
| `S3_REGION` | [config.go:323](backend/internal/platform/config/config.go#L323) | [69](deploy/.env.example#L69) |
| `S3_SECURE` | [config.go:324](backend/internal/platform/config/config.go#L324) | [70](deploy/.env.example#L70) |
| `SEARCH_ES_ENDPOINT` | [config.go:380](backend/internal/platform/config/config.go#L380) | [116](deploy/.env.example#L116) |
| `SEARCH_ES_PASSWORD` | [config.go:382](backend/internal/platform/config/config.go#L382) | [118](deploy/.env.example#L118) |
| `SEARCH_ES_USERNAME` | [config.go:381](backend/internal/platform/config/config.go#L381) | [117](deploy/.env.example#L117) |
| `SEARCH_EXTERNAL_FALLBACK` | [config.go:389](backend/internal/platform/config/config.go#L389) | [125](deploy/.env.example#L125) |
| `SEARCH_EXTERNAL_TIMEOUT` | [config.go:385](backend/internal/platform/config/config.go#L385) | [121](deploy/.env.example#L121) |
| `SEARCH_EXTERNAL_WRITE_TIMEOUT` | [config.go:386](backend/internal/platform/config/config.go#L386) | [122](deploy/.env.example#L122) |
| `SEARCH_INDEX_BATCH_SIZE` | [config.go:387](backend/internal/platform/config/config.go#L387) | [123](deploy/.env.example#L123) |
| `SEARCH_INDEX_ENABLED` | [config.go:375](backend/internal/platform/config/config.go#L375) | [111](deploy/.env.example#L111) |
| `SEARCH_INDEX_EPOCH` | [config.go:379](backend/internal/platform/config/config.go#L379), [ai_split.go:31](backend/internal/platform/config/ai_split.go#L31), [ai_split.go:31](backend/internal/platform/config/ai_split.go#L31) | [115](deploy/.env.example#L115) |
| `SEARCH_QDRANT_API_KEY` | [config.go:384](backend/internal/platform/config/config.go#L384) | [120](deploy/.env.example#L120) |
| `SEARCH_QDRANT_ENDPOINT` | [config.go:383](backend/internal/platform/config/config.go#L383) | [119](deploy/.env.example#L119) |
| `SEARCH_READ_BACKEND` | [config.go:377](backend/internal/platform/config/config.go#L377) | [113](deploy/.env.example#L113) |
| `SEARCH_SHADOW_SAMPLE_RATE` | [config.go:378](backend/internal/platform/config/config.go#L378) | [114](deploy/.env.example#L114) |
| `SEARCH_VECTOR_OVERSAMPLE` | [config.go:388](backend/internal/platform/config/config.go#L388) | [124](deploy/.env.example#L124) |
| `SEARCH_WRITE_BACKENDS` | [config.go:376](backend/internal/platform/config/config.go#L376) | [112](deploy/.env.example#L112) |
| `SHARE_ACCESS_TTL` | [config.go:393](backend/internal/platform/config/config.go#L393) | [83](deploy/.env.example#L83) |
| `SHARE_SECRET` | [config.go:392](backend/internal/platform/config/config.go#L392) | [82](deploy/.env.example#L82) |
| `TASK_CANCEL_GRACE` | [config.go:372](backend/internal/platform/config/config.go#L372) | [232](deploy/.env.example#L232) |
| `UBUNTU_MIRROR` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [7](deploy/.env.example#L7) |
| `UBUNTU_VERSION` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [6](deploy/.env.example#L6) |
| `UPLOAD_CLEANUP_BATCH` | [config.go:354](backend/internal/platform/config/config.go#L354) | [89](deploy/.env.example#L89) |
| `UPLOAD_CLEANUP_INTERVAL` | [config.go:353](backend/internal/platform/config/config.go#L353) | [88](deploy/.env.example#L88) |
| `UPLOAD_PART_URL_TTL` | [config.go:352](backend/internal/platform/config/config.go#L352) | [87](deploy/.env.example#L87) |
| `UPLOAD_SESSION_TTL` | [config.go:351](backend/internal/platform/config/config.go#L351) | [86](deploy/.env.example#L86) |
| `USER_DEFAULT_QUOTA_BYTES` | [config.go:348](backend/internal/platform/config/config.go#L348) | [84](deploy/.env.example#L84) |
| `WEB_PORT` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [25](deploy/.env.example#L25) |
| `WORKER_CONCURRENCY` | [config.go:329](backend/internal/platform/config/config.go#L329) | [91](deploy/.env.example#L91) |
| `WORKER_METRICS_ADDR` | [config.go:330](backend/internal/platform/config/config.go#L330) | [92](deploy/.env.example#L92) |
| `WORKER_MODE` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [99](deploy/.env.example#L99) |
| `WORKER_QUEUE_AI` | [config.go:332](backend/internal/platform/config/config.go#L332) | [93](deploy/.env.example#L93) |
| `WORKER_QUEUE_MAINTENANCE` | [config.go:335](backend/internal/platform/config/config.go#L335) | [96](deploy/.env.example#L96) |
| `WORKER_QUEUE_MEDIA` | [config.go:333](backend/internal/platform/config/config.go#L333) | [94](deploy/.env.example#L94) |
| `WORKER_QUEUE_OBJECT` | [config.go:334](backend/internal/platform/config/config.go#L334) | [95](deploy/.env.example#L95) |
| `WORKER_QUEUE_UPLOAD` | [config.go:336](backend/internal/platform/config/config.go#L336) | [97](deploy/.env.example#L97) |
| `YUNPAN_MIN_FREE_GB` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [19](deploy/.env.example#L19) |
| `YUNPAN_UP_ATTEMPTS` | 基础设施 / 脚本 / 镜像构建变量；沿模板与 Compose 查 | [20](deploy/.env.example#L20) |

Go config 中还有以下未出现在模板的读取键（包括兼容项）：

| 键名 | 读取位置 |
| --- | --- |
| `APP_ROLE` | [config.go:268](backend/internal/platform/config/config.go#L268) |
| `HTTP_ADDR` | [config.go:286](backend/internal/platform/config/config.go#L286) |
| `REDIS_ADDR` | [config.go:271](backend/internal/platform/config/config.go#L271) |
| `S3_ACCESS_KEY` | [config.go:320](backend/internal/platform/config/config.go#L320) |
| `S3_ENDPOINT` | [config.go:317](backend/internal/platform/config/config.go#L317) |
| `S3_SECRET_KEY` | [config.go:321](backend/internal/platform/config/config.go#L321) |
| `SERVICE_INSTANCE_ID` | [config.go:719](backend/internal/platform/config/config.go#L719) |

<a id="tests"></a>
## 10. 测试文件与开关

测试索引表示源码具备这些验证入口；本次制作地图未执行后端/前端/Python 全量测试或真实链路测试。集成夹具可能写 public、创建 schema/vhost/账号和对象，需专用测试资源。

### ai

- [answer_budget_test.go](backend/internal/ai/answer_budget_test.go)
- [backend_test.go](backend/internal/ai/backend_test.go)
- [chinese_pipeline_integration_test.go](backend/internal/ai/chinese_pipeline_integration_test.go)
- [extract_test.go](backend/internal/ai/extract_test.go)
- [grpcclient/client_test.go](backend/internal/ai/grpcclient/client_test.go)
- [grpcserver/server_test.go](backend/internal/ai/grpcserver/server_test.go)
- [http_test.go](backend/internal/ai/http_test.go)
- [index_publication_test.go](backend/internal/ai/index_publication_test.go)
- [parser_chunker_compatibility_test.go](backend/internal/ai/parser_chunker_compatibility_test.go)
- [parser_test.go](backend/internal/ai/parser_test.go)
- [parserengine/worker_test.go](backend/internal/ai/parserengine/worker_test.go)
- [parserrpc/server_test.go](backend/internal/ai/parserrpc/server_test.go)
- [polling_test.go](backend/internal/ai/polling_test.go)
- [provider_test.go](backend/internal/ai/provider_test.go)
- [rag/chinese_chunk_test.go](backend/internal/ai/rag/chinese_chunk_test.go)
- [rag/chunk_test.go](backend/internal/ai/rag/chunk_test.go)
- [rag/parent_child_boundary_test.go](backend/internal/ai/rag/parent_child_boundary_test.go)
- [rag/parent_child_property_test.go](backend/internal/ai/rag/parent_child_property_test.go)
- [rag/parent_child_test.go](backend/internal/ai/rag/parent_child_test.go)
- [ragtest/report_test.go](backend/internal/ai/ragtest/report_test.go)
- [rate_limit_test.go](backend/internal/ai/rate_limit_test.go)
- [reprocess_concurrency_test.go](backend/internal/ai/reprocess_concurrency_test.go)
- [reranker_test.go](backend/internal/ai/reranker_test.go)
- [search_chinese_test.go](backend/internal/ai/search_chinese_test.go)
- [search_test.go](backend/internal/ai/search_test.go)
- [service_lease_test.go](backend/internal/ai/service_lease_test.go)
- [service_version_test.go](backend/internal/ai/service_version_test.go)
- [shadow_test.go](backend/internal/ai/shadow_test.go)
- [tracing_cache_test.go](backend/internal/ai/tracing_cache_test.go)

### aigateway

- [ask_budget_test.go](backend/internal/aigateway/ask_budget_test.go)
- [ask_scope_test.go](backend/internal/aigateway/ask_scope_test.go)
- [error_contract_test.go](backend/internal/aigateway/error_contract_test.go)
- [integration_test.go](backend/internal/aigateway/integration_test.go)
- [json_contract_test.go](backend/internal/aigateway/json_contract_test.go)
- [status_test.go](backend/internal/aigateway/status_test.go)

### aiprotocol

- [ask_budget_test.go](backend/internal/aiprotocol/ask_budget_test.go)
- [scope_test.go](backend/internal/aiprotocol/scope_test.go)

### aisystem

- [ack_process_test.go](backend/internal/aisystem/ack_process_test.go)
- [adversarial_query_test.go](backend/internal/aisystem/adversarial_query_test.go)
- [ask_budget_test.go](backend/internal/aisystem/ask_budget_test.go)
- [capabilities_integration_test.go](backend/internal/aisystem/capabilities_integration_test.go)
- [capability_isolation_test.go](backend/internal/aisystem/capability_isolation_test.go)
- [chunk_boundary_test.go](backend/internal/aisystem/chunk_boundary_test.go)
- [cleanup_batch_test.go](backend/internal/aisystem/cleanup_batch_test.go)
- [crash_process_test.go](backend/internal/aisystem/crash_process_test.go)
- [direct_capabilities_test.go](backend/internal/aisystem/direct_capabilities_test.go)
- [direct_compare_test.go](backend/internal/aisystem/direct_compare_test.go)
- [direct_fault_integration_test.go](backend/internal/aisystem/direct_fault_integration_test.go)
- [direct_integration_test.go](backend/internal/aisystem/direct_integration_test.go)
- [embedding_integration_test.go](backend/internal/aisystem/embedding_integration_test.go)
- [integration_test.go](backend/internal/aisystem/integration_test.go)
- [job_versions_test.go](backend/internal/aisystem/job_versions_test.go)
- [lexical_parity_test.go](backend/internal/aisystem/lexical_parity_test.go)
- [migration_boundary_test.go](backend/internal/aisystem/migration_boundary_test.go)
- [migration_integration_test.go](backend/internal/aisystem/migration_integration_test.go)
- [model_errors_test.go](backend/internal/aisystem/model_errors_test.go)
- [overview_integration_test.go](backend/internal/aisystem/overview_integration_test.go)
- [parity_integration_test.go](backend/internal/aisystem/parity_integration_test.go)
- [projection_acceptance_test.go](backend/internal/aisystem/projection_acceptance_test.go)
- [projection_request_test.go](backend/internal/aisystem/projection_request_test.go)
- [publish_defense_test.go](backend/internal/aisystem/publish_defense_test.go)
- [query_parity_test.go](backend/internal/aisystem/query_parity_test.go)
- [query_vector_integration_test.go](backend/internal/aisystem/query_vector_integration_test.go)
- [real_models_test.go](backend/internal/aisystem/real_models_test.go)
- [receipt_replay_test.go](backend/internal/aisystem/receipt_replay_test.go)
- [retrieval_flow_test.go](backend/internal/aisystem/retrieval_flow_test.go)
- [summary_checkpoint_test.go](backend/internal/aisystem/summary_checkpoint_test.go)
- [summary_parity_test.go](backend/internal/aisystem/summary_parity_test.go)

### asynccontrol

- [boundaries_test.go](backend/internal/asynccontrol/boundaries_test.go)
- [direct_compare_test.go](backend/internal/asynccontrol/direct_compare_test.go)
- [direct_fault_integration_test.go](backend/internal/asynccontrol/direct_fault_integration_test.go)
- [direct_integration_test.go](backend/internal/asynccontrol/direct_integration_test.go)
- [handover_integration_test.go](backend/internal/asynccontrol/handover_integration_test.go)
- [integration_test.go](backend/internal/asynccontrol/integration_test.go)
- [model_test.go](backend/internal/asynccontrol/model_test.go)
- [runtime_integration_test.go](backend/internal/asynccontrol/runtime_integration_test.go)

### asyncjobs

- [ai_admin_integration_test.go](backend/internal/asyncjobs/ai_admin_integration_test.go)
- [ai_legacy_messages_test.go](backend/internal/asyncjobs/ai_legacy_messages_test.go)
- [committer_integration_test.go](backend/internal/asyncjobs/committer_integration_test.go)
- [direct_fault_integration_test.go](backend/internal/asyncjobs/direct_fault_integration_test.go)
- [direct_integration_test.go](backend/internal/asyncjobs/direct_integration_test.go)
- [import_integration_test.go](backend/internal/asyncjobs/import_integration_test.go)
- [maintenance_integration_test.go](backend/internal/asyncjobs/maintenance_integration_test.go)
- [receipt_replay_test.go](backend/internal/asyncjobs/receipt_replay_test.go)
- [storage_integration_test.go](backend/internal/asyncjobs/storage_integration_test.go)
- [upload_business_integration_test.go](backend/internal/asyncjobs/upload_business_integration_test.go)

### bootstrap

- [ai_command_test.go](backend/internal/bootstrap/ai_command_test.go)
- [ai_gateway_governance_test.go](backend/internal/bootstrap/ai_gateway_governance_test.go)
- [ai_online_integration_test.go](backend/internal/bootstrap/ai_online_integration_test.go)
- [ai_rpc_parity_test.go](backend/internal/bootstrap/ai_rpc_parity_test.go)
- [ai_scale_integration_test.go](backend/internal/bootstrap/ai_scale_integration_test.go)
- [ai_split_integration_test.go](backend/internal/bootstrap/ai_split_integration_test.go)
- [async_core_integration_test.go](backend/internal/bootstrap/async_core_integration_test.go)
- [async_integration_test.go](backend/internal/bootstrap/async_integration_test.go)
- [chain_whitebox_integration_test.go](backend/internal/bootstrap/chain_whitebox_integration_test.go)
- [worker_test.go](backend/internal/bootstrap/worker_test.go)

### core

- [service_test.go](backend/internal/core/service_test.go)

### drive

- [event_history_test.go](backend/internal/drive/event_history_test.go)
- [files_preview_test.go](backend/internal/drive/files_preview_test.go)
- [files_test.go](backend/internal/drive/files_test.go)
- [service_cache_test.go](backend/internal/drive/service_cache_test.go)
- [service_delete_test.go](backend/internal/drive/service_delete_test.go)
- [service_move_test.go](backend/internal/drive/service_move_test.go)
- [service_page_test.go](backend/internal/drive/service_page_test.go)

### eventcontract

- [contract_test.go](backend/internal/eventcontract/contract_test.go)

### identity

- [http_test.go](backend/internal/identity/http_test.go)
- [service_test.go](backend/internal/identity/service_test.go)

### media

- [integration_test.go](backend/internal/media/integration_test.go)
- [service_test.go](backend/internal/media/service_test.go)
- [variant_race_test.go](backend/internal/media/variant_race_test.go)

### objectstore

- [service_test.go](backend/internal/objectstore/service_test.go)

### outbox

- [compatibility_test.go](backend/internal/outbox/compatibility_test.go)
- [consumption_test.go](backend/internal/outbox/consumption_test.go)
- [dispatcher_integration_test.go](backend/internal/outbox/dispatcher_integration_test.go)
- [dispatcher_test.go](backend/internal/outbox/dispatcher_test.go)
- [execution_recovery_test.go](backend/internal/outbox/execution_recovery_test.go)
- [isolated_test.go](backend/internal/outbox/isolated_test.go)
- [rabbitmq_regression_test.go](backend/internal/outbox/rabbitmq_regression_test.go)
- [routes_test.go](backend/internal/outbox/routes_test.go)

### ownerepoch

- [epoch_test.go](backend/internal/ownerepoch/epoch_test.go)

### platform

- [breaker/breaker_test.go](backend/internal/platform/breaker/breaker_test.go)
- [cache/embedding_test.go](backend/internal/platform/cache/embedding_test.go)
- [cache/json_integration_test.go](backend/internal/platform/cache/json_integration_test.go)
- [cache/json_test.go](backend/internal/platform/cache/json_test.go)
- [config/ai_split_test.go](backend/internal/platform/config/ai_split_test.go)
- [config/config_test.go](backend/internal/platform/config/config_test.go)
- [dblock/redis_test.go](backend/internal/platform/dblock/redis_test.go)
- [dbmetrics/backlog_test.go](backend/internal/platform/dbmetrics/backlog_test.go)
- [dependencies/ai_test.go](backend/internal/platform/dependencies/ai_test.go)
- [grpcx/ask_budget_test.go](backend/internal/platform/grpcx/ask_budget_test.go)
- [grpcx/metadata_test.go](backend/internal/platform/grpcx/metadata_test.go)
- [health/health_test.go](backend/internal/platform/health/health_test.go)
- [httpapi/router_test.go](backend/internal/platform/httpapi/router_test.go)
- [registry/resolver_test.go](backend/internal/platform/registry/resolver_test.go)
- [serviceauth/auth_test.go](backend/internal/platform/serviceauth/auth_test.go)
- [serviceauth/deployed_tls_test.go](backend/internal/platform/serviceauth/deployed_tls_test.go)
- [serviceauth/transport_test.go](backend/internal/platform/serviceauth/transport_test.go)
- [storageurl/presigner_test.go](backend/internal/platform/storageurl/presigner_test.go)
- [worker/metrics_test.go](backend/internal/platform/worker/metrics_test.go)
- [worker/role_test.go](backend/internal/platform/worker/role_test.go)

### recovery

- [reconciler_test.go](backend/internal/recovery/reconciler_test.go)
- [retry_test.go](backend/internal/recovery/retry_test.go)

### search

- [chinese_integration_test.go](backend/internal/search/chinese_integration_test.go)
- [external_fencing_integration_test.go](backend/internal/search/external_fencing_integration_test.go)
- [external_integration_test.go](backend/internal/search/external_integration_test.go)
- [external_test.go](backend/internal/search/external_test.go)
- [gc_fencing_test.go](backend/internal/search/gc_fencing_test.go)
- [index_test.go](backend/internal/search/index_test.go)
- [projector_failure_test.go](backend/internal/search/projector_failure_test.go)
- [sync_external_integration_test.go](backend/internal/search/sync_external_integration_test.go)
- [sync_test.go](backend/internal/search/sync_test.go)

### sharing

- [http_test.go](backend/internal/sharing/http_test.go)
- [lifecycle_concurrency_test.go](backend/internal/sharing/lifecycle_concurrency_test.go)
- [management_test.go](backend/internal/sharing/management_test.go)
- [service_concurrency_test.go](backend/internal/sharing/service_concurrency_test.go)
- [source_deletion_test.go](backend/internal/sharing/source_deletion_test.go)

### storageops

- [operations_test.go](backend/internal/storageops/operations_test.go)
- [retry_test.go](backend/internal/storageops/retry_test.go)

### taskqueue

- [hardening_test.go](backend/internal/taskqueue/hardening_test.go)
- [rabbitmq_integration_test.go](backend/internal/taskqueue/rabbitmq_integration_test.go)
- [store_test.go](backend/internal/taskqueue/store_test.go)
- [taskqueue_test.go](backend/internal/taskqueue/taskqueue_test.go)

### textsearch

- [lexical_test.go](backend/internal/textsearch/lexical_test.go)
- [postgres_integration_test.go](backend/internal/textsearch/postgres_integration_test.go)

### upload

- [canonical_cleanup_test.go](backend/internal/upload/canonical_cleanup_test.go)
- [distributed_audit_test.go](backend/internal/upload/distributed_audit_test.go)
- [minio_integration_test.go](backend/internal/upload/minio_integration_test.go)
- [model_test.go](backend/internal/upload/model_test.go)
- [parts_test.go](backend/internal/upload/parts_test.go)
- [polling_test.go](backend/internal/upload/polling_test.go)
- [retry_cleanup_test.go](backend/internal/upload/retry_cleanup_test.go)
- [service_concurrency_test.go](backend/internal/upload/service_concurrency_test.go)
- [session_fence_integration_test.go](backend/internal/upload/session_fence_integration_test.go)
- [session_http_integration_test.go](backend/internal/upload/session_http_integration_test.go)
- [tasks_test.go](backend/internal/upload/tasks_test.go)

### workflow

- [service_test.go](backend/internal/workflow/service_test.go)

### 前端与 Python

- [web/src/App.test.js](web/src/App.test.js)
- [web/src/components/AIIndexModal.test.js](web/src/components/AIIndexModal.test.js)
- [web/src/components/AskFilePicker.test.js](web/src/components/AskFilePicker.test.js)
- [web/src/components/FileSummaryModal.test.js](web/src/components/FileSummaryModal.test.js)
- [web/src/components/IMEInput.test.js](web/src/components/IMEInput.test.js)
- [web/src/components/ImportShareModal.test.js](web/src/components/ImportShareModal.test.js)
- [web/src/components/MoveFileModal.test.js](web/src/components/MoveFileModal.test.js)
- [web/src/components/SearchResultModal.test.js](web/src/components/SearchResultModal.test.js)
- [web/src/components/ShareModal.test.js](web/src/components/ShareModal.test.js)
- [web/src/components/design/ProductUI.test.js](web/src/components/design/ProductUI.test.js)
- [web/src/contexts/AuthContext.test.js](web/src/contexts/AuthContext.test.js)
- [web/src/contexts/TransferContext.test.js](web/src/contexts/TransferContext.test.js)
- [web/src/pages/AIAsk.test.js](web/src/pages/AIAsk.test.js)
- [web/src/pages/AIWorkspace.test.js](web/src/pages/AIWorkspace.test.js)
- [web/src/pages/Drive.test.js](web/src/pages/Drive.test.js)
- [web/src/pages/Shares.test.js](web/src/pages/Shares.test.js)
- [web/src/services/ai.test.js](web/src/services/ai.test.js)
- [web/src/services/api.test.js](web/src/services/api.test.js)
- [web/src/services/drive.test.js](web/src/services/drive.test.js)
- [web/src/services/multipartUpload.test.js](web/src/services/multipartUpload.test.js)
- [web/src/services/uploadSpeed.test.js](web/src/services/uploadSpeed.test.js)
- [web/src/utils/download.test.js](web/src/utils/download.test.js)
- [web/src/utils/fileCapabilities.test.js](web/src/utils/fileCapabilities.test.js)
- [backend/parser_worker/test_parsers.py](backend/parser_worker/test_parsers.py)

### TEST_* 开关与依赖键（仅键名）

- `TEST_AI_ASYNC_FAULTS`：[ai_split_integration_test.go](backend/internal/bootstrap/ai_split_integration_test.go)
- `TEST_AI_BROWSER_READY_FILE`：[ai_split_integration_test.go](backend/internal/bootstrap/ai_split_integration_test.go)
- `TEST_AI_BROWSER_WEB_ROOT`：[ai_split_integration_test.go](backend/internal/bootstrap/ai_split_integration_test.go)
- `TEST_AI_MTLS_CORE_CONTAINER`：[transport_test.go](backend/internal/platform/serviceauth/transport_test.go)
- `TEST_AI_ONLINE`：[ai_scale_integration_test.go](backend/internal/bootstrap/ai_scale_integration_test.go), [ai_split_integration_test.go](backend/internal/bootstrap/ai_split_integration_test.go)
- `TEST_AI_POSTGRES_DSN`：[crash_process_test.go](backend/internal/aisystem/crash_process_test.go), [direct_capabilities_test.go](backend/internal/aisystem/direct_capabilities_test.go), [direct_fault_integration_test.go](backend/internal/aisystem/direct_fault_integration_test.go) 等
- `TEST_AI_PROTOCOL_VERSION`：[ai_scale_integration_test.go](backend/internal/bootstrap/ai_scale_integration_test.go), [ai_split_integration_test.go](backend/internal/bootstrap/ai_split_integration_test.go)
- `TEST_AI_SCALE`：[ai_scale_integration_test.go](backend/internal/bootstrap/ai_scale_integration_test.go), [ai_split_integration_test.go](backend/internal/bootstrap/ai_split_integration_test.go)
- `TEST_AI_SPLIT`：[ai_split_integration_test.go](backend/internal/bootstrap/ai_split_integration_test.go)
- `TEST_ASYNC_CORE`：[async_core_integration_test.go](backend/internal/bootstrap/async_core_integration_test.go)
- `TEST_ASYNC_PROTOCOL_VERSION`：[async_core_integration_test.go](backend/internal/bootstrap/async_core_integration_test.go)
- `TEST_CHAIN_WHITEBOX`：[chain_whitebox_integration_test.go](backend/internal/bootstrap/chain_whitebox_integration_test.go)
- `TEST_CHINESE_PARSER_WORKER`：[chinese_pipeline_integration_test.go](backend/internal/ai/chinese_pipeline_integration_test.go)
- `TEST_CONTROL_POSTGRES_DSN`：[ack_process_test.go](backend/internal/aisystem/ack_process_test.go), [direct_fault_integration_test.go](backend/internal/aisystem/direct_fault_integration_test.go), [integration_test.go](backend/internal/aisystem/integration_test.go) 等
- `TEST_ETCD_ENDPOINT`：[ai_split_integration_test.go](backend/internal/bootstrap/ai_split_integration_test.go)
- `TEST_MINIO_ACCESS_KEY`：[storage_integration_test.go](backend/internal/asyncjobs/storage_integration_test.go), [ai_split_integration_test.go](backend/internal/bootstrap/ai_split_integration_test.go), [async_core_integration_test.go](backend/internal/bootstrap/async_core_integration_test.go) 等
- `TEST_MINIO_ENDPOINT`：[storage_integration_test.go](backend/internal/asyncjobs/storage_integration_test.go), [ai_split_integration_test.go](backend/internal/bootstrap/ai_split_integration_test.go), [async_core_integration_test.go](backend/internal/bootstrap/async_core_integration_test.go) 等
- `TEST_MINIO_SECRET_KEY`：[storage_integration_test.go](backend/internal/asyncjobs/storage_integration_test.go), [ai_split_integration_test.go](backend/internal/bootstrap/ai_split_integration_test.go), [async_core_integration_test.go](backend/internal/bootstrap/async_core_integration_test.go) 等
- `TEST_PG_DIRECT_COMPARE`：[direct_compare_test.go](backend/internal/aisystem/direct_compare_test.go), [direct_compare_test.go](backend/internal/asynccontrol/direct_compare_test.go)
- `TEST_POSTGRES_DSN`：[chinese_pipeline_integration_test.go](backend/internal/ai/chinese_pipeline_integration_test.go), [service_lease_test.go](backend/internal/ai/service_lease_test.go), [service_version_test.go](backend/internal/ai/service_version_test.go) 等
- `TEST_POSTGRES_READONLY_DSN`：[ai_split_integration_test.go](backend/internal/bootstrap/ai_split_integration_test.go), [async_core_integration_test.go](backend/internal/bootstrap/async_core_integration_test.go)
- `TEST_RABBITMQ_CONTAINER`：[rabbitmq_integration_test.go](backend/internal/taskqueue/rabbitmq_integration_test.go)
- `TEST_RABBITMQ_MANAGEMENT_URL`：[ai_legacy_messages_test.go](backend/internal/asyncjobs/ai_legacy_messages_test.go), [ai_split_integration_test.go](backend/internal/bootstrap/ai_split_integration_test.go), [async_integration_test.go](backend/internal/bootstrap/async_integration_test.go) 等
- `TEST_RABBITMQ_URL`：[ack_process_test.go](backend/internal/aisystem/ack_process_test.go), [direct_fault_integration_test.go](backend/internal/asynccontrol/direct_fault_integration_test.go), [runtime_integration_test.go](backend/internal/asynccontrol/runtime_integration_test.go) 等
- `TEST_REAL_AI_CONFIG`：[real_models_test.go](backend/internal/aisystem/real_models_test.go)
- `TEST_REAL_VISION_MODEL`：[real_models_test.go](backend/internal/aisystem/real_models_test.go)
- `TEST_REDIS_ADDR`：[parity_integration_test.go](backend/internal/aisystem/parity_integration_test.go), [ai_gateway_governance_test.go](backend/internal/bootstrap/ai_gateway_governance_test.go), [json_integration_test.go](backend/internal/platform/cache/json_integration_test.go)
- `TEST_REDIS_FAULTS`：[json_integration_test.go](backend/internal/platform/cache/json_integration_test.go)
- `TEST_SEARCH_ES_ENDPOINT`：[chinese_pipeline_integration_test.go](backend/internal/ai/chinese_pipeline_integration_test.go), [chunk_boundary_test.go](backend/internal/aisystem/chunk_boundary_test.go), [projection_acceptance_test.go](backend/internal/aisystem/projection_acceptance_test.go) 等
- `TEST_SEARCH_ES_PASSWORD`：[ai_split_integration_test.go](backend/internal/bootstrap/ai_split_integration_test.go)
- `TEST_SEARCH_ES_USERNAME`：[ai_split_integration_test.go](backend/internal/bootstrap/ai_split_integration_test.go)
- `TEST_SEARCH_QDRANT_API_KEY`：[ai_split_integration_test.go](backend/internal/bootstrap/ai_split_integration_test.go)
- `TEST_SEARCH_QDRANT_ENDPOINT`：[projection_acceptance_test.go](backend/internal/aisystem/projection_acceptance_test.go), [query_parity_test.go](backend/internal/aisystem/query_parity_test.go), [ai_split_integration_test.go](backend/internal/bootstrap/ai_split_integration_test.go) 等
- `TEST_STABILITY_DURATION`：[rabbitmq_integration_test.go](backend/internal/taskqueue/rabbitmq_integration_test.go)
