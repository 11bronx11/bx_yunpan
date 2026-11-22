# 客户端缓存、目录 ETag、Redis 版本校验新体系施工计划

日期：2026-11-21（UTC）

性质：当前新体系的设计与施工依据，不是既有实现说明或验收报告。

源码核对基线：Git `2501b63`；生成本文时工作区没有既有未提交修改。后续施工必须重新核对源码和工作区。

本轮交付：仅此计划书；未实施迁移、修改业务代码、启动服务、修改 `deploy/.env` 或执行性能测试。

## 0. 新对话先读：目标、授权与执行边界

用户已确认的新方向：

1. 客户端是主要读缓存载体，保存文件列表、缩略图相关数据、AI 概览、分享列表及历史记录。
2. 正常条件读取在 Redis 完成轻量版本校验，不先访问 PG 查版本、目录归属或 owner epoch。
3. PG 是业务事实、持久版本、业务写入、配额、对象引用和操作结果的唯一权威。AI 发布结果继续以独立 AI PG 为权威，不把 AI 表合并回业务库。
4. 采用目录级懒更新；目录内容版本不逐层向祖先传播，不维护完整空间同步快照。
5. 写入路径是业务 PG 事务 + Outbox，提交后同步尝试 Redis Lua 版本更新，Outbox 经现有控制系统和 RabbitMQ 补偿。
6. Redis Lua 比较后单调推进 PG 已提交版本；不是用 Redis `INCR` 给业务分配版本，不使用延迟双删作为主协议。
7. 不为正常目录读写引入 etcd 目录锁。etcd 可继续承担现有服务发现；缓存恢复也不能把其可用性变成普通目录读取的强制依赖。
8. 分享只覆盖现有文件 Key 分享、有效期、撤销、源文件失效和独立导入；不扩展协作目录、编辑权限、继承 ACL、挂载共享空间。
9. 可整体替换现有读缓存，不必迁就 `JSONStore`、L1/L2 列表缓存、owner epoch 读路径和旧游标格式。

本轮用户授权的是生成计划书，不是执行后续施工或部署。新对话收到实施任务后按本文推进；不要仅因存在本计划就自行迁移运行库。已获实施授权后，不应对常规可逆实现、隔离测试反复请求批准。

本计划的实现内容全部处于待施工状态。下面的“必须”“采用”表示目标契约，不表示当前代码已经具备。历史计划只用于理解异步、AI、存储边界，不能当作本次完成记录。

## 1. 首版范围与明确取舍

### 1.1 本次必须完成

- 目录级持久版本，所有实际创建、修改、删除、移动入口共同覆盖。
- Redis 条件校验、Lua 单调更新、带凭证的冷重建、固定可信期限、故障降级。
- 同一 PG 快照内构建页面和版本；版本约束的 keyset 分页。
- HTTP ETag/304、写后最低版本约束、明确的错误与重试契约。
- 浏览器内存 + IndexedDB、统一读取仓库、并发去重、过期与失效、账号隔离。
- 业务写幂等回执，包括分享导入成功后原分享失效的结果确认。
- 分享列表自己的版本及自然过期边界，不再牵动普通目录缓存。
- 预签名到期处理、缩略图复用、AI 概览独立缓存和状态刷新。
- 基于已有 Outbox/控制 PG/MQ 的缓存投影补偿，有限预算、回执、恢复和告警。
- 隔离集成验证，明确证明正常 304 不执行业务 SQL。

### 1.2 首版不做

- 全盘预下载、祖先递归 ETag、跨整个账号的统一内容快照。
- 客户端增量变更日志、WebSocket/SSE 推送、离线写入队列。目录变化先重新获取所需页面。
- 将普通文件列表长期存进服务端 Redis，或在 API 增加另一份权威列表缓存。
- 复杂分享权限系统、撤销别人已经成功导入的文件。
- 重写现有上传字节链路、对象引用/GC、AI 拆库或异步任务权威。

首版的完整性由正确的全页替换、版本校验和恢复协议保证；不以增量同步或推送作为上线前提。

## 2. 当前源码事实：只用于定位替换入口

| 区域 | 核对到的现状 | 新体系动作 |
| --- | --- | --- |
| `backend/internal/drive/service.go` | `ChildrenPage` 查询目录及 owner epoch；只缓存首屏；游标绑定用户级 content/ACL epoch | 替换成目录 scope 校验和 PG 页面快照，不保留命中时的 epoch SQL |
| `backend/internal/ownerepoch/epoch.go` | API/background content counter 相加，另有 ACL counter | 从新目录读路径退出；仍被 core/AI grant 使用，不能直接删表和公共调用 |
| `backend/internal/platform/cache/json.go` | L1 + Redis JSON 列表缓存、singleflight、回填 lease、超时和熔断 | 新目录路径退出；审计其他使用者后再清理，不破坏 embedding 等独立缓存 |
| `backend/internal/drive/http.go` | children 返回稳定元数据后调用 `fileStatuses` 补入实时 AI 状态；无目录 ETag | 拆开稳定列表和 AI 状态；加入条件请求 |
| `backend/internal/drive/files.go` | 文件删除在业务事务内处理软删除、分享源失效、引用、配额、epoch、Outbox | 保留业务原子性，加入精确 scope 版本、回执和新投影事件 |
| `backend/internal/upload/service.go` | 秒传等路径调用 `CreateFile` 并推进 owner epoch | 覆盖实际 entry 创建事务；不在“已提交 Complete 请求”时提前宣布文件出现 |
| `backend/internal/upload/async_commit.go` | `finishAsync` 最终创建 entry、引用和配额结算 | 必须覆盖后台最终提交，不能只改 HTTP 写接口 |
| `backend/internal/sharing/service.go` | 创建、撤销推进 owner ACL；导入创建接收者独立 entry 并增加对象引用 | 分离分享版本；修复幂等结果确认顺序 |
| `backend/internal/sharing/management.go` | 按当前 PG 时间计算 active/expired；游标未绑定新的列表版本 | 增加分享集合版本与时间边界 |
| `backend/internal/sharing/http.go` | 公开分享内容走每次授权的代理入口，并设置 `no-store` | 保留公开内容访问闸门，不能替换成长效 S3 直链 |
| `backend/internal/aigateway/status.go` | `FileStatuses` 通过 core/AI RPC 补入实时状态，独立一秒预算 | 退出目录主响应，提供独立批量读取契约 |
| `backend/internal/aigateway/http.go` | `/files/:fileId/ai` 返回 AI overview；普通列表变化与 AI 发布变化不同源 | AI overview 使用独立版本，不以目录 ETag 证明 AI 结果未变 |
| `backend/internal/asynccontrol/relay.go` | 业务 Outbox 使用安全的 `(event_xid,seq)` 接管 | 复用；不能改成只按 `seq > last_seq` 扫描 |
| `backend/internal/asyncjobs/maintenance.go` | Outbox 清理受持久接管位点和保留窗口约束 | 新缓存事件沿用，不增加仅按年龄删除的分支 |
| `web/src/services/api.js` | `api` 返回 body，原生 304 被当作失败；已有刷新登录和会话代次 | 增加条件读取响应类型，保留共享登录刷新与取消语义 |
| `web/src/pages/Drive.js` | 每次进入取 children/breadcrumb，页面内保存列表；图片预览逐批请求 | 通过统一目录仓库读写和订阅 |
| `web/src/components/MoveFileModal.js` | 独立请求目录并维护自己的树 | 与主页面共享目录仓库，保留各自订阅生命周期 |
| `web/src/pages/Shares.js` | 按状态分页、到期计时刷新，无统一持久缓存 | 使用分享仓库与时间边界 |
| `web/src/contexts/TransferContext.js` | 有上传恢复线索，不是目录缓存 | 接入最终完成事件；保留已有恢复数据 |

核对时业务迁移到源码 `000037`，控制迁移到 `000006`，AI 迁移到 `000012`。实际 `.env` 写有 `ASYNC_PROTOCOL_VERSION=3`、缓存和 AI 开启；这是配置文本事实，不证明运行实例或数据库状态。新迁移编号必须在施工时重新确认。

## 3. 缓存语义与不可破坏的不变量

### 3.1 三类版本分工

| 标识 | 语义 | 何时变化 |
| --- | --- | --- |
| 文件/目录节点版本 `node_version` | 单个资源名称、位置等属性和写冲突前提 | 资源自身修改 |
| 目录内容版本 `children_revision` | 直接子项稳定表示与成员集合 | 直接子项新增、删除、改名、移动或稳定字段变化 |
| 分享集合版本 `shares_revision` | 某用户的分享管理列表事实 | 创建、撤销、修改期限、源文件失效、列表可见事实变化 |

另设按需使用的路径结构版本 `tree_revision`，仅用于 root/节点路径/breadcrumb 等结构读模型。目录新增、删除、改名、移动可推进它；文件上传、删除、改名不推进。它不参与普通 children 的 ETag，不重新变成全盘内容版本。

AI 与媒体使用各自发布版本和对象世代，见第 13、14 节。

### 3.2 目录独立、局部快照

- 一个目录缓存表示“账号 U 在目录 F、指定查询条件下，版本 R 的已加载页面”。
- `complete=false` 表示只缓存一部分；不能把首屏当成整个目录。
- 不同目录可以分别处于不同时间点；不承诺全盘统一快照。
- 父列表不嵌入子目录的 `children_revision`，否则子内容变化会改变父响应，破坏“不传播”语义。
- 父列表可以包含子节点自身 `node_version`；子目录改名/移动时父列表本来就应变化。
- 路径缓存独立验证。children 未变不能证明祖先名称和父子路径未变。
- 文件删除不代表立即删除物理字节；对象引用与延迟 GC 的业务语义保持不变。

### 3.3 全局约束

1. 业务修改、所有受影响 scope 的版本、业务幂等回执、Outbox 必须在同一业务事务提交。
2. Redis、MQ、etcd、MinIO 调用均不放进业务 SQL 事务。
3. Redis 只保存轻量版本/状态/校验元信息；普通目录列表驻客户端。
4. 所有版本由各自权威 PG 产生。Lua 实现 `max`/条件写，不给业务分配版本。
5. 版本比较使用完整 bigint 精度；Lua 不能 `tonumber` 后直接比较任意 PG bigint。
6. 请求返回的目录数据和版本来自同一 PG MVCC 快照。
7. 写后已知版本是客户端的下界，旧 Redis 不能给它确认旧 304。
8. 过期记录、重复消息、失败重试不能无限延长旧版本可信期。
9. 不把缓存“仍可展示”当作“仍被服务端授权”。
10. namespace、scope 类型、owner、resource、表示版本共同隔离，不能跨账号或跨 scope 比较数字版本。

## 4. 总体链路与一致性边界

```mermaid
flowchart LR
  UI[页面与弹窗] --> C[客户端仓库: 内存 / IndexedDB]
  C -->|条件读取| API[API]
  API -->|轻量校验| R[Redis 版本记录]
  API -->|缺失 / 过期 / 取新页| PG[权威 PG 快照]
  API -->|业务写事务| PG
  PG --> O[同事务 Outbox]
  API -->|提交后尝试| R
  O --> CTRL[独立控制 PG / Relay]
  CTRL --> MQ[RabbitMQ]
  MQ --> CW[缓存投影 worker]
  CW -->|Lua 单调更新| R
```

### 4.1 正常读取

- JWT/会话凭证校验后，服务端根据 principal 构造 scope Key，不能信任客户端提供 owner。
- Redis 中 scope 存在、属于当前缓存 namespace、状态可读、可信期限有效，并匹配条件 ETag、最低版本与表示协议时，返回 304。
- 此路径不执行目录归属查询、`ownerepoch.Current`、AI grant、列表 SQL、breadcrumb SQL 或同步 PG 探针。
- Redis 命中但版本不同、客户端没有 body、加载新页时，需要 PG 构建内容。
- 不以 Redis 中的版本数字伪造页面内容；版本缓存只能判断变化，不能产生文件列表。

### 4.2 允许的 PG 访问

- 实际业务写、写结果确认、首次获取内容、目录变化后取新内容、缺失/不可信记录重建。
- 分享访问/新导入等需要当前授权的入口，以及签发新的访问能力。
- AI 计算/发布、维护、迁移和必要的控制面后台读取。

“拦在 PG 外”针对普通读缓存命中路径，不是承诺所有 GET 永不访问 PG。需要内容或授权时仍读取事实。

### 4.3 一致性定位

- PG 提交到同步 Redis 更新之间有窗口；失败后到补偿完成之间也有窗口。
- 其他设备在窗口内可能得到旧 304；本方案不宣称线性一致或提交后所有客户端立即可见。
- 通过同步更新、Outbox 补偿、固定可信期限、写后最低版本与缓存代际限制风险。
- 闲置目录可以长期保存旧本地数据，但重新进入必须校验；离线旧数据明确标注，不能作为新授权依据。
- 可给出的边界是“服务端不会在记录自身证明到期后继续确认它”。可见页面的最终刷新还取决于前台校验周期、网络和回源成功，不能写成无条件固定时间收敛。

## 5. 业务 PG 数据模型与迁移

以下为逻辑 schema，施工时按当时迁移编号拆分；不是要求把示例 SQL直接投入运行库。

### 5.1 `folder_read_versions`

```text
folder_id          uuid PRIMARY KEY
owner_id           uuid NOT NULL
children_revision  bigint NOT NULL CHECK (> 0)
state              text NOT NULL  -- readable / deleted
updated_at         timestamptz NOT NULL
```

- 单独表使“目录节点修改冲突”和“内容变化”分开，不复用 `folders.version`。
- `folder_id` 永不复用。删除保留版本墓碑，避免旧事件复活目录。
- 不使用 `ON DELETE CASCADE` 无条件删掉版本墓碑；若物理清理目录，必须保持版本事实到约定安全期。
- owner 外键、目录外键是否保留必须与物理清理策略一致；默认允许版本墓碑独立于目录行保留，写服务维护一致性并有审计 SQL。
- 初始化 root/新目录时同事务创建版本行。禁止每次读取临时 `INSERT ... ON CONFLICT` 来掩盖遗漏写入口。
- 业务只读角色需要 SELECT，新业务 writer 需要相应 DML；新增表的 grant/default privileges 必须随部署脚本更新。
- 上传最终结果需持久保存它提交时的目录修订，例如在 `upload_sessions` 增加可空的 `completed_directory_revision`，由最终完成事务赋值。旧已完成会话该字段为空时只触发无条件目录刷新，不伪造历史修订，也不从Redis旧值反推。

### 5.2 `owner_read_versions`

```text
owner_id         uuid PRIMARY KEY
shares_revision  bigint NOT NULL CHECK (> 0)
tree_revision    bigint NOT NULL CHECK (> 0)
updated_at       timestamptz NOT NULL
```

- 分享集合按 owner 分片已经符合分享管理页的范围，不需为每个状态桶独立计数。
- 自然过期由时间边界控制，不依赖定时任务逐条改状态或给所有 owner 不断加版本。
- 普通文件内容变化不触碰 `tree_revision`；普通 children 查询不依赖此表。

### 5.3 `client_mutation_receipts`

```text
owner_id, idempotency_key       联合唯一键；同账号内不因 action 不同而容许复用 Key
action, request_digest         规范化请求身份
operation_id                   服务端稳定操作 ID
resource_id                    主结果资源
result                         可重放的公开业务结果 JSON
affected_versions              受影响 scope 与已提交版本 JSON
sensitive_result_ciphertext    仅确需重放的一次性秘密，服务端 AEAD 加密
created_at, expires_at
```

- 请求指纹含 action、路径资源、目标目录、条件节点版本、规范化 body 等；不含短期 access token、trace ID、网络重试次数。
- 回执写入与业务效果同事务；未提交或回滚的操作没有成功回执。
- 同一账号 + 同一 Key + 不同请求返回冲突，不能执行第二个动作。
- 只回放操作结果，不重新创建已被后续删除的文件，不把旧结果当作资源当前状态。
- 原分享 Key 只存 hash 的模型需要特别处理创建响应丢失：创建分享回执中的 Key 使用有目的隔离的 AEAD 加密；可用现有服务端分享根密钥经 HKDF 派生专用回执密钥，不把明文 Key 写到普通 result、日志或列表。密钥轮换须保留未过期回执的解密能力。
- 回执 TTL 不等于允许遗忘后重试。协议返回保留截止时间，超出保留期的未确认写不得自动用新 Key 重放；需要用户确认或通过业务资源核对。
- 回执清理有界、审计保留规则明确，不与控制 PG 的任务状态混作第二个任务权威。

### 5.3a `cache_projection_receipts`

本计划采用源域 PG 内独立的投影回执表，而不把 Redis 外部效果塞进现有核心领域 committer：`task_id` 唯一，保存 semantic key、协议版本、input digest、source、outcome、完成时间与已覆盖的 scope 证据。业务来源写业务 PG，AI 来源写 AI PG。它只记录投影尝试的完成事实，不保存待调度状态、租约或另一份任务预算。

清理受控制任务的确认与恢复保留窗口约束；不能在仍可能进行最终回执确认时提前删除。稳定幂等身份与大块诊断 payload 可分开维护，沿用项目“详情可收缩、语义屏障需保留”的原则。

### 5.4 `cache_domains`

保存缓存协议版本、全局随机 namespace/epoch、条件读取开关和配置修订。用于 Redis 失信、PG 恢复/PITR、协议升级时换代。

- epoch 使用不可预测的新 UUID，不用可能在 PG 恢复后重用的整数当作全局唯一代际。
- API 启动和后台控制面读取此记录，不在每次目录请求查询。
- 可采用有期限的 API 控制面租约，细节见第 8 节；它只决定是否允许 304，不承担业务写权限或任务调度。

### 5.5 回填与激活顺序

1. 建表和索引，初始化用户和所有已有目录版本，包括能继续被历史事件引用的墓碑。
2. 新 writer 从部署起始终维护新版本；同一事务内保留尚被其他模块使用的旧 epoch，直到审计证明可删除。
3. 对存量分批回填使用 `INSERT ... ON CONFLICT DO NOTHING`，不得覆盖 writer 已推进的版本。
4. 所有 API、上传、分享、后台提交 writer 升级后，验证无漏行、无旧 writer，再激活新 304。
5. 迁移只建立结构与基线，不宣称版本能反推出历史变更。
6. 新协议启用后优先逻辑关闭/回退为无条件快照读取，不用 down migration 抹掉新版本和回执。

## 6. 写事务：影响范围、版本分配、Outbox 与锁

### 6.1 写入口覆盖矩阵

| 业务动作 | 必须推进的读 scope | 其他要求 |
| --- | --- | --- |
| 创建文件、秒传 | 目标目录 children；新文件 node/read state | 实际 entry 提交时推进 |
| 后台上传完成 | 目标目录 children；新文件 node/read state | `finishAsync` 与引用、配额结算同事务 |
| 删除文件 | 所在目录 children；文件 deleted state | 若标记历史分享 source_deleted，同时推进分享集合 |
| 重命名文件 | 所在目录 children；文件 node | 不重新生成内容/AI 版本 |
| 移动文件 | 原目录与目标目录 children；文件 node | 目标等于原目录的无操作明确不加版本 |
| 创建子目录 | 父 children、新目录初始版本、tree | 新节点和版本原子创建 |
| 重命名子目录 | 父 children、目录 node、tree | 不触碰子目录内部 children |
| 移动目录 | 原父与目标父 children、目录 node、tree | 保留防环业务检查；不递归 bump 后代 |
| 删除空目录 | 父 children、被删目录墓碑、tree | 不扩展为递归删除功能 |
| 创建/撤销分享、修改期限 | owner shares | 不推进普通目录或 AI scope 的 owner ACL |
| 分享独立导入 | 接收者目标 children、新文件 node | 原分享只用于首次授权，不建立持续依赖 |
| 缩略图发布/更新 | media 发布版本 | 不改变稳定目录元数据 |
| AI 发布/概览状态变化 | AI overview 发布版本 | 独立 AI PG 事务；不修改业务目录版本 |

若稳定列表中新增字段依赖对象状态、大小、MIME 等，这些事实变化也必须推进所有受影响目录版本；不能增加 JOIN 字段却不维护版本。保留“只有 ready 对象才能出现 entry”的业务不变量，并审计所有可能改变可见性的对象状态路径。

### 6.2 统一事务结果

新服务层返回 `MutationResult`，至少包含：`operation_id`、稳定业务结果、受影响目录/文件/分享/路径 scope 的版本、回执保留截止时间。HTTP 与后台 writer 都使用同一个版本服务，不各自手写加一。

建议新增 `backend/internal/readversions/`：

```text
EnsureOwner / EnsureFolder
TouchScopes(tx, impacts) -> 已提交候选版本集合
Snapshot...              -> 在传入 tx 内读取，不自行开另一条连接
AddProjectionEvent(tx, bundle)
```

`TouchScopes` 在同一事务对同一 scope 去重，多项操作合并为一次 bump；幂等回放、失败、回滚、约定的 no-op 不再次 bump。

### 6.3 统一写顺序

```text
认证并规范化请求
  → 按 owner + Idempotency-Key 串行确认已有回执
  → 获取业务所需锁，检查 If-Match / 名称 / 目录 / 分享 / 配额
  → 修改业务事实、引用和配额
  → 按固定排序锁定并推进受影响读版本
  → 保存业务回执 + 新 cache projection Outbox 事件 + 原有领域事件
  → COMMIT
  → 有限预算尝试 Redis Lua 更新
  → 返回已经提交的结果，即使 Redis 更新失败
```

不能把 Redis 失败转换成“业务事务失败”，诱导客户端再次创建资源。响应可标注 `cache_sync=pending`，不得让客户端把此字段当作业务失败。

### 6.4 锁顺序

- 现有 source/share/object/advisory/quota 等锁顺序已有并发测试，不可机械插入新目录行锁。
- 施工第一步绘制实际锁矩阵：幂等身份 → 既有业务锁 → 统一排序的读版本锁 → 回执/Outbox。
- 推进读版本前，应已取得所有剩余业务锁，避免一个分支“版本→对象”、另一个分支“对象→版本”。
- 多目录移动按稳定 UUID 字节序锁定版本行，不能按“先 source 后 target”导致 A→B 与 B→A 反锁。
- 删除目录的排他锁、创建 entry 的目录锁和 tree 防环锁各自保留业务意义；不引入跨网络事务锁。
- 所有允许的锁等待和事务超时有界；死锁重试复用同一幂等 Key。

## 7. Redis 版本记录与 Lua 协议

### 7.1 Key 与内容

示例 Key：`bx:read:v1:<epoch>:dir:{<owner>:<folder>}`。实际编码须处理 Redis Cluster hash tag；一个脚本只操作同 slot 的 scope/lease Key，跨目录不假装原子。

一个 scope 记录允许保存：

```text
scope_type / owner / resource
revision                 十进制正整数字符串
state                    readable / deleted / filling / untrusted
instance_nonce           本次记录或重建实例的随机凭证
observed_at              权威观察开始时间
valid_until              可信截止时间，绝对时间
boundary_at              分享等时间相关表示的最近变更边界，可为空
少量必要的访问/世代标记
```

不保存文件名列表、目录完整 JSON、AI 全文、签名 URL、分享 Key 或用户凭证。可用于 file scope 的最小 owner/entry/object-generation 标记属于访问定位元信息，不是完整元数据缓存。

物理 TTL 用于回收；`valid_until` 用于可信性。即使 Redis 恢复旧记录、物理 TTL 异常，应用也要检查记录内的绝对截止时间。

### 7.2 比较精度

PG bigint 用十进制字符串传输。Lua 校验为规范的非负/正整数字符串，用“长度、再按字典序”比较；时间戳毫秒只有在明确处于安全整数范围时才可数值运算。测试至少覆盖 `9007199254740992` 附近与 bigint 上界。

### 7.3 为什么只有 `max(current,incoming)` 不够

```text
慢读拿到 10
  → 写入提交 11，Redis = 11
  → Redis Key 丢失
  → 慢读看到空 Key，写回 10
```

因此不得实现“Lua 发现空 Key 就无条件接纳任意旧快照”。冷重建还需要记录实例凭证和固定可信期。凭证只用于缓存回填，不是新的业务分布式锁。

### 7.4 `BeginFill` / `FinishFill`

1. Redis scope 缺失或不可信时，`BeginFill` 原子创建/接管 filling 实例，返回随机 `instance_nonce`；已有版本下界尽量保留。
2. 成功获得凭证后才开始 PG 快照读取，不能先读旧 PG 再申请新凭证。
3. `FinishFill` 原子检查当前 namespace、实例凭证、观察截止时间及 revision 下界。
4. 凭证匹配且候选不低于当前版本，才发布 readable/deleted 记录。
5. scope 已被删除、驱逐、重建、writer 更新或换代，旧凭证失效；旧填充不得自行重建丢失的 Key。
6. 同一 filling 超时后由新实例接管必须更换凭证；旧请求即使恢复也不能发布。
7. 抢不到填充资格时短暂等待；超过预算后可受控回源返回自洽内容，但不随意回填。

只用 Redis 做这类可丢失的填充协调。协调失败可以重复查 PG，不能导致业务写入互斥失效。

### 7.5 writer / MQ 的 `AdvanceCommitted`

- 输入来自已提交业务事务的版本 bundle；新版本只覆盖更低版本。
- 推进必须更新对应状态/完整版本元信息，不能单改数字而留下旧权限或世代字段。
- 低版本消息不覆盖高版本，不延长高版本可信期；相同消息重试不按处理时刻续命。
- writer 更新 scope 时终止旧 filling 实例；填充成功与 writer 更新之间由脚本比较保证顺序。
- Key 缺失时，只有仍在其原始可信截止时间内的已提交证据才能建立新记录；否则该事件只能触发一次受控的新 PG 观察。
- 老事件到达晚了：worker 读取当前权威 scope，生成新的观察证据后发布；不能用旧事件版本加上 `now + TTL` 假装新观察。
- 旧 epoch 的事务/事件不能直接换成新 epoch 后重用原版本证据。换代后必须读取当前源域 PG，使用新观察发布；特别是 PG 恢复后，旧任务里的高版本可能已不属于当前数据库历史。
- 如果传播的是多个目录版本，逐 scope 原子推进；中途失败记录待补偿，不能把 Redis 跨 slot 更新说成全局原子事务。

### 7.6 可信期限

- PG 快照观察在首个权威 SELECT 建立时记录服务端时间，截止时间以该观察开始计时。
- 写事件观察时间在取得对应版本锁并读取/更新权威行之后记录；截止时间从此时计算，而不是从 MQ 消费时计算。
- 长事务、慢网络、旧消息可能使证据到达时已过期，此时不得用于 304。
- GET、304、重复消息、L1 读取不能续 `valid_until`；新的 PG 权威观察才可延长。
- PG/Redis/API 时钟偏差有监测和保守余量。时钟无法满足约定时停用条件确认，不能宣称有可信陈旧上界。
- 健康记录使用期内允许新写尚未传播的短暂陈旧；本协议没有消除提交窗口。

### 7.7 Lua 返回类型

建议使用结构化枚举：`advanced`、`unchanged`、`newer_present`、`fill_rejected`、`expired_evidence`、`wrong_epoch`、`corrupt_record`。不得把所有 0 返回统一当“同步成功”。

`newer_present` 对旧事件是成功覆盖；对正在返回旧 PG 页面则需要检查客户端最低版本及是否应重取。Redis 的 11 永远不能被贴到版本 10 的页面上。

## 8. Redis 故障、换代与降级

### 8.1 正常可淘汰

Redis 可以配置淘汰以控制体积，前提是第 7 节凭证与可信期限完整实现。缺 Key 是回源条件，不是旧版本仍可信的证据。不得为了保留单调下界而让所有历史 scope 永久占内存。

### 8.2 Redis 不可用

- 快速超时、熔断；受限并发回源，避免 Redis 故障把全部流量压到 PG。
- 超出回源预算返回 503 + `Retry-After`，客户端保留旧页面并显示未更新。
- 此时不能凭客户端自己带来的 ETag 返回 304。
- 业务写只要 PG 可用仍可提交，Outbox 保留缓存补偿；API 不新增 broker/控制 PG 的同步就绪依赖。
- 同步 Redis 失败与缓存 worker 长期失败分别观测，不把 50ms 请求预算套到整个补偿生命周期。

### 8.3 故障切换恢复旧数据

已完成/ACK 的投影任务不保证 Redis 永久保留结果。落后副本可能恢复旧记录；记录内的固定截止时间阻止其无限被信任，但在截止前仍存在最终一致性窗口。

确认发生失信切换时执行：

1. 可靠控制面关闭新的条件确认，API 控制租约到期前全部停止旧代际 304。
2. 在业务 PG `cache_domains` 中生成新随机 epoch。
3. 所有就绪 API、writer 后置更新、投影 worker 加载新 epoch；旧 epoch 请求不得写到新 namespace。
4. 新 Key 按需重建，不需要 `FLUSHDB`，不清理其他 Redis 数据。
5. 收集实例确认或排空未确认实例后恢复条件读取。

建议 API 采用“后台读取 PG 缓存控制记录 + 本地有限租约”：正常请求只读本地租约；续租是固定频率控制面工作，不是每请求 SQL。无法续租的实例在截止后自动停止 304。etcd 通知可加速，不是正确性的唯一来源。

管理操作必须明确等待旧租约最长存活时间及在途请求截止，或把实例从入口流量中排空。不能收到一次 watch 就宣布所有 API 已完成换代。未被系统检测到的切换，只有固定可信期兜底；不得声称瞬时消除旧 304。

PG 恢复/PITR、数据库克隆用于新环境、revision 可能回退时也必须换 epoch。若 PG 自身恢复了旧 epoch，启动恢复流程必须额外生成全新随机值。

### 8.4 回源预算

独立配置回源并发和排队上限，保留写连接预算；同 scope 合并请求，短暂等待填充结果。PG 查询只读主库一致快照，不使用无位点证明的延迟副本来重建权威版本。

## 9. Outbox 与异步缓存投影

### 9.1 新事件

新增类型化事实事件，建议 `cache.projection.requested.v1`，payload 包含：

```text
operation_id
source                         core / ai
origin_epoch                   产生证据时的缓存代际；未知时只能触发权威重读
affected_scopes[]: type / owner / resource / committed_revision / state
observation_time / evidence_not_after
schema_version
```

事件在业务事务内追加，沿现有安全 Relay 位点接管。不能只指望旧 FileDeleted payload 反查目录：它当前不携带完整目录定位，且处理时资源可能已经移动或被删。

一个业务操作按 scope 去重，保持事件大小上限；超限分成同事务内多个事件，不能截断失效范围。原有领域事件继续驱动对象、AI 等职责。

### 9.2 执行权威和新角色

新缓存投影优先按现有 v3 直接执行协议实现，新增 `cache.version.publish` 类型、`cache` 队列及独立 `cache-worker` 角色。当前文本配置为 v3，但激活前必须检查真实控制库和运行角色。

- 保留控制 PG 作为唯一执行权威，复用任务租约、预算、MQ 通知和终态。
- 不另写一个从 Outbox 自行标记 published 的 Redis 专属调度器。
- 不用 `internal/workflow`、旧 dispatcher、Redis leader lock 或独立重试数据库再造任务系统。
- 若实际环境仍为 v2，先按现有交接流程完成 v3 验收后再激活此能力；不能仅改队列前缀或偷开新的 v3 writer，也不重跑核心 `async-import`。
- cache worker 依赖控制池、保留池、必要业务读池、缓存 Redis 及投影回执所需的最小业务写权限；不应为了复用 bootstrap 强制连接 MinIO。
- API 继续不连接 MQ 或控制 PG。上传等 worker 的同步投影器为可选后置尝试；即使不接 Redis，已提交 Outbox 仍能补偿。

### 9.3 外部效果与回执

不能把 Redis 网络调用塞进 `asyncjobs.Committer.commitDomain` 的业务事务。

建议新建专用 cache task adapter：

1. `Lookup` 只读稳定投影回执，按 task/input digest 校验身份。
2. 无回执时，验证输入，必要时重读当前 PG scope，随后在事务外执行 Lua。
3. 全部 scope 已推进或被更新版本覆盖后，用一个短业务事务保存投影尝试完成回执。
4. 返回控制 `Complete`，最后 ACK；失败沿既有预算重试。

使用第5.3a节的源域 `cache_projection_receipts`，不再另写一份核心/AI领域提交回执来竞争完成语义。回执表示“该投影尝试已成功执行/被更高版本覆盖”，不表示 Redis 在未来故障切换后仍持有该值。

崩溃窗口“Lua 成功但回执未提交”可重试同一幂等脚本。回执已提交但控制确认丢失，只恢复控制确认。最后一次 reconcile 只查回执，不再偷偷刷新 Redis 或发起新 PG 观察；无法证明就 `needs_attention`。

预算耗尽保留任务与诊断并告警；不承诺无限重试。即使补偿停止，可信期限届满也不能继续用旧记录确认 304，正常读可受控重建。人工 redo 必须产生留痕子任务，不重开原终态。

### 9.4 接入文件

必须检查：`asynccontrol/model.go` registry、command 分类与预算、`asyncjobs/planner.go`、新 cache adapter、bootstrap/config/dependencies、`cmd/cache-worker`、compose/local-run/up/status/logs/metrics 角色枚举、管理 inspect/redo 及事件保留。

新类型不应进入旧核心 `commitAuxiliary` 的默认失败分支；也不能伪造计算结果来绕过纯命令契约。

### 9.5 业务与 AI 两个事件来源

- core 来源继续使用业务 `outbox_events`，控制接管位点沿用 `business-primary`。
- AI 来源在 AI PG 建立用途单一的 `ai_cache_projection_outbox`，同 AI 概览修订一起提交。字段至少有不可变事件ID、payload、`event_xid`、`seq`、创建时间；采用相同安全快照读取原则。
- AI 来源使用独立控制位点，如 `ai-cache-primary`，不能与业务来源混用XID/seq。AI Outbox清理依据该来源自己的持久接管位点，不直接调用硬编码业务来源的维护函数。
- 控制角色在AI启用时增加最小只读来源连接，只读投影意图和所需版本视图；不因缓存工程赋予业务写权限，也不把AI query账号扩权成管理账号。
- cache worker依据可信task定义的source分发到相应源域连接和回执表；core、AI任务的effect target与receipt domain一致，禁止一次task跨两个数据库假装原子提交。
- 启动参数可选择core/AI来源或在同一角色内使用隔离的池；连接数计入角色预算。AI关闭时不打开AI池、不要求AI来源健康。
- AI PG若独立恢复，也要使AI缓存证据失效并换代，不能保留原AI代际继续接受恢复前的高版本消息。

这只增加可靠投影意图与同一控制系统的来源，不新增第二个任务执行权威。AI在线角色仍遵循原来的拆库与RPC授权边界。

## 10. HTTP 协议：页面、条件请求、分页与写响应

### 10.1 协议标识与路由

优先沿用 `/api/v1/folders/:folderId/children` 等业务路径，以 `X-Client-Cache-Protocol: 1` 协商新表示，并返回 `X-Cache-Protocol: 1`、当前 epoch。新游标包含协议版本，拒绝混用旧游标。

旧客户端暂时走无条件 200，不返回它无法处理的原生 304；新协议全量切换后删除临时表示分支。所有新旧 HTTP writer 在激活前都必须维护新版本，不能靠读协议协商掩盖漏掉的旧 writer。

目录响应只返回稳定元数据，例如：

```json
{
  "items": [
    {"type": "file", "id": "uuid", "folder_id": "uuid", "name": "A.pdf", "node_version": "3", "size_bytes": 128, "mime_type": "application/pdf", "content_generation": "1"}
  ],
  "page": {"has_more": true, "next_cursor": "opaque-signed-cursor"},
  "snapshot": {"epoch": "uuid", "folder_id": "uuid", "children_revision": "11"}
}
```

这是目标表示，不要求保留旧字段名 `version` 来兼容所有历史前端。若选择保留 `version`，必须同样以字符串表达并在 OpenAPI 中明确节点语义，不能与 `children_revision` 混用。

目录快照构建、首屏/后续分页、304校验均不签发缩略图、预览或下载URL，也不批量附带这些URL。响应只含稳定元数据，不因客户端将来可能查看文件而提前签名。媒体描述与签名申请使用第13节的独立懒加载链路。

### 10.2 ETag

推荐使用弱 ETag，例如 `W/"dir1-<digest>"`，表示稳定业务表示等价，不要求 JSON 字节序完全相同。digest 输入至少覆盖：

```text
协议/表示格式版本、epoch、owner、folder、children_revision
规范化 sort、limit、页起点/游标语义、响应稳定字段投影版本
```

- `If-None-Match` 按 HTTP 弱比较规则解析，支持合法多值；不手工简单去引号再当整数。
- 目录版本不是单个页面的 ETag；同目录不同 sort/limit/page 必须区分。
- 200/304 都返回 ETag、epoch、可信截止时间等必要 headers；304 没有 JSON body。
- `Date`、`X-Cache-Valid-Until`、校验时间等动态元信息放 headers，不塞进稳定 body 后又声称 ETag 未变。
- 条件读取响应使用 `Cache-Control: private, no-cache`，禁止共享代理保存私有列表；应用 fetch 使用 `cache: 'no-store'` 关闭浏览器隐式 HTTP body 缓存，由应用仓库明确处理 304 和 IndexedDB。
- 根据协商设置恰当的 `Vary`，至少覆盖新表示协商及认证差异；`private` 不能替代服务端 principal 校验。
- 写结果、访问凭证、签名 URL 使用 `Cache-Control: no-store`；不要把 API 的策略套到独立缩略图字节缓存上。

### 10.3 写后最低版本

目录请求支持 `X-Min-Directory-Revision: <decimal-string>`，或等价的规范化 query；只表示请求 scope 的最低版本，不是授权凭证。

- Redis 低于该值时不能 304，直接受控从业务主库构建快照。
- PG 快照低于下界：先排查旧快照/延迟副本/错误 epoch；有限重试后返回可诊断冲突或暂不可用，不能返回低版本假装满足。
- 客户端不能伪造大版本使系统无限重试；格式、范围、请求总预算严格有界。
- 最低版本只在相同 epoch/scope 内比较，epoch 变化时旧下界转为旧缓存整体失效，不能跨代数值比较。

### 10.4 快照构建

所有需内容的读取使用短的、只读、`REPEATABLE READ` 事务：

1. 在业务主库建立 MVCC 快照，读取 scope 是否存在、归属、状态、版本和观察时刻。
2. 验证游标及请求最低版本。
3. 查询文件夹和 ready 文件的有界 keyset 页面，按数据库排序规则组合。
4. 构造同版本页面、下一页游标和 ETag。
5. 结束 SQL 事务，再执行 Redis 回填。事务中不等待 Redis、AI 或 MinIO。

同一版本可有多次 MVCC 快照读取，但只要所有列表事实修改都会 bump scope，它们在稳定表示上等价。不要每个 HTTP 分页保留一个长事务、exported snapshot 或常驻数据库游标。

快照构建后若 Redis 已有更高版本：不把旧 body 改贴新 ETag。首屏可有限重取一次；持续写入时允许返回自洽页面并标明实际版本，但不得违背最低版本。下一页请求严格检查快照版本，不允许悄悄混入更新数据。

### 10.5 游标

新游标签名绑定：协议版本、epoch、owner、folder、children_revision、sort、limit、最后 kind/name/id、表示格式版本。

- 不用账号级 content/ACL epoch。
- 不把游标当作访问授权；每次请求仍验证 principal 和 scope。
- 不给稳定游标随意加独立短 TTL，导致页面 304 后复用一个必然失效的 next cursor；失效由目录版本、epoch 和协议控制。
- malformed/篡改/跨 scope：422 `drive.invalid_cursor`；目录版本变化：409 `drive.cursor_stale`。
- 文件重命名改变排序位置，必须让其目录分页过期；去重不能修复分页漏项。
- 目录 B 变化不能使目录 A 的游标失效。

### 10.6 写接口与结果确认

创建、删除、移动、重命名、分享管理统一接收 `Idempotency-Key`。有修改前提的接口还接收明确的节点 `If-Match`，不能接受目录页面的弱 ETag 当作节点写版本。

目标写响应：

```json
{
  "operation_id": "uuid",
  "result": {"resource_id": "uuid"},
  "affected_scopes": [
    {"type": "directory", "resource_id": "uuid", "revision": "11", "state": "readable"}
  ],
  "epoch": "uuid",
  "receipt_expires_at": "2026-11-28T00:00:00Z"
}
```

例子中的时间仅用于说明字段，不是确定的保留策略。删除响应改成有结果体的 200，或采用明确可读 headers，确保前端拿到版本；不能继续 204 丢掉失效信息。

增加仅限当前用户的操作结果确认入口，如 `GET /api/v1/operations/:idempotencyKey`。成功返回原提交结果；未找到表示未观察到已提交成功，不得据此生成新 Key 再执行。原请求仍在进行时，结果确认与同 Key 重试均受预算控制。

## 11. 前端统一缓存仓库

### 11.1 代码组织建议

新增文件名可调整，但职责必须清晰：

```text
web/src/cache/database.js          IndexedDB schema、事务、配额与迁移
web/src/cache/session.js           账号/会话隔离、退出屏障
web/src/cache/revisions.js         scope、下界、epoch 与字符串版本比较
web/src/cache/repository.js        公共读取状态机、去重、失效、订阅
web/src/cache/directories.js       目录页面、分页链、root 与路径
web/src/cache/shares.js            分享状态桶、时间边界
web/src/cache/aiOverview.js        AI 概览与状态
web/src/cache/media.js             缩略图字节、临时 URL、引用释放
web/src/services/mutations.js      写操作身份、确认、受影响 scope 分发
web/src/hooks/useDirectory.js      页面订阅适配
```

不要把仓库状态塞进 `Drive.js`，也不要让 `MoveFileModal`、AI 文件选择器、分享导入目的地选择器各自保存独立网络缓存。可以继续 React 18 + Ant Design，无需因缓存改造更换 UI 框架或引入整套全盘同步库。

### 11.2 缓存定位与记录

逻辑键包括 `schemaVersion + epoch + userId + resourceScope + canonicalQuery`，页面键另含 page anchor。缓存完整 manifest：

```text
directoryRevision
pages: pageKey -> items / ETag / nextCursor / lastValidatedAt
complete
knownMinimumRevision
dirtyGeneration
```

- 分页大小与排序改变视为不同查询；账号、epoch、协议变化绝不复用。
- `knownMinimumRevision` 由服务端提交结果或可信跨标签页通知推进；不随页面 LRU 淘汰一起忘掉正在进行的写后屏障。
- 页面和 manifest 的持久写入在同一个 IndexedDB 事务完成，不能出现新版本 manifest 指向旧页面。
- dirty generation、请求序号和 session generation 是客户端并发凭证，不冒充 PG 业务版本。
- 业务节点名、版本保留在已确认快照；临时修改单独做 pending overlay，不能覆盖 confirmed snapshot 的版本标签。

### 11.3 读取状态机

```text
empty -> loading -> fresh
stored -> checking -> fresh(304) / replacing(200)
fresh -> stale/dirty -> checking
checking -> stale-error   网络失败，保留旧数据并提示
任意状态 -> forbidden/deleted   服务端确认后移除可见数据
任意状态 -> session-ended / epoch-changed   禁止旧结果进入新会话
```

- 初次进入可以先展示存量缓存，明确它正在校验；不能把它显示成刚验证的最新数据。
- 没 body 不发送条件请求；body 已淘汰但收到 304 时，只允许一次无条件重取，不能返回空列表。
- 304 只能确认该请求实际携带的缓存表示；若请求期间目录已经被写操作标脏，丢弃此 304。
- 当前目录版本变化，丢弃旧分页链，先加载新首屏。滚动位置可保留 UI 锚点，不能为了保住滚动位置拼混版数据。
- 避免在最后一页 append 时把同一页重复插入；按 page key 接纳，条目 ID 去重只作为额外防线。
- 网络/500/503 不视为空目录；401 先沿现有登录刷新契约处理，最终失效清会话；403/404 清对应可见数据并终止该资源的自动重试。

### 11.4 请求去重与旧响应拦截

同一会话/epoch/scope/query/page 合并 in-flight GET。每个订阅者可取消等待；仅最后一个订阅者退出后才取消共享底层请求，不能一个弹窗关闭就取消主页面请求。

每次响应和 IndexedDB 提交前重新检查：

1. session generation 未改变；
2. epoch 未改变；
3. scope dirty generation 未改变；
4. 该页请求序号仍有效；
5. 返回目录版本不低于当前已知下界；
6. 页面属于同一目录版本的 manifest。

只做 `AbortController.abort()` 不够，网络成功可能已经进入后续处理。丢弃晚响应时既不能改界面，也不能污染持久缓存。

### 11.5 导航与懒更新

- 路由保存 `folderId`，不靠层层 props 传整份目录树；页面从仓库订阅。
- 目录进入、窗口重新获得焦点、网络恢复触发合并校验；当前可见目录可定时校验。
- 未访问目录不预取；后台闲置目录不按固定周期逐个刷新。
- 面包屑、root 使用独立结构 scope；树结构变化可以使路径缓存过期，但不丢弃所有目录 children 页面。
- 通过路由返回上一目录时先复用已有页面，校验成功后保持同版分页和选择状态；变化后清理已不存在条目的选中状态。

### 11.6 存储、容量与账号隔离

- 内存用于活跃数据，IndexedDB 保存目录/分享/概览；缩略图字节另见第 13 节。
- `localStorage` 不保存大型目录 JSON；保留现有上传恢复线索，不做无关清理。
- 按条目数、页面数与估算字节数限制容量，LRU 淘汰旧页。持久化 quota exceeded、浏览器隐私模式、数据库升级失败应降级内存，不阻断网盘使用。
- IndexedDB 需要版本升级、损坏隔离、事务失败处理；重置只能清本应用自己的缓存，不清上传恢复和用户其他存储。
- 退出先同步切换 session generation、取消请求并隔离内存，再异步清该用户持久缓存；不能等 IndexedDB 删除完才隔离用户。
- 持久写还需在同一 IndexedDB 事务内检查账号的 storage fence。退出/清理更新该 fence，使已经排队的旧写要么先提交后被清掉，要么因 fence 改变被拒绝；仅在开启事务前做一次 JavaScript 判断不足以阻止晚写复活旧缓存。
- 页面关闭、退出、账号切换释放 object URL 和订阅。
- 浏览器缓存是本设备曾获数据的副本；服务端撤销不等于能远程擦除已下载数据，不作这种产品承诺。

### 11.7 多标签页

使用 `BroadcastChannel` 发送 `{userId, epoch, operationId, affectedScopes}` 提示；不广播 token、分享 Key、签名 URL 或完整列表。

同 scope 下界取单调最大值，重复通知可重复失效，不能反复追加条目。收到通知的未展示目录只标脏；当前展示目录合并刷新。旧 epoch 或其他账号消息直接忽略。通知不是服务端授权依据，也不保证其他设备实时收到变化。

## 12. 写操作的客户端状态与幂等

### 12.1 操作身份

- 用户确认一次逻辑操作时创建随机 Key，固定请求指纹；网络重试、登录刷新后重试、结果确认继续使用同一 Key。
- 自动重试不重新生成 Key；防抖、按钮禁用只是交互措施，不是幂等保障。
- 页面重载后仍需确认的操作，保存最小 pending mutation 记录：owner、Key、action、资源/目标、非敏感指纹、创建时间与确认状态。首版不实现离线新建写任务。
- 失败的旧操作与用户明确新发起的操作区分。用户修改了目标/名称等参数就是新逻辑操作，必须新 Key，不能悄悄改旧请求。

### 12.2 操作状态

```text
prepared -> submitting -> committed
                      -> rejected       明确业务拒绝且未提交
                      -> confirming     超时、连接中断、结果不确定
confirming -> 查询回执 / 同 Key 重试 -> committed / rejected / 继续待确认
```

超时不得直接提示“删除失败”并把按钮恢复为无限新建操作。确认期间可以显示“结果确认中”。结果最终确定后才清 pending 记录；回执保留期外不得盲目重放。

### 12.3 本地变更

- 成功后把受影响 scope 的已知下界推进，标脏并取消旧代次读取。
- 当前目录立即刷新；未展示目录等待下次打开。
- 删除/改名可以用 pending overlay 提升反馈，但写被拒绝要撤掉 overlay 并校验，不覆盖新版本 confirmed 数据。
- 成功回执重复到达不会再增加本地条目、重复加配额、重复创建通知。按 operation ID 处理完成提醒去重，缓存失效本身必须可重复执行。
- 服务端已经提交但后续客户端读取失败，仍显示操作成功及目录更新失败，不把它改写成业务失败。
- 上传创建成功不等于文件入盘；`TransferContext` 在最终完成、取得 `completed_entry_id` 和目录下界后通知仓库。恢复轮询也只能发出一次逻辑完成事件，但重复失效允许。

### 12.4 服务端幂等验收规则

- 回执命中前仍验证当前登录 principal 和请求指纹；不重新要求旧源分享仍有效。
- 重放返回原提交结果和受影响版本，不重新触发 outbox、配额、引用或版本推进。
- 资源已被后续删除时，返回过去成功事实及资源 ID，不自动恢复；界面另读当前状态。
- 同 Key 并发至少验证多实例情况下只有一份业务效果；回执必须靠数据库唯一性/锁保护，不能只靠 API 内存 Map。
- 分享创建的敏感结果只向同一 owner、匹配原请求回放，并使用 `no-store`；回执查询不能绕过访问控制泄露其他人的 Key。

## 13. 预签名、缩略图与媒体

### 13.1 URL 与字节分开

签名 URL 是有时限的访问能力，不是内容身份。URL 字符串变化不代表缩略图变化；URL 仍存在也不代表没过期。

- URL 只保存在内存，记录服务端 `expires_at` 和时钟偏差估计；到期前留安全余量。
- 签名只在实际需要读取对应字节、且没有可用字节缓存或用途匹配的有效URL时申请。目录浏览不提前给全部文件签名，刷新目录快照也不刷新签名。
- 同文件同用途正在签发的请求合并；不让每个图片组件单独请求一次。
- 预览大图与缩略图分开，不因列表展示而下载所有原图。
- 已有分片上传的 part ETag 与目录 ETag 无关，不修改其确认和恢复协议。

### 13.2 缩略图缓存身份

至少绑定 owner/entry 访问范围、object ID、content generation、variant 规格与 variant 发布版本。相同字节可由底层对象复用，但不能因跨 owner 内容相同跳过授权。

第一版可用独立 CacheStorage 保存受限大小的缩略图 Blob，以应用控制的、含账号与世代的合成 Key 定位；元信息存 IndexedDB，展示时创建 object URL。无需为此引入 Service Worker。CacheStorage 不可用就降级内存/浏览器原生图片缓存。

缩略图独立版本由服务端的媒体发布事实产生：原文件内容世代、variant规格或发布版本变化，都会改变媒体身份；仅重签URL不改变媒体身份。后台缩略图发布不推进目录children版本，所以不能拿目录304证明缩略图仍是最新。

已有字节仍需按独立媒体校验规则确认版本：进入可见区域、重新获得焦点或媒体描述可信期届满时，合并请求服务端当前描述；新鲜描述可短期复用。可信Redis媒体记录可完成轻量版本校验，缺失/不可信时按现有恢复协议读PG，不能为每张图固定查询一次PG，也不能只保存本地版本永不校验。

先校验身份并检查字节缓存，再决定是否申请URL。身份未变且本地有字节时，即使旧URL已经过期，也不重签、不下载。删除/退出清理对应索引和URL，容量回收有界。不要持久缓存原始大文件或公开分享访问凭证。

### 13.3 批量媒体描述

增加批量媒体描述接口，限制最多100个entry；由前端统一仓库收集当前视口内需要校验的缩略图，短窗口合并成一个请求，API批量处理。不是API替客户端扫描整个目录，也不为尚未进入视口的文件预签名。请求尚未发出前图片已经离开视口，则从待处理集合移除；底层请求已经共享发送时保留其他订阅者，取消或丢弃本项无用结果。

每项至少携带entry ID、缩略图规格、已缓存媒体身份、是否实际存在该身份的本地字节，以及是否希望在确实需要下载时申请URL。允许额外提示同身份/用途是否已有可用URL。这些字段只是节约签名的客户端提示，不能证明访问权限，也不能让服务端跳过新签发所需授权。

接口默认只校验/返回描述；对可见缩略图，客户端可以明确设置 `acquire_url_if_needed=true`，在同一批请求中让服务端逐项执行以下分支，减少额外往返：

| 当前媒体状态与客户端缓存 | 批量接口行为 | 客户端行为 |
| --- | --- | --- |
| 版本/身份相同，且本地有字节 | 返回unchanged和当前描述，不签名、不返回新URL | 直接展示本地字节 |
| 版本/身份相同，无本地字节，有同身份同用途有效URL | 返回当前描述，不重签 | 复用URL下载 |
| 版本/身份相同，无字节也无可用URL | 明确请求懒签发时，授权后返回该项URL和expires_at | 下载并按媒体身份缓存字节 |
| 服务端已有新版本 | 返回changed和新描述；确需获取且已允许懒签发时，为新版本授权并签名 | 获取新字节，不能将旧字节标为新版本 |
| 尚未生成或不支持该规格 | 返回not_ready/unsupported，不签名 | 显示占位图，not_ready短期再检查 |
| 文件不可访问或已删除 | 返回逐项拒绝/不存在，不签名 | 清理可见项，停止该资源自动重试 |

混合批次按项决策：即使其中两张需要新URL，也不能给其余已有可用字节的图片全部签名。目录页面ETag与各项媒体版本分别校验；此POST批量接口可以用逐项unchanged/changed表达，不假装整个混合批次都是HTTP 304。

如果先查描述、后从CacheStorage读取时才发现字节已被淘汰，则只对确实缺失的项目追加一次受限批量URL申请，不重新读取目录快照。首次新签发仍由服务端确认当前访问与对象/variant状态，可批量SQL减少往返；单纯命中描述校验不触发签名所需的业务SQL。

Redis媒体记录仅存媒体版本、状态和必要定位信息，遵守本计划的证据可信期/回填凭证/Outbox投影协议，不保存URL。media-worker发布variant时同事务推进对应媒体修订并登记投影意图；签名及字节下载均在事务外。

variant not ready 不可永久负缓存，应短期检查或随 media 发布版本失效。不能把旧原图 URL 当作新缩略图发布成功。

### 13.4 过期和失败

- 使用 `Date`/服务端时间与本地单调经过时间估算寿命，页面恢复后重新检查。
- URL到期只使该访问能力不可复用，不使目录快照、匹配的缩略图字节或AI概览自动失效。没有字节访问需求时不因URL到期后台定时重签；下次实际需要获取时再申请。
- 明确过期错误可重新申请一次 URL，再重试字节 GET；不把所有 403 都认作过期，不无限循环。
- 新 URL 申请返回 401/403/404，停止并更新可见状态。
- 进行中的下载是否跨越 URL 到期由对象存储授权语义决定，不能因为客户端计时到期强制重启已成功的传输。
- 本人文件已签发的 URL 通常在有效期内仍可使用；不宣称删除能撤回已经签发的能力。
- 公开分享继续走现有逐次授权闸门；不改成可绕过撤销的长期直连 URL。

### 13.5 原文件下载与预览按用户动作签发

原文件下载仅在用户点击下载后进入签名链路，不因构建目录快照、渲染文件行、悬停、缩略图加载或后台刷新提前申请。沿用或重构 `GET /api/v1/files/:fileId/download-url`，它是按需签发入口，不属于目录响应的一部分。

```text
用户点击下载
  → 查内存中该账号/文件/内容世代/下载用途及响应参数匹配的URL
      → 有且寿命足够：直接复用
      → 没有或即将过期：合并同用途在途申请
          → API确认当前访问与对象状态
          → 返回URL + expires_at + 内容身份
  → 浏览器经同源storage入口直接从MinIO下载原文件
```

文件名、Content-Disposition等响应参数也参与下载URL复用身份，改名后不能用仍带旧下载文件名的URL冒充最新结果。本人下载字节不绕经Go API；公开分享继续采用现有逐次授权入口，二者不要混为一套长效直链。

原图/PDF等预览仅在用户打开预览时申请对应用途URL；若已打开且发生明确过期错误，按第13.4节有界刷新。下载用途、原图预览用途和缩略图用途分开缓存，不随意互换URL。

## 14. AI 概览与独立状态缓存

### 14.1 稳定列表不夹带 AI 状态

新 children 表示不调用 `FileStatuses`，也不把 `ai_status` 放进目录缓存。页面先显示文件，独立请求可见文件的状态；AI 不可用不拖住目录导航。

现有 `GET /api/v1/files/:fileId/ai` 可作为概览路由，另提供受限批量状态读取。避免每个文件一条请求，避免为不可见目录持续轮询。

### 14.2 概览版本

在 AI PG 增加用途明确的对象/内容世代/profile 概览修订号，或等价的稳定 active pointer/能力版本组合。首选显式单调 overview revision，方便 Redis 投影。

- 标识覆盖 object、content generation、profile ID/revision、AI 发布修订和表示格式。
- 摘要、向量、文本和来源的 active pointer 不同，概览版本必须覆盖所有实际展示字段。
- 只要概览稳定表示变化，在其权威 AI 事务内推进修订并登记投影意图；不能仅在“第一次索引成功”更新一次。
- 仅控制库变化的作业进度放在独立 job/status 轮询，不借用 AI 内容发布修订来声称进度不变。
- 文件名/位置属于业务节点，重命名不重算摘要；若概览响应包含这些字段，表示 ETag 必须组合节点版本，或将其从 AI 稳定 payload 分开。

### 14.3 校验与授权

- 命中概览缓存时，API 可通过可信 file scope + AI revision 的 Redis 元信息确认 304，不为此同步调用 core grant/AI RPC/业务 SQL。
- file scope 的 owner/entry/可见状态必须来自曾经授权的 PG 观察，采用同样可信期限与回填凭证；不能只知道 object ID 就给任意用户确认数据。
- 真正需要获取新概览时，继续按现有 core 服务身份和 scope grant 授权，通过 AI query RPC 从 AI PG 读取；禁止给 API 或 AI query 接回跨库 JOIN。
- 新的 AI Redis 投影与业务 cache projection 共用缓存基础库，但权威事实、事件来源和回执各留在本域；不要把 AI 状态镜像成业务 PG 事实表。
- AI publisher 的投影失败也需要持久恢复。可在 AI PG 同事务登记小型投影意图，再由已有控制系统接管和 cache worker 执行；这是投影意图，不另造 AI 任务执行权威。
- 正在构建的概览短期刷新；稳定成功结果可长期保留本地，但仍按版本校验。禁用、unsupported、失败可短缓存，不能永久缓存 503。

完整 AI 缓存属于首版交付范围，但施工应在目录闭环之后实施；不能靠“以后再说”留下目录对 AI 的同步依赖。

## 15. 分享列表、历史、自然过期与独立导入

### 15.1 产品语义

- 分享入口可过期、撤销或因源文件删除而失效。
- 成功导入后是接收者自己的 entry 与对象引用，后续原分享失效不撤回导入结果。
- 分享历史的名称等快照可保留，不要求随原文件改名同步更改。
- 当前无复杂分享类别，不新增读写协作、权限继承、挂载关系或远程删除别人文件。

### 15.2 分享缓存 scope

owner 的 `shares_revision` 作为事实修订，前端查询键还包含 status、limit、cursor。所有状态页的集合会因创建、撤销、期限修改、源删除发生变化，所以推进同一分享集合版本，标脏各状态桶。

创建/撤销/修改分享不影响本人目录列表；从这些路径删除不必要的 `ownerepoch.BumpACL` 前，确认它们确实不再改变 core/AI 访问语义。不能误删真正用于业务权限撤销的版本机制。当前 private owner 文件访问与公开分享状态分离，新代码应按此事实明确建模。

### 15.3 自然过期不靠写版本

这是强制实现项：分享在时间到达时即使没有 UPDATE，active/expired 查询结果也会变化。只比较 `shares_revision` 返回 304 不正确。

PG 分享快照必须计算：

- 当前数据库时间；
- 当前事实修订；
- 当前时间窗口标识 `temporal_revision`，可由已跨越的最近相关过期边界稳定导出；
- owner 全部相关分享中最近的未来过期时间 `next_boundary_at`。

“相关”至少包括仍未撤销且源未删的分享，不能只扫描当前返回页。**expired 结果为空时也要知道哪个 active 分享将到期；否则空 expired 页会一直 304。** 为按 owner 和 expiry 求边界增加合适索引，不在每次 Redis 命中时执行 SQL。

分享 Redis 记录包含上述窗口标识和边界，`valid_until` 取普通可信截止与下一边界的更早者。到边界后禁止旧时间窗口 304，重新从 PG 构建。

分享 ETag/游标绑定 `shares_revision + temporal_revision + 查询条件`。跨边界后旧分页返回 `share.cursor_stale` 并从首屏重取。客户端可以按时间先把已到期行标为过期，但不能据此自行构造完整 expired 分页或宣布新时间窗口已校验。

过期计时只影响管理页显示；实际新导入、公开内容访问仍按 PG 当前时间确认。前端不能因为缓存显示 active 就获得访问权。

### 15.4 修复导入幂等确认顺序

当前 `sharing.Service.Import` 先 `AccessWithContext` 检查原分享，再读取 `share_imports`。这会使“已成功但响应丢失”的请求在原分享撤销/过期后无法确认成功。

目标顺序：

1. 验证当前登录用户，规范化 share ID、目标目录、幂等 Key 和请求指纹。
2. 优先查该用户同 Key 的成功回执；匹配则回放已提交结果，不重新要求源分享或目标目录仍有效。
3. 没成功回执才进行首次导入事务，锁定源/分享/对象/目标，按 PG 当前时间校验分享和 access token。
4. 同事务创建 entry、增加引用、扣配额、推进接收目录版本、记录导入历史/统一回执和 Outbox。
5. 在业务锁后再次确认幂等身份，处理并发首次请求；只读预查不能替代事务内唯一性。

同 Key 目标变化冲突；其他用户不能查到回执；已经导入后文件被接收者自己删除，只确认过去成功，不重新导入。原分享已失效时使用新 Key 的新导入继续拒绝。

### 15.5 管理操作幂等

- 撤销第一次成功，响应丢失，同 Key 重放应返回原成功；不能因为现在已经 revoked 就返回新的业务失败。
- 对已经 expired/revoked 的分享新发起修改，继续遵循当前“失效分享只读”的产品规则，不顺带增加复活能力。
- 分享创建、修改期限、撤销都使用统一 mutation 协议；前端 `ImportShareModal` 已有内存 Key，但要接入持久确认与统一状态，不因重新打开弹窗自动掩盖未知结果。

## 16. 接口施工清单

目标路由可在 P0 做一次统一命名调整，此后必须以 OpenAPI 和前后端契约为准，不能每阶段发明不兼容字段。

| 路由/区域 | 目标改造 | 命中时允许的外部访问 |
| --- | --- | --- |
| `GET /folders/root` | 缓存 root ID/节点，结构 scope ETag | Redis/本地控制租约；不每次查 PG |
| `GET /folders/:id/children` | 稳定列表、目录修订、304、最低版本、签名游标 | Redis 轻量校验 |
| `GET /folders/:id/breadcrumb` | tree scope 与节点身份约束、独立 ETag | Redis；需新路径时 PG |
| `GET /files/:id` | 文件节点/read scope ETag | Redis；不能凭 object ID 跨 owner |
| 文件/目录 POST/PATCH/DELETE/move | 统一 mutation 与受影响 scope | 写事务必须访问 PG |
| `GET /operations/:key` | 当前用户的结果确认，`no-store` | PG 回执读取 |
| `GET /shares`、`GET /shares/:id` | 分享事实修订 + 时间窗口 + 条件读取 | Redis；边界跨越回 PG |
| 分享 POST/PATCH/DELETE/import | 幂等、分享独立版本、导入结果确认 | PG 当前事实 |
| 公开分享 resolve/content/file | 保留当前授权闸门，不因管理列表缓存放行 | 允许 PG 授权；不进入普通私有列表 304 优化 |
| `POST /files/media-descriptors`（新增建议） | 可见缩略图批量版本校验；仅显式需要且缺字节/有效URL的项目懒签发 | 可信描述校验走Redis；新签发授权允许批量PG |
| `GET /files/:id/download-url` | 仅点击下载时申请，按内容身份/用途/响应参数复用内存有效签名 | 新签发需服务端授权，允许PG |
| `GET /files/:id/preview` | 仅打开预览或实际获取缺失媒体时按需调用，不随目录快照预签名 | 新签发需服务端授权，允许PG |
| `POST /files/ai-statuses`（新增建议） | 受限批量、可见文件状态、独立修订 | 可信版本可 Redis 校验；需内容走授权 RPC |
| `GET /files/:id/ai` | AI 概览独立 ETag，file scope + AI revision | 命中校验不调用 AI/core/PG |
| 上传 session GET/完成结果 | 最终完成可返回目标目录修订；活动状态短轮询 | 不因目录缓存隐藏实际上传状态 |

公共版本下界协议应扩展到 share/tree/file 等 scope，可统一为 `X-Min-Scope-Revision`，目录专用命名在实现前统一选定。组合 AI 表示的多个 scope 可由受限请求参数携带各自下界；不能把不同 scope 的数字取一个全局最大值。

客户端可先对已有内容 GET 使用条件请求。若新增批量 `POST /cache/validate`，限制最多 100 个 scope，返回逐项 unchanged/changed/missing/expired；missing 不触发批量无界 SQL，客户端只对实际需要的数据取内容。批量校验是减少网络往返的增强，不能成为首版正确性的依赖。

OpenAPI 要同时描述：版本字符串、ETag 与其他 headers、304 空 body、所有分页错误、最低版本未满足、幂等冲突、结果确认、时间边界和缓存 epoch。

## 17. 源码改造地图与保留边界

### 17.1 后端

| 文件/目录 | 施工职责 |
| --- | --- |
| `backend/migrations/` | 版本、回执、控制元信息、权限和索引迁移；新编号施工时确认 |
| `backend/internal/readversions/`（新增） | scope 模型、事务 bump、快照版本、投影事件 |
| `backend/internal/readcache/`（新增） | Redis 记录、Lua、填充凭证、可信期限、namespace、降级与 metrics |
| `backend/internal/mutation/`（新增） | 幂等身份、请求指纹、原子回执、敏感结果加密与确认 |
| `backend/internal/drive/service.go`、`files.go`、HTTP 文件 | 写影响矩阵、同快照页面、新游标、读路径去 owner SQL、稳定表示 |
| `backend/internal/upload/service.go`、`async_commit.go`、HTTP | 秒传、后台最终提交、session 完成结果版本 |
| `backend/internal/sharing/service.go`、`management.go`、`http.go` | 独立分享版本、自然过期、幂等确认、历史语义 |
| `backend/internal/media/service.go`、`async.go` | variant 身份与发布修订，批量描述支持 |
| `backend/internal/aigateway/http.go`、`status.go` | 拆目录依赖、AI 独立条件请求、批量状态 |
| `backend/internal/aisystem/`、`backend/ai-migrations/` | AI 概览修订与发布后投影意图 |
| `backend/internal/asynccontrol/` | 新任务定义、预算/纯命令分类、控制协议验证 |
| `backend/internal/asyncjobs/planner.go`、新 cache adapter | 订阅冻结计划、投影执行与回执 |
| `backend/internal/bootstrap/`、`cmd/cache-worker/`（新增） | 新依赖注入与角色启动，不强绑 MinIO |
| `backend/internal/platform/config/`、`dependencies/` | 按角色校验、连接权限、预算 |
| `backend/api/openapi.yaml`、`internal/contract/api.gen.go` | 新 API 契约及生成物 |
| `backend/internal/ownerepoch/` | 不再支配目录缓存；保留仍用于 core/AI grant 的事实版本 |

### 17.2 前端

| 现有入口 | 目标 |
| --- | --- |
| `web/src/services/api.js` | 区分 body/304/错误并返回必要 headers，保持登录刷新和取消 |
| `web/src/services/drive.js`、`share.js`、`ai.js` | 传递条件、版本下界、mutation Key，不各自隐藏重试 |
| `web/src/pages/Drive.js` | 仓库订阅、同版分页、独立 AI/媒体、路由目录 |
| `web/src/components/MoveFileModal.js` | 共享目录仓库，弹窗取消不影响其他订阅 |
| `web/src/components/ImportShareModal.js`、`ShareModal.js` | 幂等操作、结果确认、到期和未知结果处理 |
| `web/src/pages/Shares.js` | 状态桶缓存、自然过期与分页重启 |
| `web/src/pages/AIWorkspace.js`、AI 概览/摘要弹窗 | 接入独立 overview 缓存；搜索与问答仍独立 |
| `web/src/contexts/AuthContext.js` | 账号隔离和退出屏障 |
| `web/src/contexts/TransferContext.js` | 最终完成使目录失效，保留恢复线索 |
| `web/src/App.js` | 仓库 provider 生命周期与目录路由 |

### 17.3 配置与脚本

- 新变量同时修改 `platform/config`、compose 公共环境锚点、`.env.example`、`.env.no-ai.example`，保持模板键一致。
- 新角色加入 `local-run.sh`、`up.sh`、status/logs、健康与 metrics；reader 初始化脚本授予新表最小权限。
- 若需修改 proto，更新对应源文件、生成 pb/pbv2/core，并运行 proto-check；不手改生成代码。
- 不在代码里硬编码另一个 Redis/PG 地址；宿主机地址继续由 `deploy/.env` 派生。
- 不自动覆盖实际 `.env`、生产数据、已运行任务和既有队列；不 purge、FLUSHDB 或重跑 async-import。

## 18. 候选预算与配置

以下仅是实现起点，全部未经过容量测试，施工后应依据证据校准。

| 参数类别 | 候选起点/原则 |
| --- | --- |
| Redis 访问 | 请求内总预算约 50ms，避免多次调用各占 50ms 放大尾延迟 |
| 填充等待 | 约 40ms；超时后受控回源或 503 |
| filling 实例寿命 | 约 3s；快照/请求超时小于该值，逾期填充必须被拒绝 |
| 版本证据可信期 | 约 60s；这是服务端确认期限，不是客户端数据保留期限 |
| 时钟余量 | 初始约 2s，需监测 PG/Redis/API 时差；不能靠固定余量掩盖失控时钟 |
| API 控制面租约 | 约 20s，后台约 5s 刷新；失效后不再 304 |
| 当前目录前台校验 | 约 30s，focus/reconnect 合并触发；idle/隐藏页停止高频校验 |
| AI 活动状态 | 按服务端 poll hint/退避，终态降低刷新频率 |
| URL 安全余量 | 按 TTL 的合理比例和至少数秒计算，不能超过 URL 本身寿命 |
| 客户端缓存 | 必须同时限制内存页数、持久数据和缩略图字节；给开发默认值并暴露观测 |
| 回源并发 | 每 API 独立小预算，必须留出写事务连接；全局风险按副本数计算 |
| cache worker | 小并发起步，独立队列/prefetch/连接预算，不与 GC 争用大批量工作 |
| 回执 payload 保留 | 依业务重试/离线恢复窗口确定，不硬编码示例日期 |

配置建议命名：`CLIENT_CACHE_ENABLED`、`READ_CACHE_PROTOCOL_VERSION`、`READ_CACHE_PROOF_TTL`、`READ_CACHE_FILL_TIMEOUT`、`READ_CACHE_REDIS_BUDGET`、`READ_CACHE_FALLBACK_CONCURRENCY`、`READ_CACHE_CONTROL_LEASE`、`READ_CACHE_CLOCK_MARGIN`。实际实现可合并，但配置、默认值、角色依赖和开关语义要在 P0 冻结。

回执 payload 过期后，默认保留紧凑的 Key/请求指纹/成功身份屏障；需要清掉屏障时，必须另有能拒绝过期重试 Key 的协议。不能删除所有记录后悄悄把同 Key 当成首次写入。

## 19. 分阶段施工与完成门槛

所有复选框初始未完成。施工者每完成一项，记录实际修改、执行命令、结果、skip、运行环境与剩余风险。阶段完成不等于已部署。

### P0：冻结契约与故障模型

- [ ] 重新读取 AGENTS、当前源码、Git 状态；确认真实控制协议、迁移版本和所有活跃 writer，避免覆盖用户修改。
- [ ] 冻结 scope 类型、目录/节点/路径/分享/AI 表示、ETag/header/cursor/error 规则。
- [ ] 明确两个核心不变量：正常目录 304 无业务 SQL；所有稳定列表事实变化都原子推进对应版本。
- [ ] 完成新锁顺序矩阵、迁移回填窗口、权限 grant 表、回执保留与敏感创建响应重放方案。
- [ ] 把“Key 丢失 + 慢回填”“旧消息刷新 TTL”“分享空 expired 页自然变化”“写后旧 304”写成首批可执行测试。
- [ ] 选择新缓存能力以真实 v3 就绪为激活条件；若未就绪，先按既有 v3 交接方案处理，不改写此处任务权威。

完成门槛：接口和安全重建协议已经具体到实现无需再猜；本计划中的候选命名可更新一次并注明最终选择。

### P1：PG 版本与业务写闭环

- [ ] 新迁移、回填、root/用户初始化、墓碑、索引和最小权限。
- [ ] `readversions`、统一 mutation 回执、请求规范化与唯一性。
- [ ] 覆盖第 6 节全部写入口，包括秒传、分享导入、后台 finishAsync、源文件删除影响分享列表。
- [ ] 新版本在数据库提交后返回；回滚/no-op/幂等重放不重复推进。
- [ ] Redis 调用全部在事务外，领域 Outbox 和新投影事件原子保存。
- [ ] 同用户不同目录并发、双向移动、删除对创建/分享/导入的锁顺序测试。

完成门槛：不启用客户端 304，也能通过业务事务与幂等测试证明版本维护完整。旧缓存临时运行不作为新版本正确性的证据。

### P2：Redis 脚本与故障恢复

- [ ] 实现 bigint 字符串比较、记录格式、BeginFill、FinishFill、AdvanceCommitted。
- [ ] 实现固定可信期、时钟余量、损坏记录处理、不可随 GET 续期。
- [ ] 实现 namespace/控制租约和关闭条件读取、换代、排空/确认步骤。
- [ ] 实现熔断、同 scope 合并、回源并发与503预算。
- [ ] 真实 Redis 脚本测试覆盖丢失、驱逐、过期、乱序、重复、旧凭证与新代际。

完成门槛：不能用仅 Map/mock 的测试宣称 Lua 原子性和 Redis 恢复正确。

### P3：API 与异步投影闭环

- [ ] 新快照查询、独立目录游标、稳定列表响应、ETag/304/最低版本。
- [ ] 新 cache event registry、planner、v3 adapter、专用角色/队列和回执。
- [ ] 同步更新失败、API 提交后崩溃、Lua 后回执前崩溃、控制确认丢失可恢复。
- [ ] 最终 reconcile 只读，预算耗尽有明确终态与告警。
- [ ] root/breadcrumb/file 独立校验，任何“正常命中先查 PG”的旧调用都从新路径移除。
- [ ] OpenAPI、生成物、配置模板、角色启动与权限脚本一致。

完成门槛：两 API 的真实 HTTP 场景证明 writer 与 reader 跨实例工作，稳定 304 的请求 span 无业务 SQL、无 AI RPC。

### P4：客户端目录缓存与 mutation

- [ ] api 层显式区分 304，传递响应 headers、取消和现有登录刷新语义。
- [ ] 统一内存/IndexedDB 仓库、事务 manifest、LRU/配额降级、账号与 epoch 隔离。
- [ ] Drive、移动弹窗、目的地选择共用读取；路由恢复、同版分页、旧结果拒绝。
- [ ] pending mutation、同 Key 重试/回执确认、写后最低版本、overlay 与 confirmed 分离。
- [ ] 多标签页失效、focus/reconnect、隐藏页面降频、退出清理。
- [ ] 上传最终完成接入目录仓库，恢复轮询不重复产生文件或成功提示。

完成门槛：真实浏览器目录往返不重复下载未变列表；各种晚响应和账号切换不会污染持久缓存。

### P5：分享、媒体、AI 的独立缓存

- [ ] 分享自然过期窗口、所有状态桶、空 expired 页和跨时间边界游标。
- [ ] 导入成功后分享失效仍可确认原结果；新导入仍被拒绝。
- [ ] 分享管理从普通目录失效解耦，保留公开访问闸门。
- [ ] 可见缩略图独立版本批量校验、按项懒签发、URL安全寿命、缩略图Blob缓存、403/过期单次刷新；目录快照禁止签名，原文件只在点击下载/打开预览时申请。
- [ ] AI PG 概览修订、投影意图、AI overview 条件请求、独立批量状态。
- [ ] 删除目录主响应中的 AI 依赖，AI 故障不影响目录 304 和元数据读取。

完成门槛：不能只完成目录后把已约定的分享、媒体、AI 概览永久留在旧请求模式；可分次提交，但最终验收覆盖全部。

### P6：切换与旧读缓存退役

- [ ] 在未激活 304 时完成所有 writer 部署和新版本回填审计。
- [ ] 启动 cache worker，确认 Relay 已接管新事件、无未知类型或无消费者队列。
- [ ] 新 namespace 冷启动、受控小流量启用新客户端，观察 304/回源/写后下界。
- [ ] 关闭普通目录 `JSONStore`、旧 clearFolder/clearFile、旧 owner 游标和废弃状态注入；审计其他使用者后精确删除代码。
- [ ] 删除临时新旧表示分支并更新 AGENTS/当前架构说明；保留仍供 core/AI 授权使用的 epoch。
- [ ] 开关回退验证：停用 304 后返回无条件 PG 快照，业务版本、回执、Outbox 继续保留。

完成门槛：只剩一个新目录缓存协议。不能长久保留两套失效系统并让后续对话猜哪个生效。

### P7：隔离 staging、故障验收与报告

- [ ] 专用业务/控制/AI 数据库与 MQ vhost，真实 Redis 和对象存储；迁移与角色权限先验证。
- [ ] 校准连接、消费者、回源并发等预算，再部署完整隔离 staging，最后做容量测量。
- [ ] 执行第 20 节故障矩阵和真实浏览器工作流。
- [ ] 给出前后相同负载的 SQL/传输/延迟对比，记录客户端冷/暖缓存条件。
- [ ] 写实施记录、测试证据、运行/部署状态、未完成事项和风险；全部检查未完成不得标记整体完成。

未经明确部署授权，不把隔离验证推进成现有环境切换。任何验收报告不得把 fake provider、单机测试当作跨主机 HA 或生产容量认证。

## 20. 验收测试矩阵

| ID | 场景 | 必须证明 |
| --- | --- | --- |
| D01 | 同目录创建/改名/删除 | 正确 scope 一次推进，页面事实与版本同事务 |
| D02 | 修改目录 B，继续翻目录 A | A 的 ETag/游标仍可用 |
| D03 | A→B 与 B→A 并发移动 | 无反锁、两目录均推进、无丢失引用 |
| D04 | 事务失败/配额不足/名称冲突 | 无部分 entry、版本、回执、Outbox 提交 |
| D05 | 秒传/后台上传/导入 | 无 HTTP 写旁路漏版本，最终完成后可见 |
| D06 | 目录节点改名/移动 | 父列表与路径更新，子内部页面保持可复用 |
| D07 | 删除目录墓碑、旧事件重放 | 不复活已删目录 |
| R01 | 回填 10 在提交 11 后返回 | 不能覆盖 11 |
| R02 | 提交 11 后 Key 被删，旧 fill 10 返回 | 凭证不匹配/记录丢失，拒绝旧填充 |
| R03 | filling 过期后另一个填充接管 | 旧实例不能发布 |
| R04 | 消息 11/12 重复乱序 | 版本不下降，不误删，不用旧消息续期 |
| R05 | 旧事件在证据期后首次投递 | 不用消费时刻给旧事实续命，重读当前 PG |
| R06 | bigint 超过 2^53 | 比较和序列化精确 |
| R07 | Redis 超时/故障/熔断 | 正常回源有预算，超限503，无假304 |
| R08 | 切到保存旧数据的 Redis | 绝对可信期限生效，换代后旧 Key 不再使用 |
| R09 | API 未收到换代通知/控制源断开 | 旧控制租约到期停止304，不能永远信旧代际 |
| R10 | PG 恢复/PITR | 新 epoch，旧高版本与旧客户端下界不污染恢复后数据 |
| H01 | 合法 ETag 多值/弱比较 | 正确304与空body，格式异常不导致越权 |
| H02 | 跨 owner/目录/sort/limit/cursor | 不错误复用304或内容 |
| H03 | 稳定目录连续条件读取 | 每个请求的业务 SQL=0，AI/core RPC=0 |
| H04 | Redis 低于写后下界 | 不返回旧304，内容来自主库并满足下界 |
| H05 | PG快照与并发写交错 | body/版本/next cursor自洽，不改贴较新标签 |
| H06 | 新旧协议/epoch混用 | 拒绝旧游标，客户端明确清旧缓存 |
| A01 | 同Key多实例并发写 | 一个效果、一个回执、不重复版本/配额/Outbox |
| A02 | PG提交后响应丢失 | 同Key确认得到原成功，不重新执行 |
| A03 | 同Key不同参数/不同action | 冲突，不能执行第二种操作 |
| A04 | 业务成功后资源又被删除 | 回放过去结果，不复活资源 |
| A05 | 回执payload过期 | 屏障/过期Key协议阻止同Key再次执行 |
| Q01 | 提交后API崩溃，未更新Redis | Outbox仍接管并补偿 |
| Q02 | Lua成功后worker崩溃 | 重放脚本安全，回执与控制可完成 |
| Q03 | 回执提交后控制连接失败 | 只恢复控制完成，不重复业务效果 |
| Q04 | 最后reconcile/预算耗尽 | 只查回执，证据保留，明确needs_attention |
| Q05 | MQ中断/重复/旧协议消息 | 有限重试与隔离，无purge、无双权威 |
| F01 | 同页多个订阅者，取消其中一个 | 其余订阅正常，底层请求不过早取消 |
| F02 | 旧200/304在本地写后返回 | 不改界面、不污染IndexedDB |
| F03 | 页面重复返回/新旧分页交错 | 按页接纳，不重复append、不混版 |
| F04 | 页面缓存被淘汰后收到304 | 一次无条件恢复，不显示空列表 |
| F05 | 退出、换账号时响应/IDB写入仍在途 | 不跨账号写入或显示 |
| F06 | IndexedDB不可用/配额满/升级失败 | 内存降级，核心操作可用 |
| F07 | 多标签页重复失效通知 | 下界不回退，无重复数据与成功提示 |
| F08 | 网络失败、恢复、页面隐藏/唤醒 | 不当空目录，不后台全盘刷新 |
| S01 | 已导入后原分享撤销/过期/源删除 | 接收者文件仍能按自己权限使用 |
| S02 | 导入成功响应丢失后原分享失效 | 同Key仍可确认；新Key新导入拒绝 |
| S03 | active/expired自然边界，无数据库写 | 旧时间窗口不304，状态桶与游标正确更新 |
| S04 | expired为空且将到期分享不在返回页 | 全局相关下一边界仍使缓存失效 |
| S05 | 管理分享变化 | 不使无关目录/AI scope失效 |
| S06 | 分享访问凭证、撤销及旧下载入口 | 不因管理缓存绕过公开内容闸门 |
| S07 | 分享创建响应丢失 | 同Key可恢复创建结果，秘密不出现在列表/日志/明文回执 |
| M01 | URL过期但缩略图字节已缓存 | 可复用同世代字节，不重复下载 |
| M02 | 真过期/普通403/新签发失败 | 有界重签，拒绝无穷循环与权限误判 |
| M03 | 新内容世代或variant发布 | 不复用旧缩略图；旧object URL正确释放 |
| M04 | 构建目录快照、翻页、目录304 | 签名器调用数为0，不返回媒体/下载URL |
| M05 | 缩略图版本相同且有字节，原URL已过期 | 可批量校验描述，但不签名、不下载，不因URL过期使目录缓存失效 |
| M06 | 可见图片混合批次：有字节/有URL/缺失/新版本 | 逐项处理，仅为实际需要新URL的项目签名，批量受限 |
| M07 | 滚动中图片离开视口/描述校验后字节被淘汰 | 取消未发需求或拒绝无用结果；实际缺失项目按需补签，不重拉目录 |
| M08 | 页面闲置、URL自然到期、未点击下载 | 无后台重签；点击后才申请或复用有效下载签名 |
| M09 | 文件改名、内容世代变化、用途切换 | 不复用旧下载文件名/内容/用途的签名 |
| M10 | 目录版本未变，后台发布新缩略图 | 独立媒体版本校验发现变化，获取新字节，不永久展示旧版本 |
| I01 | AI从processing变indexed/摘要更新 | 独立缓存失效，目录ETag不变 |
| I02 | AI服务故障 | 目录列表与304不调用AI、不被拖住 |
| I03 | AI profile/世代变化、文件删除 | 不跨profile/世代/owner复用概览 |

单元测试验证状态机和比较；SQL事务/锁/快照必须使用真实专用PG；Lua与恢复使用真实Redis；MQ与控制确认窗口使用专用vhost和控制库；前端需Jest及真实浏览器工作流。不要用重复实现逻辑的测试替代并发与崩溃证据。

## 21. 验证命令与环境隔离

修改实现后的常规命令，在相应目录执行；本文生成时没有执行这些测试。

```bash
# backend/，Go 1.25.13+
go build ./cmd/...
go vet ./...
go test -p=1 ./...
go test -race -p=1 ./internal/readversions ./internal/readcache ./internal/mutation ./internal/drive ./internal/sharing

# 改了 OpenAPI 后，backend/
go generate ./api

# 只有改了 proto 时，backend/
make proto
make proto-check

# web/，Node.js 22+
npm run lint
CI=true npm test -- --runInBand
npm run build

# 根目录
git diff --check
```

新增包路径在实际创建后才能执行 race 命令；不能把“目录不存在”写成测试失败已修复或跳过通过。先跑相关包和必需检查，再按变更范围跑全量，不反复无理由重跑已通过检查。

集成变量沿用 AGENTS 的 `TEST_POSTGRES_DSN`、`TEST_CONTROL_POSTGRES_DSN`、`TEST_AI_POSTGRES_DSN`、RabbitMQ、Redis、MinIO、AI split 等专用变量。新增故障开关必须显式限定测试实例。

- 不把全套集成测试指向开发库；部分现有用例仍会写 public。
- 新夹具使用独立schema或专库、独立Redis前缀、独立MQ vhost。
- 故障切换、驱逐、断网只能作用于专用Redis/代理；不得在共享实例执行FLUSHDB、CONFIG大改或随机杀服务。
- 数据迁移、reader授权、业务/控制协议和AI发布迁移分别验证，源码最新不等于运行库已升级。
- 没环境而skip就是未验证；fake provider不代表真实模型/ES/Qdrant覆盖。
- 真实浏览器使用独立测试账号，覆盖多标签页、刷新、导航、签名到期、共享导入生命周期；不要从已有用户浏览器提取token。
- Docker冷构建按资源预算控制执行，不并行启动多套重型冷构建。

## 22. 观测、收益验证与发布恢复

### 22.1 必需指标

- API：条件读取总数、304、版本变化、缺失/过期/损坏、最低版本不满足、scope拒绝、回源/排队/503、快照耗时。
- SQL：按请求/路由区分的查询数量与耗时，避免后台控制租约续期被误算成304请求SQL。
- Redis：脚本结果、超时/熔断、旧填充拒绝、旧消息拒绝、证据过期、epoch拒绝、record体积与Key数量。
- 异步：cache任务积压、最老延迟、重试、stopped/needs_attention、Lua后回执前失败与控制确认恢复。
- 前端：内存/IDB命中、网络200/304、传输字节、首屏展示/确认时间、晚响应丢弃、分页重启、缓存字节与淘汰、IDB降级、未知写结果数量。
- 分享/AI/媒体：自然边界刷新、签名重签与失败、缩略图字节复用、AI独立命中与活动轮询。

指标label不放owner/folder/file/task等高基数标识；诊断日志可用request/operation ID，禁止写签名URL、分享Key、token、DSN密码和模型密钥。

### 22.2 对照实验

相同数据与操作序列分别测客户端冷缓存、暖缓存、版本变化、连续上传、Redis故障。至少报告：列表重复传输量、业务SQL次数、AI RPC次数、请求延迟、目录导航体验、Redis元信息成本与回源峰值。

硬性验收是正常304没有业务SQL、没有AI调用，写/读/恢复语义正确。命中率、QPS、容量、内存节省比例必须来自测量；不能预写“减少90%”“百万用户可用”等数字。

### 22.3 发布门禁

1. 完成迁移与新表最小授权，初始化审计通过。
2. 所有业务writer版本维护就绪，无残留旧实例，核心异步协议已核实。
3. 缓存队列/worker与控制registry就绪，事件已安全接管。
4. 先以新协议无条件200验证页面和客户端持久化，再启用受控304。
5. 真实故障矩阵通过、观测正常后扩大流量；大规模容量验证另行执行并记录边界。

### 22.4 恢复与回退

- 应急停304，不停止正常业务写、版本维护和Outbox。
- 回退为受预算保护的无条件PG快照；Redis不可用且PG预算不足返回明确暂不可用，不伪造缓存正确性。
- 协议/数据失信时换epoch，客户端逐步丢弃旧代缓存；不清开发数据、对象、上传恢复和其他Redis用途。
- 旧前端若无法处理新响应，需要发布配套前端或明确表示协商；不能把客户端契约不兼容称为后端回退成功。
- 已写入新回执、版本与任务证据保留。删除新表、down migration、降级旧writer不是默认恢复方式。

## 23. 新对话的起手顺序与交接格式

新对话实施时按以下顺序起手，避免重新争论已确认方向：

1. 读本文第0、3、6、7、15、19节，以及最新AGENTS；确认用户当前指令是否授权实现。
2. 看Git状态，保留用户修改；核对P0涉及的源码事实和真实运行协议，不输出任何秘密。
3. 建立实际施工记录文件，例如根目录 `CLIENT_CACHE_REDIS_ETAG_EXECUTION_2026-11-21.md`，按P0–P7和测试ID记录；这是后续施工产物，本轮没有创建。
4. 先把PG写影响范围、幂等和Redis重建协议做实，再接HTTP和前端；禁止只加一个客户端Map就宣布完成。
5. 每个阶段做聚焦验证并继续已获授权的工作。遇到新事实需要调整时更新本文对应契约与施工记录，说明原因，不悄悄缩范围。
6. 收尾明确分列：改了哪些代码/配置、实际测试与skip、部署/运行状态、待办、风险。没有执行的检查写“未执行”。

施工前需要重新核实但不应推翻本次方向的事项：实际数据库版本、v3运行激活、活跃writer清单、角色授权、新迁移编号、Redis部署形态、浏览器存储预算、AI概览字段的实际发布入口。它们是现场事实，不是重新选择“每次读先查PG”或“目录祖先传播”的理由。

## 24. 本轮计划交付的验证边界

- 已完成：结合当前源码与本轮讨论形成独立施工计划；覆盖目标契约、迁移、写入口、Redis/Lua、Outbox、HTTP、客户端、分享、媒体、AI、故障、预算、阶段和验收。
- 未实施：所有P0–P7施工、任何数据库迁移、实现代码修改、服务切换或配置变更。
- 未运行：Go/Jest/浏览器/集成/压测，未验证生产HA或容量。
- 文档完成后只执行文件存在、Markdown本地链接/结构和Git差异检查，不继续修改实现。
