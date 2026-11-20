# v3 实际切换与验收（2026-11-20，UTC）

结论：**v3 已实际切换，定向 E2E 和最终数据收敛通过；完整浸泡的稳定性未通过。** 第二轮 600 秒负载中出现 4 次不调用模型的 AI 文件列表查询超时，不能计入允许的模型网络/余额失败。运行环境继续保持 v3；本次不出具整体验收通过结论。

## 本次范围

沿用实际 `bx-yunpan` 栈及存量业务/控制/AI 数据、RabbitMQ、MinIO、parser、ES、Qdrant 和真实模型。减少注册、分享、浏览器、目录 CRUD 等既有覆盖，重点核对 v2→v3 交接、稳定领域回执、完成后继、摘要专用节点、重复通知与失败收尾。本次切换执行协议，不执行控制/AI contract 归档；旧兼容表和历史证据保留。

开始时 24 个原有运行服务均已停止。先恢复基础设施，应用写者保持停止；三库备份写入私有 artifacts，未清理任何已有容器、卷、库、bucket、队列或用户数据。已有两个项目索引文档保留。运行镜像沿用此前已验收镜像，包括失败意图修复后的四个核心 worker；未将后来 sharing/UI 源码变更混入部署。

## 交接与实际配置

- 配置从 `ASYNC_PROTOCOL_VERSION=2` 切为 3；新前缀 `bx.async.v3`，真实旧前缀 `bx.async.v2`。`.env` 中原来遗留的 v1 前缀已纠正。三库迁移仍为 37 / 6 / 12，dirty=false。
- 转移前没有有效执行/模块租约、未决已接纳结果、阻塞后继或未闭合作业 observer。1337 个旧结果全部已提交。
- 1907 个旧任务均有交接快照；转移后逐项核对任务身份、冻结输入及摘要、contract、已耗/最大尝试与投递/恢复/提交预算、deadline、result ID、not_before、outcome。终态保持，未为旧任务重置预算或期限。
- 50 个原摘要节点完整核验后转移，retained=0；118 个已有 AI 对象改为 writer_protocol=3。旧已提交结果保留。
- 为实测消息交接，在停写窗口向真实旧队列追加两条已终结任务的准确 v2 重复通知；均先落 `coordination_messages` transferred 凭证再 ACK，未 purge。
- 激活后 `control_settings.coordination_protocol=v3`，所有控制任务 protocol_version=3，已有 AI 对象 writer_protocol=3；所有在线 Go 角色使用协议 3 和新前缀。
- 真实事务探测确认：旧 v2 控制写者、旧 AI 写者均被数据库 trigger 拒绝，事务回滚。
- 后续存量保护审计：1337 条旧 results、489 条旧 AI artifact 全字段一致；50 个摘要节点的 node/task/input/data hash 逐项一致。101 个仍有引用的旧 AI 对象，其活跃 source/content/vector/summary 指针、内容身份不变。另 17 个不在活跃引用范围内的旧对象不以活跃指针不变为断言；到期的原有 GC 任务按正常策略执行。

交接发现一处实际部署问题：Compose 的 `ai-direct-admin` 继承空 `AI_MIGRATION_DSN`，首次摘要交接报 `explicit role DSN required`。已为该管理角色补齐与迁移角色一致的显式 DSN 来源，再从已落盘控制交接状态继续，未绕开核验。失败日志保留；修正后原有管理镜像不加临时 env/挂载也能正常 inspect。

## 切换后定向验证

真实 HTTP 七组 E2E 全部通过，343 次记录请求：

- 原 v2 文本下载 SHA-256 一致，旧 AI overview 可用、全文检索仍命中。
- 新上传 → direct create/complete/verify/canonical → entry/配额 → 缩略图，以及 AI source/text/vector/summary/ES/Qdrant 后继完成。
- hash 错误和取消释放预留；两轮各 4 个同 owner 同内容上传，各一个完成、三个失败，6 条 canonical 失败意图完整收尾。
- 停 upload-worker 后创建 4 个真实上传，每个追加 3 条 v3 重复通知及一条旧协议通知；启动后均完成。create attempts 均为 1，4 条旧协议通知均留隔离证据。
- 真实 fulltext/semantic/hybrid、带版本引用的 scoped Ask、幂等摘要重建和越权 job 404。重建 succeeded，summary 版本引用已返回，摘要写入专用节点。本轮模型错误为零。
- 16 个读循环共 80 次尖刺，全部 200；恢复请求与 4 个并行真实上传/下载通过。
- 新 v3 任务的领域回执与稳定 task/input/effect/outcome 身份一致，旧中间表与 AI 通用 artifact 的新任务行数为零。最终审计补齐 AI 子任务使用的复合对象身份，核对全部 content 和 projection 阶段。

另在专用业务/控制/AI 测试库执行 direct 专项回归：33 项 pass（含子测试及 2 个子进程 helper），3 项 skip，0 fail。包括核心/AI 的 SIGKILL 窗口、领域提交后控制断连、重试回执复用、单次最终只读回执核对、后继事务原子性、旧 seq/墓碑、交接预算和节点保留。隔离夹具的模型使用 fake；真实部署 E2E 使用实际模型。跳过的是两项可选读写对照微基准及需显式模型环境的图片专项，不计入通过。未重跑完整后端套件。

## 浸泡和最终收敛

首轮完整浸泡 UTC 21:24:11.056–21:34:11.294，600.239 秒，15127 次请求、14 次上传/下载、42 次目录写操作、两次会话轮换。HTTP 未预期错误为零，但 6 次全容器 `docker stats` 采样命令未完成，原始 runner 明确为 FAIL；后续独立数据收敛审计为 PASS。该轮完整结果和快照保存在 `live/first-soak-monitor-timeouts/`，不计为最终通过轮次。

采样改用 Docker 本机单次统计 API，6 路有界并发，24 个容器验证采样约 1.9 秒完成；保留采样失败即失败的判定。CPU 样本保存累计计数，内存、网络和 PID 保存单次值，不将其误写为逐秒 CPU 百分比。

从零重跑：UTC **21:36:18.210–21:46:37.181**，负载窗口 600 秒，包含在途请求收尾的总执行时间 **618.974 秒**。六个读循环分别 [3256, 3243, 3266, 3254, 3264, 3251] 次；共 **19856 次请求**，19 次真实上传/下载、57 次目录写操作、两次会话轮换。20 次资源采样全部成功，每次覆盖 24 个容器；浸泡期间无重启/OOM，最终全部 healthy。P95 118.09 ms、P99 455.97 ms；这些数值仅代表本机本轮混合负载，不能外推容量或直接作为 v2/v3 性能对照。

| 响应 | 数量 | 判定 |
|---|---:|---|
| 200 | 19730 | 正常 |
| 201 / 204 / 202 | 38 / 19 / 19 | 正常写入与异步接纳 |
| 409 ai.scope_changed | 34 | 并发写入导致授权快照变化，符合预期 |
| 503 service.overloaded | 12 | 有界准入，携带 Retry-After，符合预期 |
| **504 ai.query_timeout** | **4** | **未预期失败，runner 保持 FAIL** |

四次失败集中在 UTC 21:46:25，均为 `GET /api/v1/ai/files?limit=10`。AI gRPC `BatchCapabilities` 有约 9.8–10 秒超时；同一时段 API、core-internal、AI query、async-control 均出现慢 SQL。事后主机 load average 15.96 / 11.61 / 10.91，4 vCPU，CPU pressure avg60 43.06%；数据库事后没有持续锁等待。现有证据说明发生过同时段的整体执行延迟，**根因尚未确认**，不能直接认定由 v3 协议引起，也不能将该错误归为模型失败而豁免。未通过延长查询超时、忽略 504 或继续反复压测挑选成功结果来改判。

停止写入负载后，立即以同一账号做 6 并发、60 次 AI 文件列表请求，全部 200，P95 440.36 ms、最大 554.41 ms，表明已恢复。原始请求、20 组资源数据、相关服务错误窗口日志、事后数据库等待与恢复结果均保留。剩余工作是定位并消除该持续负载下的无模型查询超时，再重新验收稳定性。

最终数据核对为 **PASS**：

- 覆盖新 v3 owner/peer 和旧 v2 owner 拥有过的全部会话、entry、对象及关联任务；1543 条事件全部进入控制 inbox，无到期待处理/停止任务。
- **320 条新 v3 核心回执、59 条新 v3 AI 回执**均匹配稳定 task/input/effect/outcome；保留的 525 条核心、101 条 AI 旧结果回执在本批 owner 范围内仍一致。
- 新任务写入旧 results/executions/task_deliveries/task_continuations、AI 通用 artifact 的行数均为 0。全库旧控制表行数保持 results=1337、executions=1423、task_deliveries=1598、task_continuations=405；AI 后继由直接完成登记，作业 summary completion_refs 已核对。
- 终态上传的未完成 create/complete/canonical 意图为 0，预留为 0；quota occupied 与实际逻辑字节、对象引用、AI 活跃指针及投影数量一致。未来 expiry/sweep/延迟 GC 按配置保留。
- MinIO **126 个对象、23076553 字节**大小和 SHA-256 一致，staging/multipart 均为 0；6 个失败 canonical 的准确私有前缀下无残留字节，清理操作成功。
- ES 7 个活跃子片、Qdrant 7 个向量与 PG 版本/内容一致；v3 12 个队列无积压，工作消费者存在。全库两条验收前的历史引用异常身份未变，未修改。
- 最终配置一致性检查通过，在线 Go 角色保持协议 3、新队列前缀；未做 contract 收缩归档。

## 证据

独立目录 `artifacts/v3-cutover-20261120/`：总结果 `acceptance-summary.json`（`PARTIAL_PASS_SOAK_QUERY_TIMEOUT`），以及三库备份、`preflight.json`、旧 tasks/results/artifacts/AI object 快照、`cutover.json`、交接 CLI 原始日志、`preservation-audit.json`、`direct-regression-{summary.json,log}`、`live/v3-e2e.json`、`live/db-*.json`、`live/first-soak-monitor-timeouts/`、`live/soak-results.json`、`live/v3-reconciliation.json`、`live/v3-post-soak-recovery.json`、资源样本、服务慢 SQL/错误窗口和最终各项审计。备份及 fixture 含私有数据/凭据，不应公开提交。
