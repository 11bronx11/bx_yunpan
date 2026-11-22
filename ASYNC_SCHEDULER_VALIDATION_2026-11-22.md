# Async 调度及异步系统回归验证（2026-11-22）

状态：功能回归、构建、vet、race 检查均完成。已执行的范围内未发现调度或领域实现回归；发现并修正了端到端测试夹具与当前接口/启动链不一致的问题。

## 验证对象与代码改动

验证当前未提交工作区中的调度优化：scheduler 主租约与 token fencing、独立发布/恢复循环、v2/v3 发布资格检查、v3 分类恢复及轮转、恢复间隔/批量配置、控制迁移 000007。

本轮新增 `backend/internal/asynccontrol/scheduler_regression_test.go`，包含四组边界测试（8 个父/子测试事件）：

- v2/v3 发布被阻塞时，恢复仍推进，过期任务不消耗执行或发布预算。
- v2/v3 主租约过期、尚无接管者时，旧 token、空 token 和多个 token 都不能改变任务。
- 四类恢复任务同时积压时，每轮遵守批量上限，四轮内每类均得到处理。
- 一类恢复事务失败时，该类回滚，先前已提交的类别保持正确，后续扫描可以继续收敛。

修正三个已有端到端测试文件：`ai_split_integration_test.go`、`ai_online_integration_test.go`、`chain_whitebox_integration_test.go`。夹具补齐独立 AI 缓存事件读取账号，只授予对应 outbox 的 SELECT；适配已有 mutation 响应封装、幂等键、If-Match、删除状态码和字符串版本号。业务断库测试改为暂停摘要消费者、等待任务入队、切断业务连接后启动消费者，避免整表锁阻塞其他 AI 工作。

本轮未修改调度或领域实现、迁移、部署配置、前端。进入任务前已有的工作区改动保持原状；调度实现的前后 SHA-256 一致。

## 环境与隔离

- Go 1.25.13，Linux ARM64；限制构建并发，使用本轮独立 Go 缓存。
- 新建专用 PostgreSQL 17、RabbitMQ 4.1、MinIO、Redis 8.10、etcd 3.6.6、Elasticsearch 8.19、Qdrant 1.15.5 测试容器；连接仅绑定 loopback。
- 三个专用数据库使用实际 migrate 命令升级：业务 39、控制 7、AI 13，均 `dirty=false`。三个库位于同一测试 PG 实例，不代表实例资源隔离。
- 关闭会话只读设置后，专用业务 reader 的 SELECT 成功，INSERT/UPDATE/DELETE/DDL 仍被数据库权限拒绝。
- 集成夹具继续使用独立 schema、vhost、bucket、投影命名空间；未将测试连接指向开发数据库。
- AI 模型使用 fake provider；parser、PG、MQ、MinIO、etcd、ES、Qdrant 为实际依赖。

## 已执行结果

计数使用 Go JSON 的父测试和子测试事件，不能理解为互不重叠的业务场景数。不同轮次不累加。

| 检查 | 实际结果 |
| --- | --- |
| 初始调度与配置测试 | 147 pass、1 skip |
| 新增调度边界测试 | 8 pass、0 skip |
| v2/v3 核心真实依赖 smoke | 2 pass、0 skip |
| 修正后完整 bootstrap 包 | 109 pass、0 skip，退出码 0 |
| 后端各包最后一次完整执行 | 46 个测试包通过，1223 pass、8 skip；另 41 个包无测试文件 |
| `go build -p=1 ./cmd/...` | 通过，31 个命令入口，退出码 0 |
| `go vet -p=1 ./...` | 通过，退出码 0 |
| Python parser unittest | 17 tests，OK |
| 调度并发边界 `-race -count=10` | 110 pass、0 skip，退出码 0，无竞态报告 |
| 异步相关六模块 `-race` | 328 pass、4 skip，六包通过，退出码 0，无竞态报告 |
| Compose config 与模板键检查 | 通过；两份 env 模板均为 286 个键，恢复配置均存在 |
| `git diff --check` 与新增/修改测试的 gofmt | 通过 |

全量结果的汇总方式：`backend-all-final.log` 中其他 45 个测试包通过，bootstrap 有三项旧夹具失败；修正后完整重跑 bootstrap 得到 109 pass。`latest-per-package.json` 使用每个包最后一次完整执行结果，保留所有原始退出码，没有把先前失败的全量命令改记为成功。

实际开启的集成开关包括 `TEST_ASYNC_CORE=true`、`TEST_AI_SPLIT=true`、`TEST_AI_ONLINE=true`、`TEST_CHAIN_WHITEBOX=true`、`TEST_REDIS_FAULTS=1`、`TEST_CHINESE_PARSER_WORKER=1`、专用 `TEST_RABBITMQ_CONTAINER`、`TEST_STABILITY_DURATION=10s`。

race 六模块为 `asynccontrol`、`asyncjobs`、`aisystem`、`cachejobs`、`readcache`、`readversions`。race 执行使用专用数据库及真实 MQ/存储/搜索连接，未开启 bootstrap 整包的 race；bootstrap 完整包以普通模式运行。MQ 的 10 秒稳定性用例实际确认并消费 484 条消息、6 个队列、重复数 0，不作为容量结果。

## 调度与执行覆盖

- 主备调度接管、旧主拒绝、发布/恢复互相独立、跳过锁定任务、续租后的任务不被旧快照误恢复。
- v2/v3 的期限、执行次数、发布次数、提交预算、最终回执检查、异常缺失期限、已领取回执检查、确认通知不重复投递。
- 恢复批量限制、四类异常轮转、事务回滚、控制迁移 000007 down/up 后任务仍可执行。
- 重复通知、发布确认丢失、执行/发布 token、generation、不可变 checkpoint、领域提交成功但控制回报失败后的回执重放。
- 控制连接中断、普通连接池耗尽、独立关键池、MQ 断连/重连/重启、死信恢复、进程终止后重新投递、有限重试预算及历史导入/交接。
- 真实 HTTP 分片上传、合并/哈希校验、安全世代复制、下载 SHA、缩略图、暂存清理、取消/到期、分享导入、引用计数、配额、对象 GC；扩展覆盖真实三分片乱序上传与请求重放。
- v2/v3 AI source/text/vector/summary、独立 ES/Qdrant 投影、Search/Ask、引用证据、摘要作业、双 query 副本、外部投影故障回退、并发改名/移动/删除时的授权校验。
- AI PG 断连时核心上传继续，恢复后原 AI 任务保持身份与预算；业务 PG 断连时，已入队 AI 摘要在 AI PG 独立发布一个回执，业务作业完成命令恢复后继续提交。
- 数据库白盒核对对象引用、配额占用、终态预留、AI active pointer、片段/向量数量与投影完成数量。

## 索引执行计划

在独立 schema 中构造 30,000 条 v3 任务，执行实际发布谓词及四类恢复谓词的 `EXPLAIN (ANALYZE, BUFFERS)`，保留默认优化器设置。

| 查询 | 实际使用索引 | 本次执行耗时 |
| --- | --- | --- |
| 按队列领取发布 | `tasks_v3_publish_due` | 0.634 ms |
| 过期执行租约 | `tasks_v3_running` | 0.240 ms |
| 执行期限到期 | `tasks_v3_execute_deadline` | 0.247 ms |
| 回执检查到期/异常 | `tasks_v3_receipt_deadline` | 0.167 ms |
| 次数或发布预算耗尽 | `tasks_v3_exhausted_budget` | 0.167 ms |

五条查询均未出现 Seq Scan。以上只证明这组数据下索引被实际采用；没有进行旧实现对比，不据此宣称加速比例或生产容量。

## 失败记录与修正

先前失败日志均保留在原始证据目录：

1. 默认 Go 缓存引用已缺失文件，改用本轮独立缓存后完成构建和验证，未清理已有缓存。
2. 第一次全量遇到 AI 夹具缺少显式只读 DSN、旧 mutation 响应取值；已修正夹具。
3. Docker 动态 MQ 端口在重启后改变，重启用例随后访问旧端口失败；专用 MQ 改为固定 loopback 端口后，重启和消息保留用例通过。
4. 扩展夹具仍按数值判断分享版本、以整张摘要表作故障屏障；改为字符串版本断言及暂停单个消费者后，定向验证和完整 bootstrap 重跑通过。
5. 一次定向复验与 MQ 重启用例重叠，出现测试 vhost 不可用；在重启用例结束后重新验证通过。

上述修正未通过跳过失败场景降低验证范围。

## 跳过及验证边界

8 个跳过事件：两个需要独占 PG 和 `pg_stat_statements` 的读写对比基准；两个需要真实模型配置的图片模型测试；四个仅供父测试拉起的 subprocess helper。真实依赖核心 smoke、AI 链路、MQ 重启和 Redis 故障用例实际执行。

这是单机隔离回归。未验证真实模型质量、跨主机网络分区、数据库故障切换、生产容量或长时间 soak。10 秒 MQ 稳定性用例只记为短时回归证据。本轮未部署、未修改 `deploy/.env`，未升级开发/业务运行库。

验证结束后停止本轮创建的专用测试容器，保留容器、PG 数据、首个 MinIO 容器数据、独立构建缓存和原始日志。后续 MinIO 使用的专用 tmpfs 随容器停止释放，其中只有本轮测试对象。未执行 prune、purge、删卷或已有资源清理；原来运行的三个业务 PG 容器仍运行。

## 原始证据

目录：`artifacts/async-scheduler-validation-20261122/`，被 gitignore 忽略。目录权限 0700，私有连接配置权限 0600；不要公开私有配置和可能携带测试凭据的完整日志。

- `latest-per-package.json`：各包最后一次完整执行汇总和来源。
- `bootstrap-final.json/.log`：修正夹具后完整端到端包。
- `backend-all.json/.log`、`backend-all-final.json/.log`：保留两轮原始全量结果及失败记录。
- `scheduler-baseline.*`、`scheduler-extra.*`：初始和新增调度验证。
- `scheduler-race-repeat.*`：调度并发边界连续十轮 race 验证。
- `race-async.*`：异步相关六模块 race 结果。
- `core-e2e-isolated.*`、`ai-failure-isolation-final.*`：真实依赖链路与断库验证。
- `query-plans.json`、`query-plan-summary.json`：执行计划及索引。
- `migrations.log`、`reader-permissions.json`、`configuration-validation.json`：迁移、权限及配置检查。
- `build-all.*`、`vet-all.*`、`parser.*`：构建、静态检查及解析器结果。
- `verified-source-sha256.json`、`initial-sha256.json`：验证代码快照及调度实现未被修改的证据。
- `runtime-final.json`：测试容器停止状态及原有运行容器状态。
