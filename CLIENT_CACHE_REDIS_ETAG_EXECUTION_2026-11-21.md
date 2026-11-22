# 客户端缓存 / Redis 版本 / ETag 实施记录

依据：`CLIENT_CACHE_REDIS_ETAG_IMPLEMENTATION_PLAN_2026-11-21.md`，2026-11-21 UTC。Git 基线 `2501b63`，本轮修改尚未提交。计划书中的“仅交付计划”属于生成计划的历史回合；本轮依据用户后续指令实施。

## 交付与部署边界

本次实现目录、tree、file、分享、媒体、AI 独立读协议，领域版本与幂等回执、Redis 投影和客户端仓库。旧 drive JSONStore/L1 列表缓存、clearFolder/clearFile、owner epoch 游标与目录 AI 状态注入已退役。权限用 owner epoch、embedding 等独立缓存继续保留。

现有环境未部署、未迁移、未切换；实际 `deploy/.env` 未修改。迁移、激活和故障注入只作用于本轮专用 PG/Redis/MQ/MinIO、独立账号及测试数据。没有删除用户数据、缓存、镜像或卷。

完整 Go/Jest 回归通过不表示每个可选集成用例都执行。真实模型、ES/Qdrant、跨主机故障转移、真实 PITR 恢复和生产容量认证不在本次验证结论内。

## 最终协议与实现

- 请求 `X-Client-Cache-Protocol: 1`；响应 `ETag`、`X-Cache-Protocol`、`X-Cache-Epoch`、`X-Scope-Revision`、`X-Cache-Valid-Until`。最低版本统一为 `X-Min-Scope-Revision`，必须与相同 epoch/scope 解释。版本和世代使用十进制字符串。
- 弱 ETag 支持合法多值比较。签名 cursor 绑定 principal、scope、epoch、revision、sort、limit、表示版本；分享另绑定 temporal revision。改变目录 B 不影响目录 A 的 children/cursor。路径用独立 tree scope，不递归推进 children。
- 业务迁移 38：folder/owner read versions、随机 cache epoch、默认关闭的 conditional 开关、mutation/projection receipts、上传最终目录 revision+epoch、分享全局到期边界索引。迁移 39：独立 media revision。控制迁移仍为 6。
- AI 迁移 13：AI PG 自有 cache domain、overview revision、可靠 projection Outbox、投影回执及 query 发布视图。事务 trigger 覆盖实际 overview 可见事实，同 object 同事务只推进一次。没有跨库 JOIN 或业务事实镜像。
- `readversions.Transaction` 在既有业务锁之后收集、排序、去重推进 scope；领域效果、版本、Outbox 原子提交。覆盖目录/文件增删改移、秒传、分享导入和后台上传最终提交。上传请求被接纳不等于文件可见，最终事务持久保存目录下界及 epoch。
- `mutation` 使用 owner+Key PG advisory lock，跨 action 约束同一个 Key，绑定规范化请求及节点条件；先查成功回执再做首次业务授权。HTTP 成功响应缓冲到 COMMIT 后。回放历史成功不复活后来删除的资源。payload 保留 7 天，到期有界置空，Key/digest 屏障继续保留。
- 分享创建结果用 HKDF 派生专用 AEAD key 加密，明文不进普通回执；密文含 key ID。`MUTATION_RECEIPT_PREVIOUS_SECRETS` 保留轮换期间旧根密钥的解密能力。结果确认路由为 `GET /operations/:key`，限定当前 principal，`no-store`。
- Redis Lua 使用 bigint 字符串比较；BeginFill/FinishFill nonce、固定绝对可信期、墓碑和 epoch 隔离。旧填充、丢 Key、过期 filler、乱序/重复事件不能覆盖更新版本或给旧事实续期。需要重新观察时先取得凭证再开 PG 快照。
- 普通可信条件命中直接 304，不查目录归属、owner epoch、业务 SQL 或 AI/core RPC。需要内容时用同一个 repeatable-read 快照构造版本、body 与 cursor。控制租约过期停止 304；Redis 故障有 semaphore、40ms 排队和独立 2s 快照预算，超额503/Retry-After。singleflight 共享回源不受单个订阅者取消破坏。
- v2扩展部署仍维护业务版本与Outbox；控制inbox保留cache事实但不创建需要v3 worker的投影任务，避免默认v2被新事件阻塞。v2不能启用CLIENT_CACHE_ENABLED；转v3后按计划先用新namespace冷启动再激活304。
- `cache-worker` 复用现有 v3 控制任务权威及 cache 队列。Redis 在 SQL 事务外，源域短事务只写投影回执；最后 reconcile 只 Lookup，不能执行 Redis。AI 来源使用独立 `ai-cache-primary` 安全 xmin+(xid,seq) 位点与模块租约；AI Outbox 维护只按该来源已接纳位点删除过期事件。
- 媒体批量每次最多100项，按项验证 file/media proof；新签发再次核对事实。目录、翻页和304不签名。客户端冷启动先批量查身份，再查已有 Blob，实际缺失项合并追加签名；URL 仅内存，按账号、节点/名称、内容、用途隔离，明确过期只重签一次。
- AI overview ETag 组合可信 file proof、AI revision、profile 与内容身份；命中不做 grant 或 RPC。需要内容时继续 core 授权 → AI query 同快照读取 → 返回前回验。媒体状态不夹进 AI 稳定表示。目录主响应不再依赖 AI；可见文件状态独立受限轮询。
- 客户端共享仓库在 `web/src/cache/`：内存+IndexedDB、原子分页 manifest、LRU/字节预算、同 scope 下界、共享取消、旧200/304拒绝、账号 generation 与持久 storage fence、core/AI 独立 epoch、BroadcastChannel 去重、未知写固定 Key 确认。未知版本的上传完成强制无条件读取并移除相应持久旧页；IDB 故障降级内存。
- root、路径和目录可先展示已保存内容，在线确认失败显示保存数据提示；403/404撤掉当前失效内容。只校验当前可见目录；隐藏页面不全盘刷新。

## 锁、权限与预算

既有领域锁顺序保留，新版本锁统一放在末端按 scope 排序。同事务同 scope 一次推进；回滚、重放和真正 no-op 不推进。MinIO、Redis、MQ、etcd 不进入领域 SQL 事务。

最小角色已用真实连接验证：业务 reader 只读新版本；core receipt writer 只 SELECT/INSERT 投影回执；AI query 只能看发布视图；AI source 只读 cache domain/Outbox/回执/发布版本；AI receipt writer 只写投影回执并按安全位点维护本域 cache Outbox，没有 AI 业务事实写权。

最终单机 staging 预算：专用 PG 启动参数实际固定 `max_connections=60`，应用池总上限41。两副本 API 各2条、各自回源1；其他领域池各1；控制池1+独立恢复保留池1。parser 无 PG 池。剩余19条包含管理/保留余量。先前试图以 ALTER SYSTEM 提高上限会被启动参数覆盖，已按实际60重新校准，未把配置值当成运行事实。测试与整套 staging 的重型步骤串行执行。

这是同一 PG17 实例的独立业务/控制/AI 数据库，不代表实例资源隔离或 HA。模型使用 fake provider，parser 使用仓库固定依赖，真实 MinIO 保存测试字节。没有启动 ES/Qdrant。

## 阶段落实

| 阶段 | 实现及隔离门禁 |
| --- | --- |
| P0 | 通读计划0–24及AGENTS，冻结 scope/headers/锁顺序；核实基线、配置与运行边界。 |
| P1 | PG版本、写覆盖、回执、加密轮换、上传最终下界及回滚/并发验证完成。 |
| P2 | Lua、可信期、凭证、墓碑、epoch、控制租约、熔断/回源预算验证完成。 |
| P3 | HTTP快照/cursor、cache-worker、v3回执恢复及两个来源安全接管完成。 |
| P4 | 共享客户端仓库、持久化/会话屏障、分页、固定Key确认、多标签页和降级完成。 |
| P5 | 分享自然边界、独立导入、按需媒体/字节复用、AI独立条件读取完成。 |
| P6 | 普通drive旧列表缓存/旧HTTP表示与AI注入退役；AGENTS/OpenAPI更新；隔离disable/rotate/enable回退完成。现有环境切换未执行。 |
| P7 | 专库迁移/权限、预算、两API及workers/parser、故障、浏览器和有限对照验证；具体结果以下列证据为准。 |

## 验收矩阵与证据

所有日志、任务脚本及脱敏结果在 `artifacts/client-cache-20261121/`，该目录被 Git 忽略。`test-env.json`、`stage-env.json`、账号和 token 夹具含秘密，不能打印或提交。下表用实际测试证明状态机/领域行为；没有把模拟窗口写成真实灾备。

| 计划ID | 实际证据 |
| --- | --- |
| D01/D02 | `readversions.TestScopeBatchRollbackNoPropagationAndTombstone`；drive分页/后台提交缓存测试。 |
| D03 | `drive.TestConcurrentOppositeMovesAndSnapshotInterleaving`：真实PG同时A→B/B→A，两scope均+2。 |
| D04 | 两API测试中的真实名称冲突核对无版本/回执/Outbox部分提交；sharing真实配额/删除回滚测试。 |
| D05 | upload实库/MinIO回归，后台最终版本落库；浏览器真实PNG完成；旧无revision会话强制无条件刷新Jest。 |
| D06 | `drive.TestDirectoryNodeChangesPreserveItsChildrenRevision`：改名/移动更新tree，内部children不变。 |
| D07 | PG墓碑与Lua强制观察/旧事件防复活测试。 |
| R01/R02/R03 | 真实Lua旧回填、Key删除、nonce丢失和filling过期接管测试。 |
| R04/R05/R06 | 重复乱序不续期、旧证据不重建、2^53以上及PG bigint最大值精确比较测试。 |
| R07 | 真实Redis断开+回源满额503测试；staging SIGSTOP专用Redis后5次均200、无假304，恢复后304。 |
| R08/R09 | 旧Redis记录绝对截止、未知epoch隔离；控制租约过期和控制不可续租状态测试。 |
| R10 | 隔离随机epoch换代/旧最大数字下界测试及真实管理工具rotate。模拟恢复后的换代契约；没有执行真实PITR。 |
| H01/H02 | 弱/多值ETag grammar、owner/folder/sort/limit签名cursor及授权隔离测试。 |
| H03 | 两API连续304逐请求业务SQL=0；依赖已从drive构造中删除。独立AI条件测试连续命中SQL=0/RPC=0。 |
| H04/H05/H06 | 人为旧Redis+最低下界；真实RR快照在revision/body之间并发提交改名；旧scope/cursor/epoch拒绝及客户端独立epoch测试。 |
| A01/A02/A03/A04 | 两API8并发同Key一效果/同结果，参数冲突，资源删除后成功回放不复活；浏览器提交后响应未交付/关页恢复确认。 |
| A05 | 过期payload维护保留Key屏障；AEAD轮换与客户端410保留未知记录测试。 |
| Q01/Q02/Q03/Q04 | `cachejobs.TestProjectionCrashWindowsAndReadOnlyFinalReconcile`；无同步投影仍有Outbox，Lua后/回执后注入崩溃；关Redis后只读证明，最终禁止执行。 |
| Q05 | 控制协议/DeadLetter/重复消息实库MQ回归；真实停止专用MQ期间业务写成功，恢复后cache任务done:succeeded，无purge。 |
| F01/F02/F03 | repository共享取消、晚304/写后大整数下界、旧分页与新manifest交错Jest。 |
| F04/F05/F06 | 缓存body淘汰后一轮无条件恢复；账号晚响应/IDB fence；IDB不可用/配额失败内存读与未知写原Key保留Jest。 |
| F07/F08 | 通知去重/下界不退；浏览器跨标签创建与退出、切账号；Drive已保存root/路径/列表离线确认失败保留显示Jest及真实浏览器断网/恢复验证。 |
| S01/S02 | `sharing.TestHTTPImportReceiptSurvivesSourceLifecycle`逐一撤销/到期/源删除：同Key及operations确认原成功，新Key拒绝，接收者文件独立；浏览器撤销后关页再开确认。 |
| S03/S04 | expired为空且边界不在当前页，真实PG时间跨越、没有业务写，旧304失效与temporal变化测试。 |
| S05/S06 | 分享管理不推进私人ACL/目录scope，现有逐次公开内容闸门、撤销/到期/删除并发回归。 |
| S07 | 敏感回执无明文、同Key恢复、密钥轮换测试；列表不输出Key。 |
| M01/M02/M03 | Blob复用、variant替换/objectURL释放，普通403不重签，明确到期最多一次重签Jest。 |
| M04/M05/M06 | 真实媒体混合批次签名计数0/0/1/1及只签缺失/新variant；冷描述先查CacheStorage、缺失项合批签发Jest；浏览器刷新Blob恢复且签名0。 |
| M07/M08/M09/M10 | 离开视口取消、无点击不申请、用途/改名晚签名拒绝；新variant身份使旧字节失效；独立媒体发布修订与目录版本解耦测试/浏览器thumbnail任务。 |
| I01/I02/I03 | `aigateway.TestOverviewIndependentPublicationAndWarmReadsWithoutSQLOrRPC`，真实两域PG+Redis：AI发布变而目录不变、AI离线仍warm304、profile隔离；AI overview同快照/发布回归；真实浏览器概览200→304。 |

## 已执行检查

- `backend-full-final.log`：专用 PG/控制PG/AI PG、真实 Redis/MQ/MinIO 条件下 `go test -p=1 ./...`通过。没有设置 `TEST_AI_SPLIT`、`TEST_ASYNC_CORE`、真实ES/Qdrant变量，对应可选用例会skip；另行启动的完整staging/浏览器只证明本记录中的流程。
- `race-final-latest.log`：计划要求的readversions/readcache/mutation/drive/sharing及cachejobs race通过；最后drive/readcache改动由 `final-delta-checks.log` 再次race通过。
- `vet-final.log`及最后delta：`go vet ./...`通过。`build-all-final.log`：30个有Go源码的cmd入口逐一 `go build -p=1 -o /dev/null`通过；空cmd/tokenprobe不算入口。等价逐入口构建用于控制受限磁盘上的链接峰值。
- `migration-privileges-final.json`：业务38/39、AI13在新schema做up/down/up通过，5类专用读/回执账号实际权限检查通过。staging用真实migrator到39/6/13，真实v3交接激活；不是仅按源码文件推断运行版本。
- `frontend-full-final.log`：全量25个测试集217项通过；后续仓库/媒体/未知写/离线改动有独立聚焦记录，最终 `frontend-full-latest.log` 为26个测试集225项全部通过，lint及最新生产构建main.5236f8b6.js通过。
- parser固定依赖17项unittest通过；parser-svc真实健康及文本解析通过，fake摘要生成任务done:succeeded。图片AI source不支持的失败是原能力边界，不宣称OCR完成。
- OpenAPI已重新生成；`make proto-check`实际执行，因未提交的pb差异返回make exit2；重新生成前后全部pb文件哈希一致，证明生成物已同步。没有为满足Git差异检查擅自提交。
- shell/Python语法、两env模板键一致、Compose全相关profile config --quiet、`git diff --check`通过。实际 `.env`未改。

早期日志曾包含磁盘满、MQ连接失败、测试连接池泄漏和前端断言时序失败，均不计为通过证据。后续有效日志使用上面的最终文件名。旧drive测试夹具已补连接池关闭；本轮生成的Python bytecode已恢复，未改parser源码。

## 有限收益对照

`read-comparison-final.json`：同机、单客户端串行、36个目录、limit100，业务数据相同；旧基线为2501b63 API，仅加与新API相同的请求SQL计数器，使用只读业务账号，未运行旧writer。两次上传会话当时仍未完成，没有把它们计入列表。

| 相同连续100次读取 | HTTP | 业务SQL | 响应body字节 | 平均 / p95毫秒 |
| --- | --- | --- | --- | --- |
| 旧服务端暖缓存 | 100×200 | 300 | 1,019,200 | 1.279 / 2.560 |
| 新协议无条件取内容 | 100×200 | 400 | 1,108,400 | 2.123 / 5.042 |
| 新客户端保有body并条件校验 | 100×304 | 0 | 0 | 0.858 / 2.317 |

另一个共同操作序列：同一目录发生5次创建，每次两个实现交替各读10次。旧API 50×200、165条SQL、551,600 body字节；新API 5×200+45×304、24条SQL（含首次预热）、59,935 body字节。数据并非旧代码与新代码响应字段完全相同；增加的协议字段使新200稍大。冷读取没有收益承诺，主要收益来自客户端已有body的条件命中。

本负载没有已完成文件，AI RPC均0；不能由这组数字推出AI调用减少。AI/core依赖退出由单独的SQL/RPC计数测试证明。这里计量的是应用body，不含HTTP头/TLS/压缩；不是并发容量、全量数据规模或生产HA测试。

## 运维与保留项

新增四处环境配置及部署角色，build目标白名单/default、up/status/logs/down均已接入cache-worker，v2的status不要求该v3角色。仅做Compose展开/脚本语法验证，未进行Docker应用镜像构建。未自动打开conditional：先迁移 → reader/receipt授权 → 所有writer与回填审计 → v3与队列就绪 → 无条件新表示 → `cache-domain-admin core|ai enable`。disable/rotate等旧控制租约+在途预算退出，不清Redis、不删新表、不回退旧writer。

可观测项包括请求scope/304/变化/最低版本/回源拒绝，Redis missing/untrusted/expired/脚本拒绝，快照与排队耗时，按静态HTTP路由的业务SQL次数与耗时，API签名次数；复用现有控制任务积压/停止指标。客户端有命中/晚响应/淘汰/存储降级、媒体批次/下载/重签及未知写计数。指标不使用owner/file/task作label。

本轮专用运行配置、测试数据、数据库卷和诊断证据保留于任务目录/任务容器。Go测试临时目录及新增编译缓存使用本轮 `/dev/shm/bx-cache-*20261121`，未清用户原有缓存。生产发布仍需按真实环境盘点writer、迁移、权限、协议、连接预算并单独执行切换；这里不把隔离成功替代上线批准。

收尾运行状态：本轮应用/API/parser、专用PG/MQ/MinIO容器和Redis已正常停止，数据库卷、账号夹具和日志保留；没有服务发布到现有环境。最终状态见 `artifacts/client-cache-20261121/final-runtime-state.json`。
