# 缓存升级独立验证（2026-11-22）

验证基线：`a5fed1c`；本文件属于升级后的独立复核，历史实施记录见 `CLIENT_CACHE_REDIS_ETAG_EXECUTION_2026-11-21.md`。

## 本轮范围与执行约束

- 检查客户端仓库、IndexedDB、会话/epoch 屏障，以及 PG 版本、Redis 证据、304、异步投影的实现。
- 在专用测试数据库运行真实 PG/Redis/MQ/MinIO 集成回归、必要的 race 检查及前端回归。
- 增补可重复复现的缓存/一致性回归，先记录失败，再修复并复验。
- 浏览器 E2E 覆盖跨标签写后刷新、分页、重载持久缓存、离线恢复、权限/删除、媒体及账号隔离。
- 手动注入 Redis 不可用/旧证据/丢 key、投影 worker 暂停、MQ 不可用等故障，同时核对 HTTP、PG、Redis 与任务回执。
- 保留已有开发环境、`.env`、原测试数据和卷。初期根分区空间不足，使用旧专用 PG 卷的只读克隆及内存盘承载运行数据、日志和临时构建；用户补足磁盘空间后，本轮二进制及最终证据保存到磁盘。未清理用户文件。

## 已复现并修复的问题

以下 9 项均先增加失败回归，再修复；跨标签页通知问题另由真实浏览器复现。

1. IndexedDB 写入只检查账号 fence，旧标签页能覆盖同 epoch 的较新目录 manifest；改为在同一读写事务内比较 bigint 字符串 revision。
2. 晚到的 IndexedDB 写入能越过持久 mutation floor；持久写现在同时校验相同 epoch/scope 的下界。
3. 保存 AI floor 会清掉 core floor，反向亦然；floor 保留集合改为完整的 epoch+scope。
4. 并发冷读最初都未携带 epoch，晚到的旧响应能替换先确定的当前 epoch；现在拒绝这种跨 epoch 晚响应。
5. 已失效请求晚到的 403/404 能清掉新版内存和持久缓存；错误处理现在先检查请求屏障。
6. 分享自然到期不推进业务 revision，旧分页仍被并入新表示；manifest 现在同时绑定 temporal revision。
7. epoch 换代后数字 revision 被复用时，Drive 仍保留旧界面；显示身份现在包含 epoch。
8. 同次 mutation 逐 scope 通知，目录订阅者立刻刷新后又被 tree 失效取消；现在先完成全部失效，再通知订阅者。
9. 已加载多页后重新校验首屏，onStored 会覆盖后续页且丢失继续翻页入口；相同 snapshot 的存量首屏不再覆盖已显示分页。

新增回归：`web/src/cache/database.test.js`、`repository.test.js`、`web/src/pages/Drive.test.js`，以及 `backend/internal/readcache/fault_regression_test.go` 中真实 Redis 错位/恢复证据与 HTTP 下界/主体隔离用例。既有 AskFilePicker 测试改为等待 Alert 动画完成后断言可见，未改变产品行为。

## 结果登记

以下为本轮实际执行结果，历史通过记录不计作本轮证据。Go 数量包含具名子测试；跳过的可选用例未计入通过数。

| 项目 | 状态 |
| --- | --- |
| 逻辑复核与新增回归 | 上述 9 项均先复现，再修复并通过回归；跨标签通知及分页另有真实浏览器复验 |
| Go/真实依赖回归与 race | 全量 1,017 pass / 28 skip；7 个相关包 race 138 pass；新增 readcache race 18 pass；vet 与 13 个运行角色构建通过 |
| Jest/lint/build | 最终全量27集、234项通过；lint通过；生产构建 `main.761c894b.js` 通过 |
| 浏览器 E2E | 当前最终构建13个场景全部通过，page errors为空；请求实际覆盖200/304/409/404 |
| 手动故障与 PG/Redis 观测 | 最终9项通过；包括MQ应用重启、真实disable/rotate/enable；最终数据库审计通过 |

本轮证据目录：`artifacts/client-cache-validation-20261122/`。运行夹具含凭证，仅保留本地且不得打印或提交。单机验证不等同生产容量、HA、真实 PITR 或真实模型验证。

## 已取得的现场证据

- 克隆库实际迁移版本为业务39、控制6、AI13，均非 dirty。新测试账号的 folder/owner 版本缺失及状态不匹配为0；PG `max_connections=60`。
- 两个真实 API 副本交替20次条件读取均304、body为空；按静态 children 路由计量的请求业务 SQL 增量均为0。
- Redis 丢 key、坏 JSON 均先200权威读取，再恢复304。暂停 Redis 时业务写成功，3次读取均200且含已提交新目录；PG mutation receipt恰好1条。
- 恢复旧Redis证据后，同 epoch 的写后下界仍返回200新内容。暂停的 cache-worker恢复后，控制任务 `done:succeeded`、源域投影回执 `core|succeeded`，PG/Redis/HTTP revision一致。
- 暂停 Redis 并用独立连接锁住专用PG的 folders 表，8个不同表示并发回源实际为1个200、7个503；503带 `Retry-After: 1`，没有304。
- 使用 `rabbitmqctl stop_app/start_app` 注入专用broker应用停机，保持网络端口与数据，业务写及API readiness成功、Outbox持久化，恢复后投影 `done:succeeded`。这是broker应用故障，未将随机端口变化当成产品故障。
- 真实管理工具执行 core `disable → rotate → enable`，两次各等待23秒让旧控制租约及在途请求退出；旧epoch的最大bigint下界未污染新epoch，随后重新恢复304。
- 浏览器13场景：跨标签刷新、IDB重载304、离线/恢复、提交响应丢失、55条唯一分页/旧游标409重启、真实文本上传、fake AI概览200→304、下载hash、PNG/CacheStorage重载、自然分享到期、删除404及持久撤销、跨标签退出、账号切换。最终记录40次200、27次304、1次409和2次404；这些是场景请求记录，不是性能对照。
- 最终PG审计仅检查本轮 `cache-review-*`、`cache-fault-*`、`cache-other-*` 账号：folder版本/owner版本/media版本、对象引用和同owner同目录名称检查均为0异常；7个实际创建的multipart会话均completed。346个新core/AI缓存任务全部 `done:succeeded`，每个task的源域回执与input digest/source/outcome匹配。测试期间的PNG内容重复拒绝未被算作已完成上传。
- 最后抽查的目录 PG/HTTP/Redis revision均为7，HTTP与PG条目集合均为4项且一致；实际连接34条、实例上限60。此单次读数不代表连接压力测试。

早期失败未计作通过：初次全量触发测试MQ磁盘告警；容器重启曾改变Docker随机宿主端口；并行重构建时内存不足及部分Jest超时。修复前回归、初次Go全量和前端失败日志保留；部分运行器故障的原始输出在本轮会话中。修正环境后重跑，实际通过结果以上述有效日志及最后结果文件为准。

## 可复查证据与运行边界

| 最终文件（位于证据目录的 `runtime/`） | 内容 |
| --- | --- |
| `backend-full-memory-mq.log` | Go1.25.13、真实专库/Redis/MQ/MinIO下全量JSON测试事件 |
| `backend-race.log` / `backend-new-regressions-race.log` | 聚焦race及新增真实Redis/HTTP回归 |
| `backend-vet.log` / `stage-build.log` | vet及13个当前运行角色的串行构建 |
| `frontend-full-complete.log` | 最终234项Jest全部通过（`--testTimeout=15000`） |
| `frontend-lint-final.log` / `frontend-build-complete.log` | 最终lint和生产构建 |
| `browser-results.json` / `browser-run.log` | 13项E2E及HTTP状态/epoch/revision，不含认证头 |
| `fault-results.json` / `fault-run-final.log` / `cache-admin.log` | 9项真实故障和管理切换证据 |
| `database-audit-final.json` | 版本、引用、会话、任务/回执及PG/Redis/HTTP交叉审计 |
| `*-before.log` | 新回归的修复前失败，包括通知批次与首屏重校验丢分页 |
| `final-runtime-state.json` | 最终测试进程状态与快照登记 |

测试代码入口在 `deploy/tests/client-cache-browser.cjs` 和 `deploy/tests/client-cache-faults.py`，使用说明见 `deploy/tests/README.md`。fixture和数据库/MQ/Redis快照包含秘密或用户数据，仅保留在被Git忽略的本地目录；不能打印、提交或附进PR。

本轮未修改或迁移现有开发/部署库，未修改 `deploy/.env`，未发布应用镜像或激活现有环境。专用PG为同一实例内的三个独立数据库；AI使用fake provider，未启动真实ES/Qdrant。Go全量中的真实模型、外部搜索、可选split/core全链路及专项容量开关仍有skip，详细以JSON事件为准。这里验证的是缓存逻辑、有限并发和可恢复故障；不宣称生产容量、跨主机HA、真实PITR或所有可选依赖均已验证。

收尾：本轮API、worker、parser、代理、Redis和专用PG/MQ/MinIO均已正常停止。原容器及卷未删除；内存盘PG、MQ、Redis在停止前分别保存了逻辑SQL、broker应用数据tar和RDB，位于本轮 `private-backups/`（0700目录，快照0600）。`runtime/` 已从内存盘链接转为磁盘上的证据副本，包含最终前端构建、日志和私有夹具；Go二进制保留于本轮 `bins/`。既有三个开发PG容器保持运行。更早任务的原卷和内存盘文件未清理。
