# API Reference — JianManager

> 本文档始终反映当前 API 状态，原地更新。每个 endpoint 标注关联的 FR。

---

## 实例用途与标签（FR-630）

实例列表、分页搜索和详情的实例对象增加只读 `labels`，包含面板身份 `deployment`、用途 `purpose`、环境 `environment`、命名空间 `namespace` 和冲突标志 `conflict`。用途取值为 `development`、`simulation`、`production`、`unbound`、`conflict`。客户端不能提交用途来改变权限。原有 `tags` 继续承载分组与路由，环境筛选优先取 `env:`，兼容 `environment:`。普通标签更新不能添加、移除或改变受管环境与命名空间。初次接管走工作台的绑定流程。

## 维护范围和授权控制（FR-641）

维护单接口相对 `/api/v1/gitops/desk`，只接受有权限的 Web 人工会话。成员范围限定 test。所有执行步骤需单号、当前修订 revision、摘要 digest、按回执顺序用半角逗号连接的实例名 confirmation。请求失败时重新获取同一单号，检查 busy、failure、blockers 和成员回执。

| 接口 | 用途 |
| --- | --- |
| POST `/operations/preview` | kind 为 drain 或 retire。targets 列出待维护后端，首项是操作单主目标。drain 另填 gateways 和 refuge。retire 只能填单个已停目标。reason 使用脱敏原因 |
| POST `/operations/request` | 传相同参数及预览摘要，重新核对依赖并占用每个成员。复核前不改变进程和准入状态 |
| GET `/operations/:id` | 按实例编号显示最近关联操作。online 为空时不可据此判断无人 |
| POST `/operations/:id/:action` | 此处为操作单编号。独立审批 approve，可选显式委托 delegate。排空步骤有 hold、notice、move、stop、backup、start、open、complete。退役步骤有 archive 和 detach。可撤销阶段允许 cancel |
| GET `/archives` | 当前管理员本人的已注销清单，上限一百条 |
| POST `/operations/:id/verify` | 已注销归档在原 Worker 临时目录再次试还原。保留原实例目录和快照 |
| GET `/api/v1/private-access/destinations` | 提供程序和外部连接的编号、启用情况、地址类别及策略拦截状态 |
| GET `/api/v1/private-access/tools/:token/:id` | 令牌编号和实例编号对应的实例授权对照。其他资源类型需要独立核验 |
| POST `/api/v1/private-access/policy` | 当前私网管理员提交 revision、profile.domain 和完整 policy。字段包括 noEgress、localOnly、denySensitive、blockedTools、pausedUsers、pausedTokens、frozen。前两项互斥 |

MCP 的 `operations_capabilities` 按目标和身份列出实例能力。用 `operations_preview` 核对范围后，由同一令牌以相同输入和摘要调用 `operations_request`。通过 `operations_status` 读取 operationId 对应单据。独立审批人主动委托后，原令牌在受控模式下可调用 `operations_advance`。参数包括主目标 id、operationId、step、revision、digest、confirmation 和覆盖全部成员的测试租约。只允许关闭入口、提醒、转移、停服、备份、启动或试归档。过期、跨令牌、越权、重复修订及最终开放或注销请求将被拒绝。请求超时应先回读单据。

### 归档灾备

相对于 `/api/v1/gitops/desk`，GET `/archives/:id/locations` 查询副本，GET `/archive-jobs` 查看可见单据。POST `/archive-jobs/preview` 和 `/archive-jobs/request` 使用 archiveId、source、destination、kind、reason 和可选的 name、jdkId。申请须携带预检 digest。kind 可选 copy、verify、rebuild 和仅 Web 的 purge。除复制外，来源与目标节点相同。POST `/archive-jobs/:id/:action` 支持 approve、reject、cancel、execute 和中断后只读核对 reconcile，需要 confirmation、revision、digest。执行或核对时还须 acknowledge 为真。审批和执行分离。

MCP 增加 `archive_status`、`archive_preview`、`archive_request`、`schedule_status`、`onboarding_status`、`onboarding_inventory` 和 `gitops_order_diff`。工具目录提供 page、capability、restriction 和 handoff。多目标操作仍需执行时逐一授权。

## 跨 Worker 晋级（FR-640）

以下接口相对于 `/api/v1/gitops/desk`。隔离镜像由控制面启动参数限定，客户端不能指定本机目录。

| 接口 | 关键字段及效果 |
| --- | --- |
| GET `/revision` | state、mirror、revision、commit。不返回目录和登录凭据 |
| POST `/orders`、`/waves` | 选择已同步主线时 kind 为 test，填完整 commit、sourceRevision 和 paths，不传 workspaceId。晋级时指定 promote 与签名 proof |
| POST `/waves` | spread 为真时保留首台，按 Worker 轮转，保留每台 Worker 内部的目标顺序。返回 nodes 与 orders 一一对应 |
| POST `/waves/:id/schedule` | 指定 digest、position、confirmation、带时区的 runAt。仅经过复核的 test 发布可用，只调度当前批次。禁止自动推进 staging 或 prod |
| POST `/waves/:id/pause` | 可暂停未开始的预约，取消排期并保留已完成位置 |
| POST `/orders/:id/sync` | 原申请人可核对批次内有回写待办的子单。匹配当前文件和 Git 后才解除待办，不授予单独执行权限 |

MCP 的 `gitops_fleet_status` 与 `gitops_verified_proof` 分别提供范围内的批次摘要和本人可导出的回执。`gitops_fleet_prepare` 只允许创建需人工批准的新候选。Agent 身份不能替代 Web 人类会话的审批、运行和调度确认。

## 专用测试入口的维护窗口（FR-639）

接口相对于 `/api/v1/gitops/desk/windows`。写入使用人类会话，审批人须拥有两端的实例管理范围与独立批准权限。范围只允许 test 的专用 Velocity 入口及 Paper 后端，禁止直接用于生产实例。

| 请求 | 参数和结果 |
| --- | --- |
| POST `/preview`、`/request` | target、gateway、reason。预览只核对范围和两端回执。申请分别占用目标与入口，等待其他人复核 |
| GET `/target/:id` | 返回最近一单。fresh 表示当前可以判读。人数为空表示不可用，后端停服时以进程状态为准 |
| POST `/:id/approve`、`/:id/cancel`、`/:id/close`、`/:id/notice` | 提交 revision 和 confirmation，确认文本为后端名、空格加号空格、入口名。close 仅关闭接入，notice 发送固定游戏内公告 |
| POST `/:id/stop`、`/:id/backup`、`/:id/restore`、`/:id/start` | 同样核对修订和双目标。在线人数不明或大于零时拒绝停服。还原先留存恢复点，完成后保持停服 |
| POST `/:id/bundle` | multipart 首段为 meta，包含 target、revision 和 paths，后续为对应的 file。先预览，再携带相同文件、摘要 digest 冻结。发布沿用 orders 的独立审批和确认。失败单可带 recoveryId，AUTO_RESTORED 代表恢复单已验证 |
| POST `/:id/open`、`/:id/finish` | 仅允许撤销本单的入口限制。开放后需有新进服记录和代理、后端双重在线证据才可结束 |

MCP 工具 `service_window_request` 和 `service_window_status` 接收 id、gateway。鉴权覆盖两个目标。前者仅发起申请，后者返回 revision、busy、state、fresh、blocked、在线人数、受阻与进服计数、快照与发布单编号，不返回私有目录、玩家列表和插件正文。

## 私网入口与协作运维（FR-637、FR-638）

以下接口相对于 `/api/v1`。私网配置仅允许人类平台管理员，变更均要提交当前 `revision`。MCP 工具仍需通过身份和资源授权。

| 请求 | 用途与条件 |
| --- | --- |
| GET `/private-access`、`/private-access/tools`、`/private-access/root` | 查看当前与候选入口、面板工具策略、下载根公钥证书 |
| POST `/private-access/stage` | profile 包含 domain、address、port、sources、可选 agentSources 和 mcp。候选禁止 controlled，确认期限十分钟 |
| POST `/private-access/confirm`、`/private-access/cancel` | 提交必须由发起人经新 HTTPS 入口确认，取消保留旧入口 |
| POST `/private-access/sources` | 在已确认的站点传入 profile.domain 与两组允许来源。拒绝移除当前浏览器 |
| POST `/private-access/renew`、`/private-access/mode` | 轮换叶证书或指定 mode 为 off、summary、read、controlled。开发模式禁止 controlled |
| GET、POST `/gitops/desk/maintenance/:id` | 查询指定实例的提议。人类提交 requestId、kind、action 和 reason，accept 创建独立维护单，reject 拒绝 |
| POST `/gitops/workspaces/:id/review/:action` | read、create、approve、request-changes、merge。提交 expectedHead，写入还需 expectedBase。已有 PR 传 number。创建传 title 与 note，审查意见填 note。返回 merged 只表示提供方合并回执，observed 表示目标分支再次读取到该版本 |

MCP 的 `maintenance_propose` 使用 id、operation 和 requestKey。操作支持 start、stop 和 restart。请求标识为 8 到 64 个字母、数字、下划线或短横线。同一身份重复请求沿用原提议。`gitops_release_propose` 使用相同的 id 和 requestKey。operation 为 test 时需要 workspaceId 和完整 commit，为 rollback 时需要原单 parentId。提议不接收配置正文和立即执行指令。读取使用 `maintenance_status` 和 `gitops_release_status`。文本读取的可选 pageBytes 为 4 到 65536，cursor 绑定身份、实例、路径、筛选条件和内容修订。分页仅适用于节点能完整读取的 UTF-8 文本，最大 4 MiB。

## 发布工作台（FR-602、FR-604、FR-605）

下列接口相对于 `/api/v1/gitops/desk`，只接受人工登录会话。按实例重新验证权限。需要具备发布和实例读取权限。申请人需制品锁管理员、工作区、文件写入与实例操作权限。复核人需独立的审批决策、发布写入和该目标的管理及文件读取权限。

| 请求 | 契约 |
| --- | --- |
| GET `/deployment` | 面板身份、Worker TLS、信任状态。仅平台管理员可看测试验收公钥 |
| GET `/guide/:id` | 目标归属、最近完成快照、来源提交、本修订受管与采样计数、本人已验收测试及其回退 |
| POST `/guide/:id/bind` | 管理员提交 nodeId、name、environment 和 platform，仅首次绑定已停服导入实例或补全同环境缺失的标签 |
| GET `/guide/:id/inventory` | 返回相对候选 paths、jars 与 omitted，不读取正文 |
| POST `/guide/:id/draft` | workspaceId、revision、nodeId、paths、jars。省略 digest 预览，携带相同请求及摘要重新读取确认 |
| GET `/orders/:id/proof` | 本人已验证的 test 单或已独立复核并验证的 staging 晋级单返回 claims 与 signature，含文件变更摘要和插件引用，无配置正文 |
| GET `/waves?target=...`、`/waves/:id` | 最近可见批次及有权查看的子单、position、confirmation |
| POST `/waves` | kind、targets、size、reason。test 传 workspaceId 和 commit，promote 传 proof，rollback 只传 parentId、kind、size 和 reason |
| POST `/waves/:id/:action` | approve、reject、pause、cancel、next 均核对 digest 与 position。next 还需完整 confirmation。执行结果以批次状态和子单回执为准 |
| POST `/import` | multipart 首项 `meta` 含 workspaceId、revision、target、paths，随后按顺序重复 file。预览返回 items、ignored、digest。确认保存时重传相同输入并指定 digest 和 selected 仓库相对路径数组 |
| GET `/versions/:id` | 个人工作区最近的提交、冻结摘要与时间 |
| GET `/live/:id?path=...` | 读取单个允许的文本及其 SHA256。拒绝 JAR、未知目标、敏感内容和不完整读取 |
| GET `/orders?target=...` | 按实例列出最近 60 条可见申请，不返回文件内容 |
| GET `/orders/:id` | 查看受权的差异和确认摘要 |
| POST `/orders` | target、kind、reason。test 或应急版本用 workspaceId 和 commit。应急单文件用 path、before、content、live。promote 传签名 proof，rollback 指定 parentId。人工维护使用 start、stop、restart |
| POST `/orders/:id/:action` | approve、reject、cancel、execute、sync 需要原摘要 digest。execute 还需 confirmation 精确匹配当前实例名，串行认领并返回实际状态 |
| POST `/orders/:id/backport` | digest、workspaceId、revision。生成个人草稿，不修改远端分支或运行文件 |

复核只改变单据状态。读取响应中的 state 和 failure 判断执行结果，HTTP 200 本身不能证明生效。拒绝未授权、过期和版本冲突。控制面在启动时将失去执行者的记录转为待人工核对。详见[工作台规格](specs/release-workbench/spec.md)。

## 认证

### GET /api/v1/setup/status

启用局域网引导时附带 `guided: true`。公开状态不含仓库、节点、来源网段及注册材料。
- **描述**: 查询系统是否需要初始化（首次启动引导）
- **关联 FR**: FR-017
- **权限**: 无需认证
- **响应** (200):
  ```json
  { "setupRequired": true }
  ```

### POST /api/v1/setup
- **描述**: 创建初始管理员账号（仅首次启动可用）
- **关联 FR**: FR-017
- **权限**: 无需认证，setupRequired=true 时可用
- **请求**:
  ```json
  { "username": "string", "password": "string" }
  ```
- **响应** (201):
  ```json
  { "accessToken": "string", "refreshToken": "string", "expiresIn": 900 }
  ```
- **错误**: 409 管理员已存在 | 400 参数校验失败

### GET /api/v1/setup/guide

只在启用同机或局域网引导时注册，须平台管理员浏览器会话。`managed` 表示由 jmctl 管理的同机 Web 安装。该模式不要求预置晋级公钥，基础安装的确认不会授予生产晋级权限。`directSource` 表示已从 GitOps 绑定远端来源，未提供本地镜像时不显示镜像比对。诊断字段包括 checkedAt、lastBeat、registeredAt、lastAttempt、lastSuccess（秒级时间）和 nodeIssue、sourceIssue（固定原因码）。这些易变字段不计入确认摘要。返回部署角色、晋级信任、Worker TLS、指定节点的隧道、心跳与日志状态、来源清单、配置源修订、只读镜像及面板提交。全部检查通过才返回非空 `digest`，`accepted` 只表示同一摘要已有成功确认记录。

### POST /api/v1/setup/confirm

权限同上。提交 `{"confirm":true,"digest":"<当前摘要>"}`。服务端重新取证，未通过、缺少确认或摘要变化返回 409。成功后记录 `setup.confirm` 并返回当前验收视图。不会创建实例或执行交付。

### 首次配置的可选服务与版本

均需交互式平台管理员会话，仅在启用内网向导的安装提供。响应不包含凭据原文。

| 方法与路由 | 含义 |
| --- | --- |
| POST `/api/v1/setup/worker` | authorize 授权或 revoke 撤销，id 检查当前授权。仅返回有效期与状态 |
| POST `/api/v1/setup/pull` | revision 保护的 connect、refresh、remove。仅 connect 提交只读 token。错误响应省略底层细节 |
| GET、POST `/api/v1/setup/releases` | 读取当前版本、此前已读版本和阅读状态。POST 仅接受当前 version |
| POST `/api/v1/private-access/access` | 同时设置 Web 来源、MCP 来源和模式，要求当前入口、revision 和 profile 匹配 |
| POST `/api/v1/private-access/disable-https` | 仅已确认的 HTTPS 入口可恢复 LAN，重新禁用 MCP |

配置来源未绑定不影响首次确认。启用后仍需核对来源版本。访问、拉取和节点状态变化均会重新核对。

### POST /api/v1/auth/login
- **描述**: 用户登录
- **关联 FR**: FR-001
- **权限**: 无需认证（登录入口）
- **请求**:
  ```json
  { "username": "string", "password": "string" }
  ```
- **响应** (200):
  ```json
  { "accessToken": "string", "refreshToken": "string", "expiresIn": 900 }
  ```
- **错误**: 401 用户名或密码错误

### POST /api/v1/auth/refresh
- **描述**: 刷新 Access Token
- **关联 FR**: FR-001
- **权限**: 无需认证（凭 refreshToken 换 accessToken）
- **请求**:
  ```json
  { "refreshToken": "string" }
  ```
- **响应** (200):
  ```json
  { "accessToken": "string", "refreshToken": "string", "expiresIn": 900 }
  ```
- **错误**: 401 refreshToken 无效或已过期

### POST /api/v1/auth/invitations/accept
- **描述**: 消费一次性邀请并创建启用的组成员。过期、撤销、已使用和伪造令牌均返回同一错误，不泄露邀请状态。
- **关联 FR**: FR-405
- **权限**: 无需认证
- **请求**: `{ "token": "string", "username": "string", "password": "string" }`（用户名 3–64 字符，密码 8–128 字符）
- **响应** (201): `{ "id": 1, "username": "string", "createdAt": "datetime" }`
- **错误**: 400 `INVALID_REQUEST` | 401 `INVITATION_INVALID` | 409 `USER_EXISTS`

> `POST /api/v1/auth/register` 已移除，任何请求均为 404；初始管理员仍只能通过首次启动的 `POST /api/v1/setup` 创建。

### GET /api/v1/auth/me
- **描述**: 当前用户有效权限节点与角色模板 key（FR-432）
- **关联 FR**: FR-432
- **权限**: 已登录（JWT）
- **响应** (200):
  ```json
  { "userId": 1, "username": "admin", "role": 10, "roleKey": "platform_admin", "isPlatformAdmin": true, "nodes": ["instance.read", "rbac.manage"] }
  ```

### RBAC 权限树管理（FR-432）

| 方法 | 路径 | 权限节点 | 说明 |
|---|---|---|---|
| GET | `/api/v1/rbac/catalog` | 登录即可 | 静态权限目录（域+节点） |
| GET | `/api/v1/rbac/roles` | `rbac.read` | 角色模板列表（含 nodes） |
| GET | `/api/v1/rbac/roles/:id` | `rbac.read` | 单个角色 |
| POST | `/api/v1/rbac/roles` | `rbac.manage` | 新建自定义角色 `{name,description?,nodes?}` |
| PATCH | `/api/v1/rbac/roles/:id` | `rbac.manage` | 更新名称/描述/节点 |
| DELETE | `/api/v1/rbac/roles/:id` | `rbac.manage` | 删除自定义角色（系统 key 拒绝） |
| PUT | `/api/v1/rbac/roles/:id/permissions` | `rbac.manage` | 整表替换角色节点 `{nodes:[]}` |
| GET | `/api/v1/rbac/users/:id/permissions` | `rbac.read` | 用户 effective + overrides |
| PUT | `/api/v1/rbac/users/:id/role` | `rbac.manage` | 绑定角色 `{roleId}` |
| PUT | `/api/v1/rbac/users/:id/overrides` | `rbac.manage` | 覆盖 `{overrides:[{node,effect}]}`，effect=`allow`\|`deny` |

有效权限算法：平台管理员（`users.role==10` 或模板 `platform_admin`）全开且不可被 deny 降权；其余 `effective = 角色模板 ⊕ 覆盖`，**deny 永胜**。

---

## 用户

### POST /api/v1/users
- **描述**: 平台管理员直接创建用户，可一次指定角色与初始状态；替代已移除的匿名注册入口。
- **关联 FR**: FR-405
- **权限**: 平台管理员
- **请求**: `{ "username": "string", "password": "string", "role": 0|1|10, "status": 0|1 }`（用户名 3–64 字符，密码 8–128 字符）
- **响应** (201): `{ "id": 1, "uuid": "string", "username": "string", "role": 0, "status": 0, "createdAt": "datetime" }`
- **错误**: 400 `INVALID_REQUEST` | 403 `FORBIDDEN` | 409 `USER_EXISTS`

### GET /api/v1/users
- **描述**: 用户列表（平台管理员）。可选服务端搜索/分页（FR-336）。
- **关联 FR**: FR-002 / FR-336
- **权限**: `user.read`
- **Query**: `q`（用户名模糊，两形态均生效）· `limit`（1–500，携带即切分页信封形态）· `offset`（≥0，仅 limit>0 生效）
- **响应形态分流**（按是否携带 `limit`）:
  - 不带 `limit`（兼容既有）: `[{ id, uuid, username, role, status, createdAt }]`
  - 带 `limit`（分页信封）: `{ items: [...同上], total, limit, offset }`（`total` 与 `q` 同源）

### GET /api/v1/users/:id
- **描述**: 用户详情
- **关联 FR**: FR-002
- **权限**: `user.read`

### PUT /api/v1/users/:id
- **描述**: 更新用户（角色/状态/重置密码）
- **请求体**: `{ role?, status?, password? }`（`password` 非空时由平台管理员重置该用户登录密码，长度下限 8，与初始化/创建一致）
- **关联 FR**: FR-002, FR-156
- **权限**: `user.write`

### DELETE /api/v1/users/:id
- **描述**: 删除用户
- **关联 FR**: FR-002
- **权限**: `user.delete`

### POST /api/v1/users/invitations
- **描述**: 签发仅组成员可用、7 天有效、一次性的邀请。邮件未配置或投递失败时邀请仍创建成功，管理员仅可在本次响应取得手动发送链接。
- **关联 FR**: FR-405
- **权限**: 平台管理员
- **请求**: `{ "email": "user@example.com", "sendEmail": true }`
- **响应** (201): `{ "id": 1, "email": "user@example.com", "role": 0, "expiresAt": "datetime", "invitationUrl": "https://…/invite#token", "emailDelivery": "sent"|"not_configured"|"failed" }`
- **错误**: 400 `INVALID_REQUEST` | 403 `FORBIDDEN`

### GET /api/v1/users/invitations
- **描述**: 列出邀请生命周期；不含明文令牌、令牌哈希、SMTP 密码或邮件正文。
- **关联 FR**: FR-405
- **权限**: 平台管理员
- **响应** (200): `[{ "id": 1, "email": "user@example.com", "role": 0, "expiresAt": "datetime", "used": false, "usedAt": null, "revoked": false, "revokedAt": null, "createdBy": 1, "emailSentAt": null, "emailDelivery": "not_configured", "createdAt": "datetime" }]`

### DELETE /api/v1/users/invitations/:id
- **描述**: 撤销未使用邀请。
- **关联 FR**: FR-405
- **权限**: 平台管理员
- **响应** (200): `{ "message": "已撤销" }`
- **错误**: 403 `FORBIDDEN` | 404 `NOT_FOUND` | 409 `INVITATION_ALREADY_USED`

---

## 用户组

### GET /api/v1/groups
- **描述**: 用户组列表
- **关联 FR**: FR-003
- **权限**: `group.read`

### POST /api/v1/groups
- **描述**: 创建用户组
- **关联 FR**: FR-003
- **权限**: `group.create`
- **请求**:
  ```json
  { "name": "string", "description": "string" }
  ```

### GET /api/v1/groups/:id
- **描述**: 用户组详情（含成员列表和配额）
- **关联 FR**: FR-003
- **权限**: `group:read`（且须可访问该组）

### PUT /api/v1/groups/:id
- **描述**: 更新用户组
- **关联 FR**: FR-003
- **权限**: `group:manage`（`CanManageGroup` 资源级判断；原文档写的 `group.write` 不是本仓库的权限节点）

### DELETE /api/v1/groups/:id
- **描述**: 删除用户组
- **关联 FR**: FR-003
- **权限**: `group:manage`（`HasPermission(PermGroupManage)`；原文档写的 `group.delete` 不是本仓库的权限节点）

### POST /api/v1/groups/:id/members
- **描述**: 添加组成员
- **关联 FR**: FR-003
- **权限**: `group:member:write`（且须为该组组管理员）
- **请求**: `{ "userId": "int", "role": 0 }`

### DELETE /api/v1/groups/:id/members/:userId
- **描述**: 移除组成员
- **关联 FR**: FR-003
- **权限**: `group:member:write`（且须为该组组管理员）

### PUT /api/v1/groups/:id/quota
- **描述**: 更新组配额（平台管理员）。FR-467 起新增 `enforceMode`：组级运行期配额强制档位，留空表示继承平台默认 `quota.enforce_mode`
- **关联 FR**: FR-003 ｜ **关联 FR**: FR-467
- **权限**: `group:quota:write`
- **请求**: `{ "maxInstances": 10, "maxBots": 50, "maxStorageMb": 10240, "enforceMode": "alert" }`
  - `enforceMode`（可选）：`alert` | `throttle` | `stop` 或 `""`（继承默认）；非法值 `400 INVALID_REQUEST`

### GET /api/v1/groups/:id/quota
- **描述**: 查询组配额及当前用量（组成员可查看本组，组管理员/平台管理员同）。FR-467 起响应含 `enforceMode`（空串 = 继承平台默认）
- **关联 FR**: FR-003 ｜ **关联 FR**: FR-467
- **权限**: `group:read`（`CanAccessGroup` 资源级；函数体不检查 `PermGroupQuotaRead`，原文档标注偏严）
- **响应**:
  ```json
  {
    "groupId": 1,
    "maxInstances": 10,
    "maxBots": 50,
    "maxStorageMb": 10240,
    "usedInstances": 3,
    "usedBots": 15,
    "usedStorageMb": 2100,
    "enforceMode": "stop"
  }
  ```
- **错误**: 404 用户组不存在或无权访问

---

## 节点

### GET /api/v1/nodes
- **描述**: 节点列表
- **关联 FR**: FR-004
- **权限**: `node.read`
- **响应**: `[{ id, uuid, name, host, status, os, cpuCores, memoryMb, lastHeartbeat }]`

### GET /api/v1/nodes/:id
- **描述**: 节点详情（含资源使用率）
- **关联 FR**: FR-004
- **权限**: `node.read` 或 `node.manage`

### POST /api/v1/nodes/:id/maintenance
- **描述**: 置/解节点维护模式（cordon）。维护中拒绝新实例调度到该节点，与在线/离线状态正交
- **关联 FR**: FR-048
- 需要 `node.manage` 权限。
- 请求体必须包含布尔值 `enabled`。缺失、空值或类型不正确时返回 400。
- **响应**: 更新后的节点对象（含 `maintenance`）
- **审计**: `node.maintenance`

### GET /api/v1/nodes/:id/mcbot

需要 node.manage。Worker 按本机操作系统和架构检查官方最新正式版。返回 currentVersion、latestVersion、sha256、platform、updateAvailable、busy 和 updated。地址及本地文件路径不从调用方接收。

### POST /api/v1/nodes/:id/mcbot

需要 node.manage。请求体为检查后确认的 version 和 sha256。版本或摘要不符、运行中有 Bot、并发更新或部署失败时拒绝。成功时返回同一状态结构，updated 表示本次是否发生切换。同版同摘要幂等。旧 Worker 不支持此操作时返回 501。

MCP 工具 node_mcbot_check 与 node_mcbot_update 要求 node.operate 及目标节点作用域。检查传 id，更新还须传 version 和 sha256。读写经节点服务及 Worker 反向隧道完成。

已安装版本也可为带匹配 Git 提交信息的干净 Go 主干伪版本（如 `v1.2.4-0.20260102121212-abcdef123456`），版本号满足条件后还需验证正式标签和候选程序的提交均包含当前修订。标签更旧、历史分叉或无法确认时不执行更新。检查与更新仍只选择官方稳定版，不接受伪版本作为下载目标。

#### MCP 安装已批准的 mcbot

`node_mcbot_upload` 仅对持有 `node.mcbot.install` 且覆盖目标节点的 V2 Agent 令牌开放。控制面未启用导入时隐藏该工具。原有 `node.operate` 不额外获得安装能力。

参数仅有节点 `id`、制品构建版本 `version`、小写 SHA-256 `sha256`。不接受 URL、路径和启动参数。制品必须预置在控制面管理的目录中，文件名为 `<sha256>.bin`，大小上限 96 MiB。每个数据帧最多 64 KiB。

成功回执包含 `currentVersion`、`installedSha256`、`bytesWritten` 和 `changed`。重复提交相同制品会复核内容并返回 `changed=false`，不会再次切换。节点未批准、节点忙、旧 Worker、版本不符和回执不一致均不报告成功。配置及升级顺序见[节点手册](wiki/nodes.md)。

### POST /api/v1/nodes/:id/drain
- 排空以请求开始时的运行实例为准，逐台复核归属和状态。等待 Worker 确认停止及平台状态落库，跳过仍在启动的实例。排空不会改变维护开关或迁移文件。
- **关联 FR**: FR-048
- 需要 `node.manage` 权限。
- 返回 `{ stoppedCount, stopped: [id], failed: [id], errors?: [string] }`。部分失败时仍返回 200，请逐项检查 `failed` 和 `errors`。节点不存在时返回 404，节点离线或隧道未连接时返回 422。
- **审计**: `node.drain`

### DELETE /api/v1/nodes/:id
- 下线保留历史记录。只允许已离线且隧道已断开的节点。接入中或在线时返回 422，强制模式也不会跳过检查。有活跃实例时返回 409 和实例清单。强制下线会在同一个事务中清理实例的平台记录、分组、版本绑定和代理注册。节点文件不受影响。
- **关联 FR**: FR-004, FR-048, FR-309, FR-393
- 需要 `node.manage` 权限。使用用户令牌时还需要 `node.destructive` 能力。
- **参数**: `force`（query，可选 bool）：离线节点显式级联删除名下实例记录
- **响应**: `{ message, instancesPurged }`（非级联时 `instancesPurged=0`）
- **错误码**: `409 NODE_HAS_INSTANCES`（名下有实例且未 force，响应含 `instances: [{ id, name, status }]`）、`422 BUSINESS_ERROR`（在线节点 / 节点不存在）、`400 INVALID_REQUEST`（force 参数非法）
- **审计**: `node.delete`

### GET /api/v1/nodes/archived
- **描述**: 已下线（软删）节点列表，按 `deleted_at` 倒序；主列表 `GET /nodes` 仍仅活跃节点
- **关联 FR**: FR-393
- 需要 `node.read` 或 `node.manage` 权限。
- **响应** (200): `[{ id, uuid, name, host, grpcPort, wsPort, status, os, arch, cpuCores, memoryMb, diskTotalMb, maintenance, lastHeartbeat, createdAt, updatedAt, deletedAt }]`（不含 secret；空列表 `[]`）

### GET /api/v1/nodes/archived/:id
- **描述**: 单个归档节点详情
- **关联 FR**: FR-393
- 需要 `node.read` 或 `node.manage` 权限。
- **响应** (200): 同上单对象
- **错误**: `404 NOT_FOUND`（非归档或不存在）

### DELETE /api/v1/nodes/archived/:id
- **描述**: 彻底清理归档节点：硬删库记录；名下仍有实例记录（含下线时软删残留）未 `force` 时 409；`force=true` 同事务 Unscoped 硬删实例平台记录及关联行，**不清理远端文件**。活跃（未软删）节点调本接口 422
- **关联 FR**: FR-394
- 需要 `node.manage` 权限。使用用户令牌时还需要 `node.destructive` 能力。
- **参数**: `force`（query，可选 bool）
- **响应** (200): `{ "message": "已清理", "instancesPurged": 0 }`
- 记录不存在返回 404，尚有实例且没有强制确认返回 409，节点未下线或隧道仍在线返回 422，参数错误返回 400。
- **审计**: `node.purge`

### GET /api/v1/nodes/repair/suspects
- **描述**: 列出疑似被串改/重名的节点（只读诊断）。信号：名字带迁移去重后缀 `-dup-<id>`（曾因重名被自动改名）、或仍存在同名活跃节点组。修复重名覆盖 BUG-A 的存量数据排查入口
- **关联 FR**: FR-004（见 ADR-039 §2）；UI 入口随 FR-177
- **权限**: 平台管理员
- **响应**: `[{ node: <节点对象>, reasons: [string] }]`

### GET /api/v1/nodes/:id/orphans
- **描述**: 统计指定节点上孤立的 JDK / 实例数量（只读，修复前评估影响面）
- **关联 FR**: FR-004（见 ADR-039 §2）
- **权限**: 平台管理员
- **响应**: `{ nodeId, jdkCount, instanceCount }`
- **错误码**: `404 NOT_FOUND`（节点不存在）

### POST /api/v1/nodes/:id/reenroll
- **描述**: 把被挤占的机器作为新节点重新 enroll——为该节点行轮换全新 `node_uuid`/`node_secret`（切断与被冒用旧身份的关联，旧 secret 即刻失效，节点置离线待重注册）。挂在该节点的 JDK/实例随 `node_id` 保留。**破坏性操作**
- **关联 FR**: FR-004（见 ADR-039 §2）
- **权限**: 平台管理员（危险操作，前端二次确认）
- **请求**: `{ confirm: bool }`（必须 `true`）
- **响应**: `{ nodeId, newUuid, newSecret, oldUuid }`（`newSecret` 仅此一次返回）
- **错误码**: `409 CONFIRM_REQUIRED`（未确认）、`404 NOT_FOUND`（节点不存在）
- **审计**: `node.reenroll`

### POST /api/v1/nodes/:id/purge-orphans
- **描述**: 清理指定节点上孤立的 JDK / 实例引用——硬删该节点 NodeJDK 行、软删该节点实例（清掉冒用期间错误挂上的残留资源）。**破坏性操作**
- **关联 FR**: FR-004（见 ADR-039 §2）
- **权限**: 平台管理员（危险操作，前端二次确认）
- **请求**: `{ confirm: bool }`（必须 `true`）
- **响应**: `{ nodeId, jdkDeleted, instancesPurged }`
- **错误码**: `409 CONFIRM_REQUIRED`（未确认）、`404 NOT_FOUND`（节点不存在）
- **审计**: `node.purge_orphans`

### GET /api/v1/nodes/:id/metrics
- **描述**: 节点实时指标快照（CPU/内存/磁盘）。节点已连接时 CP 经 Worker `GetNodeMetrics` 主动拉取；Worker 暂未连接时回退节点最新心跳快照，避免实时面板因连接池短暂缺失直接不可用。
- **关联 FR**: FR-010
- **权限**: 平台管理员
- **响应**: `{ cpuUsage, memoryUsage, diskUsage, memoryUsedMb, memoryTotalMb, diskUsedMb, diskTotalMb }`，其中 `cpuUsage`/`memoryUsage`/`diskUsage` 为 `0~1` 比例值。
- **采样边界**: CPU/iowait 由 Worker 唯一窗口采样 owner 发布，实时 RPC 与心跳仅读快照；预热、无增量、读取失败或计数回退时无效，既有标量协议仅能返回 0 降级（不能以此证明真实 0 占用）。CP iowait 时序为 pct，普通阈值告警缺失/过期样本跳过。
- **错误码**: `404 NOT_FOUND`（节点不存在），`503 METRICS_UNAVAILABLE`（Worker 已连接但实时指标拉取失败）

### GET /install-worker.sh ; GET /install-worker.ps1
- **描述**: CP 匿名静态托管 Worker 一键安装脚本（Linux/macOS 的 `.sh`、Windows 的 `.ps1`）。一键命令拼 `curl <cp>/install-worker.sh | sh` / `iex (iwr <cp>/install-worker.ps1 -UseBasicParsing).Content`，依赖 CP 自托管这两路径
- **关联 FR**: FR-080（见 ADR-020 §2「也可由 CP 静态托管」）
- **路径**: 根路径（**非** `/api/v1`），显式注册、先于前端 SPA `NoRoute` 回退
- **权限**: 匿名（无 JWT）。脚本不含机密；准入凭据 enrollment token 在一键命令参数里、不在脚本里，故与签发 token 的平台管理员 JWT 端点暴露面/鉴权物理隔离
- **响应**: `200` 脚本字节（`.sh` → `text/x-shellscript`、`.ps1` → `text/plain`）；脚本未内嵌时 `503 INSTALL_SCRIPT_UNAVAILABLE`（不回退到 `index.html`）
- **内容来源**: `go:embed` 内嵌进 CP 二进制。嵌入包 `scripts/embed`（`go:embed` 不允许 `..`，声明嵌入的文件必须与被嵌文件同目录）**就是**脚本真源所在处——`scripts/embed/install-worker.{sh,ps1}` 既是 canonical 也是嵌入输入，**不存在副本，因此不需要同步步骤**，也不再有字节一致守护测试（没有第二个副本可漂移）。`make embed-install-scripts` 保留为空目标以免既有依赖链断裂

### POST /api/v1/nodes/enroll-token
- **描述**: 签发一次性、限时的节点准入 enrollment token，返回明文 + Linux/Windows 一键安装命令（傻瓜部署）
- **关联 FR**: FR-080（见 ADR-020）
- 需要 `node.manage` 权限。
- 请求字段均可选。`nodeName` 最多 128 个字符，名称内不能包含控制字符。有效期 `ttlMinutes` 为整数分钟，默认及非正值取 30，上限为 1440。空请求体沿用默认值，格式错误返回 400，不签发凭据。
- **响应** `201`:
  ```json
  {
    "token": "jmet_xxx",
    "tokenId": 12,
    "tokenPrefix": "jmet_ab12",
    "expiresAt": "2026-06-23T12:30:00Z",
    "nodeName": "",
    "controlPlaneGrpc": "cp-host:9100",
    "scriptBaseUrl": "https://cp-host",
    "installCommandLinux": "curl -fsSL https://cp-host/install-worker.sh | sh -s -- --control-plane cp-host:9100 --token jmet_xxx --download-url 'https://cp-host/worker-assets/v0.13.0/{os}/{arch}/worker?token=...'",
    "installCommandWindows": "iex (iwr https://cp-host/install-worker.ps1 -UseBasicParsing).Content; Install-JianManagerWorker -ControlPlane cp-host:9100 -Token jmet_xxx -DownloadUrl 'https://cp-host/worker-assets/v0.13.0/{os}/{arch}/worker?token=...'"
  }
  ```
- token **落库只存 SHA-256 哈希**，明文一次性返回、不可二次读取；`controlPlaneGrpc`/`scriptBaseUrl` 由 CP 据请求 Host 推断，可经 `enroll.advertise_grpc`/`enroll.script_base_url` 配置覆盖。`scriptBaseUrl` 为 CP 托管脚本基址，前端据此拼「手动安装步骤」分步兜底命令
- 一键命令的脚本由 CP 托管（见上 `GET /install-worker.{sh,ps1}`）；二进制下载默认签发 CP-local Worker 资产 URL 模板（FR-190，`/worker-assets/:version/{os}/{arch}/worker?token=...`，脚本按运行时平台替换），`enroll.binary_url` 非空时可显式覆盖为内网源，离线场景仍可用脚本 `--binary` 本地兜底
- **审计**: `node.enroll_token.create`（detail 仅含 tokenId/tokenPrefix/nodeName/expiresAt，绝不含明文）

### GET /api/v1/nodes/enroll-tokens
- **描述**: 列出 enrollment token（仅元数据：前缀/过期/消费状态/预设名，无明文）
- **关联 FR**: FR-080
- 需要 `node.manage` 权限。
- **响应**: `[{ id, tokenPrefix, nodeName, expiresAt, used, usedAt, usedByNode, revoked, createdAt }]`

### DELETE /api/v1/nodes/enroll-tokens/:id
- **描述**: 吊销未消费的 enrollment token（标记失效，立即不可用）
- **关联 FR**: FR-080
- 需要 `node.manage` 权限。
- **错误码**: `404 ENROLL_TOKEN_NOT_FOUND`
- **审计**: `node.enroll_token.revoke`

> **gRPC `Register` 与 `Heartbeat` 节点身份（ADR-081，不改 proto）**: 重注册必须同时携带 `node-uuid` + `node-secret`；节点不存在回 `NotFound`、缺失或只携带其一回 `Unauthenticated`、secret 不匹配回 `PermissionDenied`。Host 与名称不是身份凭据，同名既有节点不得降级为 Host 匹配重注册。首次注册只能携带有效 `enroll-token`；CP 原子消费后换发全新 `node_uuid`/`node_secret`。Heartbeat 必须携带 `node-secret`，首条负载按 `node_uuid` 校验后绑定整条流；未认证请求不更新任何节点状态或下发数据。
>
> **心跳实例载荷归属**：CP 按登记的 `instances.node_id` 校验；`instance_metrics`（含世界指标）、`process_metrics` 与 `work_dir_usages` 只接受已登记且属于已认证节点的实例。未知 UUID 的 `instances` 状态观察可保留给孤儿运行时对账，不授权写入正式指标；其他节点的实例状态与正式载荷均丢弃。归属查询失败时跳过本拍实例状态、用量、指标与对账，节点自身指标和心跳响应继续处理，不能把查询失败当作空清单而停止运行实例。
>
> Worker 把换发的身份持久化到 `<dataRoot>/etc/node-identity.json`（0600），重启读取并经 metadata 出示，不重复消费一次性 token。

---

## 实例

### GET /api/v1/instances
- 搬迁任务未取得目录所有权时，实例包含 `importState`。详情和分页搜索使用相同字段，取值见下方导入接口。
- **描述**: 实例列表（按当前用户权限过滤）
- **关联 FR**: FR-005, FR-047
- **权限**: `instance.read`
- **Query**（多维筛选，任意组合，AND）:
  - `nodeId` 节点 ID
  - `groupId` 用户组 ID（非平台管理员忽略，强制按可访问组过滤）
  - `status` 状态（`RUNNING` 等）
  - `role` 角色（`backend`/`proxy`/`universal`/`beacon`）
  - `networkId` 群组（Network 软标签）ID（FR-047）
  - `env` 环境维度（`dev`/`test`/`prod`，优先使用 `env:`，兼容 `environment:`，FR-047）
  - `tag` 单个自由标签精确匹配（FR-047）
- 节点、用户组和群组的 ID 筛选值须为正整数。列表、分页搜索和计数均在收到空值、非数字或越界值时返回 `400 INVALID_REQUEST`。非平台管理员仍忽略 `groupId`。
- **示例**: `?nodeId=1&networkId=2&env=prod&tag=survival&status=RUNNING`
- **说明**: 返回**裸数组全量**（无分页）。面向 1000+ 规模请改用下面的 `GET /instances/search`（分页）+ `GET /instances/aggregate`（计数）。

### GET /api/v1/instances/events

需要 `instance.read`。浏览器通过 SSE 接收有权读取的实例的状态通知，用户组及令牌的节点、实例范围与单实例读取一致。长连接建立时先发送 `connected`，随后发送 `instance` 事件。每条数据包含 `instanceUuid`、`type`、`data` 和以秒计的 `timestamp`。

- `state_change` 来自 Worker，可能先于面板的状态写入。
- `instance_refresh` 在面板处理生命周期回执或搭建、克隆、导入任务结束后发出。收到时重新查询当前状态。刷新通知不代表操作成功。
- 此通道不再发送标准输出和标准错误。查看日志请使用有相应权限的实例终端或日志接口。

### GET /api/v1/instances/search
- **描述** 分页搜索实例，支持组合筛选和跨页排序（FR-247、FR-622）。
- **关联 FR**: FR-247
- **权限**: `instance.read`（非平台管理员强制按可访问组作用域，忽略 `groupId`）
- **Query**（均可选，AND 组合）:
  - `q` 匹配实例名称、标签子串或完整游戏端口，例如 `25565`、`:25565`。有 `node.read` 权限时也可匹配所属节点名称和主机地址。百分号、下划线按字面值处理。
  - `nodeId` / `status` / `role` / `groupId` / `networkId` / `env` / `tag`（语义同 `GET /instances`）
  - `instanceGroupId` 为组织分组正整数 ID。包含所有子组，按实例去重，和用户组 `groupId`、网络群组 `networkId` 及可见范围取交集。
  - `processType` 可选 `daemon`、`direct`、`docker` 或 `rcon`。无效类型或无效组织分组编号返回 400。
  - `sort` 支持 `name`、`status`、`createdAt`、`nodeId`、`serverPort`、`role`，省略或未知时使用 `name`。同值按实例 ID 升序排列。
  - `order` `asc`|`desc`（默认 `asc`）
  - `page` 1 基（默认 `1`，<1 归 1）
  - `pageSize` 默认 `50`，上限 `200`（超过截断）
- **响应**:
  ```json
  { "items": [ /* InstanceInfo[]（字段同 GET /instances 元素） */ ], "total": 1234, "page": 1, "pageSize": 50 }
  ```
  `total` 为当前筛选下全量条数；越界 `page` → `items: []` 且 `total` 不变。
- **示例**: `?q=survival&status=RUNNING&sort=name&order=asc&page=2&pageSize=50`

### GET /api/v1/instances/filter-options
- **用途**。为实例列表提供跨页的环境与标签候选。沿用 FR-247 的实例搜索作用域。
- **权限**。需要 `instance.read`。非平台管理员限定在可访问的用户组内，忽略请求中的 `groupId`。受限令牌还要同时满足节点和实例范围。
- **查询** 支持与分页搜索相同的 `q`、`nodeId`、`networkId`、`groupId`、`instanceGroupId`、`processType`、`role`、`status`、`uuid`、`env` 和 `tag`。忽略排序、页码和每页数量。环境候选保留标签条件，忽略当前环境条件，标签候选反之。
- **响应**。成功返回 200，例如 `{"envOptions":["dev","prod"],"tagOptions":["environment:legacy","lobby"]}`。两个数组按值去重、升序排列，空结果为 `[]`。首个有效的 `env:` 值作为环境，缺失时使用首个有效的 `environment:` 值。标签排除 `env:`、`region:`、`zone:`，旧版导入的 `environment:` 与 `namespace:` 保留原值用于标签查询。
- **错误**。无效资源编号返回 400 `INVALID_REQUEST`，未认证返回 401，无读取权限返回 403 `FORBIDDEN`，查询失败返回 500 `INTERNAL_ERROR`。

### GET /api/v1/instances/aggregate
- **描述**: 实例维度计数（FR-247）。同筛选下按状态/节点/角色分组计数，供前端筛选 chip / 分组头不拉全集即得计数。
- **关联 FR**: FR-247
- **权限**: `instance.read`（作用域同 search）
- **查询** 支持与 `search` 相同的筛选条件，返回整个筛选范围的计数。服务器列表请求状态统计时仅省略 `status`，保留 `q`、组织分组和其余筛选。
- **响应**:
  ```json
  {
    "total": 1234,
    "byStatus": { "STOPPED": 800, "STARTING": 2, "RUNNING": 400, "STOPPING": 1, "CRASHED": 31 },
    "byNode":   [ { "nodeId": 1, "count": 900 }, { "nodeId": 2, "count": 334 } ],
    "byRole":   { "backend": 1000, "proxy": 30, "universal": 204 }
  }
  ```
  `byStatus`/`byRole` 含全部枚举键（零补 0）；`byNode` 仅含出现的节点（按 nodeId 升序）。

### POST /api/v1/instances
- 手动创建时名称去除首尾空格后不能为空，输入最多 128 个字符。节点不存在返回 404，维护中的节点返回 422。
- `serverPort`、`queryPort`、`probePort` 可省略或填 0，已登记的端口范围为 1–65535。游戏与 Query 端口可同号，探针端口须独立。同节点其他实例已登记的端口返回 409 `PORT_CONFLICT`，无效端口返回 400 `INVALID_PORT`。登记不会写入游戏配置。
- **描述**: 创建实例
- **关联 FR**: FR-005, FR-078（docker 模式）, FR-079（资源限额）
- **权限**: `instance.create`
- **请求**:
  ```json
  {
    "nodeId": 1,
    "name": "Survival Server",
    "type": "minecraft_java",
    "processType": "daemon",
    "startCommand": "java -Xmx2G -jar paper.jar nogui",
    "workDir": "/servers/survival",
    "image": "itzg/minecraft-server:latest",
    "cpuLimit": 1.5,
    "memLimitMb": 2048,
    "diskLimitMb": 10240,
    "autoStart": false,
    "autoRestart": true,
    "consoleEncoding": "auto",
    "groupId": 1
  }
  ```
- **说明**: `processType=docker` 时 `image` 必填（容器镜像引用，默认 Docker Hub，本地缺失时启动前自动拉取，FR-078/ADR-019）；其它启动方式忽略 `image`。docker 模式宿主端口（FR-032 端口池分配）映射到容器内端口（MC 约定 25565），工作目录 bind-mount 到容器 `/data`。`cpuLimit`（核数，可小数）/`memLimitMb`（MiB）/`diskLimitMb`（MiB）为资源限额，`0`、负值或缺省表示无显式上限。这些容器限额不适用于 daemon。Linux daemon 读取实例的 `envVars.JM_DAEMON_MEMORY_MB` 和可选的 `envVars.JM_DAEMON_CPU_LIMIT`，值均为字符串。内存显式指定时另计 25% 余量并向上取整到 MiB，未指定时从启动命令的 `-Xmx` 推导。Docker 启动时 `cpuLimit`→`HostConfig.NanoCPUs`、`memLimitMb`→`HostConfig.Memory` 注入容器 cgroup，`diskLimitMb` 当前仅持久化展示，不向 bind mount 假装注入强制限制。`consoleEncoding` 控制台输出编码：`auto`（缺省）=自动判定+类型记忆（同类型服务器一次判对全群生效，Worker 持久化于节点 `etc/console-encoding-memory.json`），`utf8`/`gbk`=显式钉死（解码器旁路全部启发式，首字节起按指定编码解码）；变更对下次启动生效。

### GET /api/v1/instances/:id
- **描述** 实例详情。`pid` 是 Worker 心跳确认的受管根进程号。`daemon` 模式上报托管进程号。值为 0 表示尚未确认或未运行，外部漂移进程单列在 `runtimeDriftPid`。
- **关联 FR**: FR-005, FR-445
- **权限**: `instance:read`（且须可访问该实例）
- **说明**: 详情/单查响应增 `capabilities` —— 按当前 `(type, role)` 现算的实例能力画像（FR-445/ADR-091，结构见 `model.InstanceCapabilityProfile`：`type`/`role`/`mcSemantics`/有序 `capabilities[]`/各能力 `sources`）。**不落库、不缓存**，仅在详情/单查路径填充（列表响应不带）；前端据此显隐详情页 Tab。Tab 显隐只由 `capabilities` 决定，`mcSemantics` 只影响同一 Tab 内字段取舍。MCP `agent_get_instance` 同源透出。

### MCP 更新 daemon 内存预算

`instance_update_config` 接受可选整数 `daemonMemoryMb`（MiB），沿用 `instance.configure` 和现有实例范围、审批及租约检查。只对 daemon 实例开放。正值不得小于启动命令里可解析的 `-Xmx`。缺省保留原值，零清除显式声明。负数、小数、字符串和溢出值均拒绝。

直接执行成功时返回 `id`、`daemonMemoryMb` 和 `effectiveOnNextStart: true`，不返回其他环境变量。下次启动按声明加四分之一向上取整核算硬限。Docker 仍使用 `memLimitMb`。本字段仅在 MCP 工具中提供。

### PUT /api/v1/instances/:id
- 只提交改动的字段。可选的 `name` 不能全为空白，最多 128 个字符。
- 搬迁中或搬迁失败时拒绝更新，返回 409 `IMPORT_NOT_READY`。
- 可选整数 `serverPort`（1–65535）、`queryPort`（0–65535，零取消 Query 登记）。MCP `instance_update_config` 同字段，沿用 `instance.configure`。仅已停止、无存活 PID 或漂移进程的 Minecraft Java 实例可以更新登记。自身服务和 Query 可同号，同节点其他实例的服务、Query、探针、历史 RCON 与本实例的探针、历史 RCON 均不可占用。无效值返回 400，实例未停稳或端口冲突返回 409。
- 端口登记不改写游戏配置，不触发自动启停。先备份并用配置编辑接口修改实际监听，再更新登记、核对并启动。Worker 同步失败时启动前重新注册。未纳管程序的监听须在宿主机另行核对。
- **描述**: 更新实例配置
- **关联 FR**: FR-005, FR-047, FR-079（资源限额）, FR-433（角色）
- **权限**: `instance.write`
- **请求**（字段均可选，缺省/`null` 表示不变）:
  ```json
  {
    "name": "Survival",
    "startCommand": "java -jar paper.jar nogui",
    "autoStart": true,
    "autoRestart": true,
    "consoleEncoding": "gbk",
    "jdkId": 3,
    "envVars": { "TZ": "Asia/Shanghai" },
    "tags": ["env:prod", "survival"],
    "role": "proxy",
    "type": "minecraft_java",
    "cpuLimit": 2,
    "memLimitMb": 4096,
    "diskLimitMb": 0
  }
  ```
- **说明**: `tags` 传数组覆盖标签，须保留受管路由，只有无受管绑定时才可清空全部标签。编辑器同时传 `expectedTags` 原始标签数组。原值过期时返回 409 和 `TAGS_CHANGED`，受管维度冲突时返回 409 和 `PROTECTED_LABELS`。`cpuLimit`/`memLimitMb`/`diskLimitMb` 传值覆盖，缺省或 `null` 不变，`0` 或负值清除显式配置。容器 CPU 和内存设置在 Docker 下次启动时生效。Linux daemon 使用实例的环境变量声明或 `-Xmx`，无法确定内存预算时默认拒绝启动。详见[部署指南](DEPLOY.md#用户内存上限与实例启动)。磁盘限额仅持久化展示。
- **`role`（FR-433）**: 取值 `backend`/`proxy`/`universal`/`beacon`。用于纠正建实例时的角色误选——如 BungeeCord 代理被建成 `backend` 时，群组拓扑（查 `role='proxy'`）与代理注册都认不出它。**非法值返回 400**（与 `POST /instances` 的 grandfather 语义刻意不同：创建时未指定/非法静默回落 `universal` 以兼容旧调用，而更新是显式改角色，静默回落会让调用方误以为改成功）。**不做隐式级联**：把 `proxy` 改成其他角色时，该实例原有的 `server_registrations` 保留而非自动清理——与「删除 network 不触及注册关系」同口径，避免误删运维数据；如需清理请走 `DELETE /proxies/:id/registrations/:rid`。`beacon` 为配套服务实例角色（如 Beacon 控制面），属非群组服角色：不参与 proxy↔backend 拓扑、不适用 MC 探针与后端注册、不参与玩家查询。
- **`type`（FR-454）**: 取值 `minecraft_java`/`generic`（**非法值返回 400**）。与 `role` 是**两个独立字段**，改 `role` 不会替调用方猜 `type`。**硬不变量**：`role=beacon` ⇒ `type=generic`——传 `role=beacon` 时 `type` 一律被归一为 `generic`（即便同请求显式传 `minecraft_java`），并把 `probe_port` 归零；改为其它不适用探针的角色/类型（`proxy`、`generic`）时 `probe_port` 同样归零。因此把 Beacon 实例改回可加载探针的 MC 服务端时，必须**同时显式传** `{"role":"backend","type":"minecraft_java"}`——否则实例会停留在 `IsProbeApplicable=false`（不分配探针端口、不采集 `/metrics`）。未改 `role`/`type` 的普通更新不触碰 `type`/`probe_port`。
- **关联 FR**: FR-005, FR-047, FR-079（资源限额）, FR-433（角色）, FR-454（role/type 与探针端口自洽）

### DELETE /api/v1/instances/:id
- 目录搬迁中返回 409 `IMPORT_PENDING`。搬迁失败的实例与就地接管的实例均跳过目录删除。
- **描述**: 删除实例。运行中/启动中/停止中的实例由 CP 先同步停止再删（FR-310）：删除前经状态机合法转换（RUNNING/STARTING→STOPPING→STOPPED）同步调 Worker `StopInstance`（复用优雅停止链路，超时强杀进程树），停止失败中止删除并透传原因（记录保留可重试）；节点记录缺失、节点已离线或连接池无可用 Worker 时一律拒绝删除，避免 CP 记录消失而节点进程/目录成为孤儿，其中运行态无法停止返回 422 `INSTANCE_RUNNING`，其余清理路由失败返回 500 并携带明确原因。仅节点在线且 gRPC `RemoveInstance` 成功清理 Worker 注册、工作目录与派生索引后才删除 CP 记录；刚停止实例在优雅停止收敛窗口内对文件锁类清理失败有界重试。托管区（数据根 `var/servers`）外的历史手填目录与 FR-302 就地导入目录由 Worker/CP 双重 `SkipWorkDir` 保护，保留原目录但仍清理 Worker 注册后删除 CP 记录
- **关联 FR**: FR-005、FR-310
- **权限**: `instance.delete`

### POST /api/v1/instances/:id/recheck

仅查询当前运行事实并有条件地更新实例记录。无请求体，需要 `instance.operate` 和实例访问权。关联 FR-005、FR-455、FR-459。

成功返回 HTTP 200，结构与单实例详情一致。操作在途或 Worker 离线时保留原状态，在 `lifecycle.pendingReason` 中说明原因。复核不会下发启动、停止、重启或强制停止，也不会解除熔断。例子中托管进程仍在，业务进程已退出。

```json
{
  "id": 42,
  "status": "CRASHED",
  "crashCount": 0,
  "lifecycle": {
    "business": "exited", "wrapper": "running", "connected": true,
    "autoRestart": false, "checkedAtMs": 1800000000000, "confirmedAtMs": 1800000000000,
    "circuitReason": "持续崩溃已熔断，10 分钟内崩溃 5 次（阈值 5）"
  }
}
```

`lifecycle` 可缺省，旧 Worker 可能只返回状态。`business` 与 `wrapper` 各自取 `running`、`exited` 或 `unknown`。`connected` 只表示 Worker 与 wrapper 的控制连接。`autoRestart` 为复核时生效的策略。时间为 Unix 毫秒，0 表示尚无记录。核对时间可以推进，确认时间仅在事实明确时更新。可选字段 `workerOffline`、`inFlight`、`pendingReason`、`circuitReason` 分别标记 Worker 不可达、有在途操作、待确认原因和熔断原因。离线或在途时不能从缺省值推断进程已退出。

参数无效返回 400，未登录返回 401，缺少操作权限返回 403，实例不存在或不在可访问范围返回 404 `NOT_FOUND`，内部复核失败返回 500 `INTERNAL_ERROR`。

### POST /api/v1/instances/:id/start
- Linux daemon 默认同时核对内存预算、用户及其他祖先 cgroup 的余量、独立硬限、受限创建权限及内存组的 OOM 计数读取能力。共享内存压力过高、预算冲突或无法确认保护时拒绝启动，预检返回 `PREFLIGHT_FAILED` 和具体原因。预检不占位，Worker 执行时会重新检查并发预约，异步拒绝原因见实例状态。受限层级的 JVM 保护与生效条件见[部署指南](DEPLOY.md#用户内存上限与实例启动)。
- **描述**: 启动实例。启动前依次过：在途长操作闸（FR-319 二轮②/FR-331，FR-323 补漏扩展：关联本实例的 provision/import/clone 任务未终态即 422 拒绝，文案按 kind 区分「搭建中/导入中/克隆中」并引导看任务中心）、内存水位预警闸（FR-317）、同步预检（FR-314）
- **关联 FR**: FR-005、FR-314、FR-317、FR-319、FR-323、FR-331
- **权限**: `instance.operate`
- **错误**: 409 `NODE_OFFLINE`（节点未连接，预检无法执行）；422 `PREFLIGHT_FAILED`（预检未通过，带具体原因）；422 `INVALID_TRANSITION`（状态机拒绝 / 长操作在途「实例正在搭建中（核心下载未完成）…/导入中（目录搬迁未完成）…/克隆中（工作目录复制未完成）…」/ 内存水位不足）

### GET /api/v1/bots/stress-sessions/:id/report
- **描述**: 导出压测终态报告（FR-370/399）。仅 `schemaVersion=2` 且 `runState` 为终态时可导出；含 `bot.chat` 成功边界免责声明及加性 `capacity` 段。`capacity` 固定含 `testedScale`、`targetHostMemory`、`stages`、`measuredPeak`、`recommended`、环境元数据和免责声明；资源未知统一为 `null`，并在阶段或环境的 `unavailable` 中说明原因，建议值为实测值的 1.25 倍向上取整。
- **关联 FR**: FR-370 / FR-399
- **权限**: `bot.read` 且可访问该会话所属实例
- **Query**: `format=json|csv`（默认 `json`）
- **响应**: JSON 报告对象，或 `text/csv` 附件
- **错误**: 404 会话不存在；409 `BOT_LOAD_REPORT_NOT_READY` 未终态；400 非法 format

### GET /api/v1/bots/stress-sessions/:id/stream
- **描述**: 压测会话 SSE（FR-370/372）。握手 `event: connected` 后推送契约帧：`init`（`{run,lastEventId}`）、周期 `counts`（及 `run-state`）、有新样本时 `metric`、有新事件时 `history`（按 eventId 去重增量推送，前端可安全追加 Events 列表）、终态 `complete`（含 `reportReady`/`disclaimer`）。兼容旧客户端仍发 `connected`
- **关联 FR**: FR-370 / FR-372
- **权限**: 同 report
- **响应**: `text/event-stream`

### GET /api/v1/bots/stress-sessions/:id/metrics
- **描述**: 读取压测会话 5s 聚合指标样本（FR-370/399）。样本由 CP 后台 `BotLoadMetricSampler` 写入 `bot_load_metric_samples`；`executor` 加性包含本 run Bot 数、Go mcbot RSS、Go Worker RSS 与节点资源，`targetLegacy.targetResource` 包含目标进程树 RSS/CPU/运行时长、JVM 堆及目标主机内存。所有已定义的资源数值未知时均为 `null`，并在同层 `unavailable` 中说明原因。
- **关联 FR**: FR-370 / FR-372 / FR-399
- **权限**: 同 report
- **Query**: `from?`/`to?`（RFC3339）；`resolution=raw|15s|1m|5m`（默认 raw）；响应最多约 1200 点
- **响应**: `{ items:[{timestamp,stageIndex,counts,command,barrier,executor,latency,errors,targetLegacy?}], from, to, resolution }`
- **错误**: 400 非法时间；404 会话不存在或功能未启用

### GET /api/v1/bots/stress-sessions/:id/bots
- **描述**: 投影会话关联 Bot 列表（FR-370）。读 `bots` 表；支持状态/关键字筛选
- **关联 FR**: FR-370 / FR-372
- **权限**: 同 report
- **Query**: `page`/`pageSize`(1..100)、`q`(name/uuid)、`status`、`executorNodeId`、`stepId`
- **响应**: `{ items:[{id,uuid,name,status,executorNodeId?,stepId?,commandId?,reconnectCount,lastSeenAt?,lastError?}], total, page, pageSize }`

### GET /api/v1/bots/stress-sessions/:id/actions
- **描述**: 投影会话动作账本（FR-370）。读 `bot_load_action_results`，逐 Bot 逐步返回尝试次数、状态、错误码与 Worker 回执原文 `result`（仅透传合法 JSON，便于外部断言探针事件与负载）；未知会话返回 404 而非空列表
- **关联 FR**: FR-370 / FR-372
- **权限**: 同 report
- **Query**: `page`/`pageSize`(1..100)、`botUuid`、`stepId`、`status`
- **响应**: `{ items:[{id,botUuid,botName,cohortKey,stepId,actionRunId,attempt,status,errorCode?,message?,durationMs,correlationToken?,startedAt,endedAt?,result?,updatedAt}], total, page, pageSize }`
- **错误**: 404 会话不存在或功能未启用

### GET /api/v1/bots/stress-sessions/:id/failures
- **描述**: 投影会话失败项（FR-370）。数据源：`bot_load_action_results` 失败终态 + `bot_load_command_checkpoints` 失败/超时/取消；分类走 `ClassifyBotLoadError` 五类固定枚举
- **关联 FR**: FR-370 / FR-372
- **权限**: 同 report
- **Query**: `page`/`pageSize`(1..100)、`category`、`errorCode`、`botUuid`、`executorNodeId`、`stepId`、`from`/`to`(RFC3339)
- **响应**: `{ items:[{id,runUuid,botUuid?,executorNodeId?,actionRunId?,stepId?,commandId?,category,legacyCategory?,errorCode,message,retryable,occurredAt}], total, page, pageSize }`

### GET /api/v1/bots/stress-sessions/:id/events
- **描述**: 投影 append-only 运行事件（FR-370）。读 `bot_load_run_events`；`eventId` 为行 id 十进制字符串；第一页冻结 `snapshotEventId=MAX(id)`，后续页须回传以保持窗口稳定
- **关联 FR**: FR-370 / FR-372
- **权限**: 同 report
- **Query**: `page`/`pageSize`、`type`、`eventId`、`actionRunId`、`botUuid`、`executorNodeId`、`stepId`、`from`/`to`、`snapshotEventId`
- **响应**: `{ items:[{eventId,runId,runUuid,timestamp,type,stageIndex?,actionRunId?,botUuid?,executorNodeId?,stepId?,payload,legacy?}], total, page, pageSize, snapshotEventId }`

### POST /api/v1/instances/:id/stop
- 受理后返回 200 和 `{"message":"停止中"}`。此时可能仍在保存文件。以状态刷新后的 `STOPPED` 为准。
- **关联 FR**: FR-005
- **权限**: `instance.operate`

### POST /api/v1/instances/:id/restart
- Linux daemon 在停止前检查新一代所需的预算、CPU 和内存硬限，并核实原实例组的访问权限、占用状态与 OOM 计数读取能力。检查失败会拒绝重启并保留原进程。
- **关联 FR**: FR-005
- **权限**: `instance.operate`

### POST /api/v1/instances/:id/kill
- 受理强制终止请求后返回 200 和 `{"message":"强制终止中"}`。面板等待节点确认，期间显示 `STOPPING`。如果节点没有返回明确结果，面板会复核进程状态，客户端不应重复发送终止请求。
- 损毁实例返回 422 `INVALID_TRANSITION`，保留重建所需的状态。
- **关联 FR**: FR-005
- **权限**: `instance.operate`

### POST /api/v1/instances/:id/adopt-runtime
- Linux daemon 接管需要重新启动时，Worker 在发送终止信号前检查准入条件。检查失败不停止外来进程。
- **描述**: 接管实例工作目录下未被平台纳管的活进程（FR-471）——先做归属复核，再 SIGTERM 进程树等其优雅退出（超时升级 SIGKILL），随后以受管方式拉起，使面板状态与磁盘进程一一对应。用于「外部启动（tmux/脚本）的服务器在跑、平台却记 STOPPED」的脱节场景。**接管伴随一次重启**（无 wrapper 时无法经控制台通道优雅停服，这是能力边界）。仅允许已停止或崩溃且导入、搭建、复制均已结束的实例。无漂移时尝试正常启动。漂移标记见实例对象的 `runtimeDriftPid`/`runtimeDriftCmdline`/`runtimeDriftAt`
- **关联 FR**: FR-471
- **权限**: `instance.operate`（资源级按可访问实例隔离）
- **请求**: 无 body
- **响应**: `200 { "message": "..." }`
- **错误**: 404 `NOT_FOUND`（实例不存在/无权访问）；422 `ADOPT_FAILED`（状态不允许、长任务进行中、实例未注册、外来进程无法退出或启动失败）

### POST /api/v1/instances/:id/rebuild
- 后端重建时沿用建服时的探针选择，明确设置 `installProbe=false` 的实例不会自动安装探针。已有重建任务时拒绝再次重建，在任务完成前删除返回 409 `PROVISION_PENDING`。
- **描述**: 重建损毁（DAMAGED）实例（FR-342）——复用已存搭建参数（`ProvisionSpec`）重跑搭建到既有工作目录，无需重填。仅 `status=DAMAGED` 且有搭建参数的实例可重建；起后台任务返回 `{taskId}`，进度见任务中心；成功→STOPPED、失败→仍 DAMAGED。端点按实例 role 分派：代理（proxy）走代理重建（复用 `forwarding_secret`），后端/通用走 server 重建。损毁实例的 `start` 被拦（`PREFLIGHT_FAILED`「已损毁，请先重建」）
- **关联 FR**: FR-342
- **权限**: `instance.operate`
- **错误**: 422 `REBUILD_FAILED`（非损毁 / 无可复用参数 / 参数解析失败 / 核心解析失败 / 登记任务失败，带具体原因）

### POST /api/v1/instances/:id/command
- **描述**: 向运行中的实例下发一行控制台命令（复用既有 SendCommand 委托，仅对 RUNNING 实例生效；命令不改变实例状态）。批量下发见 `POST /instances/batch`（action=command）。
- **关联 FR**: FR-005
- **权限**: `instance.operate`（资源级按可访问实例隔离）
- **请求**: `{ "command": "say hello" }`
- **响应**: `200 { "message": "已发送" }`
- **错误**: 400 `INVALID_REQUEST`（缺 command）；404 `NOT_FOUND`（实例不存在/无权访问）；422 `INSTANCE_NOT_RUNNING`（实例非 RUNNING）；503 `COMMAND_FAILED`（Worker 未连接/委托失败）

### POST /api/v1/instances/batch
- **描述**: 按 id 列表或筛选条件批量执行操作，CP 侧信号量分片有界并发经 gRPC 委托对应 Worker（复用既有 per-instance RPC），返回成功/失败/跳过计数（FR-058）
- **关联 FR**: FR-058、FR-331
- **权限**: `instance:operate`（资源级按可访问实例隔离）
- **请求**:
  ```json
  {
    "action": "command",
    "ids": [1, 2, 3],
    "filter": { "nodeId": 2, "status": "RUNNING", "role": "backend" },
    "command": "say hello"
  }
  ```
  - `action` ∈ `command` | `start` | `stop` | `restart` | `kill`
  - 目标二选一：`ids` 或 `filter`（皆空 → 400；同时给出以 `ids` 为准）
  - `command`：`action=command` 时必填；目标上限 5000（超出 → 400）
  - 动作映射（复用既有 per-instance RPC）：`command`→SendCommand（仅对 RUNNING 实例）、`start/stop/restart/kill`→Start/Stop/Restart/KillInstance
  - 生命周期动作委托结果回写终态，失败回写 CRASHED；`command` 不改实例状态
  - 在途长操作闸（FR-331 补漏 FR-319 二轮②，FR-323 补漏扩展 import/clone）：`start`/`restart` 对「关联 provision/import/clone 任务未终态」的实例逐条拒绝——计入 `failed` 并带按 kind 区分的「实例正在搭建中/导入中/克隆中…」明细，**不回写 CRASHED**（实例本身无恙）
- **响应**:
  ```json
  {
    "action": "command",
    "requested": 3,
    "succeeded": 2,
    "failed": 1,
    "skipped": 0,
    "errors": [ { "instanceId": 3, "error": "Worker node-x 未连接" } ]
  }
  ```
  - `skipped`：请求 `ids` 中越权/不存在被静默剔除的数量（存在性隐藏）
  - `failed` 仅统计 Worker 委托结果；危险操作（批量 kill/stop）前端二次确认，服务端经审计中间件留痕（`instance.batch`）
- **错误**: 400 `INVALID_REQUEST`（action 非法 / 目标皆空 / command 缺 command / 超上限）；403 `FORBIDDEN`

### GET /api/v1/instances/:id/metrics
- 浏览器离开页面主动取消读取时，面板访问日志记录 499。客户端仍在等待而指标服务不可用时，返回 503 `METRICS_UNAVAILABLE`。
- 进程核数来自新版探针的 `processCpuCores` 或 `serverprobe_process_cpu_cores`。节点按宿主逻辑核数换算，避免 JVM 配额导致分母变化。托管推送和独立指标的原始采样到期后不再生成新的探针读数。在线人数缺失时允许 SLP、Query 依次补充，未报告人数不能解释为零。
- `cpuAvailable` 表示实例的进程或容器 CPU 读数可用。`cpuPercent` 以宿主逻辑核总容量为分母，范围 0 到 100。缺测或 Worker 仅提供旧版字段时，`cpuAvailable=false`，此时忽略数值占位，不能据此触发告警。
- **描述**: 实例指标。采集优先级链 `探针 → SLP → Query → 不可用`（FR-446/447，ADR-092）：经 ServerProbe `/metrics` 取富指标（TPS/MSPT/堆/线程/世界），探针缺失该指标时用 MC 直探回填基础信息（MOTD/版本/在线/最大人数/玩家名单/插件/地图）。**RCON 已退役 FR-067/ADR-016**。缺测以**显式可用性位**表达——
  **不再以 `tps=-1` / `onlinePlayers=-1` / `--` 伪值占位**；`*Available=false` 即「不可用」，前端据此渲染「不可用」。
- **关联 FR**: FR-010, FR-446, FR-447 ｜ **关联 ADR**: ADR-092
- **权限**: `instance.read`
- **响应**:
  ```json
  {
    "tps": 20.03,
    "onlinePlayers": 7,
    "memoryMb": 391,
    "msptMillis": 0.60,
    "threads": 59,
    "cpuAvailable": true,
    "cpuPercent": 7.9,
    "heapMaxMb": 2048,
    "uptimeSeconds": 112.7,
    "worlds": [{"name":"world","loadedChunks":49,"entities":84,"tileEntities":2}],
    "probeAvailable": true,
    "playersAvailable": true,
    "motd": "A Minecraft Server",
    "motdAvailable": true,
    "version": "1.20.4",
    "versionAvailable": true,
    "favicon": "data:image/png;base64,...",
    "maxPlayers": 20,
    "maxPlayersAvailable": true,
    "playerNames": ["Steve"],
    "playerNamesAvailable": true,
    "playerNamesPartial": false,
    "plugins": ["Paper", "Vault"],
    "pluginsAvailable": true,
    "map": "world",
    "mapAvailable": true,
    "slpAvailable": true,
    "queryAvailable": false,
    "sourceMask": 3
  }
  ```
  - `probeAvailable=false` 时探针富指标（TPS/MSPT/线程/堆/世界）不可用；在线人数由 `playersAvailable` 指示（探针 / SLP / Query 任一命中即为 true）。
  - 各 `*Available=false` 表示该指标本拍缺测，调用方须渲染「不可用」而非 0 / `--`。
  - `playerNamesPartial=true`：名单取自 SLP `players.sample`（弱信息、可能不完整、非实名）；实名名单只认 Query（此时为 false）。
  - `sourceMask` 本拍命中来源位：`1`=探针、`2`=SLP、`4`=Query（可位或，如 `3`=探针+SLP）；供前端标注数据来源。
  - **可选区域快照（FR-583）**：仅监控页传 `?observedRegions=true`。原响应增加 `observedRegionsAvailable`、`observedRegionsFreshness`（`fresh` / `stale` / `unavailable` / `not_folia`）、`observedRegionsTruncated`、`observedRegionsCollectedAtMs`、`observedRegions[]`、`observedRegionWorlds[]`。区域标识为十进制字符串，缺测为 null；不返回坐标或玩家标识。仅区域失败时局部降级，不影响其余指标。详见[区域字段与错误契约](specs/folia-observed-region/api.md)。

### GET /api/v1/instances/:id/env
- **描述**: 实例环境（FR-344 环境变量页签）：`configured`=自定义启动环境变量（可编辑源，解自 `instance.EnvVars`，恒返回）；`runtime`=运行中 JVM 进程实际环境（含继承 PATH/JAVA_HOME，Worker 经 gopsutil 读 Linux `/proc/pid/environ`，只读），实例未运行 / 平台受限（Windows 等）时 `runtimeAvailable=false` + `note`。上区编辑复用 `PUT /instances/:id`（`envVars`），启动时 Worker 物化为 `<workDir>/.env`（单向生成物）
- **关联 FR**: FR-344
- **权限**: `instance.read`
- **响应**: `{ "configured": {"FOO":"bar"}, "runtime": {"JAVA_HOME":"...","PATH":"...","FOO":"bar"}, "runtimeAvailable": true, "note": "" }`

### GET /api/v1/metrics/series
- **描述**: 节点/实例历史曲线。Worker 心跳上报节点指标 + 每实例 ServerProbe 快照，CP 分级降采样持久化（raw 48h / 5m 30d / 1h ≥1y，ADR-013），按区间自动选档返回
- **关联 FR**: FR-060 ｜ **关联 ADR**: ADR-013, ADR-014
- **权限**: 登录；`scope=node` 对认证用户开放，`scope=instance` 按 `instance.read` 收敛（越权 403）
- **Query**: `scope`(node\|instance) 必填；`targetId` 必填（node_uuid 或 instance_uuid）；`metrics` 可选（逗号分隔指标键；`scope=instance` 含 `world_*` 时按 world 维度返回多序列）；`range`(1h\|6h\|24h\|7d\|30d\|90d\|1y) 或 `from`/`to`(RFC3339)；`resolution`(auto\|raw\|5m\|1h，默认 auto)
- **响应**:
  ```json
  {
    "resolution": "5m",
    "from": "2026-06-20T00:00:00Z",
    "to": "2026-06-21T00:00:00Z",
    "series": [
      { "metricKey": "inst_tps", "unit": "tps", "world": "",
        "points": [ { "ts": "2026-06-20T00:05:00Z", "avg": 19.8, "min": 14.2, "max": 20.0 } ] },
      { "metricKey": "world_entities", "unit": "count", "world": "world_nether",
        "points": [ { "ts": "2026-06-20T00:05:00Z", "avg": 312, "min": 300, "max": 333 } ] }
    ]
  }
  ```
  raw 档 `points` 的 `avg/min/max` 同为样本值，缺测（探针不可用）`avg:null` 渲染为断点。
- **错误**: 400 `INVALID_SCOPE`/`INVALID_RANGE`/`INVALID_RESOLUTION`；403 `FORBIDDEN`；404 `TARGET_NOT_FOUND`

### POST /api/v1/metrics/series/batch
- 批量查询额外支持 `range="5m"`。实例侧栏配合 `resolution="raw"` 读取最近五分钟的原始样本，避免将已结束的聚合窗口当作当前值。
- **描述**: 多目标一次批量取历史曲线（消节点实例对比 N+1）。逐 targetId 复用 `scope=instance` 的 `instance.read` 鉴权，越权/不存在目标不报错、剔除进 `skipped`
- **关联 FR**: FR-340（增强 FR-060）
- **权限**: 登录；`scope=instance` 按 `instance.read` 逐目标收敛
- **请求**: `{ "scope":"instance", "targetIds":["<uuid>", ...(1~50 去重)], "metrics":["inst_tps"], "range":"24h", "resolution":"auto" }`
- **响应** (200): `{ "resolution", "from", "to", "series": { "<targetId>": [MetricSeries...] }, "skipped": [ { "targetId", "reason": "forbidden"|"not_found" } ] }`（series 与 `GET /metrics/series` 同构、逐目标独立）
- **错误**: 400 `INVALID_REQUEST`/`INVALID_SCOPE`/`INVALID_RANGE`/`INVALID_RESOLUTION`；403 `FORBIDDEN`（无鉴权上下文）；422 `TOO_MANY_TARGETS`（>50）；500 `INTERNAL_ERROR`

### GET /api/v1/metrics/bot-runtime
- **描述**: 返回节点关联的共享 Bot Worker 历史观测；资源只表示受管 Go Worker 与共享 Bot Worker 进程，绝不归属到单个 Bot 或压测会话。
- **关联 FR**: FR-401（依赖 FR-400 当前快照）
- **权限**: 登录；`nodeId` 沿用节点指标访问边界，`instanceId`/`sessionId` 按目标实例 `instance.read` 收敛；无关联筛选的全平台节点结果仅平台管理员可查。
- **Query**: `nodeId?`、`instanceId?`、`sessionId?` 三者最多一个（数值 ID）；`range` 或 `from`/`to`（RFC3339，默认 `24h`）；`resolution=auto|raw|5m|1h`（默认 `auto`）。
- **响应** (200): `{ resolution, from, to, sharedRuntime:true, notice, nodes:[{nodeId,nodeName,series:[MetricSeries...]}], unavailable:[{nodeId,reason}] }`。仅返回 `bot_worker_rss_bytes`、`worker_process_rss_bytes`、`bot_worker_cpu_pct`、`worker_process_cpu_pct`、`bot_active_count`、`bot_connecting_count`、`bot_capacity_max`、`bot_event_loop_p95_ms`；指标值/`avg|min|max` 为 `null` 表示缺测断点，`unavailable` 说明当前快照不可用原因。
- **错误**: 400 `INVALID_ARGUMENT`；403 `FORBIDDEN`；404 `TARGET_NOT_FOUND`；500 `INTERNAL_ERROR`。

### GET /api/v1/metrics/overview
- **描述**: 总览页跨节点聚合：当前总量 + 聚合历史曲线（总 CPU 均值 / 总内存合计 / 总在线玩家合计）
- **关联 FR**: FR-060
- **权限**: 登录（仅聚合总量与曲线，不暴露单实例明细）
- **Query**: `range` 或 `from`/`to`（默认 24h）；`resolution`(auto\|raw\|5m\|1h)
- **响应**:
  ```json
  {
    "totals": { "nodeCount": 3, "onlineNodeCount": 2, "runningInstances": 5,
                "cpuPct": 47.5, "loadAvg": 31.2, "memUsedBytes": 3221225472, "memTotalBytes": 8589934592,
                "onlinePlayers": 12 },
    "resolution": "5m",
    "trends": [
      { "metricKey": "node_cpu_pct", "unit": "pct", "points": [ { "ts": "...", "avg": 47.5 } ] },
      { "metricKey": "node_mem_used", "unit": "bytes", "points": [ { "ts": "...", "avg": 3.2e9 } ] },
      { "metricKey": "inst_players_online", "unit": "count", "points": [ { "ts": "...", "avg": 12 } ] }
    ]
  }
  ```
  `totals` 取 Node/Instance 表当前值 + 各实例最近 2min 在线人数合计。
- **错误**: 400 `INVALID_RANGE`/`INVALID_RESOLUTION`；403 `FORBIDDEN`

### GET /api/v1/metrics/cluster-snapshot
- **描述**: 回看指定时刻的节点水位、进程排行、活跃告警与玩家分布。沿用总览时序和平台观测能力（FR-060、FR-402），读取已持久化数据，不查询在线 Worker。
- **权限**: 平台管理员。
- **Query**: `at` 必填，带时区的 RFC3339 时间，不能是零时刻。`at` 是精确的查询上界，不是趋势图的区间标识。若曲线点标注区间起点，直接传该时间只能查到区间开始时的状态，不代表整个区间。
- **响应** (200): `{ at, nodes, topProcesses, burningAlerts, playerInstances }`。`at` 以 UTC 返回，无数据的列表返回 `[]`。
  - `nodes[]`：`nodeUuid`、`nodeName`、`cpuPct`、`loadPct`、`memUsedBytes`、`memTotalBytes`、`resolution`、`sampledAt`。各指标独立取最近非空读数，缺测值为 `null`；时间取各指标中最早的时间。最近读数可能较旧，不表示节点当时在线。
  - `playerInstances[]`：按 `players` 降序，最多 8 条，含 `instanceId`、`instanceUuid`、`name`、`sampledAt`、`resolution`。同一实例跨节点取最近的读数，不叠加；无样本或同一最新聚合桶内多个末值冲突、无法判断先后时省略。
  - 节点和玩家按 `at` 距当前时间选档：48 小时以内用 `raw`，`sampledAt` 为不晚于 `at` 的实际采样时间；超过 48 小时且在 30 天内用 `5m`，更早用 `1h`。聚合档仅使用在 `at` 时已经结束的桶，`sampledAt` 是该桶右端点（不含），并非实际采样时间。
  - 为避免清理线刚好移除上一拍，查询点落在 48 小时保留区间的最初 5 分钟、30 天保留区间的最初 1 小时（均含起点、不含终点）时，某节点或实例在首选档完全没有有效候选，才分别回退至 `5m`、`1h` 的已结束桶。每行以自身 `resolution` 为准；同一节点不跨档拼接，迁移冲突不回退。
  - `topProcesses[]`：各实例最近一拍中的 CPU 前 5 名；同节点、实例、采样时间和进程号的重放先去重。`cpuAvailable`、`rssAvailable` 区分缺测与实测为零；进程样本独立保留约 48 小时。进程和玩家保留可查的历史实例编号，已软删除的实例带 `instanceDeleted: true`。
  - `burningAlerts[]`：触发时间不晚于 `at`、当时尚未恢复的告警；恢复时刻不再计入。按严重度优先、同级触发时间倒序。
- **错误**: 400 `INVALID_AT`；403 `FORBIDDEN`；500 `INTERNAL_ERROR`。

### GET /api/v1/observability/overview
- **描述**: 平台管理员首页的有界全景观测读模型；只汇总 Control Plane 已持久化的节点、实例、告警、任务和共享 Bot Worker 快照，不调用 Worker RPC。
- **实例计数** `health.totalInstanceCount` 统计所有状态的实例，包括启动中、停止中和损毁实例。总数与运行、崩溃、停止三项计数来自同一次查询。
- **关联 FR**: FR-402（复用 FR-400/FR-401）
- **权限**: 平台管理员。
- **Query**: 无。
- **响应** (200): `{ sampledAt, health, resources, bots, alerts, tasks, exceptions }`；`alerts`、`tasks`、`exceptions` 各最多 5 条，异常项提供既有 `/monitoring?...` 或 `/instances/:id` 下钻链接。`resources` 仅聚合鲜活节点；`bots.sharedRuntime=true`，RSS/CPU/Bot 数为共享进程观察值，绝不归属到单 Bot/会话。`bots.eventLoopP95Ms` 取可用节点 P95 的最大值（最差节点），无可用节点时为 `null` 且由 `unavailable` 说明。
- **错误**: 403 `FORBIDDEN`；500 `INTERNAL_ERROR`。

### GET /api/v1/observability/health-wall
- **描述**: 集群健康墙（FR-461）。逐台节点一格的只读健康矩阵：每格含鲜度、资源水位、实例计数与活跃告警数，并给出分级 `offline|stale|degraded|healthy` 与一键下钻链接。只读 Control Plane 已持久化快照，一次查询给全，**不触发 Worker RPC**（无逐台 N+1）。
- **关联 FR**: FR-461（增强 FR-402）
- **权限**: 平台管理员。
- **Query**: `sort=level|cpu|mem|disk|instances`（默认 `level`，按严重度降序）。
- **响应** (200): `{ nodes: [{ nodeId, nodeUuid, name, zone?, freshness, cpuPct, memPct, diskPct, running, crashed, stopped, activeAlerts, botActive, botConnecting, level, href }], truncated }`。资源水位仅对鲜活节点给出（陈旧/离线为 `null`）；`href` 为 `/monitoring?node=<uuid>`。先按 `sort` 排序，最多返回 500 台。`truncated=true` 时，统计和状态筛选仅覆盖已返回的节点；只有按 `level` 排序时才优先保留最严重的节点。
- **错误**: 403 `FORBIDDEN`；500 `INTERNAL_ERROR`。

### GET /api/v1/metrics/resource-attribution
- **描述**: 首页仪表 Tooltip 的有界受管资源归因。节点当前资源来自已认证 Heartbeat；实例/进程只来自 RUNNING 的 JianManager 受管实例进程树最新快照。Worker 与共享 Bot Worker 资源均为观察值，RSS 可能含共享页，不能与节点已用内存相加或当作单 Bot 资源。
- **关联 FR**: FR-400
- **权限**: 平台管理员；不扩展 `/metrics/overview` 的普通登录聚合权限。
- **Query**: `sort=cpu|memory`（默认 `memory`）；`limit=1..10`（默认 `5`）。
  - **响应**: `{ sampledAt, freshness, nodes, topInstances, topProcesses }`；节点 `status`/顶层 `freshness` 为 `fresh|stale|offline|unavailable`。不可用 CPU/RSS/Bot 数值为 `null`；`nodes` 含 `nodeUuid` 供监控页下钻。`botWorker.capacityMax` 仅为已就绪共享 Bot Worker 上报的真实最大容量，缺失时为 `null` 且由 `capacityUnavailableReason` 解释。Bot Worker 未启动、旧 Worker 未上报或快照过期时 `botWorker.available=false` 且带 `reason`。
- **错误**: 400 `INVALID_ARGUMENT`（非法排序或上限）；403 `FORBIDDEN`。

### GET /api/v1/metrics/processes/top
- **描述**: 返回受管实例进程 TOPN 最新快照。Worker 只上报受 JianManager 管理的实例根进程及子进程，命令摘要已截断/脱敏，不返回完整命令行或环境变量
- **关联 FR**: FR-170 ｜ **关联 ADR**: ADR-060
- **权限**: 登录；指定 `instanceId` 时按 `instance.read` 收敛；未指定 `instanceId` 的全局/节点视图仅平台管理员可用
- **Query**: `instanceId?`（数值 ID）、`nodeId?`（node_uuid）、`sort=cpu|memory|io`（默认 cpu）、`limit=1..50`（默认 10）
  - `instanceId` 与 `nodeId` 均为空时返回平台范围进程 TOPN，仅平台管理员可用
- **响应**:
  ```json
  [
    {
      "instanceId": 1,
      "instanceUuid": "uuid",
      "nodeUuid": "node-uuid",
      "pid": 1234,
      "name": "java",
      "cpuPercent": 42.5,
      "rssBytes": 536870912,
      "readBytesPerSec": 0,
      "writeBytesPerSec": 0,
      "user": "minecraft",
      "commandSummary": "java -Xmx4G -jar server.jar",
      "sampledAt": "2026-07-06T12:00:00Z"
    }
  ]
  ```
- **错误**: 400 `INVALID_SORT`/`INVALID_INSTANCE`；403 `FORBIDDEN`；404 `TARGET_NOT_FOUND`

### GET /api/v1/metrics/performance/attribution
- **描述**: 对指定实例窗口内的目标指标（默认 `inst_tps`）做相关性 + 标准化系数归因，给出劣化主要贡献因子与权重（相关性非因果）。世界级因子（区块/实体/方块实体）先按 `instance_id` 跨 world 求和成实例级序列。样本不足（对齐点 <30）或无显著因子时返回 `status=insufficient` 且不给排序。
- **关联 FR**: FR-465
- **权限**: 登录；instance 维度按实例可访问性收敛（无权 403），与 `GET /metrics/series` 同口径
- **Query**: `scope=instance`（默认）、`targetId`（实例 UUID）、`metric?`（默认 `inst_tps`）、`range`(默认 24h；按跨度自动选档——≤6h raw、≤30d 5m、更长 1h) 或 `from`/`to`
- **响应**:
  ```json
  { "target": "inst_tps", "window": { "from": "...", "to": "..." }, "status": "ok",
    "tldr": "劣化主因：GC 暂停占用（权重 0.62）",
    "factors": [ { "metricKey": "inst_gc_time_ms", "label": "GC 暂停占用", "correlation": -0.81, "weight": 0.62, "note": "相关性非因果" } ],
    "samples": 2016 }
  ```
- **错误**: 400 `INVALID_SCOPE`/`INVALID_RANGE`/`INVALID_TARGET`；403 `FORBIDDEN`；404 `TARGET_NOT_FOUND`

### GET /api/v1/metrics/instances/ranking
- **描述**: 跨节点全量实例按指标窗口代表值（窗口内均值，比最新一拍稳健）排序，带名次与代表值。窗口内无样本的实例**不入榜**（不伪造 0）。走单条聚合 SQL（不逐实例查询），不复用 `/metrics/series/batch`。
- **关联 FR**: FR-469
- **权限**: 登录；平台管理员全量，非管理员仅可在其可访问实例集合内排行（响应 `scoped=true`），不整拒
- **Query**: `metric=inst_tps|inst_mspt|inst_cpu_pct|inst_heap_used|inst_players_online`（默认 `inst_tps`）、`order=asc|desc`（默认按指标语义：TPS 越低越差 → asc，其余 desc）、`window`（白名单 `5m|15m|1h|6h|24h|7d|30d`，默认 `5m`；不接受 `1h30m` 这类自由格式时长）、`limit=1..100`（默认 20）、`nodeId?`（node_uuid，限定节点）
- **响应**:
  ```json
  { "metricKey": "inst_tps", "order": "asc", "windowSeconds": 300, "scoped": false, "skippedNoData": 2,
    "items": [ { "instanceId": 1, "instanceUuid": "uuid", "name": "survival-1", "nodeUuid": "node-uuid",
                 "value": 8.4, "rank": 1, "sampledAt": "2026-07-06T12:00:00Z" } ] }
  ```
- **口径注记**: 样本档按窗口跨度选：**≤6h→raw、≤7d→5m、≤30d→1h**（30d 走 1h 是为控制聚合行数——500 实例 × 2016 个 5m 桶约 100 万行；1h 档均值为同窗口等价代表值）。`skippedNoData` 为「有该指标序列但窗口内无样本」的实例数，与进榜计数由**同一条**条件聚合 SQL 一次算出。`metric_series` 上建有 `(scope, metric_key)` 复合索引支撑序列筛选。
  - **UI 实传 `limit=50`**（`InstanceRankingPanel` 显式传参，非 hook 缺省 20）：控制台页面展示前 50 名，与 `processes/top` 的上限对齐。按文档缺省 `limit=20` 手测会得到与页面不同的条数，非缺陷。
- **错误**: 400 `INVALID_METRIC`/`INVALID_ORDER`/`INVALID_WINDOW`/`INVALID_LIMIT`；403 `FORBIDDEN`；404 `TARGET_NOT_FOUND`

### GET /api/v1/metrics/players/trend
- **描述**: 全网玩家在线趋势曲线（跨实例合计，复用 `aggregateTrend` 的 sum 语义）+ 24 时段分布 + 峰值/日均。时段按其 `bucket_ts` 的**小时**归并求均值，时区口径由 `tz` 决定（缺省服务器本地时区），响应回显 `timezone`。
  - **`tz` 不可解析时回退 UTC 而非 400**：回显形如 `"UTC (fallback from Not/AZone)"`，前端据此显示提示。官方容器镜像（alpine）不含 tzdata，故 CP 入口内嵌 `time/tzdata` 保证合法时区名必可解析。
  - **半小时偏移时区**（如 `Asia/Kolkata`，UTC+5:30）：桶按整点（UTC）对齐、按时区偏移展示，故时段边界落在 **:30**（0 时段覆盖该时区 00:00~00:30 的样本）。
  - **UI 自动下发浏览器时区**：`PlayerTrendCard` 每次请求都带上 `Intl.DateTimeFormat().resolvedOptions().timeZone`，故控制台展示的时段分布按**运维所在时区**切分。不带 `tz` 手测（缺省服务器本地时区）会得到与页面不同的时段分布，非缺陷。
- **关联 FR**: FR-469
- **权限**: 登录（仅聚合总量与曲线，不暴露单实例明细，与 `/metrics/overview` 同口径）
- **Query**: `range`(1h|6h|24h|7d|30d|90d|1y，默认 24h) 或 `from`/`to`；`resolution=auto|raw|5m|1h`；`tz?`（IANA 时区名，如 `Asia/Shanghai`）
- **响应**:
  ```json
  { "resolution": "5m", "timezone": "Asia/Shanghai",
    "trend": [ { "ts": "...", "avg": 3180, "min": 3180, "max": 3180 } ],
    "hourlyDist": [ /* 恒 24 项，0~23 时 */ ], "peakValue": 4210,
    "peakAt": "2026-07-06T12:00:00Z", "dailyAvg": 2980.5 }
  ```
  `peakAt` 可为 `null`（窗口内无有效点）。
- **错误**: 400 `INVALID_RANGE`/`INVALID_RESOLUTION`；403 `FORBIDDEN`（`tz` 非法不再 400，回退 UTC）

### GET /api/v1/metrics/slo
- **描述**: 窗口内可用率、故障次数、MTTR/MTBF 与误差预算（FR-463）。可用证据 = 该拍存在非 NULL 的 `inst_uptime` 样本（节点维度用 `node_cpu_pct` 拍）；分母按 `窗口时长 / 30s` 推算，**缺拍计为不可用**（「无证据即不可用」的保守默认）。故障以 `AlertEvent`（triggerType ∈ {`instance_crash`,`node_offline`,`metric`}）的 `FiredAt` 计次。**MTTR/MTBF 无故障时返回 `null`（不是 `Infinity`）**。
- **关联 FR**: FR-463
- **权限**: 登录；`platform`/`node` 对认证用户开放（`platform` 对非管理员收敛到可访问实例集合）；`instance` 按实例可访问性收敛（无权 403）
- **Query**: `scope=platform|node|instance`（默认 platform）、`targetId`（node/instance 维度必填）、`range`(1h|6h|24h|7d|30d|90d|1y，默认 24h) 或 `from`/`to`、`target?`（可用性目标，默认 0.995）
- **响应**:
  ```json
  { "scope": "instance", "availability": 0.9995, "totalSamples": 2880, "upSamples": 2878,
    "incidents": 2, "activeIncidents": 0, "mttrSeconds": 300, "mtbfSeconds": 43200,
    "budgetAllowedSec": 432, "budgetBurnedSec": 1.5, "target": 0.995,
    "approximatedBuckets": false, "applicable": true }
  ```
- **口径注记**:
  - 超过 raw 留存（48h）的窗口按档位近似：**≤48h 走 raw 逐样本、≤30d 走 5m 桶、更长走 1h 桶**，rollup 档每桶计入拍数取 `min(count, 桶秒/30)`（5m→10、1h→120），此时 `approximatedBuckets=true`；平台维度 = 各实例可用拍求和 / 总拍求和（不做简单平均，避免实例数变化扭曲）。
  - **`applicable=false`**：窗口内没有任何可用证据（分母为 0，如平台尚无探针实例）时置 false，此时 `availability=0`、`budgetAllowedSec=0`、`budgetBurnedSec=0` 都**不适用**，前端显示「不适用」而非「误差预算 100% 已消耗」。
    - 平台维度触发条件具体为：窗口内不存在「`scope=instance`、`metric_key=inst_uptime`、且实例仍存在」的序列（即没有任何实例上报过探针 uptime）。此时 `totalSamples=0`。这是**预期口径**而非缺陷——真机验收平台可用率前须先接入 ServerProbe，否则应验实例维度。
    - **退化窗口同样置 false（B-3）**：平台分母 = 「窗口跨度 / 采样间隔」取整 × 参与实例数；当窗口**不足一个采样间隔**（raw 档 < 30s，如 `from=T&to=T+5s`）时分母为 0，与「无可用证据」同构处理为 `applicable=false` 且各数值字段为 0。此分支此前会算出 `availability=NaN`，而 `encoding/json` 编不出 NaN → gin 写出 **200 + 空 body**，调用方既拿不到数据也拿不到错误。
  - **出口无 NaN/Inf（B-3）**：`availability`/`budgetAllowedSec`/`budgetBurnedSec`/`mttrSeconds`/`mtbfSeconds`/`target` 一律不返回 NaN/Inf。`target` 参数经归一化——`ParseFloat("NaN")` 会成功返回 NaN 且 `NaN <= 0` 为 false，故非有限值或 ≤0 一律回落默认 `0.995`（避免 `1-target` 污染全部预算字段）。
  - **故障事件的目标维度收敛**：`trigger_type=metric` 同时存在于 **node 与 instance 两个目标维度**，而 `alert_events.target_id` 只有一个数字列（`nodes.id` 与 `instances.id` 各自独立自增，会撞号）。故 `node` 维度只收 `target_type=node` 的规则事件、`instance` 维度只收 `target_type=instance`、**`platform` 维度只收 `instance` 目标**（平台是实例集合的汇总，节点离线事件不属于该集合）。规则缺 `target_type` 的存量行按触发类型家族保守判定——`node_offline` 恒归节点、`instance_crash` 恒归实例；**`metric` 因两维度都存在而无法安全判别，一律不计**（宁可少计，也不跨维度错计，与健康墙归因同口径）。
  - **平台分母只统计现存实例**：`metric_series` 从不删除，实例删除后会残留孤儿序列；平台维度按 `instances` 现存的 UUID 收敛，故已删除实例不再拉低平台可用率。装过探针后**长期离线但实例仍存在**的实例仍计入分母（窗口内无新样本 → 计为不可用），属「缺拍计不可用」的预期口径。
- **错误**: 400 `INVALID_SCOPE`/`INVALID_RANGE`/`INVALID_TARGET`；403 `FORBIDDEN`；404 `TARGET_NOT_FOUND`

### GET /api/v1/metrics/capacity/forecast
- **描述**: 对关键资源（节点磁盘/内存、实例堆内存）做 Theil–Sen 稳健线性外推，给出耗尽时间与 80% 置信区间（由残差标准差 σ_res 与斜率标准误 σ_β 合成，正态近似）。`β ≤ 0`（无增长）、样本不足（<100 点）、`β` 的 80% 区间跨 0（趋势不显著）或耗尽时间超出可预测上界时返回 `confidence=insufficient` 且 `exhaust*` 全为 `null`，**不伪造预测**。命中「预计 N 天内耗尽」时经既有 metric 规则发趋势告警（键含 targetId + metricKey）。
- **关联 FR**: FR-464
- **权限**: 登录；node 维度对认证用户开放；instance 维度按实例可访问性收敛（无权 403）
- **Query**: `scope=node|instance`（默认 node）、`targetId`（node_uuid 或实例 UUID，必填）、`metrics?`（逗号分隔的「已用」指标键，缺省 node→`node_disk_used,node_mem_used`、instance→`inst_heap_used`）、`range`(1h|6h|24h|7d|30d|90d|1y，默认 24h；推荐 7d 走 5m 档) 或 `from`/`to`、`thresholdDays?`（趋势告警阈值，默认 7）
- **响应**:
  ```json
  { "forecasts": [ { "targetId": "node-uuid", "metricKey": "node_disk_used",
      "nowValue": 83751862272, "limitValue": 107374182400, "slopePerSec": 51200.5,
      "exhaustAt": "2026-07-11T12:00:00Z", "exhaustLowDays": 4.1, "exhaustHighDays": 7.0,
      "confidence": "low", "samples": 1840, "note": "" } ] }
  ```
- **口径注记**:
  - **容量上限**优先取上限序列（`node_*_total` / `inst_heap_max`），生产从不写 `node_*_total` 序列时回退节点注册快照（`memory_mb` / `disk_total_mb`）；两者皆无则 `confidence=insufficient` 并在 `note` 说明。
  - **截距**取 `median(v − β·t)`（对离群稳健，非「窗口末值」）。
  - **可预测上界 100 年**：耗尽时间（或 80% 置信上界）超出时按「实际不耗尽」处理（`exhaust*` 全 null + `note`），**不返回过去时间**。原因是 `time.Duration` 以纳秒为 int64（约 292 年溢出），β 极小时会把耗尽时间算成过去时间、让前端把「几乎不增长」误读为「马上耗尽」。
  - **趋势告警为瞬时型**（不复用可恢复事件的恢复路径）：落库即视为已解决；重复抑制靠重发间隔（默认 6h，规则配了 `dedupWindowSec` 时以它为准）。故「首次命中 → 条件恢复 → 再次恶化」时第二次仍能告警，同时 60s 轮询不会每天堆出上千条事件。
- **错误**: 400 `INVALID_SCOPE`/`INVALID_RANGE`/`INVALID_THRESHOLD`；403 `FORBIDDEN`；404 `TARGET_NOT_FOUND`

### GET /api/v1/instances/:id/processes/:pid
- 没有祖先进程、子进程或诊断结果时，对应字段 `ancestors`、`children`、`diagnostics` 返回空数组。
- **描述**: 查询某实例当前受管进程树内目标 PID 的实时详情，并结合 `process_metric_snapshots` 最近窗口生成诊断标签。只返回该实例根进程及后代，不枚举、不泄露任意 OS 进程。
- **关联 FR**: FR-407
- **权限**: `instance.read`（且实例须可访问）
- **响应**: `{ instance, rootPid, target, ancestors, children, diagnostics, history }`；`target` 含 `pid`、`parentPid`、`name`、`isRoot`、`cpuPercent`、`rssBytes`、`readBytesPerSec`、`writeBytesPerSec`、`user`、`commandSummary`、`uptimeSeconds`、`threadCount`、`sampledAt`、`unavailableReason`。`commandSummary` 必须截断/脱敏，不返回完整命令行或环境变量；`diagnostics[]` 每项含 `code`、`severity`、`title`、`evidence`、`suggestion`。
- **错误**: 400 `INVALID_PID`；403 `FORBIDDEN`；404 `NOT_FOUND`；409 `INSTANCE_NOT_RUNNING`/`PID_NOT_MANAGED`；503 `NODE_OFFLINE`

### POST /api/v1/instances/:id/processes/:pid/actions
- 对受管实例执行进程处置。控制面核对实例权限，Worker 再核对目标 PID 是否属于当前进程树。处置根进程会导致实例退出，并可能触发自动重启。日常停服应优先走实例停止操作。
- **关联 FR**: FR-408
- **权限**: `instance.operate`（且实例须可访问）
- **请求**: `{ "action": "terminate" | "kill_tree", "confirm": true }`
- **响应**: `{ "success": true, "action": "kill_tree", "pid": 1234, "affectedPids": [1234,1250], "message": "已终止受管子进程树" }`
- **错误**: 400 `INVALID_REQUEST`；409 `CONFIRM_REQUIRED`/`ROOT_PROCESS_ACTION_DENIED`/`PID_NOT_MANAGED`/`INSTANCE_NOT_RUNNING`；422 `UNSUPPORTED`；503 `NODE_OFFLINE`
- **审计**: 成功和失败均记录 `process.terminate` 或 `process.kill_tree`，detail 仅含实例、节点、PID、动作、影响 PID 与结果码，不含完整命令行、环境变量或敏感字段。

### GET /api/v1/players
- **描述**: 在线玩家列表，经 ServerProbe 探针事件实时聚合（FR-066/067），每个玩家标注所在子服（BC 跨服感知）；按可访问实例集合收敛
  - 探针声明了完整的 `serverops` 动作清单且未提供 `players` 时，控制面直接读取实时指标。旧版探针或清单不完整时仍走原查询和降级流程。
- **权限**: `instance.read`
- **响应**: `{ "players":[{"name":"alice","instanceId":3,"instanceName":"lobby"}], "backends":[{"instanceId":3,"instanceName":"lobby","available":true,"onlineCount":1,"rosterIncomplete":false}] }`。`onlineCount` 是已知在线总数，`rosterIncomplete=true` 表示名单缺失、部分返回或与总数不一致，此时 `players` 只能作为已知样本，调用方不得把空名单解释为在线人数为零。`available=false` 的后端探针未连入时仍优雅降级，在线总数未知则省略 `onlineCount`。
- **关联 FR**: FR-054

### GET /api/v1/instances/:id/players/events

页面在事件流结束时标记断线、清空过期名册，并在 5 秒后重新订阅。切换实例或离开页面会取消旧订阅及其重连计时器。

- **描述**: SSE 推送某实例（探针）的实时玩家事件（FR-066）。CP 订阅各 Worker 的 `StreamPluginEvents`（探针经反向 WS 上报），按实例 UUID 过滤后扇出。探针未连入时事件流为空（前端据 `connected` 降级提示）。子服端（Bukkit 探针）报本服 `player_join`/`player_quit`/`chat`，代理端（BC 探针）报 `player_join`/`player_quit`/`cross_server`（精确跨服路由）
- **权限**: `instance.read`（且实例须可访问）
- **响应**: `text/event-stream`
  - 首帧 `event: init`，`data` 为 `{ "connected": true, "rosterIncomplete":true, "players":[{"name":"alice","server":"lobby"}] }`（当前探针连接状态 + 实时在线名册快照）
  - `init` 中的 `rosterIncomplete=true` 表示当前只有增量事件，没有可核对的完整名单。重新连接也要等待名单同步。人数不确定时不显示在线总数。
  - 正在订阅的后端实例只从权威玩家查询补取完整名单，仅有在线人数或抽样时保持不完整状态。核对总人数后发送 `event: roster`，数据结构与 `init` 相同，替换已知名单并保留事件历史。查询期间的成员变更或重连会使该快照失效。无法提供完整名单的实例继续展示已观察到的玩家。
  - 消费端缓冲区溢出时，慢订阅会被关闭。浏览器重连后重新读取首帧，节点流重建时重新校验连接与名单。事件历史不保证补发。
  - 无心跳的旧节点由面板通过现有隧道核实连接。仅在主动查询获得在线证据后续期，状态查询失败不续期。
  - Worker 事件流断开时，面板撤销该节点的在线标记并向订阅者发送断开事件。没有收到明确断开事件时，连接证据在 90 秒后过期。
  - 面板重启后，首帧可能先于探针心跳到达。`heartbeat` 表示当前桥会话在线，客户端保留名册和事件历史，不执行 `connected` 的清空逻辑。心跳不包含上线前已有的玩家名单。若事件带有 `rosterReset=true`，前一会话已经失效，应先清空旧名单并标记不完整，再应用该事件。
  - 增量 `event: player`，`data` 为单条事件 `{ "instanceUuid":"...","instanceId":3,"instanceName":"lobby","type":"player_join","timestamp":1719000000,"playerName":"alice","playerUuid":"...","server":"lobby" }`（`type` ∈ connected/disconnected/heartbeat/player_join/player_quit/chat/cross_server；cross_server 附 `fromServer`/`toServer`；chat 附 `message`）
- **关联 FR**: FR-066

### 实例探针只读诊断（FR-582）

仅供浏览器 JWT 登录会话，复用目标实例可见性和 `instance.read`、`monitor.read`。不开放任意工具或探针地址，新增调用不会扩大外部 Agent 接口。请求按需发起，不在查询串传入玩家名或搜索词。目录只列当前用户获准且探针支持的类别。

| 方法 | 路径 | 参数与附加权限 |
|---|---|---|
| GET | `/api/v1/instances/:id/probe/diagnostics` | 无参数；可用类别 |
| POST | `/api/v1/instances/:id/probe/diagnostics/threads` | `mode` 为 `top`、`dump` 或 `deadlocks`；`dump` 可选 `threadId` |
| POST | `/api/v1/instances/:id/probe/diagnostics/player` | `name`；另需 `player.read`，仅返回在线状态和诊断数值等摘要 |
| POST | `/api/v1/instances/:id/probe/diagnostics/logs` | `mode` 为 `tail` 或 `search`，后者需 `query`、可选字节 `offset`；另需 `log.read` |
| POST | `/api/v1/instances/:id/probe/diagnostics/evidence` | `sinceMs`、`untilMs`（不超过一小时），可选 `direction`；另需 `log.read`，只查已存在的记录 |

响应 `{available,reasonCode,data,collectedAt,truncated}`，列表可传 `limit`（默认 50，1–200）。离线、超时和旧版不支持以 HTTP 200、`available=false` 与固定原因区分，空结果则为可用的空集合。400 参数非法，401 未认证，403 无权，404 实例不可见，429 请求过于频繁，500 控制面内部错误。具体字段、预算和错误枚举见[浏览器诊断契约](specs/serverprobe-diagnostics/api.md)。

### GET /api/v1/instances/:id/probe/update
- `connectionUnknown=true` 表示节点不可达、调用失败或缺少明确的连接证据。此时不能根据 `probeConnected=false` 宣称探针离线。Worker 确认连接存在但插件无法返回版本时，仍显示连接在线。
- `probeConnected` 使用 Worker 返回的实时桥连接状态。可选的 `runningVersion` 来自在线探针自身，未连接或旧探针未上报时省略。`version`、`versionId`、`versionSha256` 和 `versionOrigin` 仅表示目标制品及其来源。选择或下发版本不会改变正在运行的插件。
- **描述**: 探针在线更新状态（FR-068/FR-409）：探针连接状态、按实例 → Worker → 全局解析后的已缓存版本、继承来源与上次下发时间
- **权限**: `instance.read`
- **响应**: `{ "instanceId":3, "instanceUuid":"...", "probeConnected":true, "versionId":12, "version":"0.2.0", "versionSha256":"...", "versionOrigin":"node", "lastPushedAt":"2026-08-24T10:00:00Z" }`。未选择已缓存版本时返回 `versionError`，不伪造可下发内容。
- **关联 FR**: FR-068 / FR-409 ｜ **关联 ADR**: ADR-083

### POST /api/v1/instances/:id/probe/update
- 调用节点后未收到部署回执时返回 `502 PROBE_DEPLOYMENT_UNCONFIRMED`。制品可能已替换，需核实后再操作。
- 更新和切换版本完成后返回部署结果，不再等待桥状态查询。界面独立刷新连接状态。若客户端在下发过程中断开，制品仍可能落盘，面板不会在已知请求取消后发起新的重启。未收到结果时请先核对下发时间和实例状态。
- **描述**: 将当前解析的已缓存 ServerProbe 版本经 `DeployServerProbe` 下发给 Worker。Worker 只从 CP-local 短期 URL 拉取 jar、校验 SHA-256 后原子替换 `plugins/ServerProbe.jar`；不传 jar 字节或依赖缓存（**下次重启生效**）。`restart=true` 时推送后立即重启实例使其生效
- **权限**: `instance.operate` ｜ **审计**: `instance.probe.update`
- **请求**: `{ "restart": false }`
- **响应**: `{ "instanceId":3, "deployed":true, "restarted":false, "versionId":12, "version":"0.2.0", "message":"探针 jar 已就位，下次重启生效" }`
- **错误**: `422 PROBE_NOT_EMBEDDED`（兼容错误码：没有已缓存并选中的版本）、`422 BUSINESS_ERROR`（该实例不适用 ServerProbe：代理/Beacon/通用二进制，附带可读原因）、`404 NOT_FOUND`
- **关联 FR**: FR-068 / FR-409

### POST /api/v1/instances/probe/update
- **描述**: 批量推送已选探针版本（按 `ids` 或 `filter`）。与单实例推送同语义（**下次重启生效**），`restart=true` 时对每个推送成功的实例异步重启
- **权限**: `instance.operate` ｜ **审计**: `instance.probe.update.batch`
- **请求**: `{ "ids": [3,4], "filter": { ... }, "restart": false }`（`ids` 与 `filter` 至少给一个）
- **响应**: `{ "requested":2, "succeeded":1, "failed":0, "skipped":1, "excluded":[ { "instanceId":5, "name":"gate", "reason":"代理实例不适用 ServerProbe 探针（Bukkit 插件，代理端无法加载），无需推送" } ], "errors":[] }`
  - `skipped`：请求 ID 未命中（不存在或越权被剔除），沿用存在性隐藏，不泄露；
  - `excluded[]`（**FR-454**）：ID 命中且可见，但该实例不适用 ServerProbe（代理/Beacon/通用二进制），逐条给出 `instanceId`、`name`、`reason`——此前这类目标被静默计入 `skipped`，调用方无从得知「谁被跳过、为什么」。`filter` 模式下不适用实例在 SQL 侧直接排除且不逐条列名单（可能数千条、无界）；其排除原因可由单实例端点或 `ids` 模式获得。
- **错误**: `400 INVALID_REQUEST`（未给 `ids`/`filter` 或参数错误）、`422 PROBE_NOT_EMBEDDED`（未装配制品版本库）
- **关联 FR**: FR-068 / FR-409 / FR-454 ｜ **关联 ADR**: ADR-083

### GET /api/v1/probe-versions

- **描述**: 返回实例操作者可选择的、已缓存的 ServerProbe 版本；不返回来源配置
- **权限**: `instance.operate`
- **响应**: `{ "package": { "id":1, "key":"serverprobe", "defaultVersionId":12 }, "versions":[{ "id":12, "version":"0.2.0", "assetId":88, "expectedSha256":"..." }] }`

### GET / PUT /api/v1/instances/:id/probe-version

Velocity 代理使用 `PUT` 和请求体 `{"versionId":12,"managedVelocity":true}`。先升级 Worker，并为 Java 代理添加 `platform:velocity` 标签。必须选择支持托管身份的已缓存 ServerProbe 版本。节点校验 Velocity 目录和插件描述，在 `plugins/serverprobe` 写入托管身份，不分配后端探针端口，不覆盖本机配置。收到部署成功回执才登记实例版本。旧 Worker、无身份或不匹配的制品会拒绝本次推送。更新后由操作者选择重启时间。批量更新仍排除代理。

常规后端模式沿用以下规则。

- **描述**: 读取或设置实例显式版本。`PUT` 的 `{ "versionId": 0 }` 表示恢复继承；非零值必须是已缓存版本。保存后立即通知该实例 Worker 拉取，运行中实例不自动重启
- **权限**: `GET instance.read`；`PUT instance.operate`
- **GET 响应**: `{ "instanceId":3, "versionId":0, "resolvedVersion":{ "id":12, "version":"0.2.0" }, "origin":"node" }`
- **PUT 校验顺序（**FR-454**，有意为之，调用方勿依赖旧行为）**: `400 INVALID_REQUEST`（请求体非法）→ `404 NOT_FOUND`（实例不可见/不存在）→ `422 BUSINESS_ERROR`（该实例不适用 ServerProbe，附带可读原因）→ `503 ARTIFACT_VERSION_LIBRARY_UNAVAILABLE`（未装配制品版本库）→ 落库并下发。适用性判定被前移到制品库可用性检查之前：「该实例不适用探针」是与制品库是否配置无关的固有事实，必须在任何副作用（落库）之前拒绝，否则拒绝时库中已被写入不适用实例的探针版本（脏写）。因此**未配置制品库时**，坏请求体仍返回 `400`、不适用实例仍返回 `422`（而非 `503`）。
- **关联 FR**: FR-068 / FR-409 / FR-454

### GET / POST / PUT / DELETE /api/v1/artifact-packages/serverprobe/*

- **描述**: ServerProbe 制品包管理：`GET /artifact-packages/serverprobe` 查看来源与版本；`POST /sources/:id/sync` 仅登记 GitHub Releases 新正式 Release；`POST /versions/:id/cache` 由 CP 下载、校验 SHA-256 并写入 CAS；`PUT /default-version` 显式设置全局默认；`DELETE /versions/:id` 仅允许删除未被全局、Worker 或实例引用的记录
- **权限**: 平台管理员
- **边界**: 同步、缓存和上传绝不自动改变全局默认；未缓存版本不可被选择。内置来源为 GitHub Releases（线上拉取，默认 `wcpe/ServerProbe`）与本地上传；同名版本按来源区分。

### POST /api/v1/artifact-packages/serverprobe/bootstrap

- **描述**: 一键把 ServerProbe 准备到可部署：确保包与来源存在 → 同步正式 Release 元数据 → 选版本（指定 `version` 或最新正式非预发布版）→ 下载、校验 SHA-256 并写入 CAS → **全局默认为空时**补默认。幂等，可重复调用。
- **权限**: 平台管理员
- **请求**: `{ "version": "0.9.0" }`（可选；省略即最新正式版，可带或不带 `v` 前缀）。空请求体等价于省略。
- **响应** (200): `{ "ready": true, "version": "0.9.0", "versionId": 12, "assetName": "ServerProbe-0.9.0.jar", "sha256": "...", "source": "github-release", "reused": false, "defaultVersion": 12, "defaultSet": true, "publicBaseReady": true, "publicBase": "https://cp.example", "bridgeReady": true }`
- **语义**: 绝不覆盖管理员已有的全局默认（此时 `defaultSet=false`）；`reused=true` 表示字节已在 CAS、本次未重下载。`publicBaseReady`/`bridgeReady` 是部署前置条件的实况（缺基址时 Worker 无法回拉 jar，探针接入也无从谈起），前端据此提示补救动作。
- **错误**: `403 FORBIDDEN`｜`404 NOT_FOUND`（指定版本不存在）｜`422 BOOTSTRAP_UNPROCESSABLE`（没有可用正式版本、或版本缺 SHA-256）｜`429 GITHUB_RATE_LIMITED`（来源限流，附配额重置时间）｜`502 ARTIFACT_OPERATION_FAILED`（下载/校验/缓存失败）
- **关联 FR**: FR-409

### POST /api/v1/artifact-packages/serverprobe/versions/upload

- **描述**: 上传本地 ServerProbe JAR，立即作为“本地上传”来源的已缓存版本登记到既有 CAS。服务端对 `file` part 直接流式计算 SHA-256 和 MD5 并写入 CAS，不采信客户端摘要；相同字节可复用既有 CAS asset。
- **关联 FR**: FR-411 ｜ **关联 ADR**: ADR-085
- **权限**: 平台管理员
- **请求**: `multipart/form-data`，字段：`version`（必填，版本号）与 `file`（必填，`.jar`，最大 64 MiB）。**字段顺序是契约**：客户端必须先发送完整的 `version` 文本 part，再发送唯一的 `file` part；服务端按顺序读取 multipart body，遇到 `file` 前未取得有效 `version` 即以 `400 INVALID_REQUEST` 拒绝，不回退为全量解析。
- **响应** (201): `{ "id": 13, "sourceId": 2, "version": "0.1.0", "releaseRef": "local-upload", "assetId": 88, "expectedSha256": "...", "cachedAt": "datetime" }`
- **错误**: `400 INVALID_REQUEST`（缺字段、字段顺序错误、版本号无效、非 `.jar` 或 multipart 无效）｜`403 FORBIDDEN`｜`409 VERSION_EXISTS`（本地上传来源内版本号重复）｜`413 UPLOAD_TOO_LARGE`（`file` 字节数超过 64 MiB）
- **流式边界**: 不得调用 `Request.ParseMultipartForm`、`FormFile`，也不得将文件 part 写入 multipart 临时文件或完整读入内存；应在 CAS 临时写入阶段按文件字节计数限额，超过 64 MiB 时删除临时内容且不创建 asset/version。`Content-Length` 只能在计入 multipart 开销后作早期拒绝优化，不能替代对文件 part 的计数。
- **其他边界**: 上传不自动设为全局默认、不改 Worker 默认，也不下发或升级既有实例；本地上传来源不支持同步操作。

### GET / PUT /api/v1/nodes/:id/probe-version

- **描述**: 查看或设置某 Worker 的新实例默认版本。`versionId=0` 继承全局默认；更新**只影响之后创建的实例**，不枚举、不升级、不回滚已有实例
- **权限**: 平台管理员

### GET /probe-artifacts/:id/download

- **描述**: Worker 使用 `DeployServerProbe` 中的短期下载 URL 从 CP 本地 CAS 拉取已缓存 jar。令牌 scope 记录目标版本和部署时的 Node UUID；直连下载将令牌作为短期 bearer capability，因此部署基址必须使用 TLS。下载路由不记录查询令牌
- **权限**: 短期下载令牌（不走浏览器 JWT）

### GET /api/v1/instances/:id/server-state
- **描述**: 按需查询某实例全量 Bukkit 内部状态（server/worlds/jvm/**classloader**/scheduler/listeners），经探针反向 WS 桥的 `QueryServerState`（action=`query_state`）同步取回探针采集的状态 JSON（FR-076）。轻指标走 `/metrics`；本端点仅前端开「服务器状态」tab/手动刷新时调用。探针采集异步非侵入、有界、超时降级，**绝不拖慢服务器**。CP 不解析 `state`（原样透传探针 JSON，探针字段演进无需改 CP）
- **权限**: `instance.read`（且实例须可访问）
- **响应**: `{ "instanceId":3, "connected":true, "available":true, "state": { "collectedAt":1750000000000, "server":{...}, "worlds":{"items":[...],"total":3,"truncated":false}, "jvm":{...}, "classloader":{"counts":{...},"pluginLoaders":{...}}, "scheduler":{...}, "listeners":{...} }, "error":"" }`
  - `connected=false`：探针未连入 → `state` 为 `null`，前端提示部署/连接探针（HTTP 200，降级不 5xx）
  - `connected=true` 且 `available=false`：探针在线但本次采集超时/失败 → `state` 为 `null` + `error` 说明，前端提示重试
  - Folia 探针可能省略 `scheduler`。世界计数为 `null`、缺失或旧版的负值时表示缺测，零表示已采集且数值为零。
- **错误**: `403 FORBIDDEN`（无 `instance.read`）、`404 NOT_FOUND`（实例不可见/不存在）
- **关联 FR**: FR-076 ｜ **关联 ADR**: ADR-016

### GET /api/v1/instances/:id/crash-snapshots
- **描述**: 实例崩溃快照列表（FR-313，增强 FR-470）：进程非正常退出的现场留存（Worker 经 gRPC `ReportCrashSnapshot` 上报入库，每实例滚动保留最近 5 条，删实例级联清）。按发生时间倒序返回（最新在前），空结果回 `[]`；供实例控制台「崩溃诊断」卡。**FR-470 起每条附根因归类 + 置信度 + 命中证据 + 资源关联**
- **权限**: `instance.read`（且实例须可访问；不可访问按存在性隐藏返回 404）
- **响应**: `200`，`[{ "id":1, "instanceId":3, "occurredAt":"2026-07-13T02:15:00Z", "exitCode":1, "signal":"killed", "durationMs":2500, "tailOutput":"...", "rootCause":"oom", "signature":"Java heap space", "confidence":0.92, "evidenceLines":["java.lang.OutOfMemoryError: Java heap space"], "correlation": {"nearOom":true,"rssAtCrash":1073741824,"memLimitMb":1024,"heapUsedMax":0,"gcNote":"GC 关联待 FR-465 落地"}, "createdAt":"..." }]`
  - `exitCode`：进程退出码，无法获知时为 `-1`；`signal`：Unix 终止信号名，Windows / 非信号退出为空
  - `tailOutput` 保留崩溃前终端尾部输出。经 Worker 核实的 Linux cgroup OOM 在最后一行附带内核计数摘要，合计仍不超过 200 行和 64 KiB。
  - `rootCause`（FR-470）：`oom` / `port_in_use` / `class_not_found` / `jvm_args` / `permission` / `segfault` / `corrupt_data` / `unknown`；**FR-470 之前入库的旧快照为空**（读侧按 unknown 渲染）
  - `signature`：归一化「同类指纹」（抹掉时间戳/地址/行号），用于同类聚合
  - `evidenceLines`：命中规则的原文行（最多 8 行），供人复核启发式判定
  - `correlation`：崩前 5 分钟窗口内的进程 RSS 峰值 / 内存上限 / 堆已用峰值（OOM 证据链）
- **错误**: `403 FORBIDDEN`（无 `instance.read`）、`404 NOT_FOUND`（实例不可见/不存在）
- **关联 FR**: FR-313 ｜ **关联 FR（增强）**: FR-470

### GET /api/v1/instances/:id/crash-trend
- **描述**: 实例崩溃趋势（FR-470）：按天 × 根因的计数序列 + Top 根因 + 同类聚合（按 `signature`）。**数据来自独立汇总表 `instance_crash_stats`，不受 K=5 快照滚动裁剪影响**——连崩超过 5 次后列表只剩 5 条，趋势计数仍完整
- **权限**: `instance.read`（且实例须可访问）
- **查询参数**: `days`（趋势窗口天数，默认 30，上限 365；非法值回落默认）
- **响应**: `200`，`{ "instanceId":3, "days":30, "total":7, "points":[{"day":"2026-07-13","rootCause":"oom","count":2}], "byRootCause":[{"rootCause":"oom","count":6}], "topSignatures":[{"signature":"Java heap space","rootCause":"oom","count":6}] }`
- **`points` 聚合口径（必须如此理解）**: 汇总表的唯一键是 (实例 × 天 × 根因 × **指纹**)，故同一天同一根因会有多行（每个指纹一行）；`points` 已**按 (天 × 根因) 求和**，每对 (天, 根因) 恰好一个点，`count` 是该对的**合计次数**（不是单行计数）。`sum(points[].count)` 恒等于 `total`，且与 `byRootCause` 同口径。前端无需再自行合并同天同因的点
- **错误**: `403 FORBIDDEN`、`404 NOT_FOUND`
- **关联 FR**: FR-470

### GET /api/v1/crash-overview
- **描述**: 崩溃总览（FR-470）：时间窗内 Top 根因 / Top 实例 / Top 同类 + 按天趋势。**按调用方可访问实例收敛**——响应会回填实例名，不按范围过滤等于跨组泄露实例清单
- **权限**: `instance.read`（且结果收敛到 `AccessibleInstanceIDs`；平台管理员不限）
- **查询参数**: `days`（默认 30，上限 365）
- **响应**: `200`，`{ "days":30, "total":12, "trend":[...], "topRootCauses":[...], "topInstances":[{"instanceId":3,"instanceName":"creative-1","count":4}], "topSignatures":[...] }`
- **`trend` 聚合口径**: 与 `GET /instances/:id/crash-trend` 的 `points` 同口径——按 (天 × 根因) 跨实例、跨指纹求和，每对恰好一个点；`sum(trend[].count)` 恒等于 `total`
- **关联 FR**: FR-470

### POST /api/v1/crash-snapshots/reclassify
- **描述**: 对历史崩溃快照按当前规则重跑分类（FR-470，平台管理员）。回填快照的分类列并**差量修正**趋势统计（旧桶减 1、新桶加 1；FR-470 之前无分类的旧快照按回填处理），因此可重复执行且幂等
- **权限**: 平台管理员（`isPlatformAdmin`）；审计动作 `crash.reclassify`
- **响应**: `200`，`{ "scanned":120, "updated":8, "backfilled":5 }`
- **错误**: `403 FORBIDDEN`（非平台管理员）、`500 INTERNAL_ERROR`
- **关联 FR**: FR-470

### GET /api/v1/instances/:id/quota
- **描述**: 实例运行期配额与实时用量（FR-467）：限额（含来源）+ 实时用量 + 强制状态。配额来源优先级为**实例级字段 > 组配额派生 > 不限**
- **权限**: `instance.read`（且实例须可访问）
- **响应**: `200`，`{ "instanceId":3, "cpuCores":1.5, "memLimitMb":2048, "diskLimitMb":0, "enforceMode":"alert", "memSource":"instance", "diskSource":"group", "cpuSource":"instance", "groupId":2, "cpuPercent":42.5, "rssBytes":536870912, "diskBytes":3221225472, "cpuAvailable":true, "rssAvailable":true, "enforcedCpu":false, "enforcedMem":false, "enforcedDisk":false, "supportedThrottle":true }`
  - `*Source`：`instance`（实例级字段）/ `group`（组配额派生，磁盘按「组 MaxStorageMB − 组内已用」软限）/ `none`（不限）
  - `enforceMode`：`alert` | `throttle` | `stop`（实例所属组的 `enforceMode` 覆盖平台默认 `quota.enforce_mode`）
  - `cpuAvailable` / `rssAvailable`：CPU/内存实时用量是否确为采集成功值；为 `false` 时对应数值未知，调用方不得把 0 展示成真实空闲。旧 Worker 心跳与存量快照没有可用位，按缺测处理
  - `supportedThrottle`：仅 `processType=docker` 为 `true`——**非 docker 模式无法内核级限流，CPU 超限只告警**（诚实边界，见 FR-467 spec §2.4）
  - `enforceStateScope`：恒为 `in_process` —— `enforced*` 是 CP **本次进程内**的连续计数状态，重启后重新累积；历史事实查审计 `instance.quota_*`
  - `throttleCpuLimit` / `throttleMemLimitMb`：throttle 档登记的**待收紧限额**（0=无）。docker 的 cgroup 限额只能在创建容器时注入，故触发时落库、下次启动生效；启动时生效限额取 `min(配置限额, 待收紧限额)`。**超限解除（连续 K 次回落正常）时这两个字段按维度独立清零并落库**——否则实例会被永久钉在收紧后的硬顶，扩容/清理等解除动作都不再有用
  - 限额的写入沿用既有路径：实例级走 `PUT /instances/:id` 的 `cpuLimit`/`memLimitMb`/`diskLimitMb`，组级走 `PUT /groups/:id/quota`
- **错误**: `403 FORBIDDEN`、`404 NOT_FOUND`
- **关联 FR**: FR-467

### GET /api/v1/instances/:id/binary-version
- **描述**: 实例二进制/Beacon 版本（FR-468）：当前版本 + 可升级候选 + 可回滚性 + 漂移提示。版本真源是制品库 asset（内容寻址），本端点只读「实例当前跑的是哪个 asset」这一绑定
- **权限**: `instance.read`（且实例须可访问）
- **响应**: `200`，`{ "instanceId":30, "bound":true, "currentAssetId":11, "currentVersion":"1.0.0", "currentFilename":"beacon-1.0.0-linux-amd64", "currentSha256":"...", "hasRollback":false, "previousAssetId":0, "previousVersion":"", "previousFilename":"", "driftDetected":false, "noLibraryVersion":false, "candidates":[{"assetId":12,"filename":"beacon-1.1.0-linux-amd64","version":"1.1.0","sha256":"...","size":32505856}] }`
  - `bound=false`：该实例未登记版本绑定（非 binary/beacon 实例，或搭建早于 FR-468）
  - `noLibraryVersion=true`：当前二进制来自 url / node_file 来源，无制品库版本（升级入口应提示先入库）
  - `driftDetected`：三层判据任一命中——①启动命令已不指向绑定文件；②绑定摘要与制品库摘要不一致；③**工作目录中实际文件的 sha256 与绑定摘要不一致**（人工同名覆盖，唯一能发现该场景的判据）
  - `diskSha256` / `diskSha256Checked`：③的比对结果与**是否真的读过盘**。`diskSha256Checked=false` 表示本次未比对（实例运行中 / 节点未连接 / 文件超过 512MiB）——**未校验 ≠ 没有漂移**，不得渲染成「已核对」
- **错误**: `403 FORBIDDEN`、`404 NOT_FOUND`
- **关联 FR**: FR-468 ｜ **关联 ADR**: ADR-090

### POST /api/v1/instances/:id/binary-upgrade
- **描述**: 受控升级到指定制品版本（FR-468）：校验目标制品 → 校验实例状态（**须已停止**）→ 记录回滚点 → 下发取件 → 落盘名变化则更新启动命令 → 换绑定 → 审计 `instance.binary_upgrade`。异步任务（`kind=binary_upgrade`）
- **权限**: `instance.write` 权限节点 **且** 实例写权限（替换实例可执行文件属破坏性写操作，只读角色不得执行）
- **请求**: `{ "assetId": 12 }`
- **响应**: `202`，`{ "taskId":"...", "instanceId":30, "fromAssetId":11, "fromVersion":"1.0.0", "toAssetId":12, "toVersion":"1.1.0", "toFilename":"beacon-1.1.0-linux-amd64", "startCommand":"./beacon-1.1.0-linux-amd64", "commandChanged":true }`
- **错误**: `400 INVALID_TARGET`（目标制品为空/失效/名非法/与当前版本相同）、`403 FORBIDDEN`、`404 NOT_FOUND`、`409 CONFLICT`（实例运行中 / 同实例已有在途操作）
- **关联 FR**: FR-468

### POST /api/v1/instances/:id/binary-rollback
- **描述**: 回滚到上一版本（FR-468 一级回滚，语义对称：回滚本身也可再回滚）
- **权限**: `instance.write` 权限节点 **且** 实例写权限
- **响应**: `202`，同升级响应结构（`from` / `to` 方向相反）
- **错误**: `400 NO_PREVIOUS_VERSION`（从未升级过，无回滚点）、`403 FORBIDDEN`、`404 NOT_FOUND`、`409 CONFLICT`（实例运行中 / 同实例已有在途操作）
- **审计**: `instance.binary_rollback`（成功与失败分别记一条）
- **关联 FR**: FR-468

### GET /api/v1/instances/:id/snapshots
- **描述**: 实例整机快照列表（FR-466）：一次快照 = 一个时间点语义的整机可回滚点（底层是一次**全量**备份 + 二进制指纹）。按创建时间倒序，空结果回 `[]`
- **权限**: `instance.read`（且实例须可访问）
- **响应**: `200`，`[{ "id":2, "uuid":"...", "instanceId":3, "name":"升级前整机快照", "kind":"manual", "state":"completed", "rootBackupId":902, "binaryName":"server.jar", "binarySha256":"...", "configHash":"...", "configSummary":"start=java -Xmx2G -jar server.jar", "triggeredBy":1, "triggeredByRollbackId":0, "sizeMb":256.1, "note":"", "failureReason":"", "rootBackupState":"ok", "createdAt":"...", "updatedAt":"..." }]`
  - `kind`：`manual`（手动）/ `pre_rollback`（回滚前自动创建，**强制且不可关闭**）/ `scheduled`（预留）
  - `state`：`pending` / `running` / `completed` / `failed` / `rolled_back`；仅 `completed` 与 `rolled_back` 可作回滚目标
  - `note`：创建时的一致性提示（运行态创建会标注「MC 世界文件可能非一致」）
  - `rootBackupState`：`ok` / `missing`（底层备份已不存在，**读时派生**）
  - `notRollableReason`：**有值即表示不可回滚**（典型为底链已被删除或保留策略清理）。前端据此禁用回滚按钮并展示原因；`state=completed` 但该字段非空时**不代表可回滚**
- **错误**: `403 FORBIDDEN`、`404 NOT_FOUND`
- **关联 FR**: FR-466

### POST /api/v1/instances/:id/snapshots
- **描述**: 创建整机快照（FR-466）：登记快照 → 全量打包工作目录 → 回填 `rootBackupId` → 采集二进制指纹。异步任务（`kind=snapshot_create`）
- **权限**: `instance.write` 权限节点 **且** 实例写权限（`requireNodes("instance.write")` + `canManageInstance`）——只读角色即使属于该组也不得创建（创建会占用节点磁盘）
- **请求**: `{ "name": "升级前快照" }`（`name` 可选，留空自动按时间命名）
- **响应**: `202`，同列表项结构（`state=pending` 起步）
- **错误**: `403 FORBIDDEN`、`404 NOT_FOUND`、`409 OPERATION_IN_FLIGHT`（同实例已有在途 `snapshot_*` / `binary_upgrade` 任务）、`409 SNAPSHOT_QUOTA_EXCEEDED`（已达 `snapshot.max_per_instance` / `snapshot.max_total_mb`）
- **审计**: `instance.snapshot_create`
- **关联 FR**: FR-466

### POST /api/v1/snapshots/:sid/rollback
- **描述**: 一键回滚到指定快照（FR-466 核心闭环）。顺序**强制**为：①校验快照可回滚**且底链存在** → ②拒绝同实例在途的 `snapshot_*` / `binary_upgrade` 任务 → ③【强制】创建 `pre_rollback` 快照（失败即中止，不留无退路的操作）→ ④运行态则先优雅停服（**非拒绝**，由快照负责停服编排；停服超时则回退 `STOPPING` 状态并清理本次 `pre_rollback`）→ ⑤取实例互斥锁并**重验实例已停止**后回放目标快照的底层全量备份 → ⑥回滚后实例恒为 **STOPPED（不自动拉起）**。异步任务（`kind=snapshot_rollback`）
- **权限**: `instance.write` 权限节点 **且** 实例写权限（覆盖实例工作目录属破坏性写操作，只读角色不得执行）
- **请求**: `{ "confirmSnapshotId": 2 }` 或 `{ "confirmName": "升级前整机快照" }` —— **破坏性操作确认要素，至少一项且必须与目标快照一致**（避免误点/脚本变量写错直接覆盖生产数据）
- **响应**: `202`，`{ "taskId":"...", "snapshotId":2, "preRollbackSnapshotId":5, "instanceId":3, "stopped":true, "binaryMismatch":false, "binaryNote":"", "finalStatus":"STOPPED" }`
  - `preRollbackSnapshotId`：回滚前留下的快照 ID —— 可据此退回回滚前状态（闭环可逆）
  - `binaryMismatch` / `binaryNote`：目标快照的二进制与当前不一致（**仅提示，不越权替换可执行文件**；二进制回滚走 `binary-rollback`）
- **错误**: `400 CONFIRM_REQUIRED`（缺确认要素或不匹配）、`403 FORBIDDEN`、`404 NOT_FOUND`、`409 CONFLICT`（快照未完成 / 底链缺失 / 同实例有在途操作 / 运行中且无法自动停服）
- **审计**: `instance.snapshot_rollback`（**成功与失败分别记一条**）、`instance.snapshot_rollback_pre`
- **关联 FR**: FR-466

### DELETE /api/v1/snapshots/:sid
- **描述**: 删除快照（含底层备份）
- **权限**: `instance.delete` 权限节点 **且** 实例写权限（销毁归档数据与删除实例同权，`instance.write` 不足）
- **响应**: `200`，`{ "deleted": true }`
- **错误**: `403 FORBIDDEN`、`404 NOT_FOUND`
- **审计**: `instance.snapshot_delete`
- **关联 FR**: FR-466

### POST /api/v1/instances/:id/business
- **描述**: 经既有探针桥（ADR-016）向实例下发 `domain.action` 并原样回传插件结果。CP 不解释插件业务字段；`domain` 和 `action` 去除首尾空白后按大小写精确匹配。
- **权限**: 先核对实例范围，再按服务端动作策略选择权限：`READ` 要求 `instance:operate`，`WRITE` 要求 `instance:business:write`（不要求同时持有）。未登记动作、保留域及通用入口无法确认的 `DESTRUCTIVE` 动作均不下发。第三方动作须按目标实例在 CP 启动策略中显式登记；manifest 不授予权限。
- **请求**: `{ "domain":"serverops", "action":"status", "payload":"{}" }`
  - `payload`：不透明的 JSON 字符串；`domain`/`action` 必填。旧 `write` 字段仍可传入，但已弃用，不影响授权、上下文注入或审计。
  - `operationId`：写动作的幂等标识，同一逻辑操作重试应复用。CP 将其作为 `taskId`，与每次传输的请求标识独立；缺省由 CP 生成。
  - `reason`：写操作原因（可选）。写信封的 `taskId`、`operator`、`operatorId`、`nodeId`、`reason` 均以可信调用上下文为准；正文同名字段与可信值冲突时拒绝，不下发。
- **响应**: `200`，`{ "instanceId":3, "domain":"serverops", "action":"status", "available":true, "output": {...业务结果JSON...}, "error":"" }`
  - 已授权但实例离线 / 探针未连入 / 域或 Provider 不可用时保留 `200 + available=false` 可用性回执；不得把 HTTP 200 当作业务成功。
- **背包 Provider 契约**: `inventory.writeBasicAttrs` 的参数形如 `{player, base:{dataVersion,basicAttrs}, edited:{dataVersion,basicAttrs}}`；能力发现不代表已授权，通用下发须先登记策略。物品发放/回收不在所述 Provider 契约中。
- **审计**: 记录实际通道、域、动作、目标及结果，区分拒绝、不可用和结果未知；不记录业务正文、回执正文、凭据或未脱敏错误。
- **错误**: `400 INVALID_REQUEST`（缺 domain/action、请求或写信封非法）；`403 FORBIDDEN`（缺策略要求的权限）；`403 BUSINESS_ACTION_FORBIDDEN`（通用入口不允许该动作）；`404 NOT_FOUND`（实例不可见/不存在）。
- **关联 FR**: FR-116, FR-121 ｜ **关联 ADR**: ADR-026, ADR-027, [ADR-046](adr/046-business-action-authorization.md)

### GET /api/v1/instances/:id/business/status
- 查询实例的业务域状态，结果按域名排序。缓存有效期为 30 秒，`stale=true` 表示使用上一次成功读取的数据。
- `domains[].lastDispatchAt` 是 Unix 秒时间戳，零表示从未调用。`dispatchCount` 和 `failureCount` 分别为探针启动以来的累计调用和失败次数。

### GET /api/v1/instances/:id/business/manifest
- **描述**: 取某实例的业务能力清单（JBIS 元查询，FR-116）。此专用入口只发送固定的 `jbis.manifest`，探针返回各 Provider 的声明；用于能力发现、动态渲染和制品核验，不授予运行时权限，也不派发到业务 Provider。保留域不能从通用下发入口调用。
- **权限**: `instance.read`（只读发现；且实例须可访问）
- **响应**: `200`，`{ "instanceId":3, "domain":"jbis", "action":"manifest", "available":true, "output": { "domains": { "economy": { "actions":[{"action":"balance","args":["player","currency"],"readOnly":true}] } } }, "error":"" }`
  - `available=false`：探针未连入/无业务 Provider → `output` 为 `null` + `error`（HTTP 200，降级不 5xx）
- **错误**: `403 FORBIDDEN`（无 `instance.read`）、`404 NOT_FOUND`（实例不可见/不存在）
- **关联 FR**: FR-116 ｜ **关联 ADR**: ADR-026, ADR-027

### GET /api/v1/instances/:id/bridge/status
- `connectionUnknown=true` 表示未能核实连接状态。
- `probeVersion` 是桥协议版本。可选的 `runningVersion` 是在线探针上报的插件版本。
- **描述**: 探针桥**线路**健康度（FR-580）。数字描述的是「CP ↔ Worker ↔ 探针」这条通道本身，不含任何业务语义：连没连、重连几次、队列多深、丢了几帧、几个重载在途
- **权限**: `instance.read`
- **响应** (200): `{ "instanceId":3, "connected":true, "connectedSince":"...", "reconnectCount":0, "lastDisconnectReason":"", "queueDepth":0, "droppedFrames":0, "pendingReloads":0, "probeVersion":"...", "fetchedAt":"...", "error":"" }`
- **重要语义**: `error` 是**降级原因**而非请求失败——探针未连/查询失败时仍回 200，把原因放这里。理由是排障接口不该在你想查的东西恰好不在时返回错误，否则前端只能渲染成红框。前端因此在降级时继续展示最后已知数值
- **`droppedFrames` 非零是明确异常**：契约要求可靠事件不得丢弃。丢弃在下游表现为「对账对不上」这种极难定位的问题，必须在发生那一刻可见
- **错误**: `403` 无权限、`404` 实例不可见（探针不可达不走这里，走 `error` 字段）
- **关联 FR**: FR-580 ｜ **关联 ADR**: ADR-016, ADR-027

### PUT /api/v1/instances/:id/bridge/subscription
- **描述**: 设置事件主题订阅（整批覆盖，幂等）（FR-580）
- **权限**: `instance.read`
- **请求**: `{ "topics":["..."], "domains":["serverops"] }`
- **语义（最容易搞反的部分）**:
  - **未设置过**：探针全量上报
  - **设置后**：只上报匹配 `topics`/`domains` 的事件，**外加所有非业务事件**（`connected` / `heartbeat` / `bridge_status` 不受过滤影响）
  - **空数组 = 订阅全部**，不是「什么都不订阅」
  - 重复 PUT 是覆盖而非追加
- **响应** (200): `{ "applied":true, "topics":[...], "domains":[...] }`
- **关联 FR**: FR-580

### POST /api/v1/business/batch/preview
- **描述**: 解析范围内的批量目标，逐个按服务端策略核对动作，取最高可信动作风险再结合影响面评估；必要时签发 `confirmToken`。不下发业务动作，可重复调用。
- **权限**: `instance:operate` 或 `instance:business:write`；目标按调用者的实例范围收敛。写权限可预览是执行确认链的必要前置，票据本身不授予执行权限。
- **请求**: `{ "target":{"groupIds":[1],"includeDescendants":true}, "domain":"serverops", "action":"status" }`。三个字段必填；目标选择条件为 **AND** 语义。旧 `actionRisk` 可传但会忽略，不授权、也不能降低风险；新客户端不应发送它。
- **响应** (200): `{ "resolved":{"instanceCount":87,"online":80,"offline":7,"instanceIds":[...],"truncated":false}, "groups":[...], "risk":{"level":"high","reasons":["影响 87 个实例"],"requiresConfirmation":true,"requiresReason":false}, "confirmToken":"...", "expiresAt":"..." }`。客户端按服务端的 `risk`、`requiresConfirmation` 和 `requiresReason` 展示与确认，不自行评估风险。
- **票据**: 仅在需要确认时签发，绑定签发者、解析后的目标集合、规范化动作和确认风险；票据不授予权限。
- **错误**: `400 INVALID_REQUEST`（包括旧版只传目标的请求；升级客户端后重新预览）、`400 TARGET_EMPTY`（无目标）、`403 FORBIDDEN`（权限不足）、`403 BUSINESS_ACTION_FORBIDDEN`（任一目标的动作未获策略授权）。
- **关联 FR**: FR-523, FR-535

### POST /api/v1/business/batch
- **描述**: 对多台实例执行同一已登记的业务动作。执行前重验调用者权限、目标集合、动作策略及确认风险；JSON/SSE 用同一套前置校验，失败时返回 JSON，不写 SSE 帧、不下发。
- **权限**: `instance:business:write` 且目标在实例范围内，持确认票据也不例外。
- **请求**: 必填 `domain`、`action`、`requestId`（同一操作重试复用）；`payload` 可省略，若填写则用 JSON 对象而非字符串。无需票据时须传 `target`；`high` / `critical` 须携带预览 `confirmToken`，且显式传入的 `target` 必须与票据选择一致。`DESTRUCTIVE` 须填写 `reason`。旧 `actionRisk` 被忽略。
- **错误**: `400 INVALID_REQUEST` / `TARGET_EMPTY` / `REASON_REQUIRED`；`403 FORBIDDEN` / `BUSINESS_ACTION_FORBIDDEN` / `TOKEN_MISMATCH`（签发者不符）；`409 CONFIRMATION_REQUIRED` / `TOKEN_EXPIRED`（过期、旧版票据或动作/风险不符）/ `TARGET_CHANGED`（目标变化）/ `IDEMPOTENCY_KEY_REUSED`。票据失效、缺失或确认依据变化时重新预览。
- **响应**:
  - 默认：`200` + `{ "succeeded":N, "failed":N, "offline":N, "total":N, "results":[{instanceId,status,output,error,durationMs}] }`
  - 传 `Accept: text/event-stream`：SSE 推送 `event: progress`（`{done,total,succeeded,failed,offline}`）与 `event: done`（完整结果，结构与同步模式一致）
- **断开 ≠ 取消**：客户端断开只停止接收进度，已下发的实例继续完成。没收到终态时不自动重发；手动重试必须复用原 `requestId`、票据及完整参数。若原票据已失效、确认依据变化或控制面重启可能导致幂等记录丢失，先核验原请求结果，不换票据或请求标识自动重派。
- **前端选路**: >20 台走流式（目标一多，用户在几十秒里看不到反馈就分不清「在跑」和「卡住」），≤20 台走同步（不用建流更快）。两条路径返回同一个终态结构
- **前端实现注意**: 流式必须用 `fetch` 绕过 axios——`EventSource` 无法携带 `Authorization` 头，只能把 JWT 塞进 URL，那会把凭据留在浏览器历史与服务端访问日志里
- **关联 FR**: FR-523, FR-535, FR-537, FR-580

### POST /api/v1/business/reconcile
- **描述**: 按调用者指定的 `domain` / `action` 拉取插件快照，CP 不解读或比对业务内容。所有范围内的目标（含离线实例）均须由服务端策略明确分类为 `READ`，否则整单在派发前拒绝。
- **权限**: `instance:operate`；目标按调用者的实例范围收敛。
- **请求**: `target`、`domain`、`action`、`requestId` 必填，`payload` 可选（不透明 JSON）。请求体只接受一个完整 JSON 值，可带尾部空白；额外内容返回 `400 INVALID_REQUEST`。
- **响应**: 默认返回 `200` 和逐实例结果；`Accept: text/event-stream` 时推送 `result` 与 `done`。已授权的停止态实例继续在逐实例结果标记 `INSTANCE_OFFLINE`，不发快照请求。
- **幂等**: 同号且同参数的并发请求等待或读取首次结果，不重复下发；重放仍重验当前范围与策略。同 `requestId` 的实际授权目标集合变化返回 `409 IDEMPOTENCY_KEY_REUSED`（若范围内已无目标则为 `400 TARGET_EMPTY`）。
- **错误**: 策略未登记返回 `403 BUSINESS_ACTION_FORBIDDEN`，已登记但非 `READ` 返回 `422 ACTION_UNSUPPORTED`。幂等容量全部占用于在途请求时，对新请求号返回可重试的 `503 BUSINESS_RECONCILE_BUSY`，不认领请求号也不下发。两种响应模式均在任何结果帧前返回前置 JSON 错误。
- **关联 FR**: FR-525

### GET /api/v1/business/economy/mirror
- **描述**: 经济余额镜像（FR-122，CP 自有汇聚镜像、非业务真源）：逐 `node→zone` 行返回最新余额（跨区同名玩家分行不混）。Query `?player=&currency=&node=&zone=&limit=`（任意组合过滤）
- **权限**: `instance.read`；非平台管理员按当前用户可访问实例 UUID 下沉过滤
- **响应**: `{ "balances":[{ "nodeUuid":"","instanceUuid":"","zoneId":"0","playerName":"Steve","currency":"coin","currencyId":1,"balance":"100.00","lastSeq":3,"lastLedgerId":7,"occurredAt":0 }] }`（余额字符串承载 BigDecimal，禁浮点）
- **关联 FR**: FR-122 ｜ **关联 ADR**: ADR-028

### GET /api/v1/business/economy/aggregate
- **描述**: 跨区经济聚合明细（FR-122）：按 `player`+`currency` 逐 `node→zone` 返回**不盲目求和**（mce 账户按 zone 隔离，是否相加由调用方按业务语义定）。Query `?player=&currency=`
- **权限**: `instance.read`；非平台管理员按当前用户可访问实例 UUID 下沉过滤
- **响应**: `{ "rows":[{ "nodeUuid":"","zoneId":"0","balance":"100.00" }] }`
- **关联 FR**: FR-122 ｜ **关联 ADR**: ADR-028

### GET /api/v1/business/economy/leaderboard
- **描述**: 某货币余额倒序 Top-N（FR-123 旁路排行：mce 无 leaderboard API，从 JM 自有镜像表派生、不穿透探针；按 DB 方言数值 CAST 排序，避免 BigDecimal 字符串字典序错排）。逐 `node→zone` 行参与排行
- **权限**: `instance.read`；非平台管理员按当前用户可访问实例 UUID 下沉过滤
- **请求**: Query `?currency=（必填）&zone=&node=&limit=`（默认 100，上限 500）
- **响应**: `{ "currency":"coin", "rows":[{ "rank":1,"playerName":"Steve","currency":"coin","nodeUuid":"","zoneId":"0","balance":"100.00" }] }`
- **关联 FR**: FR-123 ｜ **关联 ADR**: ADR-028

### GET /api/v1/business/events
- **描述**: 通用业务事件流（FR-122，按 `(domain,dedupKey)` 去重的 envelope 表，CP 自有汇聚）。经济流水由 `?domain=economy` 过滤后前端解析信封。Query `?domain=&node=&limit=`
- **权限**: `instance.read`；非平台管理员按当前用户可访问实例 UUID 下沉过滤
- **响应**: `{ "events":[{ "domain":"economy","dedupKey":"<ledgerId>","action":"","nodeUuid":"","instanceUuid":"","operator":"","payloadJson":"{...}","occurredAt":0 }] }`
- **关联 FR**: FR-122 ｜ **关联 ADR**: ADR-028

### POST /api/v1/players/:name/kick
- **描述**: 踢出玩家，经探针插件桥 `SendPluginCommand` 向目标后端集合下发 kick（FR-067）。范围互斥：`instanceId`（单服）> `networkId`（群组）> 全部可见后端
- **权限**: `instance.operate` | **审计**: `player.kick`
- **请求**: `{ "instanceId":0, "networkId":0, "reason":"" }`（均可选）
- **响应**: `{ "player":"alice","action":"kick","total":2,"succeeded":2,"failed":0,"results":[...] }`
- **错误**: `422 NO_REACHABLE_BACKEND`、`404 NOT_FOUND`（指定实例不可见）
- **关联 FR**: FR-054

### POST /api/v1/players/:name/ban
- **描述**: 封禁玩家，经探针插件桥下发 ban（FR-067）并写入封禁记录（玩家/原因/操作者/范围/是否生效）
- **权限**: `instance.operate` | **审计**: `player.ban`
- **请求**: `{ "instanceId":0, "networkId":0, "reason":"破坏" }`
- **响应**: 同 kick 的执行汇总
- **关联 FR**: FR-054

- 封禁和解封的 `results[].outcomeUnknown=true` 表示指令可能已执行但没有确定回执。该项计入 `failed`，后续解封仍核对原目标。同一玩家的操作正在执行时返回 `409 PLAYER_ACTION_PENDING`。

### POST /api/v1/players/:name/unban

- 台账解封传 `{ "recordUuid":"<封禁记录 UUID>" }`，可额外提供匹配原记录的 `instanceId` 或 `networkId`。从封禁列表取得 UUID，重试必须使用同一值。已关闭的记录返回 `alreadyUnbanned=true`、`total=0`，不会再次派发。
- 仅处理该记录中已经确认封禁或结果待核对的原目标，且须仍在当前可操作范围内。已成功解封的目标会持久化，部分失败后只重试剩余目标。旧记录与更新的生效封禁重叠时，跳过相应实例并返回 `recheckRequired=true`，请核对最新封禁。新成员不会代替已移出的成员。旧单服记录按原单服核对，无法核对的记录返回 `unknownTargets=true` 和 `scopeIncomplete=true`。
- 原生解封需显式传 `{ "native":true, "instanceId":1 }`。可改用 `networkId` 指定群组，省略范围将向全部可操作的运行中后端下发。原生操作不修改台账。
- 旧客户端仅传范围或空请求体返回 `400 INVALID_REQUEST`，请升级后再操作。两种模式互斥。台账不存在、玩家或范围不匹配时返回 `404 BAN_NOT_FOUND`，无可用目标时返回 `422 NO_REACHABLE_BACKEND`。
- 权限为 `instance.operate` 或 `player.manage`，审计动作是 `player.unban`。执行汇总与 kick 相同，另含上文的可选标志。出现 `scopeIncomplete=true` 时仍有目标未覆盖。
- **关联 FR**: FR-054

### GET /api/v1/instances/:id/whitelist
- `unresolvedCount` 为未解析出姓名的档案数，缺省按 0 处理。总数等于该值加上 `players` 的长度。仅有未解析档案时，名单仍有成员。
- 可选字段 `readOnly=true` 表示探针只支持读取名单。管理台展示名单并隐藏增删操作，旧探针没有该字段时沿用原行为。
- **描述**: 查询单后端子服白名单（FR-067）。若探针声明的 `serverops` 动作清单明确缺少 `whitelist`，返回 `available=false` 和不支持的原因。此时不能将空数组解释为白名单人数为零。
- **权限**: `instance.read`
- **响应**: `{ "instanceId":3,"available":true,"players":["alice","bob"] }`
- **关联 FR**: FR-054

### POST /api/v1/instances/:id/whitelist
- 探针声明治理入口只读时返回 `422 WHITELIST_READ_ONLY`，不下发增删命令。
- **描述**: 单后端子服白名单增删（经探针插件桥 `whitelist add|remove`，FR-067）
- **权限**: `instance.write` | **审计**: `player.whitelist.add` / `player.whitelist.remove`
- **请求**: `{ "action":"add", "player":"alice" }`（`action`：`add`/`remove`）
- **关联 FR**: FR-054

### GET /api/v1/bans
- **描述**: 封禁记录查询（平台侧台账）
- **权限**: `instance.read`
- **Query**: `player`（模糊匹配）、`active=true`（仅生效中）、`limit`（默认 100）
- **响应**: `[{ "id":1,"playerName":"alice","reason":"破坏","scope":"global","scopeId":0,"operatorId":1,"active":true,"createdAt":"...","unbannedAt":null,"operator":{"username":"admin"} }]`
- **关联 FR**: FR-054

### GET /api/v1/cores
- **描述**: 查询服务端核心可用版本/构建。无 `mcVersion` 返回版本列表；带 `mcVersion` 返回下载信息
- **权限**: 平台管理员
- **Query**: `type=paper`（默认）/`velocity`/`waterfall`（PaperMC API）/`bungeecord`（md-5 Jenkins，仅 `latest`）/`spongevanilla`（Sponge 官方 Maven metadata）/`beacon`（FR-442 预设，仅 `latest`）、`mcVersion`、`build`（可选，PaperMC 缺省最新；SpongeVanilla 按 MC 版本取最新 artifact）
- **响应（带 mcVersion）**: `{ "type":"paper","mcVersion":"1.21.1","build":196,"filename":"...","downloadUrl":"...","sha256":"...","javaMajorRequired":21 }`。`javaMajorRequired` 为该 MC 版本所需最低 Java 大版本（FR-316 搭建向导 JDK 预检）：Paper 取 fill v3 官方元数据、失败回退 CP 内置保守映射表（≤1.16→8、1.17→16、1.18~1.20.4→17、1.20.5+→21、26.1+→25）；Sponge 用映射表；代理核心/未知版本省略该字段（不设需求，前端不据此拦截）
- **`type=beacon`（FR-442）**: 无版本选择语义（恒取最新），`mcVersion` 缺省时返回 `{"type":"beacon","versions":["latest"]}`；带 `mcVersion` 时解析 GitHub Releases `wcpe/Beacon` 的最新 `linux-amd64` 产物，返回 `filename=beacon-{version}-linux-amd64`。**不返回 `binary` 的版本列表**（binary 无官方版本源，显式报错而非空列表）
- **关联 FR**: FR-034, FR-046, FR-316, FR-442

### POST /api/v1/instances/provision/server
- **描述**: 一键搭建后端子服（FR-319 异步化）：同步段解析核心 → 分配端口 → 系统分配目录 + 结构化启动 → 建实例 + 登记任务后**立即返回**；下载核心 + 写 eula/server.properties + 部署探针在 CP 后台任务推进（独立 context，前端断开不影响），进度/失败原因见任务中心（kind=`provision`）。失败时任务含错误链、实例 `statusReason` 标注「搭建未完成：…」
- **权限**: 平台管理员
- **请求**: `{ "nodeId":1,"name":"lobby","coreType":"spongevanilla","mcVersion":"1.21.1","build":0,"jdkId":1,"memoryMb":4096,"jvmArgs":["-XX:+UseG1GC"],"groupId":0,"onlineMode":false }`（`onlineMode` 缺省 false=代理就绪/离线；独立正版服可传 true）
  - `installProbe`（可选，缺省 true）：建服时自动安装并接入 ServerProbe。true 时任务先调用一键准备（有全局默认只复用缓存，无默认才同步/缓存最新正式版），并在缺公共基址、无可用版本或下发失败时**明确失败**（不再「建服成功但探针静默缺失」）。显式 false 建纯服，结果不宣称已接入。
  - `probeVersionId`（可选）：指定探针版本，钉在实例上（实例级覆盖，不改全局默认）。
- **响应**: `201 { "instance": {...}, "taskId": "..." }`；`422 PROVISION_FAILED`（核心解析/建实例失败，含代理核心误入）；`502 PROVISION_FAILED`（实例已建但任务登记失败，含实例供重试/删除）
- **关联 FR**: FR-034, FR-046, FR-319

### POST /api/v1/instances/provision/server（`coreType=binary` 通用二进制，FR-441）
- **描述**: 同一端点的二进制分流（见 ADR-090）：`coreType=binary` 时**跳过 MC 的「版本 → 构建 → 下载 URL」三段解析**，制品来源由 `binarySource` 直供。**强制异步**——同步段只做「校验来源 → 建实例 → 登记任务」，取件（下载/复制）在 CP 后台经 Worker 执行，任务 kind=`binary_provision`；二进制体积可达数十 MB，前端据阶段进度区分「在下载」与「卡住」。失败进 `DAMAGED` 且 `statusReason` 标注「搭建未完成：…」，`provisionSpec` 保留可重建
- **权限**: 平台管理员
- **请求**: `{ "nodeId":1,"name":"beacon-1","coreType":"binary","binarySource":{...},"startCommand":"","groupId":0 }`
  - `mcVersion` 不需要（二进制无版本解析语义，填了也会被忽略）；`jdkId` 不需要（编译型二进制不绑定 JDK）
  - `binarySource.kind` 三选一：
    - `asset`：`{"kind":"asset","assetId":12,"filename":"beacon-1.1.0-linux-amd64"}` —— 复用制品库既有 asset；CP 校验资产可用后签发 10 分钟签名 token，Worker 从 CP 拉取（sha256 取自制品库记录，请求内自填的 `sha256` 被忽略）
    - `url`：`{"kind":"url","url":"https://.../beacon-linux-amd64","sha256":"<64位十六进制，可选>","filename":"..."}`。仅允许公网 HTTPS 443，禁止凭据、片段、回环与私网。格式或字面地址不合规时返回 422。Worker 在实际取件和跳转时重新校验地址及主机名单，拒绝原因经任务终态返回。该来源传入 `assetId` 不会获得制品库分发权限。详见[制品下载范围](DEPLOY.md#制品下载范围)。
    - `node_file`：`{"kind":"node_file","nodePath":"/opt/binaries/beacon","sha256":"...","filename":"..."}` —— 节点本地绝对路径就地复制；**路径须落在运维放行目录内**（CP 配置 `binary.node_file_roots`，默认空集＝该来源关闭），越界一律 422 且不建实例；Worker 侧另有「必须常规文件」的纵深防御（拒绝符号链接/目录/设备）
  - `binarySource.executable` 缺省 true（置可执行位）；纯数据文件传 false
  - `startCommand` 可选：留空则按 `./<filename>` 派生（决策 2A：复用既有 startCommand 字段，不引入新启动结构）；带参数时显式给出，如 `"./beacon -config config.yml"`
- **响应**: `201 { "instance": {...,"type":"generic","role":"universal","jdkId":0,"startCommand":"./beacon-1.1.0-linux-amd64"}, "taskId": "..." }`；来源不合法 `422 PROVISION_FAILED`（不建实例、不登记任务）；`502` 任务登记失败
- **安全约束**: `filename` 会被拼进 `sh -c` 执行的启动命令，只接受紧凑字符集（字母/数字/`.`/`-`/`_`/`+`，≤128）；`node_file` 默认关闭
- **关联 FR**: FR-441 | **Spec**: `docs/specs/binary-runtime-provision/` | **ADR**: ADR-090

### POST /api/v1/instances/provision/server（`coreType=beacon` 内置预设，FR-442）
- **描述**: 在 `coreType=binary` 之上的**语法糖**（见 ADR-090 §4.2）：把「Beacon 用哪个二进制、叫什么名字、怎么启动、什么角色」内置，用户不需提供 `binarySource` 即可一键搭出可用实例。内部展开为 `binary` + 固定参数，取件通道、异步语义、失败进 `DAMAGED` 可重建等全部与 FR-441 一致
- **权限**: 平台管理员
- **请求**: `{ "nodeId":1,"name":"beacon-1","coreType":"beacon","startCommand":"","groupId":0 }`
  - `binarySource` **不需要**（提供也不生效——来源由系统按优先级解析）；`mcVersion` / `jdkId` 不需要
- **制品来源优先级**（spec §4.1，搭建时自动解析）：
  1. **制品库已有 beacon 制品（最新版本）→ 优先**。命中文件名形如 `beacon-*-linux-amd64` 的制品，取 id 最大（入库时间最新）且可交付（尺寸 >0、非失效）的一条；交付走既有签名分发通道（同 `kind=asset`）。优先理由是内网环境往往访问不了 GitHub，且已入库字节经过 sha256 校验
  2. 回落 **GitHub Releases**（仓库 `wcpe/Beacon`）→ `GET /repos/wcpe/Beacon/releases/latest`，取 tag（去 `v` 前缀）与对应 `linux-amd64` 资产的下载地址；`sha256` 取资产的 `digest` 字段（上游未提供则不做校验）。下载地址须为 https
- **默认参数**：落盘名沿用制品原始名（合规时），否则 `beacon-{version}-linux-amd64`；`startCommand` 由其派生为 `./beacon-{version}-linux-amd64`（显式 `startCommand` 优先）；`role=beacon`（FR-433，**不参与** MC 群组拓扑）；`type=generic`；不绑 JDK
- **响应**: `201 { "instance": {...,"type":"generic","role":"beacon","jdkId":0,"startCommand":"./beacon-1.1.0-linux-amd64"}, "taskId": "..." }`；`502` 任务登记失败
- **来源解析失败**：两条来源都不可用时**不静默失败**——实例照样创建（角色已定），任务终态 failed 并带上底层原因（含「先把二进制上传到制品库」的可操作提示），实例进 `DAMAGED` 且 `provisionSpec` 保留；环境修好后点重建即重新解析来源，无需重填
- **重建**：重新按优先级解析来源（不冻结上次选中的具体制品），因此把新版本传入制品库后重建即升级到新版本；解析到不同落盘名时 `startCommand` 同步更新
- **可选协同**：Beacon 与本平台是可选协同关系，**未部署 Beacon 时本平台全部能力不受影响**（本预设只在被调用时才会去解析来源）
- **关联 FR**: FR-442 | **Spec**: `docs/specs/binary-runtime-provision/` §4 | **ADR**: ADR-090

### GET /binary-assets/:id/download?token=…（FR-441 asset 来源分发）
- **描述**: 二进制制品分发端点，与 `/probe-artifacts/:id/download` 同族（匿名路径 + 短 token 保护，同 HMAC 签名密钥、同 token 形态）；scope 为 `assetId`。Worker 据此拉取 `kind=asset` 的制品。无 token / token 过期 / token 绑定其它资产 / 跨用途（拿 probe token 复用）一律 `403`
- **权限**: 匿名（凭短 token；token 由 CP 在搭建时签发，TTL 10 分钟）
- **关联 FR**: FR-441

### POST /api/v1/instances/provision/bukkit
- **描述**: 旧 Paper/Bukkit 兼容入口，实际直接复用异步 `ProvisionServer` 处理器；同步创建实例并登记 `provision` 任务后立即返回，后台继续下载核心与写入配置。新增前端能力不再通过该入口创建 SpongeVanilla
- **权限**: 平台管理员
- **请求**: `{ "nodeId":1,"name":"lobby","coreType":"paper","mcVersion":"1.21.1","build":0,"jdkId":1,"memoryMb":4096,"jvmArgs":["-XX:+UseG1GC"],"groupId":0,"onlineMode":false }`（`onlineMode` 缺省 false=代理就绪/离线；独立正版服可传 true）
- **响应**: `201 { "instance": {...}, "taskId": "..." }`；同步准备失败 `422 PROVISION_FAILED`；实例已创建但任务登记失败时 `502 PROVISION_FAILED`（响应含 `instance`，供重试/删除）
- **关联 FR**: FR-034, FR-046, FR-319

### POST /api/v1/instances/provision/proxy
- **描述**: 一键搭建代理（role=proxy，FR-202/236 异步化）：同步段解析核心 → 分配监听端口/目录 → 创建实例并登记 `provision` 任务后立即返回；核心下载、转发配置生成与后端注册在 CP 独立后台 context 推进，浏览器断开不取消。后台失败先把实例标注为「搭建失败，待清理」并记录原始原因，再调用统一 Delete 编排补偿：Worker 在线且清理成功时删除 Worker 注册、工作目录、实例记录与注册关系；节点离线或清理失败时保留实例与失败原因供恢复连接后重试，补偿错误同时写入失败任务。Velocity forwarding secret 仅在首次 HTTP 响应返回，不写入任务结果、任务日志或失败原因
- **权限**: 平台管理员
- **请求**: `{ "nodeId":1,"name":"velocity-main","proxyType":"velocity","version":"3.3.0-SNAPSHOT","jdkId":1,"memoryMb":1024,"jvmArgs":[],"groupId":0,"onlineMode":true,"backendRegistrations":[] }`（`onlineMode` 缺省 true=正版网络；离线模式群组服传 false，持久化后 resync 不会重置）
- **响应**: `201 { instance, taskId, forwardingSecret?, registrations, warnings }`；同步准备失败 `422 PROVISION_FAILED`；任务登记失败且补偿结果随错误返回时 `502 PROVISION_FAILED`
- **关联 FR**: FR-035, FR-202, FR-236 | **Spec**: `docs/specs/provision-proxy/`

### POST /api/v1/proxies/:id/resync
- 重新同步已注册路由。对已有配置保留监听地址、认证、转发方式和限流参数。仅平台托管的 Velocity modern 转发下发平台密钥。外部维护的转发配置保留原状，返回提示。
- **权限**: 平台管理员
- **响应**: `200 { synced, secretConsistent, warnings }`
- **关联 FR**: FR-035

### GET /api/v1/topology
- **描述**: 一次性返回全部 proxy 及其注册（含 backend 概要）+ 全部群组的成员实例 ID（消拓扑页逐 proxy/逐 network 的双 N+1）。registrations 与 `GET /proxies/:id/registrations` 同构、按 `priority asc,id asc` 排序，backend 已删则为 null。群组成员除代理和已注册后端外，还包括调用者可见的通用实例、配套服务和未注册后端。群组归属与代理注册独立，已删除的实例不会列入成员。
- **关联 FR**: FR-335（增强 FR-145）
- **权限**: `network.read` 或 `network.manage`。实例投影按可访问实例集合收敛。
- **响应** (200): `{ "proxies":[{ "id","name","status","serverPort","nodeId","registrations":[RegistrationView] }], "networks":[{ "id","name","memberInstanceIds":[...] }], "instances":[{ "id","name","type","role","status","nodeId","serverPort","tags" }] }`；`403`/`500`

### GET / POST /api/v1/proxies/:id/registrations，PATCH / DELETE …/:rid
- 管理代理与后端的多对多注册关系。变更落库后同步代理路由。BC 和 Waterfall 只修改匹配登记端口的监听器路由，Velocity 更新 `[servers]` 和 `[forced-hosts]`。保留已有监听，只有一键搭建在配置不存在时才初始化默认地址。
- MCP 注册工具复用相同流程。平台冲突、文件不可读、监听地址无效、端口不匹配或写入前基线变化都会阻止覆盖。注册关系可能已经保存，请修正后重新同步。
- **权限**: 平台管理员
- **请求(POST)**: `{ "backendId":21,"alias":"lobby","priority":0,"forcedHost":"","restricted":false }`
- **错误**: `404 INSTANCE_NOT_FOUND`、`422 NOT_A_PROXY`/`NOT_A_BACKEND`、`409 ALIAS_CONFLICT`/`ALREADY_REGISTERED`
- **关联 FR**: FR-032（关系）/ FR-035（同步）

### POST /api/v1/instances/:id/clone
- 未确认搬迁成功的目录不能作为源实例，返回 422 `CLONE_FAILED`。
- **描述**: 复制 backend 子服为独立新实例（同节点）：系统分配新目录/端口 → CloneWorkDir 复制 → 修正 server.properties 端口/rcon/motd/level-name（保留 forwarding secret）→ 可选注册进代理。`dryRun=true` 仅预检。**复制模式（FR-231）**：`mode=quick` 只复制核心 jar + plugins/ + 根配置（server.properties 及根 *.yml/*.properties，不含 world/logs/cache）；`mode=advanced`（或省略）按 `include`/`exclude` 筛选（include 空=复制全部）；两者都始终排除运行态垃圾
- 预检和实际复制均排除本地邮件队列目录和任意层级的 `mail_queue.*.db*` 文件。自定义排除项继续生效。
- **权限**: 平台管理员
- **请求**: `{ "name":"lobby-2","motd":"","levelName":"","registerToProxyIds":[30],"dryRun":false, "mode":"quick", "include":["plugins","*.jar"], "exclude":["world"] }`
  - `mode`: `quick` / `advanced`（省略=advanced）；`include`/`exclude`: 顶层项的目录前缀或 basename glob（如 `plugins`、`*.jar`），仅 advanced 用
- **响应**: `201`（dryRun `200`）`{ instance?, allocated, excluded, registrations, warnings, dryRun, taskId? }`（`excluded` 反映该次实际排除集；**FR-323** 实拷异步化，`taskId` 为拷贝工作目录的后台任务、进度见任务中心，dryRun/同步回退时空）；`422 NOT_A_BACKEND`/`SOURCE_RUNNING`；`502 CLONE_FAILED`
- **关联 FR**: FR-036, FR-231, FR-323 | **Spec**: `docs/specs/clone-instance/`, `docs/specs/instance-clone-modes/`

### POST /api/v1/instances/import/inspect
- **描述**: 探测节点上某现成服务器目录（导入前预检）：返回核心 jar 候选（深度≤2，已知核心名排前，MANIFEST Main-Class 嗅探作排序提示）、内嵌 JDK 候选（`jre*`/`jdk*`/`runtime`/`java` 子目录经探测）、`server.properties` 端口、eula 状态。守卫：路径须绝对、存在、为目录，且不得指向托管区内已有实例目录
- **权限**: 平台管理员
- **请求**: `{ "nodeId":2, "path":"/srv/paper" }`
- **响应**: `200 { jars:[{path,size,mainClassHint}], jdks:[{path,vendor,version,majorVersion,arch}], serverPort, eulaAccepted, propsFound }`；`503 NODE_OFFLINE`；`422`（路径非法/指向托管区内实例）
- **关联 FR**: FR-302 | **Spec**: `docs/specs/import-existing-server/`

### POST /api/v1/instances/import
- **登记与搬迁** 两种方式都先校验同节点端口。无效端口返回 400 `INVALID_PORT`，冲突返回 409 `PORT_CONFLICT`，均不移动源文件。
- 搬迁异步受理时返回 `instance.importState=pending`，此时不能启动、复制或删除。Worker 搬迁成功后面板才下发注册，后续查询省略 `importState`。搬迁失败或控制面重启后无法确认结果时为 `failed`，禁止启动或复制，移除记录保留磁盘目录。
- **描述**: 导入现成目录为受管实例（落地 ADR-007 预留的「导入已有目录」高级模式）。`mode=in_place` 就地接管（工作目录=原目录、托管区外例外，**删除实例不删原目录**）；`mode=migrate` 搬进系统分配的托管目录（同盘 rename 优先、跨盘拷贝+校验后清源）。结构化启动（ADR-008），端口沿用探测值不改文件；`registerJdkPaths` 逐个登记为节点 JDK（managed=false）
- **权限**: 平台管理员
- **请求**: `{ "nodeId":2,"path":"/srv/paper","mode":"in_place","name":"old-server","jarPath":"server.jar","jdkId":1,"registerJdkPaths":["/srv/paper/jre"],"memoryMb":2048 }`
- **响应**: `201 { instance, taskId }`（instance 含 `workDirInPlace`；**FR-323** migrate 搬迁异步化，`taskId` 为搬迁后台任务、进度见任务中心，就地接管 O(1) 同步完成 `taskId` 空）；`503 NODE_OFFLINE`；`422 IMPORT_FAILED`
- **关联 FR**: FR-302, FR-323 | **Spec**: `docs/specs/import-existing-server/`, `docs/specs/long-op-tasks/`

---

## 实例组织分组（FR-165）

> 文件夹式「实例组织分组树」——多级嵌套（自引用 `parent_id` 邻接表）+ 实例-组 M:N，与用户组（RBAC/配额）、网络群组（proxy↔backend 部署）三者**正交**，仅供人为组织归类、折叠、批量运维。详见 `docs/specs/ui-redesign/fr-165-instance-grouping.md`、ADR-033。读 `instance:read`、写 `instance:write`（不引入新权限节点；树是实例的组织视图，按实例权限收敛）。

### GET /api/v1/instance-groups
- **描述**: 返回分组树（扁平节点列表，前端据 `parentId` 重建层级），每节点含「子树聚合去重」实例数
- **关联 FR**: FR-165
- **权限**: `instance:read`
- **响应**:
  ```json
  [
    { "id": 1, "uuid": "…", "name": "亚洲区", "parentId": null, "sort": 0, "marker": "", "instanceCount": 12 },
    { "id": 2, "uuid": "…", "name": "生存", "parentId": 1, "sort": 0, "marker": "生存", "instanceCount": 5 }
  ]
  ```
  - `instanceCount`：该节点子树（含自身及所有后代）去重后的实例数（同一实例属多组/属祖先与后代只计一次）

### POST /api/v1/instance-groups
- **描述**: 新建分组节点（`parentId` 省略=根分组，给出时父必须存在）
- **关联 FR**: FR-165
- **权限**: `instance:write`
- **请求**: `{ "name": "生存", "parentId": 1 }`
- **响应**: `201` `{ id, uuid, name, parentId, sort, marker }`
- **错误**: 400 `INVALID_REQUEST`（名称空/超长）；400 `INSTANCE_GROUP_PARENT_NOT_FOUND`（父不存在）

### PUT /api/v1/instance-groups/:id
- **同级调序** 单独提交 `{ "beforeId": 7 }` 移至同级分组 7 之前，`0` 表示末尾。源和锚点需可写。同一请求混用其他属性返回 400，跨级锚点或自引用返回 409 `INSTANCE_GROUP_ORDER`。跨级移动使用 `parentId`。
- **描述** 支持重命名、移动和设置分组标记。省略 `parentId` 保持原父节点，传 `null` 移到根，传数字移到对应父节点。省略 `marker` 保留原标记，传空字符串清除标记，非空内容会去除首尾空白，最多 16 个字符。
- **关联 FR**: FR-165
- **权限**: `instance:write`
- **请求**: `{ "name": "生存服", "marker": "主服" }` 或 `{ "parentId": 4 }` 或 `{ "parentId": null }`
- **响应**: `200` `{ id, uuid, name, parentId, sort, marker }`
- **错误**: 409 `INSTANCE_GROUP_CYCLE`（移到自身或子孙下成环）；400 `INSTANCE_GROUP_PARENT_NOT_FOUND`；404 `INSTANCE_GROUP_NOT_FOUND`，标记过长返回 400 `INVALID_REQUEST`

### POST /api/v1/instance-groups/:id/merge
- **描述** 将路径中的源分组合并到目标分组。直接成员去重后并入目标，源分组的直接子分组按原顺序追加到目标末尾，最后软删除源分组。整个操作由单个事务完成，保留实例和目标分组标记。
- **关联需求** FR-165、FR-614
- **权限** 需要 `instance:write`，源分组、目标分组和源子树涉及的实例均须可写。
- **请求** `{ "targetGroupId": 4 }`
- **响应** `200`，返回 `sourceGroupId`、`targetGroupId`、新增直接成员数 `movedMembers`、重复成员数 `duplicateMembers` 和迁移子分组数 `movedChildren`。
- **错误** 合并到自身返回 400 `INSTANCE_GROUP_MERGE_SAME`，目标位于源子树内返回 409 `INSTANCE_GROUP_CYCLE`。源分组仍被配置层引用时返回 409 `INSTANCE_GROUP_HAS_LAYERS`，调用方应先迁移或删除这些配置层。分组不存在返回 404 `INSTANCE_GROUP_NOT_FOUND`，权限不足返回 403。

### DELETE /api/v1/instance-groups/:id
- **描述**: 删除分组节点。非空（有子节点或成员实例）时**拒删**（提示先清空，不级联）；删组只解绑成员关系，不删实例
- **关联 FR**: FR-165
- **权限**: `instance:write`
- **响应**: `204`
- **错误**: 409 `INSTANCE_GROUP_NOT_EMPTY`（有子组或成员）或 `INSTANCE_GROUP_HAS_LAYERS`（仍被配置层引用）；404 `INSTANCE_GROUP_NOT_FOUND`

### GET /api/v1/instance-groups/:id/instances
- **描述**: 返回该组「子树（含自身及后代）去重」的实例 ID 集合，供「按组（含子树）筛选」与右列表共用
- **关联 FR**: FR-165
- **权限**: `instance:read`
- **响应**: `{ "instanceIds": [10, 11, 23] }`
- **错误**: 404 `INSTANCE_GROUP_NOT_FOUND`

### POST /api/v1/instance-groups/:id/members
- **描述** 将有权操作的实例批量加入分组。重复关联和不存在的实例跳过，写入失败时整次回滚。只增加当前分组成员关系，保留实例原有归属。
- **关联 FR**: FR-165
- **权限**: `instance:write`
- **请求**: `{ "instanceIds": [10, 11] }`
- **响应**: `200` `{ "added": 2, "members": [ { "instanceId": 10, "name": "…", "role": "backend", "nodeId": 2, "status": "RUNNING" } ] }`

### DELETE /api/v1/instance-groups/:id/members
- **描述**: 批量从分组移除实例（不影响实例本身）
- **关联 FR**: FR-165
- **权限**: `instance:write`
- **请求**: `{ "instanceIds": [10] }`
- **响应**: `204`

---

## 侧边栏自由布局

> 登录用户的个人侧边栏布局偏好，按当前用户隔离（`user_id` 唯一）。`root` 为有序数组，元素为 `instance` 或扁平的 `folder`；同一实例在整个布局中最多出现一次；写入口不要求 `instance.write`。

### GET /api/v1/sidebar/free-layout
- **描述**: 读取当前用户的侧边栏自由布局；无记录时返回默认空布局
- **权限**: `instance:read`
- **响应**:
  ```json
  {
    "version": 1,
    "root": [
      { "type": "instance", "instanceId": 3 },
      { "type": "folder", "id": "f_xxx", "name": "常用服", "items": [1, 3], "pinned": [1] }
    ]
  }
  ```
  - 无记录时 `root` 为 `[]`（不是 `null`）

### PUT /api/v1/sidebar/free-layout
- **描述**: 校验、规范化并覆盖保存当前用户的完整布局（请求体上限约 512KiB）
- **权限**: `instance:read`
- **请求**: 与响应同结构（`version` 固定为 `1`；`folder.id` 去空白后 1..64 字符且全局唯一、不含控制字符；`folder.name` 去空白后 1..128 字符；`items`/`pinned` 内不得重复且 `pinned` 必须为 `items` 子集；文件夹节点支持可选 `folderPinned: true` 持久化置顶标记（仅 true 时输出，instance 节点不携带）；endpoint 会 trim 文件夹 id/name 并把空切片输出为 `[]`）
- **响应**: `200` 保存后的完整布局对象
- **错误**: `400 INVALID_REQUEST`（版本非法、类型非法、重复实例/文件夹 id、超限等校验失败）；`401 UNAUTHORIZED`（未登录）

---

## 群组服关系模型（FR-032）

> 全部位于平台管理员路由组。详见 `docs/specs/network-resource-model/`。

### GET /api/v1/nodes/:id/ports
- **描述**: 查看某节点端口占用与分配范围
- **权限**: `instance.create` 或 `node.manage`
- **响应**: `{ nodeId, ranges:{serverPortBase,rconPortBase,rangeSize}, occupied:[{instanceId,name,role,serverPort,rconPort,queryPort}] }`

### GET /api/v1/nodes/:id/docker/images

镜像列表、拉取、删除及 Docker 检测共用节点状态约定。未知节点返回 `404 NOT_FOUND`，已登记但未连接的节点返回 `503 NODE_OFFLINE`。

- **描述**: 列出节点本机 Docker 镜像（CP 经 gRPC 委托 Worker，FR-078/ADR-019）
- **关联 FR**: FR-078
- **权限**: 平台管理员
- **响应**: `[{ "id":"sha256:…", "tags":["itzg/minecraft-server:latest"], "sizeBytes":123456789, "created":1700000000 }]`
- **错误**: `503 NODE_OFFLINE`（节点未连接）；`422 DOCKER_UNAVAILABLE`（节点未安装/未运行 Docker）

### POST /api/v1/nodes/:id/docker/images/pull
- **描述**: 在节点拉取镜像（默认 Docker Hub）
- **关联 FR**: FR-078
- **权限**: 平台管理员
- **请求**: `{ "image": "itzg/minecraft-server:latest" }`
- **响应**: `{ "message": "已拉取" }`；**错误**: `503 NODE_OFFLINE`、`502 DOCKER_OP_FAILED`

### POST /api/v1/nodes/:id/docker/images/remove
- **描述**: 在节点删除镜像（引用含 `/` 与 `:`，故放请求体而非路径参数）
- **关联 FR**: FR-078
- **权限**: 平台管理员
- **请求**: `{ "image": "itzg/minecraft-server:latest", "force": false }`
- **响应**: `{ "message": "已删除" }`；**错误**: `503 NODE_OFFLINE`、`502 DOCKER_OP_FAILED`

### POST /api/v1/nodes/:id/docker/check
- **描述**: 探测节点本机 Docker 守护进程可用性（CP 经 gRPC 委托 Worker `CheckDocker`，FR-237）；供创建向导选 docker 模式前先测、不可用即禁用提交
- **关联 FR**: FR-237
- **权限**: 平台管理员
- **响应**: `{ "available": true, "version": "29.4.1" }` 或 `{ "available": false, "error": "连接本机 Docker 守护进程失败: …" }`（Docker 不可用不作错误，返 200）
- **错误**: `503 NODE_OFFLINE`（节点未连接）

### GET / POST /api/v1/networks，GET / PATCH / DELETE …/:id
- **权限**: `network.read` 或 `network.manage`（读）；`POST`/`PATCH`/`DELETE` 函数体内要求 `network.manage`
- **描述**: 群组（Network 非独占软标签）CRUD；删除群组不影响成员实例与代理注册
- **请求(POST)**: `{ "name":"survival","description":"" }`；**错误**: `409 NETWORK_NAME_CONFLICT`、`404 NETWORK_NOT_FOUND`
- **列表概要（FR-335）**: 每项增 `memberStatus:{running,stopped,crashed,starting,stopping}`（JOIN 实例一次聚合、五态零补齐，供列表健康分布直接消费，消逐 network 拉详情的 N+1）；`memberCount` 口径为 JOIN 后实际成员数（悬空成员剔除，只减不增）

### POST /api/v1/networks/:id/members，DELETE …/members/:instanceId
- **权限**: `network.manage`（组级另有 `network.read`/`network.manage`，写操作取交集）
- **描述**: 群组成员增删（幂等）；**请求(POST)**: `{ "instanceIds":[12,13] }`

### POST /api/v1/networks/:id/actions
- **描述**: 群组成员批量生命周期操作；**请求**: `{ "action":"start"|"stop"|"restart" }`
- **权限**: `network.read` 或 `network.manage`
- **响应**: `{ action,total,succeeded,failed,results }`

---

## 终端

### GET /api/v1/instances/:id/terminal-token
- **描述**: 签发一次性终端连接 token
- **关联 FR**: FR-007
- **权限**: `instance.terminal`
- **Query**: `?permission=write` 或 `?permission=read`
- **响应**:
  ```json
  {
    "token": "one-time-token",
    "wsUrl": "ws://<访问 Host>/ws/terminal",
    "expiresIn": 30
  }
  ```
- **说明**: `wsUrl` 指向 CP 代理端点，host 取浏览器请求的 Host（支持非 localhost 访问）；scheme 跟随访问协议——经 TLS 直连或反代标注 `X-Forwarded-Proto: https` 时为 `wss`，否则 `ws`，避免 HTTPS 页面连 `ws` 被混合内容策略拦截。前端连接时以 `?token=` 附加 token。token 用 CP↔Worker 专用 **WS 令牌密钥**签发（FR-275，见 ADR-061），CP 代理与 Worker 各校验一次。
- **错误诊断（FR-276）**: CP 代理连 Worker 握手被 401/403 拒绝时，经已升级的浏览器 WS 连接下发结构化错误后关闭：
  ```json
  {"type":"state","state":"error","code":"WORKER_TOKEN_REJECTED","data":"终端令牌被 Worker 拒绝（HTTP 401）：该节点的 WS 令牌密钥与平台不一致。…"}
  ```
  网络类拨号失败无 `code` 字段（`data` 为「连接 Worker 失败: …」），前端据 `code` 区分定向诊断与一般断连。

---

## 文件管理

### GET /api/v1/instances/:id/files
- **描述**: 文件列表（FR-373 条目加性字段：`modeOctal`/`modeString`/`readable`/`writable`/`owner`/`group`，相对 Worker 进程用户）
- **关联 FR**: FR-008 / FR-373
- **权限**: `instance.file`
- **Query**: `?path=/plugins`
- **响应元素**: `{ "name", "isDir", "size", "modTime", "modeOctal?", "modeString?", "readable", "writable", "owner?", "group?" }`

### POST /api/v1/instances/:id/files/check-access
- **描述**: 写前/打开前权限探测（相对 Worker 进程用户；不改文件）
- **关联 FR**: FR-373
- **权限**: 可读实例
- **请求**: `{ "path": "server.properties" }`
- **响应 200**: `{ "exists", "isDir", "readable", "writable", "modeOctal?", "modeString?", "owner?", "group?", "reason?" }`

### POST /api/v1/instances/:id/files/chmod
- **描述**: 单 path 非递归 chmod；`mode` 省略=在现有权限上保证属主可读写（目录含 x）。不 chown、不递归
- **关联 FR**: FR-373
- **权限**: 可管理实例
- **请求**: `{ "path": "server.properties", "mode?": "0644" }`
- **响应 200**: `{ "message": "已修改权限", "modeOctal": "0644" }`
- **审计**: `file.chmod`

### GET /api/v1/instances/:id/files/read
- **描述**: 读取文件内容（在线编辑器用；Worker `ReadFile` 带 10MiB 编辑器护栏，超限截断——下载文件请用 `download` 端点，不受此上限）
- **关联 FR**: FR-008
- **权限**: `file.read`
- **Query**: `?path=plugins/essentials/config.yml`

### POST /api/v1/instances/:id/files/write
- **描述**: 写入文件内容
- **关联 FR**: FR-008
- **权限**: `file.read`
- **请求**: `{ "path": "string", "content": "string" }`

### POST /api/v1/instances/:id/files/upload
- **描述**: 文件流式上传（multipart）。CP 流式读 multipart 并经 Worker `UploadFile` client-stream 分块转发（任意大小、双侧内存 O(chunk)、无固定短超时）；Worker 落临时文件收完原子改名，中途失败不留半截目标文件。老 Worker（无 `UploadFile`）自动回退 `WriteFile` unary（≤64MB），超限明确报错引导升级节点
- **关联 FR**: FR-008 / FR-304
- **权限**: `instance.file`（可管理实例）
- **Query**: `?path=plugins/a.jar`（目标路径**首选经 query 传递**；兼容先于 `file` 部分的 multipart `path` 字段——CP 流式顺序读，读到 `file` 时必须已知目标路径）
- **请求体**: multipart，`file` 部分为文件内容
- **错误**: `400 INVALID_REQUEST`（缺 path / 缺文件 / 非法 multipart）；`404 NOT_FOUND`（实例不存在/无权限）；`422 BUSINESS_ERROR`（节点离线/路径非法/老 Worker 超 64MB/完整性校验不符）

### GET /api/v1/instances/:id/files/download
- **描述**: 单文件流式下载。经 Worker `DownloadFile` 服务端流原样分块返回（不打包、任意大小不截断），CP 逐帧转写响应体并 `Flush`；响应携带 `Content-Length`（源文件总大小），流中途失败即字节数不符，客户端按下载失败处理，不会拿到「看似成功」的半截文件
- **关联 FR**: FR-008
- **权限**: `instance.file`（可访问实例）
- **Query**: `?path=plugins/essentials/config.yml`
- **响应**: `200`，`Content-Type: application/octet-stream`，`Content-Disposition: attachment`
- **错误**: `400 INVALID_REQUEST`（缺 path）；`404 NOT_FOUND`（实例不存在/无权限）；`422 BUSINESS_ERROR`（节点离线/文件不存在/目标是目录/路径非法；老 Worker 不支持流式下载时明确报错引导升级，**不回退**会截断的 `ReadFile`）

### POST /api/v1/instances/:id/files/archive
- **描述**: 批量打包下载。把选中的若干文件/目录（目录递归）即时打包为 **zip** 流式返回。Worker 边遍历边打包边流式发送（不全量缓冲整包），CP 把 gRPC 流转为 HTTP `application/zip` 响应体；打包开始前失败仍返回 JSON 错误
- **关联 FR**: FR-070
- **权限**: `instance.file`（可访问实例）
- **请求**: `{ "paths": ["plugins", "server.properties", "world/level.dat"] }`（相对工作目录，非空；每条经路径校验：禁 `..`/前导 `/`；目录递归、文件直纳入）
- **响应**: `200`，`Content-Type: application/zip`，`Content-Disposition: attachment; filename="<instanceName>-files.zip"`，响应体为分块 zip 字节流
- **错误**: `400 INVALID_REQUEST`（paths 为空或含非法路径）；`404 NOT_FOUND`（实例不存在/无权限）；`422 BUSINESS_ERROR`（节点离线/工作目录未设置/打包失败，流已开始则截断连接）

### POST /api/v1/instances/:id/files/search
- **描述**: 跨文件全文搜索 / 文件名快速打开。CP 仅经 gRPC 把查询转发到目标节点 Worker；索引是 Worker 本地派生资产（落数据根 `var/index/`，不进 CP 数据库，见 ADR-017）。索引**首建后台异步**（FR-113，见 ADR-024）：未就绪时本次返回 `indexing=true`（空命中），调用方稍后用同一查询重试；已就绪时查询前增量更新索引（指纹比对增/改/删），再倒排取候选文件、候选内精确行扫描返回命中
- **关联 FR**: FR-074, FR-113, FR-141
- **权限**: `instance.file`（可访问实例）
- **请求**: `{ "query": "string", "mode": "content", "maxResults": 200, "rootPath": "plugins", "extensions": [".yml", ".json"] }`。`query` 必填；`mode` 取 `content`（默认，全文）或 `filename`（文件名子串匹配，行号为 0）；`maxResults<=0` 时由 Worker 取默认上限；`rootPath` 可选，限定相对目录范围（禁止 `..`/前导 `/`）；`extensions` 可选，限定扩展名范围（服务端规范化为 `.ext`）
- **响应**: `200`，`{ "hits": [{ "path": "plugins/config.yml", "line": 12, "snippet": "命中行片段" }], "truncated": false, "indexing": false }`。`path` 相对工作目录、以 `/` 分隔；`line` 1 起（filename 模式为 0）；`snippet` 仅 content 模式有值；`truncated=true` 表示命中达上限被截断；`indexing=true` 表示索引首建未就绪（`hits` 为空，应稍后用同一查询重试，FR-113）
- **错误**: `400 INVALID_REQUEST`（缺 query）；`404 NOT_FOUND`（实例不存在/无权限）；`422 BUSINESS_ERROR`（节点离线/工作目录未设置/搜索失败）

### DELETE /api/v1/instances/:id/files
- **描述**: 删除文件
- **关联 FR**: FR-008
- **权限**: `file.read`
- **请求**: `{ "path": "string" }`。文件不会直接物理删除，而是以 UUID 物理名移动到节点工作目录的 `.jianmanager-trash/`，回收站路径不能通过普通文件 API 访问。

### GET /api/v1/instances/:id/files/trash
- **描述**: 列出实例文件回收站中仍可恢复或清理的条目。`size=-1` 表示节点未报告常规文件大小或条目为目录。
- **权限**: `instance.file`（可访问实例）
- **响应**: `{ "items": [{ "id": 7, "originalPath": "plugins/config.yml", "name": "config.yml", "isDir": false, "size": 128, "deletedAt": "..." }] }`

### POST /api/v1/instances/:id/files/trash/:entryId/restore
- **描述**: 以无覆盖原子移动恢复回收站条目。目标路径已存在、移动期间发生冲突或 Worker 不支持该能力时拒绝，回收站条目保留。
- **权限**: `instance.file`（可管理实例）
- **响应**: `200 { "restored": true }`

### DELETE /api/v1/instances/:id/files/trash/:entryId
- **描述**: 永久清理回收站条目。该操作不可恢复。
- **权限**: `instance.file`（可管理实例）
- **响应**: `200 { "purged": true }`

### POST /api/v1/instances/:id/files/rename
- **描述**: 重命名/移动文件或目录。`newPath` 跨目录时即「移动」（Worker `os.Rename`），故资源管理器树内拖拽移动复用本端点，无需独立 move 端点
- **关联 FR**: FR-008, FR-020, FR-070
- **权限**: `file.read`
- **请求**: `{ "oldPath": "string", "newPath": "string" }`

### GET /api/v1/instances/:id/files/versions
- **描述**: 列出某文件的历史版本（按 ID 倒序，最新在前）。编辑保存或上传覆盖已存在文件前自动生成快照
- **关联 FR**: FR-051
- **权限**: `instance.file`（可访问实例）
- **Query**: `?path=plugins/essentials/config.yml`
- **响应**: `[{ "id": 12, "filePath": "string", "size": 0, "authorId": 0, "rollbackOfVersionId": 0, "createdAt": "RFC3339" }]`

### GET /api/v1/instances/:id/files/diff
- **描述**: 某文件 from→to 版本差异（unified diff）。`to` 省略表示与当前文件内容比较；二进制内容返回 `binary=true` 且 `unifiedDiff` 为空
- **关联 FR**: FR-051
- **权限**: `instance.file`（可访问实例）
- **Query**: `?path=...&from=11&to=12`
- **响应**: `{ "fromVersionId": 11, "toVersionId": 12, "unifiedDiff": "string", "binary": false }`

### POST /api/v1/instances/:id/files/rollback
- **描述**: 把文件回滚到指定版本，回滚前自动快照当前内容（回滚本身可被再次回滚）
- **关联 FR**: FR-051
- **权限**: `instance.file`（可管理实例）
- **请求**: `{ "path": "string", "versionId": 12 }`
- **响应**: `{ "versionId": 15 }`（回滚写回后新生成的版本 ID）

### GET /api/v1/instances/:id/files/archive/entries
- **描述**: 列出某归档（jar/zip）内全部条目（扁平，前端按「/」重建子树）。Worker 用 Go `archive/zip` 列举，不起进程、零落盘；条目名经 zip-slip 校验，单归档条目数上限 50000（超出 `truncated=true`）
- **关联 FR**: FR-075
- **权限**: `instance.file`（可访问实例，只读）
- **Query**: `?path=plugins/Foo.jar`（归档文件相对工作目录路径，必填）
- **响应**: `{ "entries": [{ "name": "plugin.yml", "isDir": false, "size": 320, "compressedSize": 210, "modified": 1700000000, "crc32": 123456 }], "truncated": false }`
- **错误**: `400 INVALID_REQUEST`（缺 path）；`404 NOT_FOUND`（实例不存在/无权限）；`422 BUSINESS_ERROR`（非归档/路径越界/节点离线）

### GET /api/v1/instances/:id/files/archive/read
- **描述**: 读取归档内某条目内容（文本预览，流式截断到上限 4 MiB）。返回原始字节，截断/二进制经响应头标注
- **关联 FR**: FR-075
- **权限**: `instance.file`（可访问实例，只读）
- **Query**: `?path=plugins/Foo.jar&entry=plugin.yml`（归档文件 + 归档内条目名，均必填）
- **响应**: `200`，`Content-Type: application/octet-stream`，响应头 `X-Truncated: true`（截断时）、`X-Binary: true`（嗅探为二进制时），响应体为条目原始字节
- **错误**: `400 INVALID_REQUEST`（缺 path/entry）；`404 NOT_FOUND`；`422 BUSINESS_ERROR`（非归档/条目不存在/目录条目/越界/节点离线）

### POST /api/v1/instances/:id/files/decompile
- **描述**: 反编译工作目录内 `.class`/`.jar`（或归档内某 `.class`）为 Java 源码。Worker 经实例绑定 JDK（或系统候选 JDK / `JAVA_HOME` 兜底）受控 exec CFR，仅静态分析字节码、不运行目标代码；超时 30s + 输入上限 16 MiB + 输出截断 4 MiB。**失败/降级以 `success:false`+`error` 在 `200` 体内返回**（无 JDK / 无 CFR / 超时 / 超限 / CFR 非 0 退出）
- **关联 FR**: FR-075
- **权限**: `instance.file`（可访问实例，只读）
- **请求**: `{ "path": "plugins/Foo.jar", "entry": "com/example/Foo.class" }`（`entry` 可选；`path` 为 `.class` 时忽略 `entry`；`path` 为 `.jar` 且 `entry` 空时反编译整个 jar）
- **响应**: `{ "success": true, "source": "/*\n * Decompiled with CFR 0.152.\n */\npublic class Foo { ... }\n", "truncated": false, "decompiler": "CFR 0.152" }`
- **降级响应**: `200`，`{ "success": false, "error": "无可用 JDK，反编译降级" }`
- **错误**: `400 INVALID_REQUEST`（缺 path）；`404 NOT_FOUND`；`422 BUSINESS_ERROR`（路径越界/节点离线）

---

## 配置管理

### GitHub 配置源（FR-589）

前四个管理接口要求登录且有效权限为 `IsPlatformAdmin`。绑定、停用和手动同步写入审计。字段定义与错误码见[接口契约](specs/github-config-source/api.md)。通知入口独立验签。

| 请求 | 输入与成功响应 |
|---|---|
| GET `/api/v1/gitops/source` | `200 Source`，未绑定时返回 JSON `null` |
| PUT `/api/v1/gitops/source` | `Binding` 完整替换，初次传 `revision=0`，返回 `200 Source`。启用后异步检查 |
| GET `/api/v1/gitops/source/branches` | `owner`、`repo`、可空的 `tokenEnv`、从 1 起的 `page`，每页 50 个，返回 `200 {branches: string[], hasMore: boolean}` |
| POST `/api/v1/gitops/source/sync` | 无请求体，返回 `202 {accepted:true}`，同步中合并后续检查 |
| POST `/api/v1/gitops/github/webhook` | `X-GitHub-Event`、`X-Hub-Signature-256`、`X-GitHub-Delivery` 和原始 JSON，最多 2 MiB。验签通过返回 `202 {accepted:boolean}`，只有匹配仓库和完整分支的 push 唤醒主动检查 |

`Binding` 包含 `revision`、`owner`、`repo`、`branch`、`enabled`、`pollSeconds`（30～3600 的整数）、`tokenEnv`、`webhookEnv`。两个引用可传空字符串，非空时限定 `JM_GITOPS_TOKEN_` 与 `JM_GITOPS_WEBHOOK_` 前缀，后缀仅允许大写字母、数字和下划线。`Source` 额外返回 `state`（pending、syncing、ready、error、disabled）、`trigger`（binding、manual、webhook、poll 或空）、`lastAttemptAt`、`lastSuccessAt`（RFC3339 或 null）、`commit`、`tree` 和 `lastErrorCode`。失败时的版本仅代表上次成功观测。

错误体为 `{error:string, message?:string}`。管理及通知认证失败为 401，权限不足为 403。参数非法为 `400 INVALID_REQUEST`，未绑定或通知未启用为 `404 NOT_FOUND`，版本冲突或已停用为 `409 SOURCE_CHANGED` 或 `409 SOURCE_DISABLED`，通知超限为 `413 PAYLOAD_TOO_LARGE`，引用不可用为 `422 REFERENCE_UNAVAILABLE`。查询分支失败为 502，检查异常通过 `lastErrorCode` 呈现，区分 `GITHUB_TIMEOUT`、`GITHUB_UNAVAILABLE`、`GITHUB_AUTH`、`GITHUB_RATE_LIMITED`、`BRANCH_NOT_FOUND`、`GITHUB_INVALID_RESPONSE` 及 `REFERENCE_UNAVAILABLE`。内部错误为 `500 INTERNAL_ERROR`。

### Beacon 拓扑发布（FR-614）

旧通道推送审计的成功标记表示已投递。详情中的 `registration` 单独标明 `registered`、`not_registered`、`pending`、`rejected` 或 `unconfirmed`。只有机器注册回执明确为真才记为已注册。未确认回执不能用来判断在线或拓扑归属。明确拒绝记为失败，传输失败时没有注册结论。审计不保留远端错误原文。

启用前关闭 `beacon.push-enabled`。旧式注册推送只能指向一个命名空间，同时启用两种发布方式将拒绝启动。删除实例仅清理 JM 本地记录、组织分组和代理映射。Beacon 的停用、解绑与归档仍需在对应命名空间单独执行。

配置 `beacon.endpoint`、`beacon.topology-namespaces` 和独立的 `JIANMANAGER_BEACON_TOPOLOGY_TOKEN`。名单为空时不注册发布路由，环境变量 `JIANMANAGER_BEACON_TOPOLOGY_NAMESPACES` 可用逗号分隔。地址须为 HTTPS，数字回环地址也允许 HTTP。管理密钥需具备 Beacon 的 `full` 权限，作用域可能超过本应用的名单。发布与 Agent 注册、实例推送各用独立凭据。

每个环境可在 `environments/<env>/topology.yaml` 声明一份 `beacon.wcpe.dev/v1alpha1` 的 `BeaconTopology`。导入校验名称和引用，创建、验证和重新加载清单时比对所引用的 `instances/<instanceRef>/instance.yaml`。环境、namespace、实例名、serverId 和角色必须匹配。规范 JSON 上限为 65535 字节。清单创建、验证、普通文件交付均不会直接发布拓扑。

| 请求 | 权限与参数 | 结果 |
|---|---|---|
| `POST /api/v1/gitops/topology/locks` | 平台管理员本人提交 `sourceCommit`、`environment`、`targetIds`、`expectedRevision`，环境须在白名单内 | 200，返回可供创建清单使用的 `artifactLockId`。仅冻结 Git 中与目标实例对应的身份文件，重复请求复用相同配置锁 |
| `POST /api/v1/gitops/manifests/:id/topology/preview` | 平台管理员本人，提交 `{"operation":"apply"}` 或 `{"operation":"rollback"}` | 200，返回 `plan`、`planDigest`、虚拟大区差异 `changes` 和 `alreadyApplied` |
| `POST /api/v1/gitops/manifests/:id/topology/apply` | 同一申请人提交 `{"planDigest":"预览返回值","reason":"变更理由"}` | 202，返回 `approvalId`、`status` 和 `created`，待审重复请求复用审批单 |

拓扑执行通过 Beacon 的 `sourcePath` 复核来源，固定为 `environments/<environment>/topology.yaml`。JM 会在提交、回读、幂等重试和本地发布记录中同时校验来源路径、Git 提交、manifest 摘要和 revision。
| `POST /api/v1/gitops/manifests/:id/topology/rollback` | 使用已核对发布过的历史清单 ID 和该次回滚预览摘要，必填理由 | 202，独立审批，按新版本重发旧映射 |
| `GET /api/v1/gitops/topology/approvals/:id/preview` | 复核人持有 `approval.decide`，参数为待审批单 ID | 200，复算差异并核对审批冻结摘要 |
| `POST /api/v1/approvals/:id/approve` 或 `/reject` | 默认由拥有 `approval.decide` 的另一位用户人工操作，首次非生产发布的管理员逐单授权见下文 | 沿用审批中心，执行结果由 `GET /api/v1/approvals/:id` 查询 |

#### 命名空间拓扑对账

需要 `instance.read` 与 `release.read`。控制面启用拓扑发布后提供以下只读接口。

- `GET /api/v1/gitops/topology/namespaces` 返回 `namespaces` 数组，内容取自配置的命名空间白名单。
- `GET /api/v1/gitops/topology/overview?namespace=<name>` 按实例权限返回 `rows`、来源状态、Git 提交、发布提交、修订号与核对时间。单行含期望和已发布归属、JM 注册代理、实际连接的代理及差异代码。范围受限时过滤不可见实例及连线。调用方不能传入远端地址、分支、路径或目标实例列表。
- 来源不可用时仍返回可读的其他信息，`runtimeState=unavailable` 时不能据此判定机器离线。接口不会修改分组、标签、归属或路由。

#### 开发模式的 MCP 发布

开启 `server.dev_mode` 且已配置 Beacon 发布客户端时，MCP 提供两个工具。仅支持白名单内的 `test` 和 `dev`。调用者必须使用有效的 V2 Agent 令牌，签发人须为清单所属的有效平台管理员。所有目标都要在令牌授权范围内，实例的环境标签、命名空间、冻结身份和当前 Git 版本都要匹配。

1. 对已验证的完整拓扑清单调用 `gitops_topology_preview`，提交 `namespace` 与 `manifestId`。需要 `instance.read`。
2. 核对预览的来源、前后版本和摘要后，调用 `gitops_topology_apply`，另传完整的 `planDigest`。还需要 `instance.write`。开发模式直接执行，写入 MCP 调用流水，Beacon 回读一致后以令牌编号登记发布记录。再次发布同一版本前重新预览，已应用的版本只核对回执。
3. 这两个工具不接受拓扑正文、实例子集或回滚动作。关闭开发模式后工具不可用。人工审批接口继续使用独立复核策略。

大厅后端可声明 `lobbyClusterId`。其值须与本命名空间 `base/entry.yaml` 中的大厅池编号一致，入口清单成员必须完整且互斥于小区、虚拟大区和选服池。Beacon 核对现有归属，成员变更仍由资产管理流程办理。

漂移列表支持按 `state=equivalent` 筛选。该状态要求有效的采样时间、进程代次、两个不同的文件摘要以及相同的语义摘要。原始摘要仍展示给操作者。`reason=semantic_match` 表示配置值等价。密钥、歧义配置或旧版 Worker 缺少语义证明时保持原有的漂移或未知判据。

实例目录导入使用 `POST /api/v1/gitops/imports/preview`。请求指定 `sourceType=instance_git`、`sourceId`、当前绑定提交 `revision`、`environment` 和 `instanceId`。JM 根据实例名称定位 `environments/<env>/instances/<name>/instance.yaml`。实例需要匹配的 `environment` 和 `namespace` 标签，代理还要有 `platform:velocity`。角色、目录、端口或允许清单不匹配时拒绝导入。后端仅读取 `files/server.properties` 和 `files/config/` 下的允许文件，代理只读取 `files/velocity.toml`。此来源不与旧配置层、类型或采集批次混用。

#### 插件配置四层继承

插件配置使用同一预览接口，`sourceType=plugin_git`、`sourceId=1`、当前 `revision`、`environment` 和单个 `instanceId`。Git 路径固定在 `plugin-config/<Plugin>/<config>.yml`，目标文件固定映射到实例的 `plugins/<Plugin>/<config>.yml`。声明按全局、环境、`instance.yaml.spec.type` 服型和实例顺序合并，后层只覆盖声明字段，列表整组替换。预览响应只返回字段路径、层来源、差异摘要、显式删除和可创建字段，不返回节点配置正文。

- **查看影响**：`POST /api/v1/gitops/plugins/impact`，需要 `workspace.read` 和目标实例的 `instance.read`。请求为 `{"environment":"dev","revision":"<40位提交>","instanceIds":[1,2]}`，最多 64 台实例。该接口只读，不创建批次、接管关系或交付任务。
- **确认与接管**：确认预览时仍调用 `POST /api/v1/gitops/imports/:id/confirm`。确认不会写实例。接管多个已确认条目使用 `POST /api/v1/gitops/managed-files/:instanceId/adopt-plugins`，请求为 `{"batchId":1,"entryIds":[3,4],"sourceCommit":"<40位提交>"}`，整批 CAS 失败时不接管任何条目。
- **插件发布清单**：`POST /api/v1/gitops/manifests` 增加 `configScope:"plugins"` 和可选的 `pluginEntryIds`。服务端只把这些已接管条目放进清单。通过 `POST /api/v1/gitops/manifests/:id/verify` 后，使用现有 `POST /api/v1/gitops/deliveries` 提交审批。插件交付走 Worker 的专用协议，不回退到普通文件写入。
- **节点边界**：Worker 先做只读字段投影和代次检查，应用时创建本机权限受限备份，原子替换并读回摘要。节点文件发生并发变化、字段类型变化、缺少字段或旧 Worker 不支持协议时整个目标失败。未接管字段、身份、分区、数据库连接、玩家数据、缓存、日志和 JAR 保留在节点。
- **漂移与回滚**：受管字段使用既有漂移接口，节点私有字段变化不产生插件漂移。回滚要从旧 Git 提交重新预览并生成新的插件清单，不能直接恢复玩家数据或未接管字段。普通配置的清单不包含插件条目，插件清单也不会混入基础配置。

同一来源、实例路径与文件摘要未变时，新提交重新确认并接管会在原记录上推进版本，随后由 Worker 重新采样。只交付实例配置时，创建清单可省略 `artifactLockId`，服务端将绑定提交和已接管的精确文件集合。每个文件都会回读，内容一致时跳过写入。仅落盘时，目标停在 `readback_ok`，激活步骤标记为 `skipped`。

预览和确认沿用实例权限校验。确认会生成工作区文件与漂移期望，接管仍需单独选择。代理文件只按明确路径回读，默认采集范围不变。不同实例的同名文件在发布清单中只关联自己的目标。

拓扑导入可用 `POST /api/v1/gitops/imports/preview`，选择 `sourceType=topology_git` 并指定绑定 ID、当前提交和环境。只读取该环境目录内的拓扑声明，仍检查敏感内容、重复拓扑及环境归属。普通平铺文件导入用 `flat_git`。

默认不允许申请人批准自己的拓扑单。单管理员维护时可在控制面本机配置 `beacon.topology-admin-reviews` 数组，每项包含 `namespace`、`ticket-id` 与预览返回的完整 `plan-digest`。仅限已列入发布白名单的 test 和 dev，且必须是首次从修订 0 发布至 1。该运维授权只能在服务启动时装配。部署人员应先逐单核对摘要，完成维护后清除配置。它不代替审批动作，仍需申请方以具备自审资格的平台管理员身份显式批准。审批和执行均复核权限、票据和计划，审计标记 `selfReview`。人工流程中的生产发布、后续修订和回滚保留独立复核，令牌不能作出审批决定。

仅发布拓扑时可先创建配置锁，再用同一提交、环境、目标和来源修订调用 `POST /api/v1/gitops/manifests`，附上服务端返回的锁编号。通过 `POST /api/v1/gitops/manifests/:id/verify` 后再预览。锁记录标识、路径和摘要，不含配置正文，不代表插件或核心已交付。选择既有制品锁的发布仍执行原有目录和摘要校验。

发布使用人类会话，申请人必须仍能访问自己创建的已验证发布清单。提交和执行均校验基线。审批后 JM 再次核实双方权限、清单、绑定及目标实例快照。Beacon 以期望版本和摘要为条件执行写入。网络故障、408、429 和 5xx 最多尝试三轮，每次重发前先回读。已按同一来源提交和摘要生效时只对账。持续失败需重新预览、重新审批。4xx 拒绝、版本或数据漂移不会盲目覆盖。

`403 TOPOLOGY_FORBIDDEN` 表示身份或命名空间不允许。基线漂移和缺少历史记录返回 409，缺失或非法拓扑返回 422，Beacon 拒绝或不可用返回 502 或 503。回滚后应在 Git 提交相应恢复，避免下次发布重新引入原变更。回滚要求原清单仍为 verified 且仓库绑定和目标快照仍匹配。实例已变更时可按恢复后的 Git 提交重新生成和验证清单。

### GitOps 工作区与配置基线（FR-590～593）

工作区管理、分支编辑、基线预览和密钥引用接口见 [GitOps 工作区契约](specs/gitops-workspace/api.md)。每个工作区绑定操作员 ID，文件写入携带 revision，`main/master` 分支拒绝推送；工作区根路径与实例运行目录、世界、备份和凭据目录隔离。密钥接口仅接受环境变量名并返回可用性，不返回环境变量值。

### 受管基础配置的版本更新

单文件接管接口 `POST /api/v1/gitops/managed-files/:instanceId/adopt` 保留 `batchId`、`entryId` 和 `sourceCommit`。已有受管文件变更内容时必须同时提交 `previousId`（受管编号）、`previousEntryId`（原导入条目）、`previousCommit` 和 `previousHash`（原期望摘要）。部分传入返回 `INVALID_REQUEST`。全部省略时保留首次接管与等值续接规则。

仅接受 test、dev 已确认的 `instance_git` 新批次。原有工作区和实例读写权限全部适用。现场字节、实例代次、来源或旧绑定不符时停止，旧基准保持不变。成功返回原受管编号及新的来源信息，漂移状态重置为 `unknown`。此请求不写配置文件、不创建交付批次。

### GitOps 管理员复核

管理台登录的平台管理员可手动复核本人在当前控制面内的发布。开发控制面须启用开发模式，正式控制面不依赖开发开关。普通交付和历史回退仅适用于其原有环境，正式目标继续通过发布工作台。审批票、回退详情、发布单、分批子单和维护窗口按当前用户及目标返回可选的 `canSelfReview`。该字段只控制展示，不能作为请求参数授权。审批和执行分别检查身份、环境与全部目标权限。审计保留申请人和复核人，允许两者相同。

### 交付结果与运行证据

交付列表在分页前按所有目标的访问权限过滤。条目、步骤和事件使用同一范围，越界按未找到处理。后端更新 `server.properties` 基准时，允许旧文件在同一进程代次的两次采样中原始摘要稳定、语义与原 Git 基准相同。实际交付仍逐项核对原始字节。

交付批次的只读可选字段 `verification` 包含 `kind`、`checkedAt`、`manifestDigest`、`targetCount`、`fileCount`。历史核对 `historical_readback` 和被替代 `superseded` 附带 `evidenceBatches`。运行值核验 `runtime_verified` 附带进程代次摘要 `generation`、启动时间 `processStartedAt` 及状态查询值 `observedMax`。收件箱和管线沿用这些状态，实测状态附带 `observedMax`。后端配置回退若依赖后续同配置的联合交付取得预期值，`runtime_verified` 可附带最后的 `evidenceBatches`，不可见时省略编号。核验时间和进程代次来自新获取的节点观测。原始批次的 `succeeded` 只表明交付执行结束，目标和步骤保留原执行事实。禁止据此推断运行状态。

单实例运行回执可附带 `platform`（`velocity`、`paper`、`folia`）。旧回执缺省时沿用代理展示上限语义。后端的 `observedMax` 为实际状态查询人数上限，`motdVerified: true` 表示纯文本公告实测一致。服务端不会在回执中返回公告原文。未覆盖字段的实际变更会阻止整批自动确认。

联合交付的 `jarReceipt` 仍是 JSON 字符串。新回执的 `runtime` 对象含 `platform`、`plugin`、`version`、`enabled`、`checkedAt`。Paper 和 Folia 还返回 `processStartedAt`、`observedMax` 和可选的 `motdVerified`。校验时须与原批次的目标、目录锁、版本、文件摘要及进程代次关联。完整管线可见 `runtimePlatform`、`runtimePlugin`、`runtimeVersion` 和对应实测字段，页眉摘要不携带这些详情。

待审且未执行的票据撤回、驳回或过期后批次为 `cancelled`、任务为 `canceled`、目标和步骤为 `skipped`。历史错误通知在原行纠正，保留已读时间。

### GitOps 历史清单回退（FR-605，P7）

在 test 环境为单台 Velocity 交付 `velocity.toml` 或为 Paper、Folia 交付 `server.properties` 时，可同时替换一个已安装的插件。使用 `GET /api/v1/gitops/manifests/:id/jar-options` 查询当前申请人的可选单插件锁。申请人调用 `POST /api/v1/gitops/deliveries`，在原有 `manifestId,targetIds,idempotencyKey` 之外提交 `mode="approval"`、`jarLockId` 和 `jarLockDigest`。服务端复核目录、制品、当前进程和原始文件摘要，冻结审批依据。停服前先确认后端观测和当前插件探针可用，再按整批目标权限复核。交付票据的 `delivery` 摘要只展示清单、目标和必要制品信息，省略内部基线、原始冻结正文和存储位置。

`GET /api/v1/gitops/rollback-candidates` 查询同一环境的历史清单。先在 Git 中提交并评审要恢复的配置，等来源同步、受管文件重新接管，再以 `POST /api/v1/gitops/rollbacks` 提交环境、历史清单编号、实例集合和幂等键。服务端按当前提交生成并核验重放清单。申请阶段不写实例文件。

有权限的复核人调用 `POST /api/v1/gitops/rollbacks/:id/approve` 后自动尝试交付。标准交付的审批要求仍然有效。中断后先查询原单及 `GET /api/v1/gitops/rollbacks/:id/targets`，按原单核对 `deliveryId`，必要时通过 `POST /api/v1/gitops/rollbacks/:id/execute` 继续。仅交付配置时不自动重启，批次成功后仍要区分磁盘读回和运行生效。

基础配置跨绑定修订回退时，历史提交及目录树必须有同仓库、早于或等于清单创建时间的观测记录。当前绑定和已确认文件仍须逐项复核。带占位符的后端附属文件仅允许原样保留且必须语义一致。此时 `delivery.file_readback` 中 `digest` 为实读文件摘要，`expectedDigest` 为清单条目摘要，`semanticDigest` 为语义摘要，`written` 为 false。目标聚合摘要标识清单，历史逐字节证明仍要求实际摘要完全匹配。

联合回退配置提交相同时必须有不同的重放清单和有效的历史制品回执。联合回退请求还须携带候选返回的 `historyDeliveryId`。服务端从同一历史批次取得配置摘要和 JAR 锁。回退单通过复核后仍须单独批准交付票。执行会停启选定实例，完成清单内全部配置和 JAR 的逐项读回后再校验进程代次、插件运行版本和摘要。核对交付批次的 `jarReceipt` 与目标 `activated` 回执后，才能确认已生效。

普通回退限 `test`、`dev` 的受管实例基础配置或插件配置。联合回退仅支持上述单目标范围。核心 JAR、拓扑、世界及玩家数据不在写入范围。完整权限、请求、状态和错误码见[回退接口契约](specs/release-rollback/api.md)。

### 受控发布与安全停服（FR-624）

`POST /api/v1/gitops/safe-releases/preview` 预览单台后端停服、重启或已落盘 GitOps 批次生效，`POST /api/v1/gitops/safe-releases` 按预览摘要申请。以首次审批单号经 `GET /api/v1/gitops/safe-releases/:id` 查看执行状态。对子路径 `pause`、`retry`、`cancel`、`restore` 发起 POST 可暂停、继续、撤销或恢复，暂停以外的动作需独立复核。平台管理员人类 JWT 专用，详见 [请求、响应和错误](specs/safe-release/api.md)。

### POST /api/v1/gitops/artifact-locks

- **关联 FR**：FR-599。从制品目录为指定实例锁定核心和插件版本，不上传制品、不写实例目录。
- **权限**：仅平台管理员；须具备 `release.read`、`release.write`、`instance.read` 和全部目标实例的访问权限。
- **请求**：`application/json`，`{entries:{targetId:number,versionId:number}[]}`，1～256 项，分别指定实例和目录版本登记。请求体与持久化锁各限 60 KiB。服务端确定落点，不接受客户端指定路径或摘要。
- **响应**：首次建锁 `201`，同一操作员重试且复核通过 `200`，均返回 `{id:string,digest:string,entryCount:number}`。相同内容跨操作员摘要相同、锁 ID 不同。
- **清单引用**：将 `id` 作为 `POST /api/v1/gitops/manifests` 的 `artifactLockId`，目标集合须与锁完全一致。其他操作者的锁和无主的旧制品锁不能用于新制品清单。仅发布受管实例配置时可省略制品锁，由服务端生成配置锁。`POST /api/v1/gitops/manifests/:id/verify` 返回 `200` 仅表示已完成复核，还须检查 `state` 和 `reasons`。建锁错误码、清单查询与替代接口见[发布清单契约](specs/release-manifest/api.md)。

> 配置引擎（FR-031）在工作目录内读写配置文件并维护**配置版本**（`instance_config_versions`，与文件版本分离）：保留注释的多格式读写、schema 表单/文本双模式、跨文件一致性校验、版本 diff/回滚。配置读写经 gRPC 委托 Worker。前端「配置」段复用 FR-070 资源管理器组件（左树右内容/编辑器 + 交互全集），叠加 schema 双模式编辑、收藏与配置版本（FR-071）。

### GET /api/v1/instances/:id/configs/discover
- **描述**: 递归发现实例工作目录下**全部**配置文件（按扩展名识别 properties/yml/yaml/toml/json/txt/conf，不限内置 schema），返回相对路径扁平列表。供「已发现配置」快速面板与收藏解析。CP 经既有 `Worker.ListFiles` gRPC 逐目录遍历（不新增 gRPC），深度上限 8、目录上限 2000，超限截断标 `truncated`
- **关联 FR**: FR-071
- **权限**: `instance.file`（可访问实例）
- **响应**: `{ "files": [{ "path": "server.properties", "format": "properties", "supported": true }], "truncated": false }`（`supported=true` 表示命中内置 schema，可走表单模式）
- **错误**: `404 NOT_FOUND`（实例不存在/无权限）；`422 BUSINESS_ERROR`（节点离线/工作目录未设置）

### GET /api/v1/instances/:id/configs
- **描述**: 列出某目录内可管理配置文件（内置可识别格式）。`?path=` 可选子目录
- **关联 FR**: FR-031
- **权限**: `instance.file`

### GET /api/v1/instances/:id/configs/read
- **描述**: 读取单配置文件：原文 + 字段 + schema JSON + 校验结果。`?path=server.properties`
- **关联 FR**: FR-031
- **权限**: `file.read` 或 `instance.read` 或 `file.write` 或 `instance.write`

### POST /api/v1/instances/:id/configs/write
- **描述**: 文本模式写入配置，保存成功生成配置版本
- **关联 FR**: FR-031
- **权限**: `file.read` 或 `instance.read` 或 `file.write` 或 `instance.write`
- **请求**: `{ "path": "string", "content": "string", "message": "string?" }`
- **响应**: `{ "versionId": 12, "validation": { "valid": true, "issues": [] } }`

### POST /api/v1/instances/:id/configs/write-fields
- **描述**: 表单模式写入：字段级补丁回原文（保留注释/键顺序），生成配置版本
- **关联 FR**: FR-031
- **权限**: `file.read` 或 `instance.read` 或 `file.write` 或 `instance.write`
- **请求**: `{ "path": "string", "fields": { "server-port": "25566" }, "message": "string?" }`

### POST /api/v1/instances/:id/configs/cross-check
- **描述**: 跨文件/跨实例一致性校验（端口唯一 / online-mode 与转发配套 / forwarding secret 跨代理一致）。返回 warning 列表，不影响写入
- **关联 FR**: FR-031
- **权限**: `file.read` 或 `instance.read` 或 `file.write` 或 `instance.write`
- **请求**: `{ "path": "string", "content": "string" }`
- **响应**: `{ "issues": [{ "level": "warning", "message": "string", "key": "string?" }] }`

### GET /api/v1/instances/:id/configs/versions/*file
- **描述**: 列出某配置文件历史版本（按 ID 倒序）
- **关联 FR**: FR-031
- **权限**: `file.read` 或 `instance.read` 或 `file.write` 或 `instance.write`

### GET /api/v1/instances/:id/configs/diff/*file
- **描述**: 配置版本差异。`?from=11&to=12`，`to` 省略表示与当前文件对比
- **关联 FR**: FR-031
- **权限**: `file.read` 或 `instance.read` 或 `file.write` 或 `instance.write`

### POST /api/v1/instances/:id/configs/rollback/*file
- **描述**: 回滚配置到指定版本并生成新版本记录
- **关联 FR**: FR-031
- **权限**: `file.read` 或 `instance.read` 或 `file.write` 或 `instance.write`
- **请求**: `{ "versionId": 12, "message": "string?" }`

### GET /api/v1/instances/:id/configs/surface
- **描述**: 受管配置项清单（配置源明面化）。每项显式声明来源：`inline` 内联值（平台持有、可编辑、可版本化）或 `file` 文件引用（平台不覆写，只读展示生效值预览）。涵盖启动项（`startup.command`/`startup.launchSpec`）与 `server.properties` 关键项（含 `props.enable-query`/`props.query.port`/`props.view-distance`）。旧实例（登记表为空）平滑过渡：启动项视作内联取实例现值，关键 props 视作文件隐含
- **关联 FR**: FR-451
- **权限**: `file.read` / `instance.read`（可访问实例）
- **响应**: `{ "items": [{ "itemKey": "props.query.port", "source": "file", "registered": true, "effectiveValue": "25566", "effectiveSource": "file", "editable": false, "filePath": "server.properties", "fileKey": "query.port" }] }`

### PUT /api/v1/instances/:id/configs/surface
- **描述**: 按项更新配置源。二态互斥、显式：`source=inline` 时写回真源（`startup.*` 经实例 Update、`props.*` 经 `write-fields` 保留注释/顺序并生成版本）；`source=file` 时仅登记引用（+ 预览校验，离线降级不阻断）。`file→inline` 以文件现值为初值；`inline→file` 不删除文件原值。变更写审计
- **关联 FR**: FR-451
- **权限**: `file.write` / `instance.write`（可管理实例）
- **请求**: `{ "items": [{ "itemKey": "props.query.port", "source": "file", "filePath": "server.properties", "fileKey": "query.port" }] }`
- **响应**: `{ "items": [...] }`（刷新后的清单）
- **说明**: 直接经 `POST /configs/write` / `write-fields` 改到受管 `file` 项时，响应附 `warnings`（不静默覆盖，仅提示）

### POST /api/v1/instances/rolling
- 批量和滚动启动、重启复用单实例的启动预检。启动另检查节点可用内存。执行到某批次时已删除的目标计入失败，按 `failFast` 决定是否继续。暂停和恢复以状态写入成功为准，已完成或已取消的编排不可恢复。
- **描述**: 创建并启动实例滚动/分批/灰度编排会话（FR-457）。支持批大小、批间隔、失败即停、按比例灰度；`batchSize=0` 时单批全量（向后兼容旧批量语义）。逐台仍复用既有 per-instance RPC。`ratio` 灰度抽样**仅在 `filter` 模式生效**（`ids` 为显式指定，不抽样）。若目标集合与任一活跃编排（pending/running/paused）重叠则拒绝（幂等/互斥，spec §2.1）
- **关联 FR**: FR-457
- **权限**: `instance.operate`
- **请求**: `{ "action": "restart|start|stop|kill|command", "ids": [1,2], "filter": { "role": "backend", "instanceIds": [1,2] }, "command": "say hi", "batchSize": 5, "batchIntervalSec": 30, "failFast": true, "ratio": 0.2 }`
  - `filter.instanceIds`（可选）：按显式实例集合走 **filter 语义**；前端滚动对话框据此下发选中实例，使 `ratio` 灰度抽样真正生效（若只发 `ids` 又带 `ratio`，后端按 spec §2.1 不抽样 → 会静默退化为全量）
- **响应**: `{ "id": 7, "action": "restart", "state": "running", "targets": [1,2], "requested": 2, "cursor": 0, "succeeded": 0, "failed": 0, "errors": [] }`（`state` 为启动后回读，非 `pending`）

### GET /api/v1/instances/rolling/:opId
- **描述**: 查询编排会话（含进度游标/计数/失败明细）。**scope 隔离**：非平台管理员仅能访问其目标集合全部落在可访问实例内的会话，否则返回 404
- **关联 FR**: FR-457
- **权限**: `instance.read` / `instance.operate`

### POST /api/v1/instances/rolling/:opId/pause · /resume · /cancel
- **描述**: 暂停（阻塞在批边界，并打断批间隔等待）/ 继续（CP 重启后按 DB 游标续跑）/ 取消后续批。写审计。**scope 隔离**同 GET（越权返回 404）
- **关联 FR**: FR-457
- **权限**: `instance.operate`

### 配置交付单

- `GET /api/v1/config-deliveries` 分页列出可见交付单，`POST` 创建草稿并返回 201。
- `GET /api/v1/config-deliveries/:id` 读取单据。同一路径支持 `PUT` 更新和 `DELETE` 删除。
- 详情路径下的 `targets`、`impact`、`observe` 通过 `GET` 查询。使用 `POST` 请求 `submit`、`approve`、`start`、`pause`、`resume`、`cancel` 或 `rollback` 可推进单据状态。
- 上述带 ID 的接口对不存在的交付单统一返回 `404 NOT_FOUND`。读取目标失败时仍返回服务错误。

### GET /api/v1/config-baselines
- **描述**: 列出配置基线（模板）。基线键为 `(scopeKey, filePath)`，`scopeKey` 限定应共享该基线的实例（`group:<id>` 含子树 / `network:<id>` / `tag:<tag>` / `instance:<id>` / `all`）。**scope 隔离**：非平台管理员仅返回 scope 与可访问实例集合相交的基线
- **关联 FR**: FR-458
- **权限**: `file.read` / `instance.read`

### POST /api/v1/config-baselines
- **描述**: 创建或更新基线（同 scopeKey+filePath 覆盖），计算内容 sha256。**scope 归属校验**：非平台管理员仅能创建/覆盖 scope 指向的实例全部落在其可访问集合内的基线（防止以 `scopeKey:"all"` 覆盖平台基线），越权返回 403
- **scope 解析（fail-closed）**: `group:<id>` 的 id 是**组织树分组**（ADR-033 `InstanceGroupNode`，含子树），与用户组（ADR-004）、网络群组（ADR-007）三者 id 空间正交、不可混用。分组 id 在组织树中不存在 → `404 SCOPE_GROUP_NOT_FOUND`；分组存在但子树内无成员实例 → `422 SCOPE_GROUP_EMPTY`；两者都不再静默解析为空集。`network:<id>` / `instance:<id>` / `tag:<tag>` 目前仍允许解析为空集（口径差异，未收敛）
- **关联 FR**: FR-458
- **权限**: `file.write` / `instance.write`
- **请求**: `{ "scopeKey": "group:1", "filePath": "server.properties", "content": "server-port=25566\n", "message": "string?" }`

### GET /api/v1/config-baselines/:id · DELETE /api/v1/config-baselines/:id
- **描述**: 读取 / 删除基线。**scope 隔离**：非平台管理员读取 scope 不相交的基线返回 404；删除要求 scope 全部落在其可访问集合内，越权/不可见一律 404（隐藏存在性，防止跨 scope 破坏性删除）
- **关联 FR**: FR-458
- **权限**: `file.read`/`instance.read`（读）、`file.write`/`instance.write`（删）

### GET /api/v1/config-baselines/:id/drift
- **描述**: 漂移检测（只读、零副作用）：对 scope 内每台实例取该文件当前内容哈希（优先最新配置版本，缺失则现场读取），与基线比对。返回逐台 `{instanceId, drift, currentHash, baselineHash, error?}`。读取错误仅记 `error`、**不计入 drift**。**scope 隔离**：非平台管理员只检测 `scope ∩ 可访问实例`
- **关联 FR**: FR-458
- **权限**: `file.read` / `instance.read`

### POST /api/v1/config-baselines/:id/converge
- **描述**: 一键收敛：把基线推送到所有漂移实例（复用 `ConfigService.Write`，逐台落新版本），收敛后再跑一次检测复核并回报残余漂移。**scope 隔离**：非平台管理员只收敛 `scope ∩ 可访问实例`。同步阻塞至收敛完成（取舍见 spec）
- **关联 FR**: FR-458
- **权限**: `file.write` / `instance.write`
- **请求**: `{ "batchSize": 0, "failFast": false }`
- **响应**: `{ "baselineId": 3, "targeted": 5, "succeeded": 5, "failed": 0, "results": [{ "instanceId": 1, "success": true, "versionId": 42 }], "residualDrift": [] }`

---

## 插件 / 模组

> 复用文件 gRPC（ListFiles/ReadFile/WriteFile/RenameFile/DeleteFile）在实例 `plugins/`、`mods/`、`resourcepacks/`、`datapacks/` 目录上操作；`plugins/mods` 接受 `.jar`，`resourcepacks/datapacks` 接受 `.zip`，禁用态统一追加 `.disabled`。列表会有界读取 jar/zip 内 `plugin.yml`、`bungee.yml`、`fabric.mod.json`、`mods.toml`、`pack.mcmeta` 提取版本、作者与依赖摘要，解析失败仅降级为空。实例级隔离（AuthzService），写操作经审计中间件记录（`plugin.deploy`/`plugin.delete`/`plugin.toggle`/`plugin.batch_deploy`）。

### GET /api/v1/instances/:id/plugins
- **描述**: 列出实例四个受控目录的 jar/zip 制品，识别启用/禁用状态（目录不存在视为空），并尽量返回制品内元信息
- **关联 FR**: FR-052, FR-143
- **权限**: 实例可访问（成员仅限有权实例）
- **响应**: `[{ "name": "EssentialsX.jar", "dir": "plugins", "enabled": true, "size": 1024, "modTime": 1710000000, "version": "2.20.1", "author": "EssentialsX", "dependencies": ["Vault"] }]`

### GET /api/v1/instances/:id/plugins/runtime

查询当前运行实例的 ServerProbe 插件清单，无查询参数或请求体。需要登录会话同时拥有 `instance.read`、`monitor.read` 和目标实例的管理范围。自助令牌与 Agent 令牌不可用。沿用探针诊断的限流、禁止缓存和摘要审计。

成功时返回 `{"instanceId":7,"pid":1234,"available":true,"plugins":[{"name":"Example","version":"1.2.0","enabled":true}]}`。其中 `pid` 是 JM 受管根进程，启用守护模式时可能与 JVM 不同。查询前后均核对实例与节点绑定、生命周期、根进程及唯一 JVM 的 PID 和启动时间。插件版本来自探针，不能用来证明 JAR 摘要。

实例停服、进程不确定、探针不可用或返回不完整时，HTTP 200 返回 `{"instanceId":7,"pid":0,"available":false,"plugins":[]}`。不会回退到磁盘清单。参数非法返回 400，未登录返回 401，权限不足返回 403，实例不存在或不在管理范围返回 404。

### POST /api/v1/instances/:id/plugins
- **描述**: 上传单服制品（multipart）。jar 制品先入制品库（FR-045，`type=plugin`，sha256 去重）再部署到目标目录；zip 资源包/数据包直接写入受控目录
- **关联 FR**: FR-052, FR-045, FR-143
- **权限**: 实例可管理
- **表单**: `file`（必填；`plugins/mods` 为 `.jar`，`resourcepacks/datapacks` 为 `.zip`）、`dir`（可选，`plugins`|`mods`|`resourcepacks`|`datapacks`，默认 `plugins`）、`overwrite`（可选，`true`/`1` 时覆盖同名文件）
- **响应**: `201 { "message": "已上传", "asset": { ...Asset } }`
- **错误**: `409 FILE_EXISTS`（同名文件已存在且未允许覆盖）

### DELETE /api/v1/instances/:id/plugins/:name
- **描述**: 删除指定制品（同时匹配启用/禁用文件名）。二次确认在前端完成
- **关联 FR**: FR-052, FR-143
- **权限**: 实例可管理
- **Query**: `?dir=plugins|mods|resourcepacks|datapacks`（可选，默认 `plugins`）
- **路径参数**: `name` 为展示名（不含 `.disabled`）

### POST /api/v1/instances/:id/plugins/:name/toggle
- **描述**: 启用/禁用制品（在原文件名与 `.disabled` 后缀之间重命名，不删除文件）
- **关联 FR**: FR-052, FR-143
- **权限**: 实例可管理
- **Query**: `?dir=plugins|mods|resourcepacks|datapacks`（可选，默认 `plugins`）
- **响应**: `{ "message": "已切换", "enabled": false }`

### POST /api/v1/plugins/batch-deploy
- **描述**: 从制品库选择 `type=plugin` 的一个或多个 jar，批量部署到多个实例的 `plugins/` 或 `mods/` 目录；同步返回逐实例/逐插件结果
- **关联 FR**: FR-053, FR-045
- **权限**: `instance:write`，目标实例按 AuthzService 可访问集合收敛；显式 ids 中不存在或越权目标计入 `skipped`
- **请求**: `{ "assetIds":[1,2], "target": { "ids":[10,11], "filter": { "status":"STOPPED", "role":"backend", "nodeId":1 } }, "destination":"plugins", "overwrite":false }`
  - `target.ids` 与 `target.filter` 二选一；单次可见目标上限 500
  - `destination`: `plugins` / `mods`，非法或空值回落到 `plugins`
  - `overwrite=false` 时同名文件已存在会返回该条失败；`overwrite=true` 允许覆盖
- **响应**: `{ "requestedInstances":2, "requestedAssets":2, "succeeded":3, "failed":1, "skipped":0, "results":[{ "instanceId":10, "assetId":1, "ok":true }, { "instanceId":11, "assetId":2, "ok":false, "error":"文件已存在: plugins/Foo.jar" }] }`

---

## Bot

发压节点使用 Go mcbot 引擎。行为配置与各级回执见 [本机 Bot Worker 契约](specs/botworker-grpc/api.md)，管理台不直接连接子进程。

### GET /api/v1/bots/load-nodes
- **描述**: 查询目标实例可使用的 Bot 发压节点容量摘要（FR-351 / ADR-074）。目标实例只决定权限与被测对象，返回节点是实际运行 mcbot 的候选 Worker
- **关联 FR**: FR-351
- **权限**: `bot:read`，并须具备目标实例读取权限；无权实例按 404 隐藏存在性
- **Query**: `instanceId`（必填，正整数）
- **响应** (200):
  ```json
  {
    "items": [
      {
        "nodeId": 2,
        "nodeUuid": "uuid",
        "nodeName": "load-node-a",
        "online": true,
        "tunnelConnected": true,
        "botWorkerReady": true,
        "legacy": false,
        "maxBots": 50,
        "activeBots": 10,
        "connectingBots": 0,
        "reservedBots": 5,
        "availableBots": 35,
        "capacityGeneration": 7,
        "workerEpoch": "uuid",
        "botWorkerVersion": "0.4.0",
        "runtimeSource": "worker-grpc",
        "rssBytes": 134217728,
        "eventLoopP95Ms": 4.2,
        "lastHeartbeatAt": "datetime"
      }
    ],
    "totalCapacity": 50,
    "availableCapacity": 35,
    "updatedAt": "datetime"
  }
  ```
  - `availableBots = max(0, maxBots - activeBots - connectingBots - reservedBots)`；`reservedBots` 合并未完成持久批次与 CP 内存软预留
  - `capacityGeneration` 只表示 max/features/epoch/admission 等容量语义版本；`activeBots` 等即时利用率快照变化本身不使已有计划失效
  - 不可用节点仍可出现在 `items`，通过 `unavailableReason`（如 `NODE_OFFLINE` / `NODE_MAINTENANCE` / `LEGACY_WORKER` / `CAPACITY_SNAPSHOT_STALE`）说明原因，`availableBots=0`
  - 响应不返回节点 host、gRPC 端口、node secret、计划签名密钥或其他敏感配置
- **错误**: 400 `INVALID_REQUEST`（instanceId 缺失/非法）| 403 `FORBIDDEN`（缺 `bot:read`）| 404 `NOT_FOUND`（实例不存在或无权）| 500 `INTERNAL_ERROR`

### GET /api/v1/bots

列表与摘要可选 `kind=persistent`（独立 Bot）或 `kind=temporary`（压测 Bot）。`stressSessionId`、`loadBatchId` 任一非空即由会话管理。权限范围在计数和分页前生效。

- **运行态** 手动 Bot 仍期望运行、原为在线或连接中，但成功获取的 Worker 清单没有对应进程时，返回断开状态和 `RUNTIME_MISSING`。目标实例已删除且没有独立执行节点时，列表、详情和节点重连对账通过创建时记录的 Worker 核对运行名单。此回退仅用于查询，不能据此下发操作。查询失败不清空原记录。重新连接成功后清除该原因，压测或编队管理的 Bot 沿用各自的状态机。
- **描述**: Bot 列表，分页 + 多维筛选（替换原扁平数组返回，FR-038）
- **关联 FR**: FR-009, FR-038
- **权限**: `bot:read`（资源级按可访问实例隔离）
- **Query**: `?page=1&pageSize=20&instanceId=xxx&nodeId=xxx&status=connected&behavior=guard&q=keyword`
  - `page` 默认 1（< 1 归一为 1）；`pageSize` 默认 20，范围 [1,100]，越界裁剪
  - `nodeId` 经实例联表过滤；`q` 匹配 `name` 或 `uuid`
- **响应**:
  ```json
  {
    "items": [
      { "id": 1, "uuid": "...", "instanceId": 1, "name": "GuardBot",
        "status": "connected", "behavior": "guard", "config": "{...}",
        "workerId": "node-uuid", "createdAt": "...", "updatedAt": "..." }
    ],
    "total": 1,
    "page": 1,
    "pageSize": 20
  }
  ```
  - 非平台管理员：`items`/`total` 仅含其可访问实例下的 Bot

### GET /api/v1/bots/summary
- **描述**: Bot 计数聚合（全局或按 `groupBy` 分组），不返回逐条 Bot（FR-038）
- **关联 FR**: FR-038
- **权限**: `bot:read`（资源级按可访问实例隔离）
- **Query**: `?groupBy=instance|node|status|behavior` + 同 `GET /bots` 的筛选维度（先过滤再聚合）
- **响应（无 groupBy）**:
  ```json
  { "total": 12800, "byStatus": { "connected": 12000, "connecting": 800 } }
  ```
- **响应（groupBy=instance|node|status|behavior）**:
  ```json
  {
    "total": 12800,
    "byStatus": { "connected": 12000, "connecting": 800 },
    "groupBy": "instance",
    "groups": [ { "key": "1", "label": "生存服", "total": 50, "online": 48 } ]
  }
  ```
  - `groups[].key`：分组键（instance/node 为 ID 字符串，status/behavior 为该值）
  - `groups[].label`：可读名（instance→实例名，node→节点名）；`online`：该组 `connected` 数
  - 仅做 DB 聚合（COUNT + GROUP BY），不序列化任何 Bot 行
- **错误**: `groupBy` 非法值 → 400 `INVALID_REQUEST`

### POST /api/v1/bots/batch

批量筛选接受与列表相同的 `filter.kind`。普通批量操作按项检查会话归属，`start`、`stop`、`delete`、`set-behavior` 均拒绝接管压测成员。已有会话自身的收尾和受控回收流程仍可操作对应成员。HTTP 200 仍可能包含失败或跳过项。调用方需检查 `requested`、`succeeded`、`failed`、`skipped` 与 `errors`。

- **描述**: 按 id 列表或筛选条件批量执行操作，经 gRPC 委托对应 Worker，返回成功/失败计数（FR-038）
- **关联 FR**: FR-038
- **权限**: `bot:manage`（资源级按可管理实例隔离）
- **请求**:
  ```json
  {
    "action": "set-behavior",
    "ids": [1, 2, 3],
    "filter": { "instanceId": 1, "nodeId": 2, "status": "connected", "behavior": "idle", "q": "guard" },
    "behavior": "follow",
    "target": "PlayerName"
  }
  ```
  - `action` ∈ `set-behavior` | `start` | `stop` | `delete`
  - 目标二选一：`ids` 或 `filter`（皆空 → 400；同时给出以 `ids` 为准）
  - `behavior`：`action=set-behavior` 时必填；目标上限 5000（超出 → 400）
  - 批量切换行为时可省略 `target`，每个 Bot 沿用自己的原目标。显式传空字符串会清空目标。只更新 Worker 确认成功的行。MCP 工具 `bot_set_behavior` 遵循相同的目标语义。
  - 动作映射（复用既有 per-bot RPC）：`set-behavior`→SetBotBehavior、`start`→CreateBot、`stop`→DeleteBot(保留行,置 stopped)、`delete`→DeleteBot+软删
- **响应**:
  ```json
  {
    "action": "set-behavior",
    "requested": 3,
    "succeeded": 2,
    "failed": 1,
    "skipped": 0,
    "errors": [ { "botId": 3, "errorCode": "BOT_FLEET_MANAGED", "error": "该 Bot 由压测会话管理，请在对应会话中操作" } ]
  }
  ```
  - `skipped`：请求 `ids` 中越权/不存在被静默剔除的数量（存在性隐藏）
  - `set-behavior` 在任何 DB 写入前识别 Fleet-owned Bot（`loadBatchId` 或 `stressSessionId` 非空），逐项返回 `BOT_FLEET_MANAGED` 且不调用旧 SetBotBehavior RPC；混合批次只更新委托成功的 legacy Bot。
  - `set-behavior` 仅在 Worker 委托成功后更新 DB；Worker 失败时行为账本保持原值。其他批量动作保持既有账本语义。
- **错误**: 400 `INVALID_REQUEST`（action 非法 / 目标皆空 / set-behavior 缺 behavior / 超上限）；403 `FORBIDDEN`

### POST /api/v1/bots
- **描述**: 创建 Bot
- **关联 FR**: FR-009
- **权限**: `bot.manage`
- **请求**:
  ```json
  {
    "instanceId": 1,
    "name": "GuardBot",
    "config": "{\"server\":\"mc.example.com\",\"port\":25565,\"auth\":\"offline\",\"version\":\"1.20.1\"}",
    "behavior": "guard",
    "target": "0,64,0"
  }
  ```
  - `config` 是序列化后的 JSON 字符串。选择代理时记录入口地址、端口和 `proxyId`、`proxyAlias`。创建成功仍需核对返回的 `status` 和 `lastError`。
  - `target` 可选：行为目标（follow 为玩家名，patrol/guard 为分号分隔坐标点），随 Bot 落账并在重连/reconcile 时继续下发。

### DELETE /api/v1/bots/:id
- 压测成员返回 409 `BOT_FLEET_MANAGED`。独立 Bot 的 Worker 删除请求失败时返回 503 `DELETE_FAILED` 并保留记录。
- **描述**: 删除 Bot
- **关联 FR**: FR-009
- **权限**: `bot:manage`（且须可访问该 Bot 所属实例所在组）

### GET /api/v1/bots/:id
- **描述**: Bot 基础详情（DB 基础字段 + 读取时经 Worker `ListBots` 懒回填 `status`）；位置/血量/背包/事件流等富遥测归 FR-041，当前 HTTP 详情不承诺返回
- **关联 FR**: FR-009（基础详情）, FR-041（富遥测延后）
- **权限**: `bot:read`（按 Bot 所属实例隔离）

### GET /api/v1/bots/:id/events
- 在线状态帧保留零血量和零饥饿值。缺少指标或事件流断开时，界面清除旧值。
- **描述**: 单 Bot 实时事件 SSE（状态、血量、饥饿、位置、聊天/行为事件）
- **关联 FR**: FR-041
- **权限**: `bot:read`（按 Bot 所属实例隔离）
- **事件**:
  - `event: init`：`{ "botId": 1, "botUuid": "..." }`
  - `event: bot`：
    ```json
    {
      "botId": 1,
      "botUuid": "uuid",
      "type": "state",
      "data": { "status": "connected", "health": 20, "food": 20, "behavior": "guard", "position": { "x": 0, "y": 64, "z": 0 } },
      "timestamp": 1780000000000
    }
    ```
- **错误**: 403 `FORBIDDEN`；404 `NOT_FOUND`；503 `STREAM_UNAVAILABLE`

### POST /api/v1/bots/:id/behavior
- **描述**: 切换 legacy Bot 行为模式与行为目标；Worker 委托成功后才更新 DB 行为账本
- **关联 FR**: FR-009, FR-352
- **权限**: `bot:manage`（且须可访问该 Bot 所属实例所在组）
- **请求**: `{ "behavior": "follow", "target": "PlayerName" }`；旧客户端可省略 `target`，此时保留已有目标；显式传空字符串表示清空目标。
- **语义**: `target` 随 `behavior` 一并落账并透传到 Worker 的 `SetBotBehavior`；新客户端显式传空可清空旧目标，省略 `target` 的旧客户端请求会保留已有目标；Worker 委托失败时行为与目标均保持原值
- **错误**: 409 `BOT_FLEET_MANAGED`（Bot 的 `loadBatchId` 或 `stressSessionId` 非空，由 Fleet 场景账本管理，禁止旧行为接口修改）；500 `INTERNAL_ERROR`（Worker 委托或 DB 更新失败，DB 行为保持原值）

### POST /api/v1/bots/:id/command
- 手动命令只适用于独立 Bot，压测成员返回 409 `BOT_FLEET_MANAGED`。多选控制逐个调用该接口，每次最多 4 个并发请求。转服成功需另行核对实际子服名册。
- **描述**: 向 Bot 下发聊天/控制命令（链路：CP → Worker SendBotCommand → mcbot SendCommand）
- **关联 FR**: FR-009
- **权限**: `bot:manage`（且须可访问该 Bot 所属实例所在组）
- **请求**: `{ "command": "/tp 0 64 0" }`
- **响应**: `200 { "message": "已发送" }`；mcbot 已确认发送，不证明游戏服接受、权限通过或业务生效。
- **错误**: 400 `INVALID_REQUEST`（缺 command）；404 `NOT_FOUND`（Bot 不存在或无权访问）；503 `COMMAND_FAILED`（Worker 未连接、gRPC 调用失败或 mcbot 拒绝）。

### 独立 Bot 游戏操作与自动化（FR-635、FR-636）

所有接口需要 `bot.manage` 和目标 Bot 的管理范围。只对显式的独立 Bot ID 操作。压测成员的动作和测试返回 409 `BOT_FLEET_MANAGED`，不支持新服务的执行节点返回 501 `BOT_GAME_UNAVAILABLE`。并发写或重复运行返回 409 `BOT_BUSY`。批量调用逐个提交，逐个核对状态。

| 方法 | 路径 | 结果 |
|---|---|---|
| GET | `/api/v1/bots/:id/game` | 当前连接、世界轮次、坐标、朝向、血量、饥饿值、行为、物品和容器、附近实体、地形、最近 32 条消息。不会主动连接 |
| POST | `/api/v1/bots/:id/game/actions` | 传 `action`、快照的 `connection` 和 `spawnRound` 及动作参数。200 返回 `accepted`、动作名和发送前的消息游标 |
| POST | `/api/v1/bots/:id/automation` | 提交 `steps` 数组和可选布尔值 `cleanup`。202 返回运行编号和初始状态 |
| GET | `/api/v1/bots/:id/automation` | 最近一次报告，包含 `id`、`state`、每步 `kind/state/detail/elapsedMs` 和可选下线结果。没有记录时状态为 `idle` |
| POST | `/api/v1/bots/:id/automation/:runId/cancel` | 202 接受取消，轮询报告确认终态。运行编号失配返回 404 |

动作字段见 `proto/bot_game.proto`，HTTP 使用 lowerCamelCase。移动 `move_to` 接受 `x/y/z/radius`，需持续驱动，长距离使用自动化。同组还有 `stop`、`jump`、`look`（`yaw/pitch`）和 `respawn`。聊天和命令使用 `chat/command` 及 `text`。物品使用 `switch_item`（槽位 0–8）或 `use_item`（`hand` 0 或 1）。`click_slot` 要求快照对应的 `windowId/stateId/slot/button`，`close_window` 传 `windowId`。实体使用 `interact_entity/attack` 和 `entityId`，攻击仅允许非玩家。方块使用 `interact/place/dig` 和整格坐标、`face`，挖掘可传 `durationMs`。客户端受理后需另行确认业务效果。

测试计划示例

```json
{
  "steps": [
    {"kind":"connect","timeoutMs":15000},
    {"kind":"switch_server","serverId":2,"timeoutMs":20000},
    {"kind":"command","params":{"action":"command","text":"/list"}},
    {"kind":"wait_message","text":"online","timeoutMs":5000},
    {"kind":"assert_health","minimum":1}
  ],
  "cleanup":false
}
```

每个步骤有 `kind` 和可选 `timeoutMs`（默认 15000，最多 120000）。游戏动作的 `params.action` 与步骤同名，不接受指定 Bot、连接、世界或运行时窗口编号。点击容器前需要 `wait_window`，并在点击步骤传 `container:true`。另有 `wait_ready`、`wait_server`（`serverId`）、`wait`（`durationMs`）、`assert_item`（`itemId/count`）、`assert_position`（`params.action` 为 `move_to`，只检查坐标）、`log`（`text`）、末步 `disconnect`。转服按登记别名调用并核对在线名册，要求代理可读、`network.read` 或 `network.manage`、`file.read`、`player.read` 和目标实例访问权限。等待消息只匹配游标之后的新消息。

单次计划最多 64 步、64 KiB。单个 Bot 同时运行一个计划，控制面并发上限 32，每次最长 10 分钟。终态为 `completed/failed/cancelled`，失败或取消会跳过后续步骤。启用 `cleanup` 时在收尾阶段重新核对连接，再尝试让该 Bot 下线。报告留在当前控制面内存中，每个 Bot 保留最新一份，最多 256 份。报告保留用户显式填写的备注，避免在其中写入敏感内容。

### GET /api/v1/bots/route-check

传入 `instanceId`（目标子服）和 `proxyId`（登录代理），需要 `bot.read`、`file.read` 和 `network.read` 或 `network.manage`，并须可访问两台实例。编号不合法返回 400，缺权限返回 403，不在可见范围或未注册返回 404。

响应包含 `instanceId`、`instanceName`、`proxyId`、`proxyName`、`kind`、`server`、`port`、`alias`、可用时的 `defaultAlias` 和 `ready`、`blockers`、`warnings`。若入口仅监听回环地址，返回 `localNodeId`，预检和启动限定在该代理节点。`backendNodeId` 指目标子服所在节点。检查在控制面通过 Worker 读取固定配置文件，每份上限 256 KiB，超限不解析。响应不返回原始文件、转发密钥。检查范围为面板运行状态与配置一致性，不建立玩家连接。

### POST /api/v1/bots/stress-sessions
- 选择注册代理时 `instanceId` 仍为目标子服，`config.server` 和 `config.port` 指向入口，`config.proxyId` 与 `config.proxyAlias` 成对记录代理编号和目标别名。创建、预检和启动都会复核映射，映射变更或被阻断返回 409（`BOT_ROUTE_CHANGED`）。停止和取消不依赖当前转发配置。
- 可选字段 `name` 用于显示和检索会话。去除首尾空白后最多 128 个字符，留空回退到 `namePrefix`。
- 快速连接压测提交 `behavior: "idle"`、离线连接配置、正整数 `count` 和与数量一致的 `stable` 类型 `loadProfile`。创建后为待启动的 V2 会话。所有 V2 会话启动都要携带新鲜的预检凭据，旧会话保留兼容路径。
- **描述**: 创建持久化 Bot 压测会话；FR-352 在原端点加性支持 Scenario V2，**不新增独立场景 HTTP endpoint**。
- **关联 FR**: FR-352
- **历史来源**: FR-042 / FR-274（仅追溯原端点与旧编排，不表示当前所有权）
- **权限**: `bot:manage`（资源级按目标实例隔离）
- **兼容别名**: `POST /api/v1/bots/stress-test`
- **请求**（Scenario V2 JSON 对象）:
  ```json
  {
    "instanceId": 1,
    "count": 50,
    "namePrefix": "load",
    "config": { "server": "127.0.0.1", "port": 25565, "auth": "offline" },
    "scenario": {
      "version": 2,
      "seed": 20260719,
      "cohorts": [
        {
          "key": "all",
          "percent": 100,
          "steps": [
            { "id": "spawn", "type": "wait_spawn" },
            {
              "id": "observe",
              "type": "roam_in_area",
              "observationStep": true,
              "durationMs": 60000,
              "area": { "type": "radius", "center": { "x": 0, "y": 64, "z": 0 }, "radius": 30 }
            }
          ]
        }
      ]
    }
  }
  ```
- **YAML 输入**: 同一 `scenario` 字段也可为 YAML 字符串，例如 `"version: 2\nseed: 20260719\ncohorts: ..."`；它不是新的 content-type 或新端点。旧请求仍可使用 `behavior` 或 `orchestrationYaml`。
  - `instanceId`: 必填。
  - `count`: 范围保持 `1..5000`，FR-274 真实验收固定使用 50。
  - `namePrefix`: 必填，启动时生成 Bot 名称前缀，形如 `load-001`。
  - `config`: 保持现有 Bot 连接配置 JSON。
  - `scenario`: 可选；可直接提交 Scenario V2 JSON 对象，也可提交包含 JSON 或 YAML 的字符串。Control Plane 将两种输入规范为同一节点树，严格拒绝顶层、cohort、动作及嵌套结构中的未知字段，再解码到同一 DTO 并执行同一 validator；JSON/YAML 的同类字段错误返回相同叶子 `path`。每个 cohort 必须恰有一个 `roam_in_area` 或 `attack_until` 持续动作标记 `observationStep:true`。`attack_until` 可加性使用 `selector.priority:"random"`、`searchArea`、`respawn:{maxAttempts,retryBackoffMs,timeoutMs}` 与 `stop.minClientAttackAttempts`；后者只核验 mcbot 客户端攻击调用次数，不证明服务端伤害或击杀。`bot_op` 由 mcbot 执行：`op` 匹配 `[a-z][a-z0-9_-]{0,63}`，`args` 为不超过 64 KiB 的 JSON 对象，具体字段由运行时严格校验。`legacy_behavior` 仅供 V1 内部转换，HTTP 新建 V2 不接受。`scenario` 与 `orchestrationYaml` 不可同时提交。
  - `behavior`: `scenario` 与 `orchestrationYaml` 都为空时必填；提交 Scenario V2 时响应中的 `behavior` 为 `scenario_v2`。
  - `target`: 可选；仅旧单 `behavior` 模式（未提供 `scenario` / `orchestrationYaml` / `commandSchedule`）生效，随会话落账并写入兼容快照：`follow` 为玩家名，`patrol` / `guard` 为分号分隔坐标点。`orchestrationYaml` 各阶段自带 `target` 时以阶段配置为准。
  - `orchestrationYaml`: FR-274/V1 兼容字段；非空时必须通过旧 YAML 编排校验，CP 会尽力转换为兼容 Scenario V2 snapshot，转换失败仍保留原编排行为。
- **当前边界**：本端点当前没有 `commandSchedule` 请求字段，也没有通用命令计划解析、校验或执行能力；调用方不得提交或依赖该字段。未来设计仅见 `docs/specs/bot-load-probe-events/api.md`，实际落地后才回写本正式 API。
- **响应**: `201`
  ```json
  {
    "id": 1,
    "uuid": "uuid",
    "instanceId": 1,
    "count": 50,
    "behavior": "scenario_v2",
    "namePrefix": "load",
    "config": { "server": "127.0.0.1", "port": 25565, "auth": "offline" },
    "scenario": {
      "version": 2,
      "seed": 20260719,
      "cohorts": [
        { "key": "all", "percent": 100, "steps": [
          { "id": "spawn", "type": "wait_spawn", "timeoutMs": 30000, "maxAttempts": 1, "retryBackoffMs": 0, "resumePolicy": "restart_step" },
          { "id": "observe", "type": "roam_in_area", "observationStep": true, "timeoutMs": 3600000, "maxAttempts": 1, "retryBackoffMs": 0, "resumePolicy": "restart_step", "durationMs": 60000, "area": { "type": "radius", "center": { "x": 0, "y": 64, "z": 0 }, "radius": 30 }, "pauseMs": { "min": 0, "max": 0 }, "maxPathFailures": 3 }
        ] }
      ]
    },
    "status": "pending",
    "startedAt": null,
    "stoppedAt": null,
    "createdAt": "datetime",
    "updatedAt": "datetime",
    "counts": { "total": 0, "byStatus": {} }
  }
  ```
  - `scenario` 仅返回公开可表达的规范化 Scenario V2；YAML 输入不会原样回显为场景正文。V1 转换 snapshot 仍由 CP 内部冻结并用于 assignment，但只要含 `legacy_behavior` 或其他兼容标记，对外响应即省略 `scenario`，避免内部字段泄漏；旧详情继续通过 `behavior`、`orchestrationYaml` 与 `orchestrationSummary` 提供可理解摘要。
- **错误**:
  - 400 `INVALID_REQUEST`：参数缺失、数量越界、`scenario` 与 `orchestrationYaml` 同时提交、旧模式缺 `behavior`，或旧 `orchestrationYaml` 编排非法。
  - 422 `BOT_LOAD_SCENARIO_INVALID`：Scenario V2 的 JSON/YAML 解析、未知字段、字段类型、模板语法或语义校验失败；响应稳定携带叶子字段路径与原因，同语义 JSON/YAML 使用相同 `path`：
    ```json
    {
      "error": "BOT_LOAD_SCENARIO_INVALID",
      "message": "场景校验失败",
      "details": { "path": "cohorts[0].steps[0].timeoutMs", "message": "必须在 100..3600000 之间" }
    }
    ```
  - 403 `FORBIDDEN`：无权管理目标实例。

### GET /api/v1/bots/stress-sessions
- **描述**: 分页列出压测会话，返回会话状态、关联 Bot 聚合计数和编排摘要。
- **关联 FR**: FR-352
- **历史来源**: FR-042 / FR-274（仅追溯原列表能力，不表示当前所有权）
- **权限**: `bot:read`（按可访问实例集合收敛）
- 除 `page` 和 `pageSize` 外可组合以下查询参数。筛选在权限范围内、计数和分页之前生效，非法参数返回 400。
  - `q` 最多 128 个字符，按会话名、Bot 前缀或实例名进行字面子串匹配。整数或 `#编号` 同时匹配会话 ID，请求中将 `#` 编码为 `%23`。
  - `instanceId` 为正整数，限定目标实例。
  - `runState` 可选 `active`（启动、运行、降级、停止或取消中）、`waiting`（待启动、预检中、就绪）、`ended`（全部终态）、`failed`（失败或错误）。优先使用 `runState`，历史会话回退到 `status`。
- 列表项附带可用的 `instanceName`。`counts.total` 为已登记数量，在线数取 `loadCounts.connected` 或旧会话的 `counts.byStatus.connected`。
- **响应**:
  ```json
  {
    "items": [
      {
        "id": 1,
        "instanceId": 1,
        "count": 50,
        "behavior": "idle",
        "namePrefix": "load",
        "status": "running",
        "orchestrationSummary": {
          "enabled": true,
          "loop": true,
          "staggerMs": 500,
          "phaseCount": 4,
          "durationSec": 330,
          "behaviors": ["idle", "patrol", "guard", "custom"]
        },
        "counts": { "total": 50, "byStatus": { "connected": 50 } }
      }
    ],
    "total": 1,
    "page": 1,
    "pageSize": 20
  }
  ```

### GET /api/v1/bots/stress-sessions/:id
- **描述**: 查询单个压测会话详情；V2 会话返回规范化 `scenario`，旧会话继续返回持久化 `orchestrationYaml`。
- **关联 FR**: FR-351 / FR-352
- **历史来源**: FR-042 / FR-274（仅追溯原详情与旧编排，不表示当前所有权）
- **权限**: `bot:read`（按会话目标实例隔离）
- **响应**: `200` 同创建响应；公开 V2 snapshot 的 `scenario` 原样返回规范化对象，含 V1 内部兼容字段的 snapshot 不投影到 HTTP `scenario`，旧会话仍由 `behavior`/`orchestrationYaml`/`orchestrationSummary` 表达。FR-351 起在已预检/启动的会话上加性返回 `allocations[]` 与 `batches[]` 摘要。`instanceId` 仍是被测目标，`batches[].executorNodeId` 才是实际发压节点；批次摘要为 `{ id, uuid, executorNodeId, ordinal, plannedCount, acceptedCount, connectedCount, failedCount, state, startedAt?, endedAt? }`，其中 `connectedCount` 只统计 Fleet runtime 已确认 connected 的 Bot
- **错误**:
  - 403 `FORBIDDEN`：无读取权限。
  - 404 `NOT_FOUND`：会话不存在或无权访问。

### POST /api/v1/bots/stress-sessions/:id/preflight
- **描述**: 为尚未启动或可重试的压测会话执行预检；重新校验冻结的 ScenarioSnapshot 和执行节点容量，再生成跨 Worker 确定性分片、短期软预留和签名 `planToken`。预检不要求 ServerProbe，不验证连接配置、服务器接受、游戏服命令权限或业务效果；场景非法时在容量查询、计划持久化与 Worker 下发之前失败
- **关联 FR**: FR-351 / FR-352
- **权限**: `bot:manage`（按会话目标实例隔离）；写审计 `bot_load.run.preflight`，审计仅记录节点数量、目标数、ready 和 blocker code，不记录 planToken/计划正文
- **请求**（body 可空）:
  ```json
  {
    "executorNodeIds": [2, 3],
    "connectRatePerSecondPerNode": 5
  }
  ```
  - `executorNodeIds` 可选；省略时由 CP 从可用节点池自动选择，重复 ID 去重，最多 256 个
  - `connectRatePerSecondPerNode` 可选，范围 `1..50`，省略使用默认 5
- **响应** (200):
  ```json
  {
    "runId": 1,
    "runUuid": "uuid",
    "ready": true,
    "planToken": "opaque-signed-token",
    "expiresAt": "datetime",
    "targetBots": 100,
    "totalAvailable": 150,
    "allocations": [
      {
        "batchId": "uuid",
        "ordinal": 1,
        "executorNodeId": 2,
        "executorNodeUuid": "uuid",
        "executorNodeName": "load-node-a",
        "plannedCount": 50,
        "connectStartAt": "datetime",
        "connectIntervalMs": 200,
        "idempotencyKey": "bot-load-..."
      }
    ],
    "nodeCapacities": [],
    "probe": {
      "required": false,
      "connected": false,
      "instanceId": 1,
      "instanceUuid": "uuid"
    },
    "estimatedDurationSeconds": 10,
    "warnings": [],
    "blockers": []
  }
  ```
  - 容量不足或指定节点不可用时仍返回 200，`ready=false`、无 `planToken`，原因进入 `blockers[]`；容量 blocker code 为 `BOT_LOAD_CAPACITY_INSUFFICIENT`，节点 blocker code 为 `BOT_LOAD_NODE_UNAVAILABLE`
  - `probe` 是当前响应保留的兼容字段；通用预检固定按 `required=false` 解释，不执行 ServerProbe 连接校验，`connected=false` 或 ServerProbe 缺失均不形成 warning/blocker，也不改变 `ready`
  - 当前 service 内仍保留一个仅测试/历史调用可触达的 `Required=true` dormant 分支及 `BOT_LOAD_PROBE_REQUIRED` 常量，但公开 handler 从不传 true，故不属于公开 API；FR-359 接入新 preflight 前必须删除或私有隔离该分支，禁止新调用复活 Probe 硬阻断
  - 单个 allocation 的 `plannedCount` 为 `1..50`；`planToken` 只作下一步 start 的不透明凭据，客户端不得解析、拼装或回传 allocation plan
  - 软预留位于 CP 内存、与 token 同期过期，不写数据库；CP 重启后 start 仍会即时快检
- **错误**: 400 `INVALID_REQUEST` | 403 `FORBIDDEN` | 404 `NOT_FOUND` | 409 `BOT_LOAD_INVALID_STATE` | 422 `BOT_LOAD_SCENARIO_INVALID`（同创建端点的 `details.path/message`，且不产生 allocation plan） | 500 `INTERNAL_ERROR`

### POST /api/v1/bots/stress-sessions/:id/start
- **描述**: 使用预检签发的 `planToken` 启动分布式压测会话。CP 校验服务端计划、容量世代与即时节点可用性，在单事务中创建/恢复批次和 Bot desired 记录，提交后异步 dispatch
- **关联 FR**: FR-351
- **历史来源**: FR-042 / FR-274（仅追溯原启动入口，不表示当前所有权）
- **权限**: `bot:manage`（按会话目标实例隔离）；写审计 `bot_load.run.start`
- **请求**:
  ```json
  { "planToken": "opaque-signed-token" }
  ```
- **响应**: `202 Accepted`，返回会话视图。新增字段为加性字段：
  - `allocations[]`: 服务端保存计划的只读摘要（执行节点、批次大小、连接时间门控）
  - `batches[]`: `{ id, uuid, executorNodeId, ordinal, plannedCount, acceptedCount, connectedCount, failedCount, state, startedAt?, endedAt? }`
  - 返回 202 仅表示事务已提交且后台派发已接受；不会等待 Worker accepted，更不会等待 Bot connected。accepted 只来自逐项批量回执，`connectedCount` 只来自 Fleet runtime 事件并会由完整 baseline 重算
  - 响应不返回节点密钥、planToken 签名材料、数据库中的 allocation_plan 原文或批次内部错误明细
- **V1 空 body 兼容**: 仅旧字段形态、尚无分布式计划且 `count<=50` 的 V1 会话，可在目标实例节点容量足够时由服务端内部预检并启动；旧连接配置允许显式 `auth=offline`。若配置含 `scenario`/`scenarioId`/`scenarioJson`、`loadProfile`、`cohorts`、`executorPool`/`executorPoolId`/`executorNodeIds` 等 V2 专属字段，则仍必须提供 `planToken`，缺失返回 409，禁止静默退回单节点
- **错误**:
  - 400 `INVALID_REQUEST`：请求体/连接配置非法
  - 403 `FORBIDDEN`：缺少会话目标实例的 Bot 管理权限
  - 404 `NOT_FOUND`：会话不存在或无权访问
  - 409 `BOT_LOAD_INVALID_STATE`：当前状态不允许启动
  - 409 `BOT_LOAD_CAPACITY_CHANGED`（CAPACITY_CHANGED）：planToken 过期、签名/计划不匹配或使用节点的 `capacityGeneration` 已变化，须重新预检
  - 422 `BOT_LOAD_CAPACITY_INSUFFICIENT`（CAPACITY_INSUFFICIENT）：即时可用容量不足且尚未物化既有批次
  - 503 `BOT_LOAD_NODE_UNAVAILABLE`（NODE_UNAVAILABLE）：计划中的 Worker/Go mcbot 当前离线、未就绪或不可达

### POST /api/v1/bots/stress-sessions/:id/stop
- **描述**: 记录 stopped desired intent，并按 Bot 的实际执行节点分组、每批最多 50 条异步停止；可重复调用
- **关联 FR**: FR-351
- **历史来源**: FR-042 / FR-274（仅追溯原停止入口，不表示当前所有权）
- **权限**: `bot:manage`（按会话目标实例隔离）；写审计 `bot_load.run.stop`
- **请求**（body 可空）: `{ "reason": "人工结束压测" }`，`reason` 最长 255 个字符
- **响应**: `202 Accepted` 会话视图。它表示停止意图和后台任务已接受，不表示全部 Bot 已断开；Worker 逐项 accepted 也只确认停止命令已接收，不会把 Bot runtime 伪写为 `stopped`。会话在 `waiting_runtime` 中等待 Fleet stopped/not-found 事件或完整 baseline 缺失项收敛，真实退出全部确认后才把批次/会话标为 stopped；RPC 拒绝或归真失败时保留 error 与可诊断原因
- **不泄露**: 响应与审计不返回节点密钥、Bot 凭据、停止批次内部错误明细或其他敏感配置
- **错误**: 400 `INVALID_REQUEST`（JSON 非法或 reason 超长）| 403 `FORBIDDEN` | 404 `NOT_FOUND` | 500 `INTERNAL_ERROR`

### POST /api/v1/bots/stress-sessions/:id/cancel

立即取消非终态的 V2 压测会话，要求调用者有 Bot 管理权限且能管理目标实例。请求体可省略，或传入
`{"reason":"取消本轮"}`，原因最长 255 个字符。审计动作 `bot_load.run.cancel` 只记录原因长度和状态摘要。

接受后返回 202 和会话视图。存在运行中的 Bot 时先进入 `cancelling`，待节点确认回收完成后进入
`cancelled`，判定为 `aborted`。没有待回收的 Bot 时可直接返回终态。重复提交取消中的请求不会重复推进期望世代。
旧版会话和已进入终态的会话返回 409，非法请求体或超长原因返回 400。

### POST /api/v1/bots/stress-sessions/:id/retry-failed
- **描述**: 只重试失败 Bot 子集；事务内 `desired_state=running` 且 `desired_state_generation+1`，清当前 `last_error`，按执行节点批量 `ApplyBotBatch`；不改变 Bot UUID/Name/cohort
- **关联 FR**: FR-365（HTTP 所有权）；响应形态供 FR-370/372 消费
- **权限**: `bot:manage`（按会话目标实例隔离）；写审计 `bot_load.run.retry_failed`（含 `requestId` 幂等键）
- **状态限制**: 会话 `running`（V1 兼容 status）；已记录 stop intent 或终态返回 409
- **请求**: `{ "requestId": "<UUID>", "botUuids"?: string[], "errorCodes"?: string[], "fromStepId"?: string }`；`botUuids`/`errorCodes` 均省略表示全部失败 Bot；`requestId` 为审计幂等键，重复调用不重复 generation+1
- **响应**: `202 Accepted` `{ "requested": number, "accepted": number, "skipped": number, "errors": [{ "botUuid"?: string, "errorCode": string, "message": string }] }`
- **不泄露**: 审计 detail 不含凭据/节点密钥
- **错误**: 400 `INVALID_REQUEST`（requestId 非法等）| 403 `FORBIDDEN` | 404 `NOT_FOUND` | 409 `BOT_LOAD_INVALID_STATE` | 500 `INTERNAL_ERROR`

### POST /api/v1/bots/stress-sessions/:id/signals
- **描述**: 向指定 Bot 正在等待的场景动作注入外部探针信号（`wait_probe_event` 的完成来源）。按 `botUuid` + `stepId` 从动作账本定位 `running` 动作，补齐 `actionRunId`/`correlationToken` 后经该 Bot 当前执行节点投递到 Worker；找不到等待动作时返回 404，不伪造成功
- **关联 FR**: FR-363（wait_probe_event）；FR-369（事件注入增强）
- **权限**: `bot:manage`（按会话目标实例隔离）
- **请求**: `{ "botUuid": "<UUID>", "stepId": "wait-probe", "type": "probe.ready", "payload": { ... } }`；三个字符串字段必填，`payload` 省略时按 `{}`，非空时必须是合法 JSON
- **响应**: `202 Accepted` `{ "Items":[{ "Input":{ "RunID":"...", "BotUUID":"...", "ActionRunID":"...", "CorrelationToken":"...", "Type":"probe.ready", "Payload":{...} }, "SignalID":"<稳定摘要>", "Status":"accepted|skipped|rejected|failed", "Accepted":true, "Skipped":false, "Retriable":false, "ErrorCode":"", "Error":"" }] }`；逐项回执保持原输入顺序，部分失败不被掩盖，`Retriable=true` 的项可用同一 `SignalID` 幂等重试
- **错误**: 400 `INVALID_REQUEST`（字段为空或 payload 非 JSON）| 403 `FORBIDDEN` | 404 `NOT_FOUND`（未找到等待中的动作）| 500 `INTERNAL_ERROR`

### FR-352 内部场景契约（非 HTTP endpoint）

- **CP → Worker `BotAssignment`**：`cohort_key` 固定该 Bot 的分组；`scenario_json` 为规范信封 `{ "seed": int64, "botOrdinal": int, "runDeadlineUnixMs": int64, "scenario": { "key": string, "steps": [...] } }`。`botOrdinal` 按会话与 Bot UUID 稳定恢复，重试/重放不重新抽 cohort；`runDeadlineUnixMs` 以该 Bot 冻结的 `max(session.startedAt, connectNotBefore)` 加所属 cohort 完整有界场景预算计算，覆盖所有前置 step、重试/退避和完整 observation。该信封参与 `config_hash`，Worker/Bot Worker 不解析 YAML。
- **Bot Worker → Worker → CP**：mcbot 的 `StreamEvents.action_event` 映射到 `StreamBotFleetEvents.action_event`，携 `botUuid/sessionUuid/generation/actionRunId/stepId/attempt/status/errorCode/message/correlationToken/resultJson/durationMs/observedAtUnixMs`。V2 `correlationToken` 必须非空且为 UUID；非法 start、finish、barrier 不落账。CP `ActionResultService` 按执行节点、会话、Bot 与 desired generation 强校验，以 `actionRunId` 幂等写 running 和首个终态。Worker 在当前进程内维护 60,000 条上限的有界压缩 action journal：按 action identity 只保留最新 running/waiting 或首个 terminal，terminal 替代非终态，覆盖 50 Bot × 100 step × 10 attempt 的 50,000 合法 identities 并保留 20% 余量；新 Fleet 订阅按接收序号 replay 后再接 live。该 journal 不落盘；Worker 进程重启后 Bot 集合由 CP desired-state reconcile 恢复（FR-365）。
- **CP → Worker → Bot Worker**：`SignalBotActions` / 本机 gRPC `SignalActions` 每批最多 100 条，信号携 `signalId/botUuid/sessionUuid/generation/actionRunId/stepId/type/correlationToken/payloadJson/observedAtUnixMs`，逐项返回 accepted/skipped/error。`ActionSignalRouter` 每 500 项批量查询等待动作，按节点最多 16 路并发、节点内每 100 项分块，只投递与当前 running 动作完整关联的信号；receipt 保持原输入顺序，重试复用稳定 `signalId`。屏障内部信号类型为 `barrier-release`（payload=`{round,releaseAtUnixMs}`）与 `barrier-fail`（payload=`{round,failAtUnixMs}`）；二者均复用既有字符串 `type`/JSON payload，不新增 proto 枚举或字段。CP 首次 scope 冻结唯一 deadline，并按 `min(1s, timeoutBudget/4, remaining)` 动态 lead 在 deadline 前投递；Bot Worker 对 deadline 同毫秒的已接收屏障动作优先于通用 timeout，`barrier-fail` 最终上报 `timed_out/BARRIER_TIMEOUT`。
- **CP → Worker → Bot Worker（FR-369）**：`ApplyBotCommandSchedules` 每批最多 100 项，下发 CP 已展开 occurrence plan（含 `durationMs/jitterMs/occurrences[commandId,occurrence,declarationIndex,baseAtMs,jitterOffsetMs,actionRunId,command]`）与 `start.mode=absolute|barrier`、`runDeadlineUnixMs`、`jitterSeed`、`skipOccurrences`；`ReleaseBotCommandSchedules` 以共同 `releaseAtUnixMs` 启动 prepared 命令计划；`CancelBotCommandSchedules` 下发 `unresolvedOccurrences` 用于无活动计划/tombstone 时的合成 cancelled。Worker 派生稳定 IPC requestId = `UUIDv5(requestId, "apply|release|cancel" + NUL + botUuid + NUL + generation + NUL + scheduleRunId)`，Bot Worker 集中 scheduler 每个 `scheduleRunId` 维护唯一 plan：occurrence 已发立即写入 sent，未开始 occurrence 在取消时立即写 cancelled，正在执行的同步发送不强制中断。`command-schedule-result` 经 Worker 映射为既有 `BotActionEvent`（`sent→succeeded`、`failed/timed_out/cancelled` 原样透传错误码），最终仍只经 `StreamBotFleetEvents.action_event` 回传并经 ActionResultService 首终态胜出。
- Worker 将计划的创建、放行和取消发送给目标 Bot 的归属分片。mcbot 的回执须唯一且与请求的 `scheduleRunId` 一致。缺失、重复或错配时返回 `unknown`，不得据此推进屏障。
- **动作终态错误码**：`CONNECT_TIMEOUT`、`CONNECT_ENDED`、`PATHFINDER_UNAVAILABLE`、`PATH_NOT_FOUND`、`MOVE_TIMEOUT`、`TARGET_NOT_FOUND`、`ATTACK_ASSERTION_UNMET`、`ATTACK_ACTIVITY_UNMET`、`RESPAWN_LIMIT_EXCEEDED`、`PROBE_EVENT_TIMEOUT`、`BARRIER_TIMEOUT`、`ACTION_CANCELLED`、`ACTION_INTERNAL_ERROR`。其中 `ATTACK_ASSERTION_UNMET` 表示 `attack_until` 截止时可信伤害/击杀/事件或证据窗口断言未满足；`ATTACK_ACTIVITY_UNMET` 只表示本地攻击调用次数未达配置下限；二者均不得记为成功。
- **模板绑定边界**：`tower-defense-core-v1` 是内部纯数据预设，不构成新 HTTP 模板端点；调用方必须提供安全 `RoomKey`，构建期把 `{{roomKey}}` 烘焙进进房命令并保留运行期 `{{correlationToken}}`。通用 Scenario V2 当前没有 roomKey 值来源，因此提交未绑定 `{{roomKey}}` 返回 422 `BOT_LOAD_SCENARIO_INVALID`，而不是下发后才失败。
- **成功边界**：`send_command` 由客户端确认发送即为命令动作成功；路由、gRPC、参数处理或客户端发送失败仍为动作失败。ServerProbe/业务事件只可作为独立观测，不改变该结果。
- **真机边界**：FR-352 自动化完成不代表真 MC/pathfinder 或 500 Bot 真机通过；通用 `command_schedule` 与集中调度扩展由 FR-369 实施（已交付自动校验与 Bot Worker 集中 scheduler；500 Bot 真机由后续版本验证）。

---

## 定时任务

### GET /api/v1/schedules
- **描述**: 定时任务列表
- **关联 FR**: FR-012
- **权限**: `schedule.read`
- **Query**: `?instanceId=xxx`

### POST /api/v1/schedules
- **描述**: 创建定时任务
- **关联 FR**: FR-012
- **权限**: `schedule.read`
- **请求**:
  ```json
  {
    "instanceId": 1,
    "name": "Daily Restart",
    "cronExpr": "0 4 * * *",
    "action": "restart"
  }
  ```

### PUT /api/v1/schedules/:id
- **描述**: 更新定时任务（`cronExpr`/`action`/`enabled` 可选；`action=command` 时可携 `payload` 改命令，FR-153）
- **关联 FR**: FR-012, FR-153
- **权限**: `schedule.read`

### DELETE /api/v1/schedules/:id
- **描述**: 删除定时任务
- **关联 FR**: FR-012
- **权限**: `schedule.read`

### GET /api/v1/schedules/:id/logs
- **描述**: 定时任务执行日志列表
- **关联 FR**: FR-012
- **权限**: `schedule.read`
- **Query**: `?page=1&pageSize=20`
- **响应** (200):
  ```json
  {
    "items": [{ "id": 1, "scheduleId": 1, "action": "restart", "status": "success", "error": "", "startedAt": "datetime", "finishedAt": "datetime" }],
    "total": 50,
    "page": 1,
    "pageSize": 20
  }
  ```

---

## 备份

### GET /api/v1/instances/:id/backups
- **描述**: 实例备份列表（含 `mode` 全量/增量、`parentId` 备份链、`storageId` 存储位置、`checksum`/`checksumAlgo` 完整性校验字段；历史备份可能为空）
- **关联 FR**: FR-013, FR-056, FR-057, FR-171
- **权限**: `backup.read` 或 `backup.write`

### POST /api/v1/instances/:id/backups
- **描述**: 创建备份。`incremental=true` 时挂到该实例最近一次已完成备份后形成备份链（仅打包变化文件）；`storageId` 指定远程存储后端，缺省存于节点本地；Worker 完成后返回并持久化归档 SHA-256
- **关联 FR**: FR-013, FR-056, FR-057, FR-171
- **权限**: `backup.read` 或 `backup.write`
- **请求**: `{ "name": "string", "incremental": false, "storageId": 0 }`
- 同实例已有创建或恢复任务时返回 409 `OPERATION_IN_FLIGHT`。增量缺少可用的全量基准备份时返回 422 `BUSINESS_ERROR`。若任务登记失败，接口返回 500，记录标记为失败，释放名额后可以重试。

### POST /api/v1/backups/:id/restore
- 同实例已有创建或恢复任务时返回 409 `OPERATION_IN_FLIGHT`。若恢复任务登记失败，返回 422 `BUSINESS_ERROR`，可重新发起。
- **描述**: 恢复备份。增量备份沿父链回溯解析整链（全量基 + 各增量），委托 Worker 按序回放；远程备份先拉回本地再回放；有 `checksum` 的归档在解压前校验，不一致则拒绝恢复
- **关联 FR**: FR-013, FR-056, FR-057, FR-171
- **权限**: `backup.read` 或 `backup.write`
- **错误**: 409 `INSTANCE_NOT_STOPPED`（实例进程可能存活——STARTING/RUNNING/STOPPING 时拒绝恢复，须先停止实例；STOPPED/CRASHED 放行）；422 `BUSINESS_ERROR`（备份未完成/链断裂等）

### DELETE /api/v1/backups/:id
- 备份已排队且有对应的创建操作、正在归档或同实例正在恢复时返回 409 `OPERATION_IN_FLIGHT`。无在途操作的历史待处理记录仍可删除。
- **描述**: 删除备份。被增量子备份依赖时拒绝（422），避免割裂备份链
- **关联 FR**: FR-013, FR-056
- **权限**: `backup.read` 或 `backup.write`

### GET /api/v1/backup-storages
- **描述**: 备份远程存储后端列表（凭证以 `${ENV_VAR}` 引用，不返回明文），并返回容量聚合与最近一次人工测试结果
- **权限**: 平台管理员
- **关联 FR**: FR-057, FR-152
- **响应加性字段**: `backupCount`、`usedBytes`、`lastTestAt`、`lastTestOk`、`lastTestMessage`

### POST /api/v1/backup-storages
- **描述**: 创建远程存储后端（`type` ∈ s3/sftp/webdav）。凭证字段须为 `${ENV_VAR}` 引用，明文/非法类型回 422；名称与既有后端冲突回 422（FR-338 与 PUT 同源预检）
- **权限**: 平台管理员
- **关联 FR**: FR-057, FR-152, FR-338
- **请求**: `{ "name": "string", "type": "s3", "endpoint": "", "bucket": "", "region": "", "prefix": "", "accessKeyEnv": "${VAR}", "secretKeyEnv": "${VAR}", "useSsl": true }`

### PUT /api/v1/backup-storages/:id
- **描述**: 编辑远程存储后端（全量替换）。`type` 不可改（与现值不一致回 422，改型=删重建）；凭证字段须为 `${ENV_VAR}` 引用；名称冲突（排除自身）回 422；成功后清空 `lastTestAt/lastTestOk/lastTestMessage`（配置已变，旧连通性结论失效）。被备份引用的后端允许编辑（换密钥/endpoint 为合法运维，不加引用锁）；保存仅做静态校验不探活，连通性由 test 端点显式测试
- **权限**: 平台管理员
- **关联 FR**: FR-338
- **请求**: 同 `POST /api/v1/backup-storages`
- **错误**: 404 `NOT_FOUND`；422 `BUSINESS_ERROR`（类型非法/类型变更/凭证非 `${ENV_VAR}`/名称冲突）

### POST /api/v1/backup-storages/test
- **描述**: 测试未保存的存储后端配置；不创建记录，不写 `lastTest*`。S3 使用短超时 SigV4 `HEAD bucket`，WebDAV 使用 `OPTIONS`，SFTP 建立 SSH 握手
- **权限**: 平台管理员
- **关联 FR**: FR-152
- **请求**: 同 `POST /api/v1/backup-storages`
- **响应**: `{ "ok": true, "message": "连接正常", "latencyMs": 0 }`

### POST /api/v1/backup-storages/:id/test
- **描述**: 测试已保存的存储后端，并更新 `lastTestAt`、`lastTestOk`、`lastTestMessage`；探测方式同未保存配置测试
- **权限**: 平台管理员
- **关联 FR**: FR-152
- **响应**: `{ "ok": true, "message": "连接正常", "latencyMs": 0 }`

### DELETE /api/v1/backup-storages/:id
- **描述**: 删除远程存储后端。被备份引用时拒绝（422）
- **权限**: 平台管理员
- **关联 FR**: FR-057, FR-152

---

## 制品存储渠道与存量迁移（FR-347/348，见 ADR-073）

> 客户端分发制品（client-file）的外置对象存储渠道：活跃渠道决定新上传制品落点（local 原样 / s3 上传对象），存量制品按记录自述读取。与备份域 `backup-storages` 独立（消费方不同：备份下发 Worker 执行，本渠道由 CP 自身上传/预签名）。凭证面板直填、AES-256-GCM 可逆加密落库（复用 FR-192 KeyEncryptor）；**响应永不含凭证明文或密文**，以 `hasAccessKey`/`hasSecretKey` 布尔标示。全部端点限平台管理员。

### GET /api/v1/artifact-storages
- **描述**: 渠道列表（内置「本机存储」恒排最前），含 `active/builtin/hasAccessKey/hasSecretKey/lastTestAt/lastTestOk/lastTestMessage/presignTtlSeconds`
- **权限**: 平台管理员
- **关联 FR**: FR-347

### POST /api/v1/artifact-storages
- **描述**: 创建 s3 渠道（**仅 `type=s3`**；local 由内置行独占）。校验名称唯一、endpoint/bucket 非空、`presignTtlSeconds` ∈ [60,3600]（缺省 600）；凭证加密器未配置（生产 autogen 失败降级态）时 422 快失败、不落明文
- **权限**: 平台管理员
- **关联 FR**: FR-347
- **请求**: `{ "name": "string", "type": "s3", "endpoint": "rustfs.lan:9000", "bucket": "jm-artifacts", "region": "us-east-1", "prefix": "jm", "accessKey": "明文", "secretKey": "明文", "useSsl": false, "presignTtlSeconds": 600 }`
- **错误**: 400 `INVALID_REQUEST`；422 `BUSINESS_ERROR`（名称冲突/类型非法/endpoint 或 bucket 缺失/TTL 越界/加密器未配置）

### PUT /api/v1/artifact-storages/:id
- **描述**: 编辑渠道。内置行不可编辑；`type` 不可改；`accessKey`/`secretKey` 传空 = **保留原密文**（脱敏编辑语义）、传非空 = 重加密覆盖；成功后清空 `lastTest*`（配置已变旧结论失效）
- **权限**: 平台管理员
- **关联 FR**: FR-347
- **请求**: 同 `POST /api/v1/artifact-storages`
- **错误**: 400；404 `NOT_FOUND`；422 `BUSINESS_ERROR`（内置不可编辑/类型不可改/名称冲突/校验失败）

### DELETE /api/v1/artifact-storages/:id
- **描述**: 删除渠道（硬删除）。内置行拒；活跃渠道拒（先切走）；被制品引用拒（422 附引用数——读路径按 `assets.storage_channel_id` 自述定位，删被引用渠道即断链）；存在非终态制品迁移任务时粗粒度禁止删除任何渠道，避免逐条迁移期间源渠道被移除
- **权限**: 平台管理员
- **关联 FR**: FR-347, FR-348
- **错误**: 404；422 `BUSINESS_ERROR`（内置不可删/活跃不可删/被 N 个制品引用/制品存量迁移在途）

### POST /api/v1/artifact-storages/test
- **描述**: 真连探测候选配置，不写库。s3 = 写探测对象（PUT 8 字节 → HEAD → DELETE，探测键挂渠道 prefix 下 `probe/`，验证的正是写路径所需权限）；local = 数据根可写探测。可带 `id`：编辑态凭证留空时用存库密文解密后探测
- **权限**: 平台管理员
- **关联 FR**: FR-347
- **请求**: 同 POST + 可选 `"id": 1`
- **响应**: `{ "ok": true, "message": "连接正常", "errorCode": "", "latencyMs": 12 }`

### POST /api/v1/artifact-storages/:id/test
- **描述**: 真连探测已保存渠道，并持久化 `lastTestAt/lastTestOk/lastTestMessage`
- **权限**: 平台管理员
- **关联 FR**: FR-347
- **响应**: 同上

### POST /api/v1/artifact-storages/:id/activate
- **描述**: 设活跃渠道（事务先清后设，全表恰一条活跃）。**只影响新上传**；存量制品按各自 `storage_backend + storage_channel_id` 读取，不受影响
- **权限**: 平台管理员
- **关联 FR**: FR-347
- **响应** (200): 渠道对象
- **错误**: 404

### POST /api/v1/artifact-storages/:id/migrate
- **描述**: 发起全部存量 `client-file` 制品迁移到路径指定渠道的 CP 后台任务。同一时间只允许一个在途迁移；发起前对目标渠道真连探测。重新对同一目标发起新任务即幂等续跑，已在目标渠道的制品计入 `skipped`、不重传
- **权限**: 平台管理员
- **关联 FR**: FR-348
- **响应** (202): `{ "taskId": "uuid" }`；任务 `kind=artifact_migrate`、`nodeId=0`，进度与终态可在任务中心查看
- **错误**: 404 `NOT_FOUND`（目标渠道不存在）；409 `MIGRATION_IN_FLIGHT`（已有在途迁移）；422 `BUSINESS_ERROR`（目标真连探测失败或凭证解密/连接解析失败，`message` 携具体原因）

### GET /api/v1/artifact-storages/migration
- **描述**: 查询最近一次制品迁移任务及实时计数；从未迁移过返回双 `null`
- **权限**: 平台管理员
- **关联 FR**: FR-348
- **响应**: `{ "task": Task|null, "migration": { "taskId":"uuid", "targetChannelId":2, "targetName":"rustfs", "total":10, "migrated":7, "failed":1, "skipped":2 }|null }`
- **错误**: 500 `INTERNAL_ERROR`

### GET /api/v1/artifact-storages/migration/:taskId/failures
- **描述**: 查询指定迁移任务的逐制品失败明细，按 id 升序、最多返回 500 条；完整失败总数以迁移计数 `failed` 为准
- **权限**: 平台管理员
- **关联 FR**: FR-348
- **响应**: `[{ "id":1, "taskId":"uuid", "assetId":42, "sha256":"…", "filename":"modpack.jar", "size":1024, "reason":"写入目标失败", "createdAt":"RFC3339" }]`
- **错误**: 500 `INTERNAL_ERROR`

## 制品索引与 S3 对账（FR-349）

> 全部端点限平台管理员。对账单位为一个 S3 渠道；local 渠道不参与。运行异步执行并持久化缺失（索引有、对象无）与孤儿（对象有、索引无）报告；修改索引或删除对象只在显式处置端点发生。

### GET /api/v1/artifact-reconcile/settings
- **描述**: 读取定期对账设置。缺失时初始化为启用、24 小时周期；`nextRunAt` 为空表示尚未排期或已禁用
- **权限**: `node.manage`
- **响应**: `{ "enabled": true, "intervalHours": 24, "nextRunAt": "datetime" }`

### PUT /api/v1/artifact-reconcile/settings
- **权限**: `node.manage`
- **请求**: `{ "enabled": true, "intervalHours": 24 }`，周期范围 `[1,720]`；启用时从当前时间重算下次执行，禁用时清空 `nextRunAt`
- **响应**: 同 GET；写审计 `artifact_reconcile.settings_update`
- **错误**: 400 `INVALID_REQUEST`；422 `BUSINESS_ERROR`

### POST /api/v1/artifact-reconcile/runs
- **权限**: `node.manage`
- **请求**: `{ "channelId": 2 }` 触发单渠道；缺省或 0 触发全部 S3 渠道
- **响应** (202): `{ "started": [Run], "skipped": [{ "channelId": 2, "channelName": "rustfs", "reason": "该渠道对账正在进行中" }] }`
- **语义**: 单渠道在途返回 409；全局触发跳过在途渠道。无 S3 渠道或指定 local 渠道返回 422。写审计 `artifact_reconcile.trigger`

### GET /api/v1/artifact-reconcile/runs
- **权限**: `node.manage`
- **查询参数**: `channelId` 可选；`limit` 默认 20、上限 100
- **响应**: `Run[]`，按 ID 倒序。`Run.status` 为 `running|succeeded|failed`，包含索引/对象/一致/缺失/孤儿计数与失败原因

### GET /api/v1/artifact-reconcile/runs/:id
- **权限**: `node.manage`
- **响应**: 单条 `Run`
- **错误**: 404 `NOT_FOUND`

### GET /api/v1/artifact-reconcile/runs/:id/diffs
- **权限**: `node.manage`
- **查询参数**: `kind=missing|orphan`；`page` 默认 1；`pageSize` 默认 50、上限 200
- **响应**: `{ "items": [Diff], "total": 1, "page": 1, "pageSize": 50 }`。处置态为 `open|resolved`，处置动作 `marked_lost|cleaned|stale`
- **错误**: 400 `INVALID_REQUEST`；404 `NOT_FOUND`

### POST /api/v1/artifact-reconcile/runs/:id/resolve-missing
- **描述**: 将成功报告内仍有效的 open missing 资产标为 `storageState=lost`；已删除或迁走的差异翻 `stale`
- **权限**: `node.manage`
- **响应**: `{ "marked": 1, "stale": 0 }`；写审计 `artifact_reconcile.mark_lost`
- **错误**: 404；409（运行中）；422（运行失败、无完整报告）

### POST /api/v1/artifact-reconcile/runs/:id/cleanup-orphans
- **描述**: 删除成功报告内仍未被索引引用的 open orphan 对象；处置前再次检查同渠道同键索引，命中则翻 `stale` 不删除；删除失败保持 open 可重试
- **权限**: `node.manage`
- **响应**: `{ "cleaned": 1, "stale": 0, "failed": 0 }`；写审计 `artifact_reconcile.cleanup_orphans`
- **错误**: 404；409（运行中）；422（运行失败、无完整报告）

---

## 告警

> FR-011 阈值告警在 FR-085 扩展为多通道 + 多触发类型 + 分级聚合静默 + 确认历史。
> 所有端点沿用 `protected` 分组：未登录返回 401，认证用户可访问全局告警事件与 `/alerts`；本 FR 不额外按平台/组管理员收紧。

### 告警规则

#### GET /api/v1/alerts/rules
- **描述**: 告警规则列表
- **关联 FR**: FR-011, FR-085

#### POST /api/v1/alerts/rules
- **描述**: 创建告警规则
- **关联 FR**: FR-011, FR-085
- **请求**（按 `triggerType` 取用相应字段）:
  ```json
  {
    "name": "High CPU",
    "triggerType": "metric",
    "level": "warn",
    "targetType": "node",
    "targetId": null,
    "metric": "cpu", "operator": ">", "threshold": 90, "durationSec": 60,
    "keyword": "",
    "eventMatch": "",
    "channelIds": [1, 2],
    "dedupWindowSec": 300,
    "silenceStart": "23:00", "silenceEnd": "07:00",
    "notifyRecover": true
  }
  ```
- **字段**:
  - `triggerType`: `metric` | `instance_crash` | `node_offline` | `log_keyword` | `player_event` | `backup_failed` | `baseline` | `saturation`（缺省 `metric`）。`metric` 现同时评估 node 与 instance 目标（FR-462 补齐实例级评估缺口）。
  - `targetType`: `metric` 触发支持 `node` 与 `instance` 两种目标（2026-09-23 修复：此前创建校验硬编码为 `node`，与评估能力及本文档不符，导致实例级 metric 规则建不出来、FR-464 实例维度容量趋势告警静默失效）。`node_offline` 仅支持 `node`；`instance_crash`/`log_keyword`/`player_event`/`backup_failed` 仅支持 `instance`；`baseline`/`saturation` 两种均可（维度由 `scope` 决定）。
  - `level`: `info` | `warn` | `critical`（缺省 `warn`）
  - `targetType`/`targetId`: `metric`、`node_offline` 使用 `node`；`instance_crash`、`log_keyword`、`player_event`、`backup_failed` 使用 `instance`；`baseline`、`saturation` 可用 `node` 或 `instance`（维度由 `scope` 决定）；`targetId=null` 表示该目标类型全局匹配
  - FR-462 动态基线/饱和度字段：`baselineMethod`（`ewma`(缺省) | `roc` 突升突降 | `mom` 环比 | `yoy` 同比）、`baselineWindowSec`（默认 3600）、`sensitivity`（ewma/roc 为 k 倍标准差，mom/yoy 为偏离比，默认 3）、`minDelta`（最小绝对增量，默认 0）、`direction`（`up` | `down` | `both`(缺省)）、`scope`（`node` | `instance`，缺省按 `targetType` 推导）。`saturation` 用 `metric`（如 `disk`/`memory`/`heap`）+ `threshold`（饱和度百分比）判定 used/max 逼近上限。
  - `keyword`: 仅 `log_keyword` 用且必填；`eventMatch`: 仅 `player_event` 用（`join`/`quit`/`chat`/`cross_server`，空=任意）
  - `channelIds`: 路由的通知通道 ID 列表（空=不外发，仍入事件库 + 站内）
  - `dedupWindowSec`: 去抖聚合窗口；`silenceStart`/`silenceEnd`: 静默窗口（`HH:MM`，支持跨午夜）
  - `notifyType`/`notifyTarget`: 兼容 FR-011 单 webhook 直发（未配 `channelIds` 时回退）；`notifyTarget` 仅接受 `${ENV_VAR}` 引用，创建与列表响应不回显该字段
- **错误**: `400 INVALID_REQUEST`（非法触发类型/级别）

#### PUT /api/v1/alerts/rules/:id
- **描述**: 更新告警规则可变字段（`triggerType`/`targetType` 不可改）
- **关联 FR**: FR-011, FR-085
- **请求**（均可选）: `enabled` `threshold` `level` `channelIds` `dedupWindowSec` `silenceStart` `silenceEnd` `notifyRecover` `keyword` `eventMatch`，以及 FR-462 基线字段 `baselineMethod` `baselineWindowSec` `sensitivity` `minDelta` `direction` `scope`

#### DELETE /api/v1/alerts/rules/:id
- **描述**: 删除告警规则
- **关联 FR**: FR-011

### 告警事件

#### GET /api/v1/alerts/events
- **描述**: 告警事件分页列表（含规则名预加载，按触发时间倒序，FR-149）
- **关联 FR**: FR-011, FR-085, FR-149
- **Query**: `ruleId` `resolved`(true/false) `acknowledged`(true/false) `level` `triggerType` `keyword`(模糊匹配 message) `from`/`to`(RFC3339 时间范围) `page`(从 1 起) `pageSize`(默认 50)
- **响应**: `{ "items": [...], "total": <命中总数> }`；事件含 `level` `triggerType` `count`(聚合计数) `direction`(基线/饱和度偏离方向 `up`|`down`，其余触发类型省略) `resolved` `acknowledged` `acknowledgedBy` `acknowledgedAt` `read`

#### GET /api/v1/alerts/events/unread-count
- **描述**: 未读告警数（站内角标）
- **关联 FR**: FR-085
- **响应**: `{ "unread": 3 }`

#### POST /api/v1/alerts/events/:id/ack
- **描述**: 确认/认领一条告警事件（记录确认人与时间，置已读）
- **关联 FR**: FR-085
- **错误**: `404 NOT_FOUND`

#### POST /api/v1/alerts/events/:id/read
- **描述**: 标记单条事件为已读
- **关联 FR**: FR-085

#### POST /api/v1/alerts/events/read-all
- **描述**: 标记全部未读事件为已读
- **关联 FR**: FR-085

### 通知通道（FR-085）

> 通道是可复用的通知出口，多条规则可路由到同一通道。凭证子字段（URL/token/password）
> 强制以 `${ENV_VAR}` 引用环境变量，落库不含明文（见 config-files 规范）。

#### GET /api/v1/alerts/channels
- **描述**: 通知通道列表
- **关联 FR**: FR-085

#### POST /api/v1/alerts/channels
- **描述**: 创建通知通道
- **关联 FR**: FR-085
- **请求**:
  ```json
  {
    "name": "运维钉钉",
    "type": "dingtalk",
    "enabled": true,
    "config": { "url": "${JM_DINGTALK_WEBHOOK}" }
  }
  ```
- **`type`**: `webhook` | `email` | `dingtalk` | `wecom` | `feishu` | `discord` | `telegram` | `qq` | `inapp`
- **`config`（按类型）**:
  - webhook/dingtalk/wecom/feishu/discord: `{ "url": "${ENV}" }`
  - telegram: `{ "token": "${ENV}", "chatId": "..." }`
  - email: `{ "host", "port", "username", "password": "${ENV}", "from", "to" }`
  - qq（FR-494）: `{ "appId", "appSecret": "${ENV}", "targetType": "group"|"c2c", "targetId", "baseUrl" 可选 }`——经 QQ 开放平台主动推送；`targetId` 为 `group_openid`（群）或 `user_openid`（单聊），须手工填入；`baseUrl` 留空取 `https://api.bot.qq.com`；注意群消息禁含 URL（开放平台返回 `40054010`）
  - inapp: `{}`
- **错误**: `400 INVALID_REQUEST`（凭证非 `${ENV}` 引用 / 必填缺失 / 非法类型）

#### PUT /api/v1/alerts/channels/:id
- **描述**: 更新通知通道
- **关联 FR**: FR-085

#### DELETE /api/v1/alerts/channels/:id
- **描述**: 删除通知通道
- **关联 FR**: FR-085
- **错误**: `409 CHANNEL_IN_USE`（被规则引用）、`404 NOT_FOUND`

#### POST /api/v1/alerts/channels/:id/test
- **描述**: 向通道发送一条测试通知（验证配置与连通性）
- **关联 FR**: FR-085
- **错误**: `502 TEST_SEND_FAILED`（投递失败，message 含原因）

### QQ 扫码接入（FR-494 / FR-495）

> **扫码绑定**：控制台出二维码 → 手机 QQ 扫码 → CP 拿到 `appId` / `appSecret` / `user_openid`
> → 密钥落盘 `<dataRoot>/etc/qq/qq-<appId>.key`（0600）→ 前端表单只填引用名 `${QQ-<appId>}`。
> **密钥不入库、不经前端明文传递**；`appSecret` 永不作为响应字段返回。
>
> 引用名 `${QQ-<appId>}` 的解析：`resolveEnvRef` 先查环境变量，未命中再回落查
> `<dataRoot>/etc/qq/<变量名小写>.key`。回落目录**固定**为该子目录（不提供「直接指定目录」的接口），
> 以免 `etc/` 下的 CP 主密钥文件被同名引用命中。
>
> 权限与通道 CRUD 一致（`alert.manage`）。群聊路径（`targetType=group`）因平台拒绝群主动消息
> （`40034105`）已从前端下线；下方 `share-link` / `groups` 端点保留供平台开放后复用。

#### POST /api/v1/alerts/qq/bind-task
- **描述**: 创建扫码绑定任务，返回二维码 URL（前端渲染为二维码）
- **关联 FR**: FR-494
- **权限**: `alert.manage`
- **响应 200**: `{ "taskId": "8eff9ed0-...", "qrUrl": "https://q.qq.com/qqbot/openclaw/connect.html?task_id=...&source=JianManager&_wv=2" }`
- **错误**: `502 BIND_TASK_FAILED`（上游创建失败，message 含上游原因）
- **说明**: 二维码约 3 分钟过期，前端需轮询并在过期后重新申请

#### GET /api/v1/alerts/qq/bind-task/:taskId
- **描述**: 查询扫码绑定结果
- **关联 FR**: FR-494
- **权限**: `alert.manage`
- **响应 200**: `{ "status": "none|pending|completed|expired" }`；**仅 `completed`** 追加
  `{ "appId": "...", "userOpenid": "...", "secretEnv": "${QQ-1020001}" }`
- **错误**: `404 BIND_TASK_EXPIRED`（本地任务态已过期，需重扫）、`502`（上游协议异常）
- **说明**: 轮询幂等，可重复调用；**响应绝不含 `appSecret` 明文**——前端只把 `secretEnv` 填进表单

#### POST /api/v1/alerts/qq/share-link
- **描述**: 生成机器人分享链接（前端渲染为二维码；刷新即重新生成）
- **关联 FR**: FR-495
- **权限**: `alert.manage`
- **请求**（body 可空，空 = 默认机器人即首个启用 `qq` 通道的 `appId`）:
  ```json
  { "appId": "1020001" }
  ```
- **响应 200**: `{ "url": "https://qun.qq.com/qunpro/robot/qunshare?..." }`
- **错误**: `502 SHARE_LINK_FAILED`（未配置 qq 通道 / 取 token 失败 / 开放平台返回非 0 code，message 含原因）

#### GET /api/v1/alerts/qq/groups
- **描述**: 已发现群列表（`GROUP_ADD_ROBOT` 事件落库，按 `group_openid` 去重）
- **关联 FR**: FR-495
- **权限**: `alert.manage`
- **Query**: `?page=1&pageSize=20`（`pageSize` 上限 100，越界回退 20）
- **响应 200**: `{ "items": [{ "id", "groupOpenid", "opMemberOpenid", "firstSeenAt", "lastSeenAt", "sourceAppId" }], "total": 5 }`

#### GET /api/v1/alerts/qq/gateway/status
- **描述**: QQ 网关连接状态（`connected` | `connecting` | `disconnected` | `error`；`error` 为人工介入态，停止重连）
- **关联 FR**: FR-495
- **权限**: `alert.manage`
- **响应 200**: `{ "appId": "1020001", "status": "connected", "lastEventAt": "2026-09-29T00:00:00Z", "lastError": "" }`
- **说明**: 无 `1<<25`（`GROUP_AND_C2C_EVENT`）权限时 status 为 `error`，`lastError` 明确指向 intent 权限；网关断开不影响 `qq` 通道投递（投递只走 HTTP）

---

## 模板

### GET /api/v1/templates
- **描述**: 服务端模板列表
- **关联 FR**: FR-014
- **权限**: `template.read` 或 `template.manage`

### POST /api/v1/templates
- **描述**: 创建模板（平台管理员）
- **关联 FR**: FR-014
- **权限**: `template.read` 或 `template.manage`

### DELETE /api/v1/templates/:id
- **描述**: 删除模板。模板与实例为松关联（建实例时拷贝 startCommand），删除模板不影响已创建的实例。
- **关联 FR**: FR-064
- **权限**: `template.read` 或 `template.manage`
- **响应 200**: `{ "message": "已删除" }`
- **错误**: `400 INVALID_REQUEST`（ID 非法）、`500 INTERNAL_ERROR`

---

## 制品库

> 平台级共享资产，内容寻址（sha256）+ 类型分区存储，统一由平台管理员管理。物理文件位于数据根 `var/artifacts/<type>/<sha256[:2]>/<sha256><ext>`。参见 ADR-011。
> 权限：以下接口均要求平台管理员。

### GET /api/v1/assets
- **描述**: 列出资产，可按类型筛选、分页
- **关联 FR**: FR-045
- **权限**: `node.manage` 或 `node.read`
- **Query**: `?type=core&page=1&pageSize=20`
  - `type`: 可选，`core|plugin|image|video|archive|blob`，非法值返回 400 `INVALID_TYPE`
- **响应 200**:
```json
{
  "items": [
    {
      "id": 1, "type": "core", "name": "paper-1.20.4", "version": "435",
      "filename": "paper.jar",
      "sha256": "<64hex>", "md5": "<32hex>", "size": 48234123,
      "contentType": "application/java-archive", "sourceUrl": "",
      "metadata": "", "storageState": "hot", "storageBackend": "local",
      "refCount": 0, "relPath": "var/artifacts/core/ab/<sha256>.jar",
      "createdAt": "2026-06-19T00:00:00Z", "lastUsedAt": "2026-06-19T00:00:00Z"
    }
  ],
  "total": 1, "page": 1, "pageSize": 20
}
```

### GET /api/v1/assets/:id
- **描述**: 资产详情
- **关联 FR**: FR-045
- **权限**: `node.manage` 或 `node.read`
- **响应**: 单个资产对象（字段同上）；不存在返回 404 `NOT_FOUND`

### POST /api/v1/assets
- **描述**: 入库一个资产——multipart 上传 **或** 从本地路径登记。入库即算 sha256+md5；同 `(type, sha256)` 去重复用并刷新 `last_used_at`；提供期望校验和则比对，不符拒收。
- **关联 FR**: FR-045
- **权限**: `node.manage` 或 `node.read`
- **方式 A（multipart 上传）** `Content-Type: multipart/form-data`：
  - `file`（必填，文件）、`type`（必填）
  - 可选：`name`、`version`、`contentType`、`sourceUrl`、`metadata`(JSON 字符串)、`expectedSha256`、`expectedMd5`
- **方式 B（从本地路径登记）** `Content-Type: application/json`：
```json
{ "type": "core", "path": "/abs/or/rel/path/to/paper.jar",
  "name": "paper-1.20.4", "version": "435", "filename": "paper.jar",
  "expectedSha256": "<64hex>" }
```
- **响应 201**: 新建或复用的资产对象
- **错误**:
  - 400 `INVALID_REQUEST`（缺 type 或既无 file 也无 path）
  - 400 `INVALID_TYPE`（类型非法）
  - 422 `CHECKSUM_MISMATCH`（期望校验和与实际不符）
  - 500 `INGEST_FAILED`

### DELETE /api/v1/assets/:id
- **描述**: 删除资产；被引用（`refCount>0`）时拒绝。`client-updater-core` 内置归档或被频道选定时同样拒绝删除，避免楔子首次/下次启动拉不到 updater-core
- **关联 FR**: FR-045 / FR-259
- **权限**: `node.manage` 或 `node.read`
- **错误**: 404 `NOT_FOUND`；409 `ASSET_IN_USE`（附当前引用数；`client-updater-core` 内置或被频道选定时也返回该错误）

> 备注：内部「下载入库」（download → store）能力已实现于服务层（`AssetService.IngestFromURL`），供 FR-034 建服取核心时复用，暂未单独暴露为公开 endpoint。

## 服务端制品版本目录（FR-596～598）

> 以下端点要求平台管理员权限，只接受已有本地 core/plugin 资产，不接受远程地址或实例路径。逻辑版本以类型、包键、来源键、版本和 SHA-256 摘要锁定。

### GET /api/v1/artifact-catalog
- **查询**：`type=core|plugin`、`keyword`、`state=pending|registered|unavailable`、`page`、`pageSize`
- **响应**：`{ items: Entry[], total, page, pageSize }`

### POST /api/v1/artifact-catalog
- **请求**：`{ assetId, type, packageKey, sourceKey, version, sha256 }`
- **语义**：同身份同摘要幂等；同身份不同摘要返回 `409 VERSION_CONFLICT`；资产类型、可用性或摘要不符返回相应 `4xx`。
- **审计**：记录登记结果、幂等命中或冲突，不记录文件内容和凭据。

### GET /api/v1/artifact-catalog/assets/:id
- **响应**：资产的已登记版本和使用关系；资产不存在返回 `404`。

### POST /api/v1/artifact-catalog/versions/:id/distribute

FR-597。平台管理员选择目录版本编号，提交 `{nodeId:number}`。面板经 Worker 反向隧道将该版本分发到节点缓存，返回 `200 {nodeId:number,versionId:number,size:number,sha256:string}`。应逐项核对回执。此操作不写实例目录，不会安装或启用插件。运行中的插件名称、版本和启用状态另查 `GET /api/v1/instances/:id/plugins/runtime`。

请求无效返回 400，非平台管理员返回 403，版本或节点缺失返回 404，节点不支持、资产不可用或摘要不符返回 422，传输失败返回 502，节点离线返回 503。回执丢失后先核对缓存，禁止以超时推断节点一定未写入。

### DELETE /api/v1/assets/:id
- **补充语义**：存在服务端制品目录引用时返回 `409 ASSET_IN_USE`，错误原因标识为 `CATALOG_VERSION`。

---

## 世界与插件持久数据备份（FR-606）

> 备份要求实例已停止、路径通过 Worker 安全校验，并使用专用 S3/RustFS 渠道。恢复接口属于后续独立功能。

### GET /api/v1/instances/:id/world-backups/policy
- **权限**：`backup.read` 或 `backup.write`
- **响应**：策略、修订、下次执行、最近成功摘要；不返回密码值。

### PUT /api/v1/instances/:id/world-backups/policy
- **权限**：`backup.write`
- **请求**：`revision`、`enabled`、`storageId`、`worldDirs`、`pluginDirs`、`passwordEnv`、`intervalMinutes`、`keepLast`、`confirmRetention`
- **语义**：乐观修订校验；路径/渠道/密码引用非法或保留策略未确认时拒绝。

### POST /api/v1/instances/:id/world-backups/runs
- **权限**：`backup.write`
- **响应**：202 `{ runId, taskId }`
- **语义**：手动提交异步备份；实例运行、状态未知、节点不支持或已有在途操作时不产生副作用并返回结构化错误。

### GET /api/v1/instances/:id/world-backups/runs
- **权限**：`backup.read` 或 `backup.write`
- **查询**：`page`、`pageSize`
- **响应**：运行记录、快照摘要、文件/逻辑/新增字节、保留结果和错误码；密码和仓库凭据不返回。

---

## 运行时与制品全局页（FR-082 / FR-301）

> 聚合端点，给「运行时与制品」全局页一次性提供 JDK 矩阵 + 引用关系 + 制品占用/去重/冷热统计；
> FR-301 起 overview 加性携带**JDK 与历史扩展登记矩阵**（`node_jdks` + `node_runtimes` 读侧拼装）与每节点/整体上次同步时间；`node_runtimes` 只保留历史资产展示，不参与当前 Worker 运行时或 Bot 执行。
> 另有 `refresh` 强制全节点库存同步。跨现有表（`nodes`/`node_jdks`/`node_runtimes`/`instances`/`assets`）聚合。
> 权限：平台管理员。删除受引用项仍走各自端点（JDK：`DELETE /nodes/:id/jdks/:jid`；制品：`DELETE /assets/:id`），本组端点只展示引用。

### GET /api/v1/runtime-assets/overview
- **描述**: 跨节点 JDK 矩阵（每项含引用实例清单）+ 制品按类型分组（每组含占用/去重/冷热统计）+ 两区汇总；FR-301 加性扩展 `runtimes` / `runtimeSyncs` / `syncedAt`；FR-349 加性扩展 `artifactChannels:[{id,name,type}]`、组/汇总 `lostCount`，资产行包含 `storageChannelId` 与 `storageState=lost`
- **关联 FR**: FR-082（聚合 FR-033 JDK 绑定语义 + FR-045 制品库元数据）/ FR-301（多运行时矩阵 + 同步时间）/ FR-349（存储位置与失效状态可视化）
- **引用解析**:
  - JDK 引用由实例绑定真实推导：`instances.jdk_id`（直接绑定，`binding=direct`）或 `instances.java_major_version`（按 Java 大版本绑定，解析到同节点同大版本中 id 最大者，`binding=major`）；跨节点不串台
  - 制品当前不持久化「实例↔制品」连接（FR-045 消费侧 `ref_count` 为占位，见 ADR-011），故制品区给「按类型」占用/去重/冷热 + 既有 `refCount`，不臆造实例连接
  - `client-file` 制品沿用 `metadata` JSON 暴露客户端相对路径/codec（如 `path`、`targetPath`、`codec`），前端据此展示 OTA 文件来源
  - `runtimes` 运行时矩阵（FR-301）：`type=jdk` 行来自 `node_jdks`（`name`=厂商，含引用实例）；历史扩展类型来自 `node_runtimes`——当前无「实例↔非 JDK 运行时」引用消费者，`instances` 恒空 / `refCount` 恒 0（不臆造），且这些历史行不参与当前 Worker/Bot 运行
  - `runtimeSyncs` 每节点上次库存同步状态（源自 `nodes.runtime_synced_at`，JDK `syncFromWorker` 成功即刷新；`syncedAt=null`=从未同步）；顶层 `syncedAt` = 各节点最大值
- **权限**: 平台管理员；未登录返回 401，普通成员返回 403，均不返回聚合数据
- **响应 200**:
```json
{
  "jdks": [
    {
      "id": 10, "nodeId": 1, "nodeName": "node-a", "nodeOnline": true,
      "vendor": "Temurin", "majorVersion": 21, "version": "21.0.4", "arch": "x64",
      "path": "/opt/jdks/temurin-21", "managed": true,
      "instances": [
        { "id": 100, "uuid": "<uuid>", "name": "paper-1", "status": "RUNNING", "binding": "direct" },
        { "id": 101, "uuid": "<uuid>", "name": "lobby-proxy", "status": "STOPPED", "binding": "major" }
      ],
      "refCount": 1
    }
  ],
  "jdkSummary": { "nodeCount": 1, "jdkCount": 1, "referencedJdk": 1, "instanceRefs": 1 },
  "assets": [
    {
      "type": "core",
      "items": [ { "id": 1, "type": "core", "name": "paper-1.20.4", "sha256": "<64hex>", "size": 48234123, "refCount": 0, "storageState": "hot", "...": "（字段同 GET /assets 单条）" } ],
      "count": 1, "totalSize": 48234123, "referencedCount": 0,
      "hotCount": 1, "archivedCount": 0, "externalCount": 0
    }
  ],
  "assetSummary": { "assetCount": 1, "totalSize": 48234123, "referencedCount": 0, "hotCount": 1, "archivedCount": 0, "externalCount": 0 },
  "runtimes": [
    { "id": 10, "nodeId": 1, "nodeName": "node-a", "nodeOnline": true, "type": "jdk",
      "name": "Temurin", "majorVersion": 21, "version": "21.0.4", "arch": "x64",
      "path": "/opt/jdks/temurin-21", "managed": true,
      "instances": [ { "id": 100, "uuid": "<uuid>", "name": "paper-1", "status": "RUNNING", "binding": "direct" } ],
      "refCount": 1 },
    { "id": 3, "nodeId": 1, "nodeName": "node-a", "nodeOnline": true, "type": "<历史扩展类型>",
      "name": "<历史登记>", "majorVersion": 0, "version": "<历史值>", "arch": "x64",
      "path": "<历史路径>", "managed": false, "instances": [], "refCount": 0 }
  ],
  "runtimeSyncs": [ { "nodeId": 1, "nodeName": "node-a", "online": true, "syncedAt": "2026-07-12T10:00:00Z" } ],
  "syncedAt": "2026-07-12T10:00:00Z"
}
```
- **错误**: 401（未登录）；403（已登录但非平台管理员）；500 `INTERNAL_ERROR`

### POST /api/v1/runtime-assets/refresh
- **描述**: 强制全节点库存 `syncFromWorker`（FR-301 手动刷新）。逐节点执行 JDK 库存同步（成功即前移该节点 `runtime_synced_at`）；**失败容忍**——单节点同步失败（离线/RPC 失败）不阻断整体，结果逐节点回报 `ok`/`error`，DB 旧数据保留（前端显旧数据 + 提示失败节点）。`node_runtimes` 无 Worker 侧清单可同步，仅作为历史登记只读来源，不代表当前 Bot 或 Worker 运行时。
- **关联 FR**: FR-301
- **权限**: 平台管理员；写审计 `runtime_assets.refresh`（detail 含 total/ok/failed）
- **请求体**: 无
- **响应 200**:
```json
{
  "results": [
    { "nodeId": 1, "nodeName": "node-a", "ok": true, "syncedAt": "2026-07-12T10:00:00Z" },
    { "nodeId": 2, "nodeName": "node-b", "ok": false, "error": "节点未连接", "syncedAt": null }
  ],
  "syncedAt": "2026-07-12T10:00:00Z"
}
```
- 说明：失败节点 `syncedAt` 保留旧时间戳（`null`=从未同步）；顶层 `syncedAt` = 本轮各节点最大值
- **错误**: 401（未登录）；403（非平台管理员）；500 `INTERNAL_ERROR`（同步器未装配/查库失败）

---

## 平台存储（FR-083）

> 对 Control Plane 侧数据根（ADR-010 FHS 布局）只读浏览 + 占用统计 + 制品归档冷热可见 + `cache/` 受控清理。
> 数据根是平台级资源（仅 CP 读写，见架构不变量），故全部端点限平台管理员。Worker 侧数据根（`var/servers`、`opt/jdks` 落各节点本机）按节点经实例文件管理浏览，不在此组范围。

### GET /api/v1/storage/overview
- **描述**: 按固定 FHS 布局统计各子目录占用（大小/文件数）+ 用途标注 + 跨 `assets` 表聚合制品库冷热分布（FR-045 `storage_state`）
- **关联 FR**: FR-083（聚合 FR-044 数据根布局 + FR-045 归档状态）
- **权限**: 平台管理员
- **统计目录**（固定顺序，缺失目录仍列出且 `exists=false`）: `bin`、`etc`、`opt/jdks`、`var/servers`、`var/log`、`var/artifacts`、`cache`（仅 `cache` 的 `clearable=true`）
- **响应 200**:
```json
{
  "base": "/abs/path/to/data",
  "dirs": [
    { "path": "bin", "label": "bin", "size": 0, "fileCount": 0, "exists": true, "clearable": false },
    { "path": "etc", "label": "etc", "size": 0, "fileCount": 0, "exists": true, "clearable": false },
    { "path": "opt/jdks", "label": "jdks", "size": 320000000, "fileCount": 240, "exists": true, "clearable": false },
    { "path": "var/servers", "label": "servers", "size": 1048576, "fileCount": 30, "exists": true, "clearable": false },
    { "path": "var/log", "label": "log", "size": 8192, "fileCount": 3, "exists": true, "clearable": false },
    { "path": "var/artifacts", "label": "artifacts", "size": 48234123, "fileCount": 12, "exists": true, "clearable": false },
    { "path": "cache", "label": "cache", "size": 4096, "fileCount": 2, "exists": true, "clearable": true }
  ],
  "totalSize": 369294987,
  "totalFiles": 287,
  "archive": { "hotCount": 3, "archivedCount": 1, "externalCount": 0, "hotSize": 48234123, "archivedSize": 2048, "externalSize": 0 }
}
```
- **错误**: 401/403（非平台管理员）；500 `INTERNAL_ERROR`

### GET /api/v1/storage/files
- **描述**: 列举数据根内某目录的直接子项（只读，目录在前再按名排序）。不读取文件内容
- **关联 FR**: FR-083
- **权限**: 平台管理员
- **Query**: `?path=var/artifacts`（相对数据根，以「/」分隔；空/省略表示数据根本身）
- **路径守卫**: `..` 折叠后经 `filepath.Rel` 二次校验，绝不逃出数据根；布局声明但未创建的目录返回空列表
- **响应 200**:
```json
[
  { "name": "core", "isDir": true, "size": 0, "modTime": 1719100000 },
  { "name": "index.json", "isDir": false, "size": 256, "modTime": 1719100001 }
]
```
- **错误**: 400 `INVALID_PATH`（路径越出数据根）；400 `NOT_A_DIR`（目标不是目录）；401/403；500 `INTERNAL_ERROR`

### POST /api/v1/storage/cache/clear
- **描述**: 清空 `cache/` 目录内容（受控清理，二次确认由前端强制）。仅删除 `cache/` 下直接子项、保留 `cache/` 本身，绝不触及其他目录
- **关联 FR**: FR-083（受控清理，FR-059 二次确认）
- **权限**: 平台管理员
- **响应 200**: `{ "removed": 2 }`（删除的条目数）
- **错误**: 401/403；500 `INTERNAL_ERROR`

---

## 数据库资源管理器（FR-084）

> 只读浏览 Control Plane 自身数据库（表清单 + 分页行数据）。严守「数据库仅 Control Plane 可读写」不变量：只执行元数据读取与 `SELECT`，无写入、导出、执行 SQL、删除或迁移端点；全部端点限平台管理员。

### GET /api/v1/db/tables
- **描述**: 列出 Control Plane 当前数据库全部表及行数；表名按稳定顺序返回
- **关联 FR**: FR-084
- **权限**: 平台管理员
- **响应 200**:
```json
{
  "tables": [
    { "name": "users", "rowCount": 3 },
    { "name": "instances", "rowCount": 12 }
  ]
}
```
- **错误**: 401（未登录）；403（已登录但非平台管理员）；500 `INTERNAL_ERROR`

### GET /api/v1/db/tables/:name/rows
- **描述**: 分页只读查询某表行数据，并返回列定义；敏感列在服务端脱敏后返回
- **关联 FR**: FR-084
- **权限**: 平台管理员
- **Query**:
  - `page`: 页码，从 1 起，默认 1
  - `pageSize`: 每页行数，默认 50，最大 200（越界钳制）
  - `sort`: 排序列名，必须命中该表列白名单；非法列忽略
  - `order`: `asc` / `desc`，默认 `asc`
  - `filterColumn` + `filterValue`: 简单过滤；列名必须命中列白名单，过滤值参数化绑定
- **脱敏规则**: 列名（不区分大小写）命中 `password`、`passwd`、`secret`、`token`、`node_secret`、`private_key`、`priv_key`、`sign_priv`、`salt`、`api_key`、`access_key`、`credential`、`pull_key`、`key_hash` 任一片段时，非空值替换为 `******`
- **响应 200**:
```json
{
  "table": "users",
  "columns": [
    { "name": "id", "type": "integer", "sensitive": false },
    { "name": "username", "type": "text", "sensitive": false },
    { "name": "password_hash", "type": "text", "sensitive": true }
  ],
  "rows": [
    { "id": 1, "username": "admin", "password_hash": "******" }
  ],
  "page": 1,
  "pageSize": 50,
  "total": 3
}
```
- **错误**: 401；403；404 `TABLE_NOT_FOUND`（表名不在白名单）；500 `INTERNAL_ERROR`

---

## 审计日志

### GET /api/v1/audit
- **描述**: 审计日志列表（平台管理员）
- **关联 FR**: FR-015, FR-172
- **权限**: `audit.read`
- **Query**: `?userId=xxx&action=instance.start&targetType=instance&from=2024-01-01T00:00:00Z&to=2024-12-31T23:59:59Z&page=1&pageSize=50`
- **参数说明**:
  - `from`/`to`: RFC3339 格式时间，按 created_at 筛选范围
  - `page`/`pageSize`: 传入任一分页参数时返回分页 envelope；`pageSize` 上限 200
  - `limit`: 仅旧数组模式兼容使用；新前端应使用 `page/pageSize`
  - `domain`/`verb`/`channel`（FR-580）: 业务通道维度。三个字段都是**独立可索引列**（不是 detail JSON 里的键），专为「按业务域回溯」而做；留空表示该维度不过滤（行为与既有完全一致）
    - `domain`: 业务域，如 `serverops`
    - `verb`: 业务动作名，如 `player.action`
    - `channel`: 下发入口，`human`（浏览器 JWT）/ `agent`（Agent Token）。**不靠 `userId` 推断**：Agent Token 调用时 userId 是签发者的，混在一起就再也分不开「这条是谁下的」
    - 非业务审计行（登录/改配置/启停实例）三列均为 NULL，选中任一业务维度后它们自然不参与匹配
- **响应**:
  - 分页模式：`{ "items": [AuditLogInfo], "total": 123, "page": 1, "pageSize": 50 }`
  - 旧数组模式：`AuditLogInfo[]`
  - `AuditLogInfo` 含 `failed`（bool，FR-321：失败操作也留痕；历史行零值=未失败）与 `error`（失败时响应 error body 截断，≤512 字符）
  - 含业务通道事实 `domain` / `verb` / `channel`（FR-580，仅业务下发相关行有值，其余缺省）。这三个字段回答「谁从哪条路往哪个域下了什么动作」；**不含 payload/output**——平台只记通道事实（ADR-106）

### GET /api/v1/audit/export
- **描述**: 按过滤条件导出审计日志 NDJSON（平台管理员）
- **关联 FR**: FR-172
- **权限**: `audit.read`
- **Query**: `?format=ndjson&userId=xxx&action=instance.start&targetType=instance&from=2024-01-01T00:00:00Z&to=2024-12-31T23:59:59Z`
- **参数说明**:
  - `format`: 当前仅支持 `ndjson`；传其它值返回 `400 UNSUPPORTED_FORMAT`
  - `page`、`pageSize`、`limit` 会被忽略，导出始终按过滤条件导出全量匹配记录
- **响应**: `application/x-ndjson`，服务端按批次流式写出，每行一条白名单 JSON
- **字段白名单**: `id`、`createdAt`、`userId`、`username`、`action`、`targetType`、`targetId`、`ip`
- **审计**: 导出行为写入 `audit.export`，detail 记录 `format`、过滤条件摘要与 `success/failure` 状态

---

## 任务中心与站内信（FR-183，见 ADR-040）

> 长耗时跨进程动作（首批：JDK 一键下载安装）改为异步任务：发起即返回 `taskId`，进度/日志/历史经心跳汇聚到 CP，完成发站内信。
> 任务/站内信按归属隔离：非平台管理员只见自己发起的任务、只读/操作自己的站内信；平台管理员可见全部任务。

### POST /api/v1/nodes/:id/jdks 与 PUT /api/v1/nodes/:id/jdks/:jid

平台管理员登记已有 JDK 或编辑登记信息。需填写厂商 `vendor`、正整数大版本 `majorVersion`、版本 `version`、架构 `arch` 和路径 `path`。同一节点的路径不能重复。手工登记为外部安装，编辑不能改变安装来源或更换托管目录。直接被实例引用的记录拒绝修改。卸载托管 JDK 须经在线 Worker 确认后才移除记录。

### POST /api/v1/nodes/:id/jdks/install（行为变更）
- JDK 镜像设置只接受不带查询参数的公网 HTTPS 443 基址。目录查询、厂商返回的归档地址和重定向都受 [Worker 取件策略](DEPLOY.md#制品下载范围) 约束。
- **描述**: 一键下载安装 JDK（**异步化**）。建任务 + 令 Worker 启动即返回，立即回执 `taskId`；进度/完成在任务中心与站内信查看。取代原「同步阻塞最长 20min 返回 JDK 记录」。
- **关联 FR**: FR-072, FR-183, FR-178
- **权限**: 平台管理员
- **请求体**: `{ "vendor": "Temurin", "majorVersion": 21, "arch": "x64", "version": "21.0.4" }`
  - `version` 可选（FR-178）：非空时 Worker 经 foojay 按具体版本解析下载源；为空取该大版本最新 GA。
- **响应**: `202 Accepted` `{ "taskId": "<uuid>", "task": { ...Task } }`（新受理）；**幂等复用**（FR-570）：同节点同参数的安装任务已在途时**不新建任务也不报错**，返回 `200 OK` 同形响应并带 `"reused": true`——202 与 200 区分「真受理了新任务」与「复用在跑任务」，前端据此显示不同文案
- **错误码**: `503 NODE_OFFLINE`（节点未连接，不建悬挂任务）；`404 NOT_FOUND`（节点不存在）；`409 TASK_EXCLUSIVE_BUSY`（FR-570 单在途：同节点**异参**同类重型任务在途，响应带 `existingTask` 占用者对象，前端可展示「是谁在占着」并跳转任务中心）；`502 INSTALL_FAILED`（下发 Worker 失败，任务已置 failed）

### POST /api/v1/nodes/:id/jdks/probe（FR-228）
- **描述**: 探测节点上某路径（JDK home 目录或 java 可执行文件）的 JDK 信息，供「登记已有」自动填厂商/版本/架构（免手填）。Worker 归一路径后跑 `java -XshowSettings:properties -version` 解析。
- **关联 FR**: FR-228（增强 FR-178/033）
- **权限**: 平台管理员
- **请求体**: `{ "path": "/opt/jdks/temurin-21" }`（或指向 `.../bin/java`）
- **响应**: `{ "valid": true, "vendor": "Temurin", "majorVersion": 21, "version": "21.0.4+9", "arch": "x64", "javaHome": "/opt/jdks/temurin-21" }`；非 JDK → `{ "valid": false, "error": "未找到 bin/java 或无法读取版本…" }`（HTTP 200，valid=false 不作 5xx）
- **错误码**: `503 NODE_OFFLINE`；`404 NOT_FOUND`（节点不存在）；`400 INVALID_REQUEST`（缺 path）

### DELETE /api/v1/nodes/:id/jdks/:jid（FR-228 细化）
- **描述**: 删除已登记 JDK。**按来源区分文件处置**：`managed=true`（平台下载托管）删记录 + 移除 Worker 上的文件（前端要求二次输入「厂商 主版本」确认）；`managed=false`（外部登记）**仅删记录、不动磁盘文件**（外部 JDK 由用户自管）。被实例引用时拒绝。
- **关联 FR**: FR-036 / FR-072 / FR-228
- **权限**: 平台管理员
- **响应**: `{ "message": "已删除" }`
- **错误码**: `409 JDK_IN_USE`（被实例占用，附 `instances`）；`404 NOT_FOUND`

### 节点运行时管理（FR-178）

> 节点级运行时面板后端：制品缓存（性能优化，真·节点级）、JDK 版本目录（foojay）、目录浏览。
> 全部经 gRPC 委托 Worker（CP 不直接读节点 FS），仅平台管理员；缓存破坏性操作写审计。

#### GET /api/v1/nodes/:id/artifact-cache
- **描述**: 列出节点本地制品缓存项 + 总占用 + 当前容量上限。`name`/`version` 缺失时 CP 用全局制品库（asset 表）按 sha256 补全。
- **关联 FR**: FR-178
- **权限**: 平台管理员
- **响应**: `{ "items": [{ "sha256", "name", "type", "version", "size", "cachedAt", "lastUsedAt" }], "totalBytes": 0, "capBytes": 0 }`（`capBytes=0` 表示不限；时间为 Unix 秒）
- **错误码**: `503 NODE_OFFLINE`；`404 NOT_FOUND`；`502 WORKER_ERROR`

#### DELETE /api/v1/nodes/:id/artifact-cache/:sha256
- **描述**: 逐项清除指定 sha256 的缓存（幂等）。写审计 `node.artifact_cache.evict`。
- **关联 FR**: FR-178
- **权限**: 平台管理员
- **响应**: `{ "message": "已清除" }`

#### POST /api/v1/nodes/:id/artifact-cache/clear
- **描述**: 清空节点全部制品缓存。写审计 `node.artifact_cache.clear`。
- **关联 FR**: FR-178
- **权限**: 平台管理员
- **响应**: `{ "removed": 3 }`

#### PUT /api/v1/nodes/:id/artifact-cache/cap
- **描述**: 设置缓存容量上限（字节，0=不限）。设定后即按新上限触发一次 LRU（`lastUsedAt` 升序）淘汰。写审计 `node.artifact_cache.set_cap`。
- **关联 FR**: FR-178
- **权限**: 平台管理员
- 请求体必须显式指定 `capBytes`，单位为字节。例如 `{"capBytes": 1073741824}`。零表示不限，缺失、空值、负数或非整数返回 400。
- **响应**: `{ "capBytes": 1073741824, "totalBytes": 0 }`
- **错误码**: `400 INVALID_REQUEST`（上限为负）；`503 NODE_OFFLINE`

#### GET /api/v1/nodes/:id/jdk/catalog?vendor=&major=&arch=
- **描述**: 经 CP 代理 foojay disco 查询某发行版可选的具体 JDK 版本（喂前端版本选择器）。统一出站代理、避前端跨域。
- **关联 FR**: FR-178
- **权限**: 平台管理员
- **Query**: `vendor`（必填，如 Temurin/Liberica/Microsoft/Semeru/GraalVM…）；`major`（可选大版本）；`arch`（可选，x64/aarch64）
- **响应**: `[{ "distribution", "majorVersion", "javaVersion", "archiveType", "latest" }]`
- **错误码**: `400 INVALID_REQUEST`（缺 vendor）；`502 WORKER_ERROR`（foojay 不可达，前端降级为手填版本）

#### GET /api/v1/nodes/:id/browse?path=
- **描述**: 只读列出节点上某绝对路径下的子目录（JDK 路径登记目录选择器）。`path` 为空时返回起点（Windows 盘符 / Unix 根）；只列目录、防穿越。FR-373：`dirs[]` 加性含 `modeOctal`/`modeString`/`readable`/`writable`/`owner`/`group`；目录本身不可读时返回业务错误（中文诊断），不空列表冒充。
- **关联 FR**: FR-178 / FR-373
- **权限**: 平台管理员
- **响应**: `{ "path": "/opt", "parent": "/", "dirs": [{ "name": "jdks", "path": "/opt/jdks", "readable": true, "writable": true, "modeOctal?": "0755" }] }`
- **错误码**: `503 NODE_OFFLINE`；`502 WORKER_ERROR`（路径不可访问/非目录/相对路径/无权限）

#### POST /api/v1/nodes/:id/fs/check-access
- **描述**: 节点绝对路径权限探测（导入/选目录场景，FR-373）
- **权限**: 平台管理员
- **请求**: `{ "path": "/home/user/server" }`
- **响应**: 同实例 `check-access` 形状

#### POST /api/v1/nodes/:id/fs/chmod
- **描述**: 节点绝对路径单 path 非递归 chmod（FR-373）；语义同实例 chmod
- **权限**: 平台管理员
- **请求**: `{ "path": "/home/user/server", "mode?": "0755" }`
- **审计**: `node.fs.chmod`

### 节点运行时库（FR-298）

> 仅提供 JDK 查询、扫描、探测、登记与删除。旧版 Node.js 安装、包管理器和全局包端点已退役，节点不会执行 npm。跨节点资产页的历史登记只读。

#### GET /api/v1/nodes/:id/runtimes
- **描述**: 统一 Runtime 视图。JDK 部分复用 JDK List 的 `syncFromWorker` 容忍语义（同步失败仍回 DB 数据）；排序 type 升序（jdk 在前）→ major 降序。
- **关联 FR**: FR-298
- **权限**: 平台管理员
- **响应**: `[{ "id", "nodeId", "type": "jdk", "name": "Temurin", "majorVersion", "version", "arch", "path", "managed", "createdAt" }]`（`id` 按 `type` 归属各承载表，增删须带 type）
- **错误码**: `404 NOT_FOUND`（节点不存在）

#### POST /api/v1/nodes/:id/runtimes/scan
- **描述**: 代理 Worker `ScanRuntimes` 扫描常见安装路径回候选列表。Worker 侧托管根下候选标 `alreadyRegistered`，CP 再按 DB 已登记 (type,path) 补标（重复扫描已入库项即标出）。路径不存在/探测失败静默跳过。
- **关联 FR**: FR-298
- **权限**: 平台管理员
- **请求体**: `{ "types": ["jdk"] }`（可空/省略 = 全部可扫描类型）
- **响应**: `{ "candidates": [{ "type", "vendor", "version", "majorVersion", "arch", "path", "alreadyRegistered" }] }`
- **审计**: `node.runtime.scan`（detail 含 types 与候选数）
- **错误码**: `422 BUSINESS_ERROR`（未知扫描类型）；`503 NODE_OFFLINE`；`404 NOT_FOUND`；`502 WORKER_ERROR`

#### POST /api/v1/nodes/:id/runtimes/probe
- **描述**: 由 Worker 读取 JDK 目录或 Java 可执行文件的版本信息。探测失败返回 `200 { valid: false, error }`，不等于节点失联。
- **关联 FR**: FR-572
- **权限**: 平台管理员
- **请求体**: `{ "type": "jdk", "path": "/opt/my-runtime" }`（`type`/`path` 去空白后必填）
- **响应**: `200 { "valid": true, "candidate": { "type", "vendor", "version", "majorVersion", "arch", "path", "alreadyRegistered" } }` 或 `200 { "valid": false, "error": "<失败原因>" }`
- **审计**: `node.runtime.probe`（detail 含 nodeId/type/path/valid）
- **错误码**: `400 INVALID_REQUEST`（缺 type/path）；`404 NOT_FOUND`；`503 NODE_OFFLINE`；`502 WORKER_ERROR`

#### POST /api/v1/nodes/:id/runtimes
- **描述**: 登记 JDK，沿用 `node_jdks` 写入链路。
- **关联 FR**: FR-298
- **权限**: 平台管理员
- **请求体**: `{ "type": "jdk", "vendor": "Temurin", "majorVersion": 21, "version": "21.0.4", "arch": "x64", "path": "/opt/jdks/temurin-21", "managed": false }`
- **响应**: `201 Created` 统一视图行（同 GET 元素结构）
- **审计**: `node.runtime.register`
- **错误码**: `422 BUSINESS_ERROR`（未知类型 / 同 node+type+path 重复登记 / JDK 缺 vendor 或 majorVersion）；`404 NOT_FOUND`；`400 INVALID_REQUEST`

#### DELETE /api/v1/nodes/:id/runtimes/:rid?type=
- **描述**: 仅接受 `type=jdk`，沿用 JDK 占用守卫与托管目录删除语义。
- **关联 FR**: FR-298
- **权限**: 平台管理员
- **响应**: `{ "message": "已删除" }`
- **审计**: `node.runtime.delete`
- **错误码**: `400 INVALID_REQUEST`（缺 type）；`409 JDK_IN_USE`（jdk 被实例占用，附 `instances`）；`404 NOT_FOUND`；`422 BUSINESS_ERROR`（未知类型）；`502 WORKER_ERROR`（托管删除下发失败/被拒）

### 节点出站代理（FR-185，见 ADR-043）

> 节点级出站代理：继承平台全局默认（设置面板配，见「平台设置」network 键）或为本节点自定义。
> 真相源 = CP DB；设置经心跳下发到 Worker，节点运行时重建出站 client（免改 worker.yml/重启）。
> 含凭据的代理 URL 在响应中一律脱敏（仅 `scheme://host:port`）。仅平台管理员；设置写审计。

#### GET /api/v1/nodes/:id/proxy
- **描述**: 查看节点出站代理配置（脱敏），含当前生效值与全局默认值。
- **关联 FR**: FR-185
- **权限**: 平台管理员
- **响应**: `{ "mode": "inherit"|"custom", "url": "<脱敏，仅 custom>", "noProxy": "<仅 custom>", "effectiveUrl": "<脱敏；custom→节点值，inherit→全局默认>", "effectiveNoProxy": "", "globalDefaultUrl": "<脱敏>", "online": true }`
  - `online=false` 时前端标注「待下发」（下次心跳上线后生效）。
- **错误码**: `404 NOT_FOUND`（节点不存在）

#### PATCH /api/v1/nodes/:id/proxy
- **描述**: 设置节点继承全局/自定义代理。`mode=custom` 时 `url` 必填且须为合法代理地址（http/https/socks5，复用 httpclient 校验）；`mode=inherit` 时清空自定义字段、改用全局默认。生效经心跳下发到 Worker。写审计 `node.proxy.set`（仅记录 mode，不记录敏感 URL）。
- **关联 FR**: FR-185
- **权限**: 平台管理员
- 自定义代理的请求示例为 `{"mode":"custom","url":"https://proxy.example.com:8443","noProxy":"localhost"}`。如果仅修改免代理列表，可设置 `keepUrl: true` 并传现有的脱敏地址。服务端核对通过后只写 `noProxy`，地址已变化时返回 422。切回 `inherit` 时不能同时要求保留地址。
- **响应**: 同 `GET`（脱敏视图）
- **错误码**: `404 NOT_FOUND`（节点不存在）；`422 BUSINESS_ERROR`（mode 非法 / custom 缺地址 / 代理地址非法）

### GET /api/v1/tasks
- **实例任务** `instanceId` 精确筛选关联实例，须为正整数。与 `activeFirst=1` 一起使用时，先列出 `pending` 和 `running`，再列出终态任务。每部分均按创建时间和 ID 倒序排列。`limit=1` 可查询详情页任务摘要。原有归属限制和令牌作用域仍生效。
- **描述**: 任务列表（`created_at DESC, id DESC` 倒序）分页信封。非平台管理员只见自己发起的（`total` 同口径），平台管理员见全部。
- **关联 FR**: FR-183 / FR-227（筛选）/ FR-337（分页信封，**破坏性**：裸数组 → 信封）
- **权限**: 所有认证用户（归属隔离）
- **Query**: 分页 `?limit=100&offset=0`（`limit` 缺省 100、钳制 [1,500]；`offset` 缺省 0、负值归 0）；筛选（FR-227）`?kind=&state=&nodeId=&keyword=&since=&until=`（`since`/`until` 为 RFC3339；`keyword` 模糊匹配标题/详情）。非法整数/时间沿既有行为忽略该项取缺省
- **响应**: `{ "items": [{ id, taskId, nodeId, instanceId, kind, state, progress, title, detail, error, result, cancelRequested, createdBy, createdAt, updatedAt }], "total": 342, "limit": 100, "offset": 0 }`
  - `items[]` 元素字段与原裸数组元素完全一致，仅外层包裹信封（FR-337）
  - `total`: 同筛选 + 同归属隔离口径的命中总数；`limit`/`offset` 回显钳制后的实际生效值
  - `state`: `pending` / `running` / `succeeded` / `failed` / `canceled`；`progress`: 0~100
  - `cancelRequested`: 已请求强制停止但 Worker 尚未确认中断（在线 running 取消时为 true，前端显「取消中」，FR-227）

### GET /api/v1/tasks/:taskId
- **描述**: 单个任务详情（含滚动日志）。越权或不存在返回 404（不泄露存在性）。
- **关联 FR**: FR-183
- **权限**: 所有认证用户（仅自己发起的；平台管理员不限）
- **响应**: `{ "task": { ...Task }, "logs": [{ id, taskId, seq, line, ts }] }`

### POST /api/v1/tasks/:taskId/cancel
- **描述**: 强制停止任务（FR-227）。**Worker 任务真中断**：pending（Worker 未起）或节点离线 → 直接置 `canceled`；running 在线 → 置 `cancelRequested=true`，经心跳 `HeartbeatResponse.cancel_task_ids` 下发，Worker 取消执行 context（中断下载 + 清理临时文件）后回报 `canceled` 终态。**CP 本地制品迁移任务**（FR-348，`kind=artifact_migrate/nodeId=0`）直接置 `canceled`，迁移循环在处理下一条制品前读取任务状态并退出，不再触碰后续制品
- **关联 FR**: FR-227, FR-348
- **权限**: 需要 `task.read` 和 `task.manage`。非管理员只能操作本人任务，令牌受实例和节点范围限制。越权或不存在返回 404
- **错误**: 已结束返回 409 `ALREADY_TERMINAL`。审批执行和 GitOps 交付必须由所属流程控制，返回 409 `WORKFLOW_TASK`
- **响应**: `{ "message": "已请求停止" }`

### GET /api/v1/notifications
- **描述**: 当前用户的站内信列表（倒序）。
- **关联 FR**: FR-183
- **权限**: `notification.read`（仅自己的）
- **Query**: `?unread=true&limit=50`（`unread=true` 仅未读）
- **响应**: `[{ id, userId, level, title, body, taskId, readAt, createdAt }]`
  - `level`: `info` / `success` / `warning` / `error`；`readAt` 缺省=未读

### GET /api/v1/notifications/unread-count
- **描述**: 当前用户未读站内信数量（用于角标）。
- **关联 FR**: FR-183
- **权限**: `notification.read`
- **响应**: `{ "unread": 3 }`

### POST /api/v1/notifications/:id/read
- **描述**: 标记一条站内信为已读（已读幂等返回成功）。
- **关联 FR**: FR-183
- **权限**: `notification.read`（仅自己的）
- **错误码**: `404 NOT_FOUND`（不存在或非本人）

### POST /api/v1/notifications/read-all
- **描述**: 标记当前用户全部未读站内信为已读。
- **关联 FR**: FR-183
- **权限**: `notification.read`
- **响应**: `{ "updated": 5 }`

## 消息与任务

登录后通过人类会话访问。控制面按权限、目标组、申请人及审批资格裁剪数据。汇总失败返回 503，客户端显示状态未知。摘要与列表不提供原始日志、命令、路径、冻结参数或凭据。

| 接口 | 行为 |
|---|---|
| GET `/api/v1/inbox` | 默认 `view=summary`，返回 `pending`、`urgent`、`active`、`incidents`、`healthKnown`、可选提醒标识 `signal` 和个人 `preferences`。摘要不含明细 |
| GET `/api/v1/inbox?view=todo` | 也可选 `active`、`all`、`unread`、`updates`、`archive`、`pipelines`。可按 `environment`、`instance`、`priority`、`kind`、`key` 过滤。返回总数和可选条目，页码从 1 起，默认每页 30，最多 100 |
| POST `/api/v1/inbox/mark` | 单个 `{key,version,archived}`，版本不符、不可见或归档待办时返回 409，成功返回 204 |
| POST `/api/v1/inbox/batch` | 同结构数组，每批 1 至 100 项，事务提交 |
| POST `/api/v1/inbox/preferences` | `{muteTasks,muteSuccess,muteAlerts,quietUntil}`，截止时间为 RFC3339 或空，最长 24 小时。仅影响普通动态预览 |

审批与交付沿用现有接口。状态改变后，管理台刷新待办、任务和批次。审批页展示原有交付范围、制品锁与重启提示。

## 统一通知中心（原始记录）

> 站内信按收件人查询，告警为运维事件。新阅读操作只影响当前用户。团队认领、恢复与阅读分开处理。

### GET /api/v1/notifications/feed
- **描述**: 统一通知流分页列表（站内信 + 告警合并，按发生时间倒序）。
- **关联 FR**: FR-216
- **权限**: 站内信需要 `notification.read`，告警需要 `alert.read` 或 `alert.manage` 并按目标范围过滤
- **Query**: `?source=message|alert`（空=全部）、`unread=true`（仅未读）、`keyword=`（标题/正文模糊）、`page=1`、`pageSize=50`
- **响应**: `{ "items": [{ source, id, level, title, body, read, createdAt, taskId?, triggerType?, acknowledged?, resolved? }], "total": 12 }`
  - `source`: `message`（站内信）/ `alert`（告警事件）；`level`: `info`/`success`/`warning`/`error`（统一枚举）
  - `taskId` 仅 message；`triggerType`/`acknowledged`/`resolved` 仅 alert
  - `total` = 两源命中数之和（两源不重叠，不去重）

### GET /api/v1/notifications/feed/unread-count
- **描述**: 统一未读数（当前用户未读站内信 + 本人未读告警），供原始记录使用。
- **关联 FR**: FR-216
- **权限**: 按各来源的读取权限与目标范围过滤
- **响应**: `{ "unread": 5 }`

### POST /api/v1/notifications/feed/read-all
- **描述**: 全部标记已读（当前用户站内信 + 本人可读告警）。
- **关联 FR**: FR-216
- **权限**: 按各来源的读取权限与目标范围过滤
- **响应**: `{ "updated": 7 }`

### POST /api/v1/notifications/feed/:source/:id/read
- **描述**: 标记单条通知为已读。`:source` = `message`（下推站内信，按本人归属）/ `alert`（下推告警，按本人）。
- **关联 FR**: FR-216
- **权限**: 按各来源的读取权限与目标范围过滤（message 仅本人）
- **响应**: `{ "message": "已标记已读" }`
- **错误码**: `400 INVALID_REQUEST`（source 非法）；`404 NOT_FOUND`（message 不存在或非本人）

---

## 日志中心（FR-049 / FR-403）

> **按日志来源分流**：只有实例日志进入 Worker 受管 VictoriaLogs，经 `/logs/federation` 提供检索、分析、导出和实例原生尾流；节点 Worker 与平台 CP 自身日志使用各自的普通轮转文件。
> 平台文件窗口走 `GET /api/v1/diagnostics/log`，节点文件窗口走 `GET /api/v1/nodes/:id/diagnostics/log`，两者均不接入 VL。
> `/logs` 页面把三类来源放在同一工作台中，但文件模式只筛选已加载的有限窗口，不提供全历史检索、精确总量、游标分页或联邦导出。
> **CP `logs` 表已废弃（2026-10-29）**：`GET /api/v1/logs`、`/logs/export`、`/logs/legacy`、`/logs/cutover` 全部下线（一律 404）。这里的下线指 API，不是前端 `/logs` 页面。

### ~~GET /api/v1/logs~~（已下线 2026-10-29）

> **端点已随 CP `logs` 表删除而移除，现返回 404。**
> 实例日志请用 `GET /api/v1/logs/federation`（游标分页，`range=all` 跨全时段）；
> 平台日志请用 `GET /api/v1/diagnostics/log`（文件尾部，无分页、无总数）。
> 下方历史文档仅存作演进参考，**不要按它接入**。

- **描述（历史）**: 分页查询日志；默认进入节点/实例视图。页码模式供日志中心任意跳页；游标模式供实例控制台稳定地向更早日志回溯。
- **关联 FR**: FR-049, FR-050, FR-403, FR-419
- **权限**: 所有认证用户可查节点/实例视图。平台管理员可另查平台或全部视图；组成员/组管理员仅见有权实例日志，平台和全部视图均返回 `403 FORBIDDEN`，节点 Worker 日志不对其开放。
- **Query**: `?view=node_instance&level=error&instanceId=12&nodeId=3&keyword=NPE&from=2026-01-01T00:00:00Z&to=2026-12-31T23:59:59Z&page=1&pageSize=50`
- **参数说明**:
  - `view`: `platform`（仅 `control_plane`，仅平台管理员）/ `node_instance`（默认，聚合 `worker` 与 `instance`）/ `all`（全部来源，仅平台管理员）
  - `source`: `instance` / `control_plane` / `worker`；仅在平台管理员的 `view=all` 时生效
  - `level`: `debug` / `info` / `warn` / `error`
  - **页码模式（默认）**：不传 `limit`/`cursor` 时使用 `page`/`pageSize`，响应保留 `total/page/pageSize`，现有日志中心调用行为不变。
  - **游标模式（FR-419）**：传 `limit`（默认 200、最大 500）或 `cursor` 时启用；`cursor` 是上页返回的 `<RFC3339Nano>_<id>`，省略表示从最新开始。响应为 `{items,nextCursor,limit}`，`nextCursor=null` 表示已到最早。排序和续页条件均为 `time DESC,id DESC` / `(time,id)<cursor`，避免新日志插入时 OFFSET 漂移造成重复或漏行。
  - `keyword`: 在 message 上做 DB 侧 LIKE 检索
  - `from`/`to`: RFC3339 时间，按日志产生时间筛选
  - `page`（默认 1）/`pageSize`（默认 50，上限 500）
- **响应**:
```json
{
  "items": [
    { "id": 1, "source": "instance", "level": "info", "instanceId": 12, "instanceUuid": "...", "nodeId": 3, "stream": "stdout", "message": "Done (3.2s)! For help, type \"help\"", "time": "2026-06-20T12:00:00Z" }
  ],
  "total": 1,
  "page": 1,
  "pageSize": 50
}
```

### ~~GET /api/v1/logs/export~~（已下线 2026-10-29）

> **同上，端点已随 CP `logs` 表删除，现返回 404。**
> 联邦视图的导出走 `POST /api/v1/logs/federation/export`（NDJSON，带覆盖/质量门禁）；
> 平台/节点文件窗口和全部日志汇总可在浏览器导出当前已加载、筛选后的 NDJSON 快照；首行 `window_metadata` 标注 `scope=loaded_window_only`、`complete_history=false` 以及各源捕获时间、行数限制、截断和失败状态。此本地快照不调用已下线的 `/logs/export`，也不等同实例 VL 的服务端历史导出。

- **描述（历史）**: 按当前筛选导出日志为 NDJSON 附件（每行一条 JSON，按时间正序）
- **关联 FR**: FR-049, FR-050, FR-403
- **权限**: 同 `GET /logs`（同样的视图限制与资源可见性收敛）
- **Query**: 同 `GET /logs` 的筛选参数；额外 `limit`（最大导出行数，默认/上限 50000）。分页参数忽略
- **响应**: `Content-Type: application/x-ndjson`，`Content-Disposition: attachment`

---

## 进程日志文件窗口（CP / Worker）

> 两个端点只读取对应进程最近的文件尾部，不接受服务端关键字、级别、时间窗、分页或多目标聚合参数。它们同时供日志中心的文本模式与诊断入口使用。
> 日志中心可在**已加载窗口内**筛选关键字和级别、原生拖选复制、手动刷新；开启跟随后每 3 秒重取窗口，回看或存在文本选区时暂停替换正文。它是文件快照刷新，不是 VL 原生流，也不是完整历史检索。
> 窗口可选 50 / 100 / 200 行；CP 与 Worker 共用 `taillog`，硬上限为 **200 行 / 64 KiB**，字节限制可能使实际行数更少。

### GET /api/v1/diagnostics/log
- **描述**: 读 CP **自身**进程日志文件的尾部（`<data>/var/log/control-plane.log`）
- **权限**: 平台管理员（路由 `system.update` + handler 内再判）
- **Query**: `lines`（目标行数，默认 200；日志工作台可选 50/100/200）。不传、非正数使用默认；超过 200 夹紧为 200，不能放宽 64 KiB 读取上限。
- **响应**:
```json
{
  "content": "{\"time\":\"…\",\"level\":\"INFO\",\"msg\":\"…\"}\n…",
  "truncated": true,
  "fileBytes": 472453,
  "path": "/…/data/var/log/control-plane.log",
  "note": ""
}
```
  - `content`：尾部原文（旧→新）。读取只读有界区间，**与文件大小无关**（不因文件大而变慢或 OOM）。
  - `truncated`：是否因行数/字节上限被裁——UI 必须显式标出，否则会让人以为看到全部。
  - `fileBytes`：文件总大小，让运维知道「还有多少没看到」。
  - `path`：实际读取的文件路径，供 UI 展示可复制的 `tail -n N <path>` 命令。
  - `note`：读取失败/文件尚未创建时的说明；非空时 `content` 通常为空。
- **与实例检索的边界**: 文件是平台与节点进程日志的来源；界面展示已加载行数、文件大小、更新时间、截断与读取说明，不把这些读数称为日志总量。窗口筛选无命中只说明此窗口未命中。文件未创建以 `note` 说明，读取失败显式报错；不回退 CP `logs` 表或 VL。
- **错误**: 403 `FORBIDDEN`（非平台管理员）；503 `LOG_FILE_DISABLED`（文件日志未初始化）；500 `LOG_READ_FAILED`（读取失败）。文件尚未创建返回 200、空 `content` 和明确的 `note`，不能当作已证明全历史为空。

### GET /api/v1/nodes/:id/diagnostics/log
- **描述**: 读**节点 Worker** 进程日志文件的尾部，经反向隧道调 Worker 的 `PullSelfLog` RPC 拉取
- **权限**: `node.manage`（路由）+ handler 内**仅平台管理员** + 目标节点存在性校验；组内实例权限不等于读取 Worker 进程日志的权限。
- **Query**: 同 CP 版（`lines`，默认及硬上限 200，字节硬上限 64 KiB）
- **响应**: 同 CP 版（`content` / `truncated` / `fileBytes` / `path` / `note`）；`path` 是**该节点本机**的路径，命令需在该节点上执行
- **失败语义**: 节点离线 / 隧道未建立 ⇒ 503 `WORKER_OFFLINE`；旧 Worker 无此 RPC ⇒ 501 `RPC_UNIMPLEMENTED`；RPC 失败 ⇒ 502 `WORKER_RPC_FAILED`；空 RPC 响应 ⇒ 502 `EMPTY_RESPONSE`。Worker 读取说明放在 `note`，不得用无说明的空 `content` 冒充「没有日志」。

---

## Worker 日志平台（FR-473～484，2026-10-22 回归修复中）

> **当前接线与验收边界**：实例日志使用单个受管 VL 与 CP 联邦查询，节点/平台进程日志使用上文的文件窗口。`logs` 表、legacy 与 cutover 已下线；旧归档/冷热分层不代表当前运行架构。以下只读检索、聚合、导出与原生流契约以实现为准；能力禁用、旧 Worker 或数据面未就绪须显式失败，不能空成功。既有验收记录保留在 [共享规格](specs/worker-log-platform-contract/spec.md)；新工作台、高级查询与浏览器流式的联合验收独立记录，不能用旧回归或组件测试外推为部署、生产或持续性能通过。

### Worker Log RPC 摘要（gRPC，`proto/worker.proto`）

全部走 CP↔Worker 反向隧道（ADR-081）；浏览器不得直连 Worker/VL。老 Worker / 服务禁用 / RangeClient 未实现时返回 `LOG_UNSUPPORTED` 或 `GetLogCapabilities.supported=false`，**不得把空响应当作完整结果**。Export **不新增 Worker RPC**：CP 用同一 `QueryViewRef` 分页调用 `LogSearch`，物化校验通过后才发布下载。

| RPC | 请求 / 响应 | 说明 | 实现层状态 |
|---|---|---|---|
| `GetLogCapabilities` | `GetLogCapabilitiesRequest` → `GetLogCapabilitiesResponse` | 协议版本（`fr433/v1`）、能力位、max_limit、取消语义 | Worker 主进程已委托 `grpcsvc`；RangeClient 未接时 `supported=false` / `LOG_UNSUPPORTED` |
| `LogSearch` | `LogSearchRequest` → `LogSearchResponse` | Query View 内事件检索；coverage/quality/next_cursor/exhausted | 配置健康 localhost VL 后走 `query/vlrange`，否则 `LOG_UNSUPPORTED` |
| `LogStats` | `LogStatsRequest` → `LogStatsResponse` | `time_bucket` / `group_by` / `metric_field`；count、sum、min、max、avg | 指标字段经 CP→RPC→Worker→VL 传递；未知/不支持不伪造数值 |
| `LogFields` | `LogFieldsRequest` → `LogFieldsResponse` | 可查询字段 + coverage | 同上 |
| `LogFacets` | `LogFacetsRequest` → `LogFacetsResponse` | 受控维度 Facets；高基数 `truncated` | 同上 |
| `LogTail` | `LogTailRequest` → stream `LogEvent` | 兼容的单次尾取；FOLLOW_LIVE / VIEW_BOUNDED | 保留旧有界批次语义，不能当作持续原生订阅 |
| `LogTailLive` | `LogTailRequest` → stream `LogEvent` | 实例原生持续订阅，mode 为 FOLLOW_LIVE | Worker→VL `/select/logsql/tail` 逐条转发；旧 Worker Unimplemented 明确回报 unsupported |
| `LogRehydrate` | `LogRehydrateRequest` → `LogTaskResponse` | 兼容协议保留 | 当前单 VL 装配无归档回灌，不能据协议存在推定能力可用 |
| `LogArchiveStatus` | `LogArchiveStatusRequest` → `LogArchiveStatusResponse` | 兼容协议保留 | 当前无归档后端，能力不可用时显式错误 |

公共请求基座 `LogQueryRequestBase`：`request_id` / `protocol_version` / `time_range`（UTC 闭开）/ `authorized_targets`（CP 计算；`online_only` 仅显式选择）/ `budget`（limit/max_bytes/timeout_ms/max_fanout）/ `view`（view_id/cursor/order_version）/ `filter` / `permission_scope` / `cancellation_token`。Search/Stats 响应携带 `LogCoverage` 与 `LogQuality`；Fields/Facets 当前 proto 只有 coverage、字段/维度值及现有截断证据，没有 `LogQuality`，不得虚构 Worker quality。CP Facets 的统计质量可依据覆盖/截断保守派生，Fields 无独立 quality 字段。

`LogSearchResponse.ingest_position_gaps` 是独立的人工永久放弃位置凭据，不表示查询时间覆盖缺口。`IngestPositionGap` 原字段 1～6 保持 `storage_namespace/from/to/reason_code/operator/at_utc`，仅追加 `log_source_id=7`、`source_generation=8`（来自真实源键）；既有 RPC 与 `fr433/v1` 不变。CP Search 与门面可选返回 `ingest_position_gaps[]`：`worker_id` 为可信路由绑定的 Worker UUID，`from/to` 为无损十进制字符串，其余字段沿用上述 snake_case。空集合省略，旧 Worker 未提供的真实源/代次字段省略，禁止从 namespace 或结果事件推断；不同 Worker/源/代次的凭据不得按 namespace 合并。即使 `items=[]` 也可返回凭据；它不参与 `coverage`、`quality` 或 Export 闸门判断。

`coverage.partial_reasons` 里 `ENGINE_NOT_READY` 与 `TARGET_NO_DATA` 语义不同，不可互相替代：前者表示**查询引擎 / Worker 数据面未就绪**（调用失败、空响应、Query View 未建立、混版 Unimplemented），后者表示**该目标没有可查日志**（RPC 成功返回，但该目标在 Worker 侧没有 Catalog 分区）。二者按以下口径区分（2026-10-19 定稿）：

- **响应非空、但缺该目标** ⇒ 该目标无数据，`state=success`，不进入 `partial_reasons`、不使 `complete=false`。
- **响应本身为空** ⇒ 记 `TARGET_NO_DATA` 且该目标 `state=not_ready`，使 `complete=false`（不静默放行导出）。原因：Worker 在「没有任何匹配分区」与「有分区却枚举不出来」两种情形下都返回空 targets（`planner.selectKeys` 为空 ⇒ `coverage.targets` 亦为空，`Coverage` 只是 `Targets` 的另一投影），现有 wire 无法区分，因此不能判 success——否则会把后一类故障静默成「无数据」。
- 前端**不得**把 `TARGET_NO_DATA` 映射为「日志查询服务未启用」（它走 partial 分支），以免把排查引向 VL。

**2026-10-19 语义修正**：该情形此前归一化为 `ENGINE_NOT_READY`，导致「VL 有数据、采集正常」的节点在日志页显示「日志查询服务未启用」，把排查引向 VL。

`quality`（`LogQuality`）与 `coverage` 正交：覆盖完整**不**代表内容无歧义。CP→浏览器为 snake_case 小写枚举：`quality.duplicate_quality` = `exact` | `unresolved` | `conflict` | `unspecified`，`quality.stats_quality` = `exact` | `partial` | `unavailable` | `unspecified`（wire 上是 `LOG_QUALITY_DUPLICATE_*` / `LOG_QUALITY_STATS_*`；适配层归一，空串与本版本不认识的枚举一律收敛为 `unspecified`）。

`duplicate_quality` 回答「同一事件身份（`event_id`）是否出现内容分歧」，下列任一条成立即**不得**报 `exact`：

- **Worker 单 range 路径**：同一 `event_id` 出现两个不同规范化哈希（`canonical_hash`）⇒ `unresolved`，检出即置、不复位。**同 `event_id` 同哈希的纯重复不降级**——该重复按 `id+哈希` 去重丢弃，不构成内容歧义；把它算进来会让普通重复误封导出
- **Worker 合并路径**（多 range 并集）：同一 `event_id` 在跨 range 合并时**再次出现**即 ⇒ `unresolved`（哈希相同也置位：该行按 `event_id` 去重丢弃，但质量仍降级——同一事件身份出现在两个分区本就需要归因）。不同哈希的两行都保留给上层归因
- **Worker planner**：投影 `coverage_complete=false` ⇒ `unresolved`；该投影 `conflict_count>0`（存在未裁定的身份冲突记录）⇒ `conflict`（优先于 `unresolved`）。⚠️ **2026-11-06 起 `conflict` 基本不会出现**：冲突记录的写入方（旧采集账本）已删除，新采集器不产生身份冲突；连带的「清空冲突」端点也已下线（见下方）。该标记保留是为了兼容旧数据快照。
- **CP 联邦聚合**：逐 Worker 按最差值合并（`conflict > unresolved > unspecified > exact`），任一 Worker 报非 `exact` 即整体降级，不被其它 Worker 的 `exact` 掩盖；未上报（`unspecified`）**也高于** `exact`，不会被当成 `exact` 放行。此外任一目标 `coverage.state` 为 `partial` / `stale` ⇒ 提升为 `unresolved`
- **导出闸门**：要求 `duplicate_quality=exact` **且** `stats_quality=exact`，否则不交付 NDJSON 附件，并在 `incomplete_reasons` 追加 `quality_<值>` / `stats_<值>`（如 `quality_unresolved`）

查询预算是整请求扫描额度而非每 Worker/range 独享额度：入口 `max_bytes=0` 使用 32 MiB 默认，执行前分配正数子额度，零份额不发请求；正常 `limit` 分页不等于扫描预算耗尽。Search/Stats 顶层保留 Worker 的 partial 原因与预算截断，不能被逐目标成功覆盖；未完整页边界同戳组或扫描截断时不提供可跨过缺失集合的全局游标。固定窗口续页须携原 view 与复合 cursor，不以毫秒时间锚点替代。

实例注册消息 `CreateInstanceRequest` 另增可选字段 `log_target_id=19`、`log_acquire_mode=20`、`log_source_generation=21`，由 CP 统一创建/重连规格下发。Worker 将它们绑定到实例的受管日志采集面：Java 文件主源、通用进程 stdout/stderr 主源；缺字段保持旧 CP 兼容，不凭 UUID 猜测授权数字 ID。采集绑定失败时注册返回 `success=false`；已有实例 Resync 的绑定失败返回 `FailedPrecondition`。绑定持久化及无绑定实例禁止 cutover，见 FR-474 spec。

### 日志联邦查询端点（FR-479/480/482，**HTTP 已注册**）

文件采集器在 `record_start` 和 `record_end` 中记录事件原始字节区间，含起点、不含终点。压缩日志使用解压后的偏移。相同时间、来源和代次的记录按字节位置倒序，终端回放时反转为原文件顺序。旧记录两项均为零时，无法从内容恢复同秒顺序。

- **`GET /api/v1/logs/federation`** — 前端门面（FR-482）：内部调用 Search，返回 `{ok,sourceTag,items,coverage,quality,view,notes,…}`；coverage/quality 为 FR-473 snake_case
- **`GET /api/v1/logs/federation/search|stats|facets`** / **`POST /api/v1/logs/federation/export`** — FR-480 精确端点；导出 incomplete 时不返回 NDJSON 附件
- **状态**: LogsPage 通过 CP 查询实例数据；404、能力未启用或混版不支持均按真实错误/降级状态呈现。旧 `/logs` API 已下线，不能回退到已删除的数据库检索路径；节点/平台模式直接使用文件窗口。

> 服务层真源：`internal/controlplane/logcoord` + `internal/worker/logs/query`。联邦侧经过 Worker-local View、Catalog、coverage 和权限校验；能力不可用时仍返回结构化 not-ready，禁止空成功。**CP 为浏览器唯一入口**；覆盖语义继承 FR-473。

- **`GET /api/v1/logs/federation`** — 跨 Worker 联邦检索（FR-480）
  - **关联 FR**: FR-479, FR-480, FR-482
  - **权限**: 认证用户；资源收敛到授权实例；平台/全量视图仅平台管理员
  - **Query**: `from`/`to`（RFC3339/Nano、UTC 闭开区间 `[from,to)`）、`keyword` 或 `advanced=true&logsQL=…`、`level`、`source`、`nodeId`/`instanceId`、`onlineOnly`（默认 false）、`viewId`、`limit`、`cursor`；续页使用原 view 和复合 cursor，不能以 offset 或毫秒锚点替代。
  - **筛选语义**: `keyword` 承载兼容的 LogsQL 过滤条件，不是数据库 LIKE；`level` 和来源前缀作为附加过滤相交。新工作台的 VL 路径使用 `source=instance`。兼容 `source=worker` 只过滤 VL 中已有的 `node:` 行，不读取 Worker 日志文件；`source=control_plane` 不会改为文件读取。节点/平台界面分别走文件端点，不把联邦空结果当作进程日志为空。高级模式的范围与限制见下节。
  - **节点范围**：平台管理员只指定 `nodeId` 时，`source=instance` 展开为该节点所属的实例目标，不能把 `node:<id>` 与 `inst:` 过滤条件直接相交；`source=worker` 仍只查询节点目标。兼容的 `source` 省略或 `all` 查询合并节点与该节点实例目标。节点没有实例时不得把空目标集合回退为全平台 `*`；非管理员的节点全量查询仍拒绝。
  - **响应**: `{ view, coverage, quality, items[], next_cursor, exhausted, budget_cut, query_meta? }`；门面另含 `ok/sourceTag/notes`，不把前端内部 camelCase 名称当作原始 HTTP 字段。事件可含 `fields` 结构化字段；旧 Worker 未提供时保持缺省。
  - **历史结构化字段读取**：保留 canonical 字段的时间 top-K 查询；只对安全页边界确定后的有界返回前缀补查全字段，不对全历史做全宽排序。补查复用原授权 selector、用户过滤、时间窗口及总字节/物理请求预算，按完整事件身份和正文/级别/流复核；字段补查失败、身份不一致或预算不足明确 partial/error，不把缺字段伪装成完整响应。
  - **状态**: 已在隔离开发环境用真实 CP、Worker、受管 VL v1.52.0 与 Chromium 联合验证；详细样本、故障与界面记录见 [查询工作台规格](specs/logs-query-workbench/spec.md)。Fast 首屏以实际 Worker Search 的 view/vector 原子绑定，缓存保留同一引用；任一 Worker 未证明安全页边界时无新 cursor、`exhausted=false`，可见 `PAGE_RETRY_REQUIRED` 供同页重试。

- **`GET /api/v1/logs/federation/stats`** / **`GET /api/v1/logs/federation/facets`**
  - 继承 Search 的 scope/view 与 FR-473/480 语义；Stats 返回独立 coverage/quality，Facets 保留顶层 coverage、`truncated` 与逐维度截断信息，任一来源 partial/截断时 CP `quality.stats_quality=partial`，不能把空桶报为精确 0。
  - **Stats 参数**：`timeBucket`（如 `1m`、`5m`、`1h`）、`groupBy`（逗号分隔字段）、`metricField`（数值字段）。不传指标字段时统计 count；指定后返回可合并的 count/sum/min/max/avg，`avg` 按全局 sum/count 计算，不做平均值的平均。响应 `points[]` 包含维度、时间桶及 `agg`；缺失/不支持的数值聚合不能显示为 0。
  - **Facets 参数**：必填 `dimensions`（复数，逗号分隔字段），`dimensionLimit`（默认受控维度模式每维最大 1000）。自定义文档字段值探索必须显式 `explore=true&dimensions=<field>&dimensionLimit=20`，只接受一个字段、上限 1–20，并先在相同授权 View/Filter/时间窗证实字段存在；不修改原模式的低基数白名单。截断、未验证、unsupported 和失败分别展示，值包含/排除动作生成安全字段名与转义值的精确过滤表达式。
  - **界面分析**：时间图使用当前固定 Query View 的**整个有效时间窗** Stats time bucket，不用当前页的事件时间戳推测全量趋势。按需字段面板复用同一 view 与已应用条件，可查看常见值、选择数值字段、分组和时间桶；数值表最多显示 100 行，显示上限不代表服务端扫描已完整。
  - HTTP 聚合结果可能使用 4s 同参缓存；它不构成点击下载时的新鲜授权/质量证明，当前页导出不借用该缓存。
  - Facets 的维度聚合走 VictoriaLogs 官方 `/select/logsql/field_values`（**不是** `/select/logsql/facets`——后者的语义是「自动发现低基数字段」，会忽略 `field=`，与「按指定维度查」的契约不匹配）。

- **`GET /api/v1/logs/federation/fields`** — 固定查询视图中的字段名
  - 默认仅返回原有受控字段；工作台通过 `explore=true` 请求有界文档字段发现。探索必须使用有限绝对时间范围（可继承已存在 View 的冻结窗口），仍按当前授权目标与已应用 Filter 读取。
  - 探索模式最多 256 个安全字段名、单名最多 128 字节；支持字母或下划线开头、后续为字母/数字/下划线/点号/连字符，点号与连字符字段在过滤、分面和数值统计的 QL 字段位置安全引用。内部身份、正文和时间列不作为探索维度。VL v1.52 的 `field_names` 只提供块级候选，不能直接证明字段在匹配行中存在；服务器按同一 selector/filter/time 的批量条件计数证实非空值后才暴露名称。
  - **探索共享预算**：Fields 与 Facets 的每次请求最多 1 MiB、5 秒、16 次物理读取，包含候选元数据、存在性补查和取值；跨 Worker 分摊，父预算只能收紧，不能通过补查或重定向重置。超限/截断保留明确 coverage/错误状态，缩小实例或时间范围后可重试。
  - **执行确认**：探索响应带 `explore_applied: true`，只证明协议被理解，不代表完整/成功；仍检查 coverage、quality、truncated。新 CP 拒绝旧 Worker 缺少执行确认的旧结果，新前端也拒绝旧 CP 缺标记的伪探索；不把静态字段列表当作完整发现。

- **`GET /api/v1/logs/federation/streams`** — 窗内流清单
  - **关联 FR**: FR-479, FR-480
  - **权限**：同 Search。
  - **Query**：继承 Search 的 `from/to`、筛选、目标、`onlineOnly`、`viewId`。
  - **响应**：`{ view, coverage, quality, streams:[{log_source_id, stream, raw, hits}], complete }`
  - **与 `/fields` 的区别**：`/fields` 给的是窗内出现过的**文档字段名**（level / parser_version …）；`/streams` 给的是窗内有哪些**流**、各多少条。前者回答「能按什么筛」，后者回答「谁在刷日志」。
  - **`complete=false` 的语义**：条数**不可信**。VictoriaLogs 的 `streams` 端点在结果被截断时会把**所有** hits 静默归零，所以此时 `hits=0` 不等于「该流没有数据」。服务端因此**从不向 VL 传 `limit`**。
  - 同样可能命中 4s 同参缓存。

- **`GET /api/v1/logs/federation/stream-field-names`** — stream 的标签维度名
  - **响应**：`{ view, coverage, fields[] }`。
  - **实测恒为 `[log_source_id, stream]`**：VL 在入库时按流标签建索引，而我们行上的流标签就这两个。接口保留该端点而不是在代码里写死，是为了将来 VL 给流加新标签时前端无需改码。

- **`GET /api/v1/logs/federation/stream-field-values`** — stream 标签维度的取值分布
  - **Query**：多一个必填 `field`。
  - **`field` 只能取 `log_source_id` / `stream`**；其他值 ⇒ 400 `INVALID_REQUEST`。提前拦下是因为向 VL 传文档字段（如 `level`）会返回**空结果而不报错**，前端会显示「这个维度可选但永远没数据」。
  - **响应**：`{ view, coverage, quality, field, values:[{value, count}], complete }`。
  - 同样**不向 VL 传 `limit`**（同一截断归零陷阱），由服务端拿全量后自行裁剪。

- **`POST /api/v1/logs/federation/export`** — 三种界面范围复用此端点，不新增 Worker Export RPC。
  - **参数位置**：全部使用 query，继承 `from/to`、筛选、目标、`onlineOnly`、`viewId`、`cursor`、`limit`；不接收客户端原始行作为产物来源。
  - **`range=all`（默认）**：省略 range 保持兼容；服务端清除 cursor，导出当前有效时间窗内全部匹配，不因界面位于后页漏掉前页。显式自选时间段改变 scope 时使用匹配新 view，不能混用旧 viewId。
  - **`range=page`**：必须有已存在且匹配的 `viewId`，入页 cursor 首屏省略；使用该 view 固定 page limit，指定非零 `limit` 时必须相等，省略/0 沿 view。前端须显式携带点击时页面的 limit，不能把整窗导出上限代入当前页。
  - **新鲜闸门**：服务端禁用 Search 缓存并对同 view 新鲜 Search、直接 Stats，重新复核主体/授权、coverage 完整、无 pending/partial 原因、重复与统计质量均 exact、无预算截断；页面和 Stats 共用本请求累计字节预留；显式超时贯穿整次页导出，取消沿请求上下文传播。仅物化服务端实际当前逻辑页，页面无须把整个 Search 集合枚举到尾。
  - **错误**：未知 range 或 page 缺 viewId ⇒ 400 `INVALID_REQUEST`；view 不存在 ⇒ 400；固定 scope/filter/time/onlineOnly 或非零 page limit 不匹配 ⇒ 409 `VIEW_STALE`（`errorCode=LOG_VIEW_STALE`）；主体/授权范围变化 ⇒ 403 `FORBIDDEN`（`errorCode=LOG_VIEW_AUTHZ_DENIED`）。
  - **成功**：200 `application/x-ndjson` + attachment。完整性/质量/pending/预算阻断返回 200 JSON、`export_incomplete=true`、`incomplete_reasons[]`、`artifact:null`，不交付附件；`limits:{max_rows,max_bytes,rows}` 回传实际采用上限与实取行数，预算原因含 `budget_exceeded` 及 `row_limit_exceeded`/`byte_budget_exceeded` 等精确码。
  - **物化预算**：CP `log_export.max_rows/max_bytes` 默认 10000 行/64MiB，请求只能收紧；page limit 仍受固定 view 与配置共同约束，不能以当前页名义绕过预算。
  - **验收边界**：本批已通过定向 HTTP→CP→Adapter→Service 回归和跨 Worker Reader 字节/并发追加验证；不含真实网络、真实 VL 或浏览器下载验收。

- **`GET /api/v1/logs/federation/tail`** — 兼容的单次尾部查询
  - **关联 FR**: FR-479, FR-480, FR-482
  - **权限**: 与 Search 同一套认证及资源收敛。
  - **Query**: 继承 Search 的筛选参数，另加 `mode`：`FOLLOW_LIVE`（默认）执行一轮动态尾取；`VIEW_BOUNDED` 在既有 view 边界内取尾。
  - **响应**: JSON `{ view, coverage, quality, items[], next_cursor, exhausted, query_meta? }`，不是持续 SSE。`coverage.enumeration_state=OPEN` 也不证明完整或无漏。
  - **兼容**: 原端点与 `LogTail` 保留；不支持新原生流的 Worker 可显式回退到该轮询路径，界面必须显示回退状态。

- **`GET /api/v1/logs/federation/fields`** — 可用字段发现（FR-479/557）
  - **权限**: 同 Search。
  - **Query**: 继承 Search 的固定时间、目标、已应用筛选与 `viewId`，包括高级 `advanced/logsQL`。
  - **响应**: `{ view, coverage, fields: string[] }`；没有独立 quality 字段，不据字段存在推定数值统计受支持。
  - **状态**: 在授权范围内发现字段；能力不可用时明确 not-ready/unsupported，失败不得显示成“没有字段”。文档字段与 stream 标签不同，后者由 stream-field 端点提供。

### 实例高级过滤查询（FR-558，ADR-109）

适用于门面、Search、兼容 Tail、Fields/Facets/Stats/Streams 和 Export 的同一查询基座，不另设绕开授权的“原始查询”端点。

| 参数 | 语义 |
|---|---|
| `advanced=true` | 显式启用高级实例过滤；默认实例工作台与普通授权用户均可使用 |
| `logsQL` | 必填非空过滤表达式（按 URL query 编码），`*` 表示当前授权与时间范围内的全部；与非空 `keyword` 互斥 |
| `maxBytes` | 高级请求整请求字节预算，上限 33554432（32 MiB） |
| `timeoutMs` | 高级请求超时上限 30000（30 秒），沿 HTTP context 与 Worker deadline 传播 |
| `maxFanout` | 高级请求 Worker 扇出上限 64；不是每路各获一份完整预算 |
| `limit` | 页面查询结果最多 1000 行；实际页大小可更小。安全游标允许 Worker 多读一条前瞻，不多交付一行 |

- `maxBytes/timeoutMs/maxFanout` 省略使用上述上限，正整数只能收紧，超上限钳制；非法、零或负值返回 400 `INVALID_REQUEST`。整窗导出继续受 `log_export` 配置与本请求字节/时间预算约束，不误套 1000 行页面上限。
- `logsQL` 与兼容 `keyword` 共用 **8192 UTF-8 字节**的过滤边界：检查引号、括号及半开区间，最大嵌套 64；拒绝未引用的管道、注释及非法控制字符。引号内正则的 `|` 可用；具体字段/函数语法交 VL 解析。`stats/union/stream_context` 等管道不开放，统计走分析接口。
- 高级模式拒绝 `view=platform` 或显式 `source=worker/control_plane`。省略 source 时服务端仍加实例过滤；授权目标、Principal/PermissionScope、`[from,to)`、封窗和 Query View 独立强制。历史检索的授权 selector 在 VL `query`，用户表达式在独立 `extra_filters`，两者相交；表达式内的 OR、`_time` 或 `log_source_id` 不能扩大授权或时间窗。原生流的授权与表达式也独立，具体见下节。
- 更换模式、已应用表达式或结构化条件会改变页面 scope identity；聚合、分页和导出复用该已应用身份。高级草稿按 Enter/查询应用，普通输入保持去抖；未应用草稿、请求中、失败或旧占位数据禁止导出。
- 高级成功响应中，**门面/Search/兼容 Tail**增加可选 `query_meta`；普通响应可省略，聚合、导出和原生 SSE 不承诺该字段：

```json
{
  "query_meta": {
    "elapsed_ms": 12.5,
    "returned_rows": 100,
    "limit": 100,
    "max_bytes": 33554432,
    "timeout_ms": 30000,
    "max_fanout": 64
  }
}
```

`elapsed_ms` 为本次处理耗时，`returned_rows` 为实际返回行数；其余是实际采用的预算上限，**不是实际扫描量**。新前端收到缺少高级确认字段的旧 CP 响应时显示 `LOG_ADVANCED_UNSUPPORTED`，不展示可能未经筛选的“高级结果”。400 保留服务端原因；429 沿已有退避，unsupported/超时/取消/预算截断保持独立状态，不转成成功 0 条。高级访问记录只留查询内容摘要与字节数，以及主体、scope、时间、预算、HTTP 状态、耗时与取消，不记表达式原文。

### GET /api/v1/logs/federation/live（FR-559，ADR-110）

- **描述**：实例日志原生持续订阅，链路为 VL `/select/logsql/tail` → Worker `LogTailLive` → CP → 浏览器。它不以周期性 Search/Tail 包装 SSE。
- **认证**：与 Search 相同的 JWT、`log.read` 和授权实例收敛。浏览器使用 fetch + `Authorization: Bearer <accessToken>`，不把 JWT 放在 query；也不使用无法设置该 header 的裸 EventSource。CP 是浏览器唯一入口。
- **Query**：复用 `instanceId/nodeId`、`onlineOnly`、`from`、`level`、`keyword` 或 `advanced=true&logsQL=…` 等过滤。source 只用于实例；不接收历史结束时间 `to` 或分页 `cursor`（400 `INVALID_REQUEST`）。浏览器订阅另起身份，不携历史 `viewId/cursor/to`；直接传入 viewId 时仍须通过 CP 身份校验，不会把历史 Worker read pin 传入持续订阅。
- **权限**：连接内冻结授权实例集合；每 2 秒复核当前用户、角色/授权版本、`log.read` 和目标可访问性，变更即取消下游。新流或新 UTC 日可继续出现；不会自动把新获授权的实例加入旧连接。Worker 以独立 VL `extra_filters` 约束实例前缀与时间下界，并逐条复核返回源；用户 filter 单独解析，不能放宽范围。
- **响应**：200 `text/event-stream; charset=utf-8`，`Cache-Control: no-cache, no-store`、`X-Accel-Buffering: no`。注释心跳不含业务事件；SSE 记录使用 `event: <type>` 和 `data: <JSON>`，类型如下：

| type | JSON 字段与含义 |
|---|---|
| `ready` | `{type,viewId,partial?,replayWindowSeconds:10,message}`；仅说明订阅建立的范围/模式，不证明所有 Worker 支持、已有数据或历史完整 |
| `event` | `{type,event:{…}}`；事件逐条转发，事件字段沿日志事件契约，含可选结构化 `fields` |
| `heartbeat` | `{type:"heartbeat"}`；当前 CP 约每 2 秒发送，不能当作日志数据或覆盖证明 |
| `error` | `{type,code,message}`；流已开始后的失败通过此帧表达并关闭连接，不能再按 HTTP JSON 成功读取 |

- **有界性**：会话最长 **45 秒或 access token 到期（取较早者）**；单连接最多 **10000 行 / 8 MiB / 8 Worker**，请求 limit 可更小；事件队列 **64 条**，单事件 **64 KiB**，HTTP 写入 deadline 3 秒。CP 进程总连接最多 32、每用户最多 2，超并发返回 HTTP 429。慢消费者/预算超限停止订阅，不静默丢队列或无限缓存。
- **续接**：实时流用 `offset=8s` 为默认多行合并与入库留出时间，每秒查询一次，画面相对日志发生时间约有 8 秒延迟。若采集延迟超过跟随窗口，需通过历史检索补查。VL 原生 `start_offset=10s` 只提供有限 **best effort** 回放；不是持久 cursor，可能重复，断线超过窗口可能缺行，不承诺 ExactlyOnce、全历史完整或跨 Worker 严格全局时间排序。历史检索/补查仍走固定 Query View，不拿 ready/heartbeat 冒充 coverage。
- **错误动作**：`UNSUPPORTED` 可显式回退兼容轮询；`FORBIDDEN` 停止；`SLOW_CONSUMER/BUDGET_EXCEEDED` 停止并提示收窄条件；`SESSION_EXPIRED/STREAM_UNAVAILABLE` 可有界退避重连。连接前 HTTP 400/401/403/429 与流内错误分开；fetch、gRPC、VL HTTP body 共享取消链，切源/暂停/卸载应 Abort。
- **浏览器消费函数**：`subscribeLiveLogs(params: Record<string, unknown>, options: { signal: AbortSignal; onFrame: (frame: LiveLogFrame) => void }): Promise<void>`。单次连接原语刷新将到期的 token，401 最多刷新重试一次；`parseLiveSSE` 按 UTF-8 跨块解码，多行 data 合并并限制未闭合帧，不把半帧当完整事件。回看/原生选区期间保护正文 DOM，恢复及重连由页面订阅层控制。
- **验收边界**：原生流后端、RPC、解析器及隔离真实 VL 测试与 Chromium 页面联合验收分别记录；本节不宣称主页面联合验收、部署或长时间容量验收已完成。

### ~~POST /api/v1/nodes/:id/log-runtime/migrate~~（已下线 2026-11-27）

**端点已删除，请求返回 404。**

冷层迁移是冷热双层（HOT/COLD）日志平台的概念：把同一物理 UTC 日的分区批次搬到 COLD 命名空间。
2026-11-27 日志平台按「单实例」重做（FR-569），只保留 `hot` 一个命名空间——没有冷层，
「迁移到冷层」没有作用对象。CP 侧路由与前端入口均已删除。
### ~~POST /api/v1/nodes/:id/log-runtime/ingest/resolve-gaps~~（已下线 2026-11-06）

**端点已删除，请求返回 404。**

「缺口」是旧采集账本（`ingest` / `ledger`）的概念：它记录源位置上哪段没被投递、哪段被人工裁定永久放弃。
2026-11-06 采集链路整体重建为 Fluent Bit / Filebeat 模型（`tailer` + `logtail`），新采集器**主动不追踪完整性**，
没有缺口账本、没有放弃裁定，也就没有可核销的对象。Worker 侧已**不再实现** `LogResolveIngestGaps`（调用得 gRPC `UNIMPLEMENTED`），CP 侧路由与前端入口均已删除。
proto 定义保留仅为 wire 兼容（详见 [ARCHITECTURE](ARCHITECTURE.md) 采集链路一节）。

用户裁定原文：「日志不重要，投递失败就失败了，做好提示消息就行」。

### ~~POST /api/v1/nodes/:id/log-runtime/ingest/clear-identity-conflicts~~（已下线 2026-11-06）

**端点已删除，请求返回 404。**

「身份冲突」指同一个 `event_id` 对应多份不同内容（同区间多哈希）。这套检测依赖旧账本的
「源区间 + 逐字段校验」，随采集链路重建一并消失；新采集器按文件 fingerprint + offset 采集，
用内容指纹（`logtail.contentID`）做 `event_id`，**不产生也不累积身份冲突**。

因此「清空冲突记录」没有作用对象。Worker 侧已**不再实现** `LogClearIdentityConflicts`（调用得 `UNIMPLEMENTED`）；CP 侧路由与前端「清空冲突」对话框均已删除。

> 日志页仍会展示「数据可能有歧义 / 不完整」这类**只读提示**（来自 `coverage` / `quality` 聚合），
> 但不再提供「一键清掉提示」的动作——那个动作的前提（可枚举、可裁定的冲突记录）已不存在。

### ~~POST /api/v1/nodes/:id/log-runtime/ingest/import-archives~~（已下线 2026-11-06）

**端点已删除，请求返回 404。**

手动触发历史 `.gz` 归档导入，服务的是旧采集链路的「归档回灌」：把躺在源目录里、尚未被
`ArchiveImporter` 导入的 `.gz` 走一遍与自动路径相同的管道。

新采集器没有「待导入队列」这个概念——它要么按 `log_tailer.include_gzip` 直接读 gz（在采集线径内），
要么不读。Worker 侧已**不再实现** `LogImportArchives`（调用得 `UNIMPLEMENTED`）；
CP 侧路由与前端「手动导入归档」对话框均已删除。

> **想补历史 gz？** 把 `log_tailer.include_gzip` 打开、并让采集 glob 覆盖到那些 `.gz` 即可——
> 采集器会把它们当普通文件逐行读取（gzip 流式解压，见 `tailer/gzip.go`）。
> 注意 VL **不按 `event_id` 去重**，同一份内容若被重复采集会重复入库。

### GET /api/v1/nodes/:id/log-runtime

- **描述**：读取该节点受管 VictoriaLogs 的运行时状态。CP 经反向隧道代理 Worker（不直连 VictoriaLogs），按 `hot` / `cold` / `rehydrate` 三个命名空间逐个采集。
  > **2026-10-30 修订**：`cold` / `rehydrate` 两个 namespace 已随「单 VL」改造从**装配层**移除，
  > 当前只启动 `hot`。`vlsup` 包本身仍是通用的 namespace 管理器（引擎能力保留），
  > 所以接口形状不变，只是返回里只剩 `hot` 一项。
- **权限**：路由经 `permRead("node.manage")` 挂载（`RequireAnyPerm`，任一命中即放行）。**无目标级授权**：handler 只按 `:id` 解析节点与隧道 client，不做 `CanAccessInstance` 或归属校验 ⇒ 任何持有 `node.manage` 的自定义角色都能读取任意节点的运行时状态。
- **请求**：无 body、无 query 参数影响行为；可选 header `X-Request-ID`，作为 `request_id` 下发并由 Worker 回显。CP **不填** `protocol_version`。
- **错误顺序**（顺序即优先级）：
  1. `:id` 非十进制 ⇒ 400 `INVALID_NODE_ID`（`0` 可解析成功，随后走第 2 步 ⇒ 404）
  2. 节点不存在或无 UUID ⇒ 404 `NODE_NOT_FOUND`
  3. 隧道无 client 或 Worker 离线 ⇒ 503 `WORKER_OFFLINE`
  4. RPC 传输失败 ⇒ 502 `WORKER_RPC_FAILED`（另带 `message: <err.Error()>`）
  5. Worker 回 `error` ⇒ 503，`code == LOG_UNSUPPORTED` 时 501；body 为 `{ "error": "<错误码名>", "message": "<Worker 文案>" }`——注意此处 `error` 是**码名字符串**，与成功响应里的 `error` 对象不同形
- **响应** (200)：Worker 的 `LogRuntimeStatusResponse` 原样序列化：
```json
{
  "request_id": "…",
  "supported": true,
  "instances": [
    {
      "namespace": "hot",
      "state": "RUNNING",
      "port": 9428,
      "listen_addr": "127.0.0.1:9428",
      "storage_data_path": "/var/lib/…",
      "pid": 1234,
      "asset_tag": "v1.52.0",
      "asset_build_id": "…",
      "asset_sha256": "…",
      "last_error": "",
      "health_ok": true,
      "partition_recovery_complete": true,
      "query_ready": true
    }
  ]
}
```
- **JSON 形状注意**：响应体由 proto 结构体直接 `encoding/json` 序列化（非 protojson），故 `omitempty` 生效——`supported=false`、空 `instances`、空串 / `0` / `false` 的字段**整个不出现**；成功响应里若带 `error`，其 `code` 是**整数枚举**（`LogErrorCode`），不是码名。`instances[].state` 是 supervisor 账面字符串状态，取值 `STOPPED` / `STARTING` / `RUNNING` / `STOPPING` / `FAILED`（与「进程健康」「分区恢复完成」「查询可用」是四件独立的事，见下方三个布尔/字段）。
- **Worker 侧语义**：`runtime` 未配置 ⇒ `error.code=LOG_UNSUPPORTED`（CP 501）；否则三命名空间逐个取状态，`supported` 置 `true`。`query_ready` = 健康探测通过 **且** catalog 该命名空间下所有键的恢复已完成、投影已发布（`runtimeCatalogReadiness`）；健康探测带 2s 超时。**任一命名空间 `Status()` 出错会写入 `error` 并跳过该命名空间**，而 CP 见 `error` 非空即整体返回 503 ⇒ 其它命名空间已采集到的信息一并丢弃（同一响应无法既报错又给部分状态）。
- **审计**：**无**。GET 不进入审计中间件（其只记录非 GET），handler 也未调用 `recordAudit`、不解析操作人。
- **状态**: 已注册；前端 `NodeLogRuntimePanel` 经 `useLogRuntime` 每 10s 轮询。

### POST /api/v1/nodes/:id/log-runtime/:namespace/:action

- **描述**：启动 / 停止 / 重启该节点上某个受管 VictoriaLogs 命名空间实例。CP 只做转发，取值合法性由 Worker 判定。
- **权限**：路由级 `node.manage`，handler 另以 `requireNodes("node.manage")` 复核；任何 RPC 前从已认证上下文解析操作人，缺失返回 403 `OPERATOR_UNKNOWN`。这里的 namespace 仅指 `hot/cold/rehydrate` 三个节点级日志基础设施进程，不是 `inst:`/`node:` 业务目标，不套用实例归属授权。
- **路径参数**（CP 侧 `ToLower` + `TrimSpace` 后原样下发，**CP 不校验取值集合**）：
  - `:namespace`：允许 `hot` | `cold` | `rehydrate`（Worker `vlsup.Namespace`）。其它值 ⇒ Worker 回 `LOG_ERROR_UNSPECIFIED` / `unknown VictoriaLogs namespace` ⇒ CP **503**
  - `:action`：允许 `start` | `stop` | `restart`
    - `restart` 实现为 `Stop` 后 `Start`；**`Stop` 的错误被丢弃**（`_ = s.runtime.Stop(...)`），只有 `Start` 的错误会上报
    - 未知 action ⇒ Worker 回 `LOG_NOT_READY` / `unknown VictoriaLogs runtime action "<action>"` ⇒ CP **503**
    - proto 另声明了 `install`，但本路由下 CP **不下发** `package_url` / `package_sha256`，Worker 的 install 分支因两者为空必然失败（`LOG_ERROR_UNSPECIFIED` / `approved package URL and SHA-256 required`，CP 503；安装器未配置则 `LOG_UNSUPPORTED`，CP 501），且该分支**在命名空间校验之前**、完全不看 `:namespace`。制品安装请走 `POST /api/v1/nodes/:id/log-runtime/install`（另一 handler，另有授权）
- **请求**：无 body（CP 不读请求体，`Content-Type` 随意）；可选 header `X-Request-ID`。
- **校验顺序**（顺序即优先级）：
  1. 解析已认证操作人，缺失 ⇒ 403 `OPERATOR_UNKNOWN`；再复核 `node.manage`，失败不发 RPC。
  2. 取 client ⇒ 400 `INVALID_NODE_ID` / 404 `NODE_NOT_FOUND` / 503 `WORKER_OFFLINE`，早于路径参数空值校验。
  3. `namespace` 或 `action` 去空白后为空 ⇒ 400 `INVALID_RUNTIME_ACTION`；只在空白路径段等异常输入时可达。
  4. 下发 RPC（`request_id` 取 `X-Request-ID`；`protocol_version`、`package_url`、`package_sha256` 均不填）。
  5. RPC 传输失败 ⇒ 502 `WORKER_RPC_FAILED`；Worker 回 `error` ⇒ 503，`LOG_UNSUPPORTED` ⇒ 501，body `{ "error": "<码名>", "message": "…" }`。
  6. 成功受理写 CP 审计，再返回 202 Accepted。
- **响应** (202)：`LogTaskResponse` 原样序列化：`{ "task_id": "…", "state": 2, "error": {...} }`。`state` 是**整数枚举**（`LogTaskState`：`QUEUED=0`、`RUNNING=1`、`SUCCEEDED=2`、`FAILED=3`、`CANCELLED=4`、`STALE=5`）；因 `omitempty`，`state=0` 时该字段**不出现**。前端当前不读取该字段。
- **审计**：成功受理由 handler 写 `node.log_runtime.control`，目标为路由节点，detail 包含 `namespace/action/operator/state`。Worker 错误或传输失败不写成功受理行；不依赖通用 POST 审计中间件推导动作。
- **状态**: 已注册；前端仅使用 `start` / `stop` / `restart` 与三个命名空间（`useControlLogRuntime`）。

### ~~GET /api/v1/nodes/:id/log-archive/status~~（已下线 2026-11-27）

**端点已删除，请求返回 404。**

归档对象完整性核验服务的是冷热双层时代的「冷层归档 + 再水化」流程。2026-11-27 日志平台
单实例化（FR-569）后该流程整体退役，CP 侧路由与前端入口均已删除。
### ~~POST /api/v1/nodes/:id/log-archive/rehydrate~~（已下线 2026-11-27）

**端点已删除，请求返回 404。**

再水化（rehydrate）是把冷层归档临时拉回可查询层的动作，依赖冷热双层与独立 rehydrate 命名空间。
2026-11-27 日志平台单实例化（FR-569）后该命名空间与流程整体退役，CP 侧路由与前端入口均已删除。
### ~~日志入库切换与 Legacy 端点~~（FR-481，已下线 2026-10-29）

> **本节描述的三个端点（`/logs/cutover` GET/PUT、`/logs/legacy` GET）已随 CP `logs` 表删除而下线：**
> `router/log_cutover.go` 与 `service/log_cutover.go` 已删除，路径不再注册（404）。
> 切换的前提「CP 与 Worker 双写同一张表」已不存在——现在实例日志只进 Worker 的 VL，
> 平台日志只进本地文件，**没有可切换的两侧**，FR-481 随表废弃而失去意义。
> 下方历史文档仅存作演进参考，**不要按它接入**。

#### ~~GET /api/v1/logs/cutover~~（已下线）
- **描述**: 读取全局切换开关、逐 Worker 水位与 Legacy 独立保留预算
- **关联 FR**: FR-481
- **权限**: 平台管理员（非管理员 403）
- **响应**:
```json
{
  "enabled": false,
  "blockedCount": 0,
  "watermarks": [
    {
      "workerUuid": "…",
      "capabilityConfirmed": true,
      "ledgerReady": true,
      "cutoffTime": "2026-09-21T00:00:00Z",
      "cutoverApplied": true
    }
  ],
  "legacyRetentionDays": 30,
  "legacyMaxTotalMB": 0,
  "platformPurgeExcludesLegacy": false
}
```

#### ~~PUT /api/v1/logs/cutover~~（已下线）
- **描述**: 设置全局开关与/或登记逐 Worker 水位
- **关联 FR**: FR-481
- **权限**: 平台管理员
- **请求体**:
```json
{
  "enabled": true,
  "workerWatermarks": [
    {
      "workerUuid": "…",
      "capabilityConfirmed": true,
      "ledgerReady": true,
      "cutoffTime": "2026-09-21T00:00:00Z",
      "apply": true
    }
  ]
}
```
- **语义**:
  - `enabled`：可空；非空时只改全局开关。打开后 **instance/worker 来源停止新入 CP `logs`**；`control_plane`/platform 不受影响
  - `workerWatermarks[].apply=true`：要求 `capabilityConfirmed && ledgerReady`，否则 **400** 且不写该 Worker（保持旧路径）
  - `apply=false`：只登记前置位，不标记路由已切换
- **响应**: 同 GET，并附 `applied[]`（本次写入的水位）
- **审计**: `action=log.cutover.update`

#### ~~GET /api/v1/logs/legacy~~（已下线）
- **描述**: Legacy 只读查询——切换水位前仍留在 CP `logs` 的 instance/worker 存量
- **关联 FR**: FR-481
- **权限**: 平台管理员
- **Query**: `source`（仅允许空或 `legacy`）、`level`、`keyword`、`instanceId`、`nodeId`、`from`/`to`（RFC3339）、`page`/`pageSize`
- **响应**:
```json
{
  "sourceTag": "legacy",
  "items": [ … ],
  "total": 0,
  "page": 1,
  "pageSize": 50,
  "statsExact": true,
  "coverage": {
    "sourceTag": "legacy",
    "complete": false,
    "ndjsonInScope": false,
    "fromTime": "…",
    "toTime": "…",
    "workerCutoffs": { "worker-uuid": "…" },
    "notes": ["已转 NDJSON 的历史不纳入本批集合"]
  },
  "notes": []
}
```
- **硬约束**: `sourceTag=legacy`；NDJSON 归档不纳入本批集合（`coverage.complete` 恒 false）；**不得与联邦事件统计拼接成无标记精确总量**（`statsExact` 只在单侧 Legacy 表内集合语义下为 true）

---

## 连通性自检（FR-229）

> 「先测后用」连通性探测，仅平台管理员。出站 HTTP 测试经 CP 当前出站客户端（含已配置代理，FR-185）发起，反映「CP 能否到达该源」；目标必须为解析到公网地址的 HTTP(S) URL，请求固定使用经校验的解析地址且不跟随重定向，以避免该入口探测内网。节点存活经 gRPC 调用 Worker 轻量 `GetVersion` 主动探活（不读心跳缓存）。

### POST /api/v1/diagnostics/http-test
- **描述**: 经 CP 出站客户端 GET 目标 URL 测可达性（代理设置 / JDK 下载源连通性复用）
- **关联 FR**: FR-229（增强 FR-185/178）
- **权限**: 平台管理员
- **请求体**: `{ "url": "https://api.github.com" }`（仅允许解析到公网地址的 http/https 绝对 URL；私网、回环、链路本地、含凭据地址和重定向目标均拒绝，否则 400 `INVALID_URL`）
- **响应**: `{ "ok": true, "status": 200, "latencyMs": 371 }`；连接失败返 `{ "ok": false, "latencyMs": <ms>, "error": "<原因>" }`（连接失败不作 5xx，置 `ok=false`）
- **超时**: 10s

### POST /api/v1/nodes/:id/ping
用于 JDK 下载前的轻量探活，也供节点诊断显式检查 Worker 托管。
- **关联 FR**: FR-229
需要 `node.read` 或 `node.manage`。可选查询参数 `includeManagement=true` 只开启本次诊断，不接受远端传入的单元名。
- **响应**: `{ "alive": true, "latencyMs": 0, "version": "0.12.0", "os": "windows", "arch": "amd64" }`；未连接/调用失败返 `{ "alive": false, "latencyMs": <ms>, "error": "<原因>" }`（非 5xx）；节点不存在 404 `NOT_FOUND`
- **超时**: 5s

开启诊断时，`lastHeartbeat` 是控制面上次收到心跳的时间，未收到时省略。本次 gRPC 成功时 `alive=true`，即使单元失败或查询不可用也不改变。旧 Worker 可省略 `management`。常规探活和升级检查不查询 systemd。

```json
{
  "alive": true,
  "latencyMs": 12,
  "lastHeartbeat": "2026-01-01T12:00:00Z",
  "management": {
    "expected": "systemd",
    "unit": "example-worker.service",
    "source": "session",
    "check": "mismatch",
    "active": "failed",
    "sub": "failed",
    "autostart": "enabled",
    "restart": "on-failure"
  }
}
```

`expected` 取 `unconfigured`、`manual`、`systemd`、`systemd-user` 或 `invalid`。`source` 取 `service`、`session` 或 `unknown`，表示当前进程归属。`check` 取 `unconfigured`、`manual`、`invalid`、`unavailable`、`unverified`、`matched` 或 `mismatch`。仅最后一项提示不一致。单元名和各项 systemd 读数不可用时省略，接管前请看[部署清单](DEPLOY.md#worker-在线但预期单元失败)。

---

## 平台设置（FR-063）

> 平台配置在 YAML+env 基线上叠加一层 DB 覆盖层（`platform_settings`），生效优先级 **DB 覆盖 > 环境变量 > YAML 默认**。仅白名单项可运行时修改；启动固定/敏感项只读展示，敏感值脱敏不下发明文。参见 ADR-015。

### GET /api/v1/settings
- **描述**: 返回当前有效配置视图，分为可编辑项（`editable`）与只读项（`readOnly`）。每项含当前生效值（敏感项已脱敏）、是否可编辑、是否敏感、是否被 DB 覆盖、运行时修改是否在 CP 内即时生效
- **权限**: 平台管理员
- **关联 FR**: FR-063
- **响应**:
  ```json
  {
    "editable": [
      { "key": "log.level", "value": "info", "editable": true, "sensitive": false, "overridden": false, "effectiveImmediately": true },
      { "key": "jdk.mirror.temurin", "value": "https://api.adoptium.net", "editable": true, "sensitive": false, "overridden": false, "effectiveImmediately": false },
      { "key": "graceful_stop.timeout", "value": "30s", "editable": true, "sensitive": false, "overridden": false, "effectiveImmediately": false },
      { "key": "backup.retention_days", "value": "14", "editable": true, "sensitive": false, "overridden": false, "effectiveImmediately": false },
      { "key": "proxy.url", "value": "http://127.0.0.1:7890", "editable": true, "sensitive": true, "overridden": true, "effectiveImmediately": true },
      { "key": "proxy.no_proxy", "value": "localhost,10.0.0.0/8", "editable": true, "sensitive": false, "overridden": true, "effectiveImmediately": true },
      { "key": "instance_reverse_reconcile.grace_period", "value": "10m", "editable": true, "sensitive": false, "overridden": false, "effectiveImmediately": true },
      { "key": "instance_reverse_reconcile.auto_dispose", "value": "false", "editable": true, "sensitive": false, "overridden": false, "effectiveImmediately": true }
    ],
    "readOnly": [
      { "key": "server.port", "value": "8080", "editable": false, "sensitive": false, "overridden": false, "effectiveImmediately": false },
      { "key": "jwt.secret", "value": "dev***-me", "editable": false, "sensitive": true, "overridden": false, "effectiveImmediately": false }
    ]
  }
  ```

### PUT /api/v1/settings
- **描述**: 写入一批白名单配置覆盖。非白名单键或值不合法时整体拒绝（422）且不落库；成功后返回更新后的最新视图。设置页按外观、日志、运行时、网络、备份、邀请邮件、安全 / 系统共 **7 类**展示；是否立即改变 CP 行为以每项 `effectiveImmediately` 与下列生效链路为准，不能泛化为所有白名单项无条件热生效
- **权限**: 平台管理员
- **关联 FR**: FR-063
- **可写白名单键**: `log.level`（debug|info|warn|error）、`debug.mode`（true|false）、`jdk.mirror.temurin` / `jdk.mirror.corretto` / `jdk.mirror.zulu`、`graceful_stop.timeout`（Go duration 文本）、`backup.retention_days`（非负整数）、`proxy.url`（network 类，敏感，FR-185）、`proxy.no_proxy`（network 类，FR-185）、`instance_reverse_reconcile.grace_period` / `instance_reverse_reconcile.auto_dispose`（FR-326）、`platform.public_base_url`、`invite.smtp.host` / `invite.smtp.port` / `invite.smtp.username` / `invite.smtp.password` / `invite.smtp.from`（FR-405）、`github.token`（network 类，敏感，FR-409）、`oauth.auth_code_ttl` / `oauth.access_token_ttl` / `oauth.refresh_token_ttl` / `approval.ticket_ttl` / `jwt.access_ttl` / `jwt.refresh_ttl`（凭证与审批有效期，正 Go duration ≤365 天，默认 `60s` / `1h` / `720h` / `24h` / `15m` / `168h`）
- **各项生效方式**（FR-063 / FR-185 / FR-225 / FR-326）：
  - `log.level`：`effectiveImmediately=true`，落库即在 CP 内切换（slog LevelVar）
  - `debug.mode`：`effectiveImmediately=true`，开启时切换 CP 日志与 Gin debug 模式；关闭时恢复 `log.level` 基线与 Gin release 模式
  - `jdk.mirror.*`：安装 JDK 时 CP 取生效值经 `InstallJDK.mirror_base` 下发 Worker，影响下载源
  - `graceful_stop.timeout`：启动实例时 CP 取生效值经 `CreateInstance.graceful_stop_timeout_seconds` 下发 Worker→wrapper；对设置变更后**新启动**的实例生效，已运行实例保留启动时的值
  - `backup.retention_days`：CP 后台巡检（约每小时一轮）裁剪 `createdAt` 早于 N 天的备份；`≤0` 不裁剪；被未超期增量子链引用的全量基跳过以保链可恢复
  - `proxy.url` / `proxy.no_proxy`（FR-185/ADR-043）：`effectiveImmediately=true`，落库即重建 CP 出站持有者（CP 自身下载立即走新代理）；`proxy.url` 敏感，回显脱敏（含凭据时仅 `scheme://host:port`），非法地址（非 http/https/socks5 / 不可解析）整体拒绝（422）。此全局值同时作为各节点默认代理（节点页可覆盖），优先级 settings DB > control-plane.yml > env
  - `instance_reverse_reconcile.grace_period`（FR-326）：`effectiveImmediately=true`，正 Go duration（默认 `10m`）；无主运行时首次发现后观察期，期内 CP 又有实例记录则取消
  - `instance_reverse_reconcile.auto_dispose`（FR-326）：`effectiveImmediately=true`，`true|false`（**默认 false**）；宽限后是否自动下发 `DisposeOrphanRuntime`，关则仅列表/日志，管理员手动确认
  - `platform.public_base_url`（FR-405）：平台生成绝对链接的唯一公共基址，必须为无查询参数、无 fragment 的完整 HTTP 或 HTTPS 地址；签发邀请时据此生成 `<base>/invite#<token>`，未配置或非法时拒绝签发，绝不从请求 Host 或转发头推断。无 TLS 的自托管内网可使用 HTTP，公网部署应使用 HTTPS。
  - `invite.smtp.host` / `invite.smtp.port` / `invite.smtp.username` / `invite.smtp.password` / `invite.smtp.from`（FR-405）：独立于告警通道的邀请邮件配置；密码仅接受 `${ENV_VAR}`，GET 仅回显“已配置”状态。邮件未配置或投递失败时邀请仍创建，响应带 `emailDelivery` 与一次性手动发送链接。
  - `github.token`（FR-409）：可选 GitHub API 令牌，自更新（FR-175）与 ServerProbe 制品版本库同步共用；非空时 GitHub API 请求带 `Authorization`，额度从匿名 60 次/时/IP 提升到 5000 次/时。`effectiveImmediately=true`（各调用点发请求时读取生效值，保存即生效、无需重启）；敏感项回显仅掩码（首尾各 3 字符）；接受字面令牌或 `${ENV_VAR}` 引用（引用未配置的环境变量视同未配置），空=清除覆盖回退 `update.github_token` 基线（优先级 settings DB > yml > env）；含空白字符的值整体拒绝（422）。未配置时共享出口 IP 耗尽匿名限额即同步 403，错误信息带配额重置时间。
  - `oauth.auth_code_ttl` / `oauth.access_token_ttl` / `oauth.refresh_token_ttl` / `approval.ticket_ttl` / `jwt.access_ttl` / `jwt.refresh_ttl`：**读取点在新签发/出票时**（`effectiveImmediately=true`：保存后下一次签发/出票即用新值），已签发凭据与已出票的 `exp`/`expires_at` 不变（不追溯、不热改已签发对象）。值须为正 Go duration 且 ≤365 天（默认 `60s` / `1h` / `720h` / `24h`，`jwt.access_ttl` / `jwt.refresh_ttl` 默认取 yml/env 基线 `15m` / `168h`）；非法值整体拒绝（422）。`server.dev_mode` 保持只读：只能经配置文件/环境变量开启，不可后台改。
- **请求**: `{ "values": { "log.level": "debug", "backup.retention_days": "30" } }`

---

## 日志采集配置（FR-502 / FR-503 / FR-504）

> 两层语义：**Worker 覆盖 > 平台默认 > worker.yml 基线**，经心跳下发（≤1 心跳周期生效、无需重启 Worker）。平台键 `log.acq.*`，节点级覆盖写作 `log.acq.*@node:<nodeUuid>`。键清单：`log.acq.rules_enabled`（规则引擎）/ `log.acq.realtime_tail`（实时采集应急开关）/ `log.acq.gz_import_enabled`（gz 导入总开关）/ `log.acq.gz_scan_interval`（定时扫描周期）/ `log.acq.path_overrides`（实例路径覆盖 JSON）。参见 `docs/specs/log-config-delivery/spec.md`。

### GET /api/v1/settings/log-acquisition
- **描述**: 读取日志采集的**平台默认**视图
- **权限**: `settings.read` / `settings.write` / `license.read`
- **关联 FR**: FR-503
- **响应** (200): `{ "items": [ { "key", "default", "platform", "effective", "override", "overridden" } ] }`（平台视图下 `override` 恒为空）

### PUT /api/v1/settings/log-acquisition
- **描述**: 写平台默认（批量键值）
- **权限**: `settings.write`；写审计
- **关联 FR**: FR-503
- **请求**: `{ "values": { "log.acq.rules_enabled": "false", ... } }`。仅接受上述 5 个键，含其它键整体拒绝（422）。值语义逐项校验：布尔项 `true|false`；`gz_scan_interval` 按下方校验口径；`path_overrides` 留空或 JSON 对象文本，且逐条校验（2026-10-20）：键须为规范的 `inst:<十进制ID>`；值须非空、**非绝对路径**、不含 Windows 盘符/UNC、折叠 `..` 后不得逃出实例工作目录、首尾不得有空白。任一不合返回 422 `BUSINESS_ERROR`。
- **`log.acq.gz_scan_interval` 校验口径**（顺序敏感；前端 `validateSettingDraft` 与后端 `validateSettingValue` 逐层对齐）：
  - 空 / 纯空白 ⇒ 合法，语义是**未配置**：Worker 回落该节点 `worker.yml` 的 `log_ingest.archive_scan_interval` 基线。它**不是**「关闭定时扫描」——要停定时扫描只有把 `log.acq.gz_import_enabled` 置 `false`
  - `time.ParseDuration` 失败或 `d <= 0` ⇒ 拒（含 `0s`：零周期属语义非法，提示不混入越界文案）
  - `d > math.MaxInt32` 毫秒（≈ 24.855 天）⇒ 拒。下发载体是 int32 毫秒，超限会被截断成错值——`720h`（30 天）截成负数后被 Worker 当作「未配置」，`1200h`（50 天）截成 ≈ 6.96 小时并按错误周期扫描
  - `d < 1ms` ⇒ 拒。不足 1ms 会被截断成 0，语义变回「未配置」
  - 错误文案语义：后端逐层给不同提示（「须留空或为正的 Go duration」/「上限约 24 天（协议以 int32 毫秒下发）」/「不得小于 1ms」）；前端用两条独立 i18n key 分别提示「请调小」与「请调大」。前端上界比较前先截断到整毫秒（对齐后端 `d/time.Millisecond` 的整数除法），故 `2147483647.5ms` 合法、`2147483648ms` 被拒
- **生效**: 经心跳下发 Worker（`effectiveImmediately=false`）

### GET /api/v1/nodes/:id/settings/log-acquisition
- **描述**: 读取某节点的**对照视图**（平台默认 / 本节点生效值 / 是否被覆盖）+ 节点名
- **权限**: `node.read` / `node.manage`
- **关联 FR**: FR-503
- **响应** (200): 同平台视图，另含 `nodeUuid` / `nodeName`；`overridden=true` 表示该键**存在**节点级覆盖——**空串也是显式覆盖**（对 `gz_scan_interval` 而言即「本节点回落 `worker.yml` 基线，且**不再继承平台默认**」，不是「关闭定时扫描」；对 `path_overrides` 而言即「无路径覆盖」）

### PUT /api/v1/nodes/:id/settings/log-acquisition
- **描述**: 写某节点的采集覆盖（仅平台管理员）；写审计 `node.log_acq.override.set`
- **权限**: `node.read` 或 `node.manage`
- **请求/校验**: 同平台端点（键必须属于上述 5 项；服务端自动加 `@node:<uuid>` 后缀，客户端不需要拼），含 `gz_scan_interval` 的 1ms～`math.MaxInt32` 毫秒上下界判据；节点级置空 = 本节点回落 `worker.yml` 基线（覆盖优先于平台值，不会继承平台默认）

### DELETE /api/v1/nodes/:id/settings/log-acquisition
- **描述**: 清除节点级覆盖（恢复继承平台默认，幂等）；仅平台管理员；写审计 `node.log_acq.override.clear`
- **权限**: `node.read` 或 `node.manage`
- **查询**: 可选 `?key=<平台键>` 只清一项；缺省清全部 5 项

> 节点**彻底删除**（`Purge`）时在同一事务内清理该节点全部 `log.acq.*@node:<uuid>` 键；软删除 / 归档**不清理**（归档节点可恢复，其配置保留）。

## 无主运行时反向对账（FR-326）

> Worker 心跳 `instances` 清单与 CP `instances` 表比对：Worker 有、CP 无记录（含软删视为无）→ 记 `orphan_runtimes`；宽限期默认 10m、**默认不自动杀**。处置只清 Worker 运行态（Kill + 注册移除 + PID/sock），**不删工作目录、不重建 CP 实例**。见 ADR-079、`docs/specs/instance-reverse-reconcile/spec.md`。

### GET /api/v1/orphan-runtimes
- **描述**: 列出无主运行时跟踪记录
- **权限**: 平台管理员
- **关联 FR**: FR-326
- **查询**:
  - `status`：可选 `pending` / `confirmed` / `disposed` / `cancelled`（指定时忽略 activeOnly）
  - `activeOnly`：默认 `true`（仅 pending+confirmed）；`0`/`false` 返回含终态
  - `limit`：默认 100
- **响应** (200): `{ "items": [ { "uuid", "nodeUuid", "instanceUuid", "workerState", "workerPid", "status", "firstSeenAt", "lastSeenAt", "disposedAt?", "disposeMode?", "lastError?" } ] }`

### GET /api/v1/orphan-runtimes/:uuid
- **描述**: 单条无主运行时详情
- **权限**: 平台管理员
- **错误**: 404 `ORPHAN_RUNTIME_NOT_FOUND`

### POST /api/v1/orphan-runtimes/:uuid/dispose
- **描述**: 管理员手动确认处置：CP 经 gRPC 调 Worker `DisposeOrphanRuntime`，成功后状态 `disposed`、`disposeMode=manual`；写审计 `orphan_runtime.dispose_manual`
- **权限**: 平台管理员
- **响应** (200): 更新后的记录
- **错误**: 404 `ORPHAN_RUNTIME_NOT_FOUND` | 409 `ORPHAN_RUNTIME_NOT_ACTIVE`（已 disposed/cancelled）| 503 `NODE_OFFLINE` | 502 `DISPOSE_FAILED`（含老 Worker Unimplemented）

---

## 面板自更新（FR-081 / FR-175 / FR-182 / FR-186 / FR-190）

> Control Plane 与各节点 Worker 的二进制在线升级与回滚（ADR-020 / ADR-036 §7 / ADR-042）。均挂运营者浏览器 JWT 入口、**仅平台管理员**。
> **更新源**（FR-175，见 ADR-036 §7）：默认**原生读 GitHub Releases API**（`control-plane.yml` 的 `update.github_repo`，默认 `wcpe/JianManager`），`update.channel` 选 `stable`（取 `/releases/latest` 最新正式）或 `prerelease`（取滚动 `latest` 预发布，FR-182 由 `nightly` 改名）；sha256 取自 release 的 `checksums.txt` 资产（ADR-036 §2 契约），资产名按 ADR-036 §1 命名 `<component>-<os>-<arch>[.exe]` 反解。`update.github_token` 可选，提升 GitHub API 限流额度（匿名 60 次/时）。`github_repo` 为空且 `feed_url` 非空时**回退**原 feed JSON 路径（FR-081）；二者均空即未配置。下载经 FR-174 出站代理。
> 升级类操作写审计（detail 仅含版本/节点元数据，绝不含下载 url 或凭据）。升级流程：下载目标版本制品 → **sha256 校验** → 替换二进制 → 平滑重启；Worker 升级经 CP gRPC 编排（`GetVersion`/`UpgradeWorker`），daemon 模式下不杀运行中的游戏服。
> **升级前自动备份 + 一键回滚**（FR-182，见 ADR-042）：升级（CP 自升 / 节点升）在替换前把当前二进制 + 版本/sha256 备份到数据根 `cache/selfupdate-backup/<component>`（每组件单份，覆盖上一份）。`check` 透出各组件 `backupVersion`，可一键回滚到上一版（校验备份 sha256 → 换回 → 平滑重启）；节点回滚经 gRPC `UpgradeWorker(action=rollback)`，Worker 走本地备份不下载。无备份返回 `UPDATE_NO_BACKUP`。
> **Worker 二进制 CP 代理缓存下发**（FR-190，见 ADR-059）：节点升级前，CP 按当前 `version.Version + os + arch` 从 self-update feed/GitHub release artifact 下载并 sha256 校验 Worker 二进制，缓存到数据根 `cache/worker-assets/<version>/<os>-<arch>/`，再向 Worker 下发 CP-local 下载 URL + sha256；Worker 升级无需访问公网 release 源。CP-local 下载 URL 使用短期 query token，审计不记录 token 明文；`purpose=upgrade` token 必须绑定 `nodeUuid`，安装 token 与升级 token 分开签发。

### GET /api/v1/self-update/check
- **描述**: 返回**服务端缓存的上次成功检查结果**（FR-186），**不触发 live 网络调用**（毫秒级返回，进系统更新页即时回显）。缓存空时返回 `cached:false` 的最小结果（仅当前 `configured`/`source` + CP 本机当前版本），由前端据此触发一次 `refresh`。live 检查走 `POST /self-update/check/refresh`
- **权限**: 平台管理员
- **关联 FR**: FR-186、FR-081、FR-175、FR-182
- **响应** (200): `{ "configured", "latestVersion", "notes", "source", "controlPlane": ComponentStatus, "nodes": [ComponentStatus], "cached", "checkedAt?" }`，其中 `cached`（FR-186）报告本结果是否命中缓存、`checkedAt`（FR-186，ISO 时间，缓存空时省略）为上次成功检查时刻；`source` 标更新源（`github:owner/repo@channel` | `feed` | 空），`ComponentStatus = { "nodeId?", "nodeUuid?", "name?", "online", "currentVersion", "os", "arch", "updateAvailable", "artifactAvailable", "backupVersion?" }`；`backupVersion`（FR-182）为升级前备份的版本，非空时该组件可一键回滚
- **错误**: 502 `UPDATE_CHECK_FAILED`（读取缓存失败，罕见）

### POST /api/v1/self-update/check/refresh
- **描述**: 显式触发一次 **live 检查更新**并更新缓存（FR-186）——按配置的更新源（GitHub Releases 或 feed）解析最新版本，经 gRPC `GetVersion` 实时拉取各节点当前版本与 `backupVersion`，对比标注是否有更新及是否有匹配平台（component+os+arch）的制品；**成功后 upsert 覆盖服务端缓存**并返回最新结果（`cached:true` + `checkedAt`）。**失败时不清缓存**（断网/限流后 `GET /check` 仍可回显上次结果）。「检查更新」按钮与进页后台静默刷新均调此。未配源不报错，返回 `configured:false` 的可渲染结果（同样写缓存）
- **权限**: 平台管理员
- **关联 FR**: FR-186、FR-081、FR-175、FR-182
- **请求**: 无
- **响应** (200): 同 `GET /check` 的结构，`cached:true` + `checkedAt` 为本次检查时刻
- **错误**: 429 `UPDATE_RATE_LIMITED`（GitHub API 限流，可配 github_token 提额）| 502 `UPDATE_CHECK_FAILED`（拉取/解析更新源失败）

### POST /api/v1/self-update/control-plane/upgrade
- **描述**: 升级 CP 自身（下载 → sha256 校验 → 替换 → 平滑重启）。替换成功后异步延迟重启，先返回 202
- **权限**: 平台管理员
- **关联 FR**: FR-081、FR-175
- **请求**: `{ "version": "可选，留空取更新源最新" }`
- **响应** (202): `{ "status": "restarting", "fromVersion", "toVersion" }`
- **错误**: 409 `UPDATE_NOT_CONFIGURED` / `UPDATE_ALREADY_LATEST` | 422 `UPDATE_NO_ARTIFACT`（更新源无匹配本平台制品）| 429 `UPDATE_RATE_LIMITED` | 502 `UPDATE_FAILED`
- **审计**: `self_update.control_plane`

### POST /api/v1/self-update/control-plane/rollback
- **描述**: 回滚 CP 自身到升级前备份（FR-182）。校验备份 sha256 → 换回备份二进制 → 平滑重启。替换成功后异步延迟重启，先返回 202。不依赖更新源/网络
- **权限**: 平台管理员
- **关联 FR**: FR-182
- **请求**: 无
- **响应** (202): `{ "status": "restarting", "fromVersion", "toVersion"(回滚到的备份版本) }`
- **错误**: 409 `UPDATE_NO_BACKUP`（无可回滚的备份）| 502 `UPDATE_FAILED`（回滚失败，如备份 sha256 不符）
- **审计**: `self_update.control_plane_rollback`

### POST /api/v1/self-update/nodes/:id/upgrade
- **描述**: 经 gRPC 令目标节点下载校验替换并重启 Worker（daemon 模式下游戏服不掉）。FR-190 起，CP 会先预缓存与当前 CP 版本一致的目标平台 Worker 资产，签发短期下载 token，并把 CP-local URL + sha256 下发给 Worker；若更新源版本与 CP 当前版本不一致则拒绝，避免节点拿到与控制面协议错位的 Worker
- **权限**: 平台管理员
- **关联 FR**: FR-081、FR-175、FR-190
- **请求**: `{ "version": "可选，留空取更新源最新" }`
- **响应** (202): `{ "status": "upgrading", "nodeId", "fromVersion", "toVersion" }`
- **错误**: 409 `UPDATE_NOT_CONFIGURED` | 422 `UPDATE_NO_ARTIFACT` | 429 `UPDATE_RATE_LIMITED` | 503 `NODE_OFFLINE`（节点未连接）| 502 `UPDATE_FAILED`
- **审计**: `self_update.node`

### POST /api/v1/self-update/nodes/:id/rollback
- **描述**: 经 gRPC 令目标节点回滚到其升级前备份（FR-182）。Worker 走本地备份（`UpgradeWorker(action=rollback)`，不下载），校验备份 sha256 → 换回 → 重启 Worker（daemon 模式下游戏服不掉）
- **权限**: 平台管理员
- **关联 FR**: FR-182
- **请求**: 无
- **响应** (202): `{ "status": "rolling-back", "nodeId", "fromVersion", "toVersion" }`
- **错误**: 409 `UPDATE_NO_BACKUP`（节点无可回滚的备份）| 503 `NODE_OFFLINE`（节点未连接）| 502 `UPDATE_FAILED`
- **审计**: `self_update.node_rollback`

### POST /api/v1/self-update/nodes/upgrade-all
- **描述**: 全网逐节点升级编排（串行、异步）。同一时刻仅允许一个 rollout 运行中。`nodeIds` 省略=全部在线节点
- **权限**: 平台管理员
- **关联 FR**: FR-081
- **请求**: `{ "version": "可选", "nodeIds": [1, 2] }`
- **响应** (202): Rollout 快照（见下）
- **错误**: 409 `UPDATE_NOT_CONFIGURED` | 409 `ROLLOUT_BUSY`（已有全网升级进行中）
- **审计**: `self_update.rollout`

### GET /api/v1/self-update/rollout
- **描述**: 查询当前/最近一次全网升级编排进度（逐节点状态）。从未发起过返回 `state=idle` 空快照
- **权限**: 平台管理员
- **关联 FR**: FR-081
- **响应** (200): `{ "rolloutId", "targetVersion", "state"(idle|running|completed), "startedAt", "finishedAt", "total", "succeeded", "failed", "pending", "nodes": [ { "nodeId", "name", "state"(pending|upgrading|succeeded|failed), "fromVersion", "toVersion", "error", "attempts" } ] }`

### GET /api/v1/self-update/worker-assets
- **描述**: 查看 CP 本地已缓存的 Worker 二进制资产元信息（FR-190）。仅列缓存目录中已有 metadata 的条目；若文件损坏或 sha256 不符，`cached=false` 并返回 `lastError`
- **权限**: 平台管理员
- **关联 FR**: FR-190
- **响应** (200): `[ { "version", "os", "arch", "cached", "sha256", "size", "sourceUrl", "cachedAt", "lastError" } ]`
- **错误**: 500 `WORKER_ASSET_LIST_FAILED`

### POST /api/v1/self-update/worker-assets/cache
- **描述**: 手动预缓存目标平台 Worker 二进制资产（FR-190）。CP 按当前 `version.Version` 在更新源中匹配 `component=worker, os, arch`，下载经当前 CP 出站代理，sha256 校验通过后落 `cache/worker-assets`
- **权限**: 平台管理员
- **关联 FR**: FR-190
- **请求**: `{ "os": "linux", "arch": "amd64" }`
- **响应** (200): `{ "version", "os", "arch", "cached": true, "sha256", "size", "sourceUrl", "cachedAt" }`
- **错误**: 409 `UPDATE_NOT_CONFIGURED` | 422 `UPDATE_NO_ARTIFACT` | 502 `WORKER_ASSET_FAILED`
- **审计**: `self_update.worker_asset_cache`（记录 version/os/arch/size，不记录下载 token）

### GET /worker-assets/:version/:os/:arch/worker
- **描述**: Worker 二进制 CP-local 下载端点（FR-190）。该端点不走 JWT，必须携带 CP 签发的短期 query token：`?token=<opaque>`。升级 token 绑定 `version/os/arch/purpose/nodeUuid`；安装 token 绑定 `version/purpose` 并允许 `os/arch` 通配，供安装脚本运行时替换平台模板；默认 TTL 10 分钟。`purpose=install` 且当前版本缓存未命中时，CP 会按更新源即时拉取、校验并缓存后下发。响应为二进制文件流
- **权限**: 短期 Worker 资产下载 token
- **关联 FR**: FR-190
- **响应** (200): `application/octet-stream`
- **错误**: 403 `INVALID_WORKER_ASSET_TOKEN` | 404 `WORKER_ASSET_NOT_CACHED` | 409 `UPDATE_NOT_CONFIGURED` | 422 `UPDATE_NO_ARTIFACT` | 502 `WORKER_ASSET_FAILED`

---

## 客户端分发（频道 + 拉取密钥）

> 运营管理端点（运营者浏览器 JWT 入口，仅平台管理员）。面向玩家公网的 manifest/制品端点见 FR-087。
> 密钥落库只存 SHA-256 哈希，明文仅创建/轮换响应一次性返回、不可二次读取（FR-086、ADR-022）。
> 路径中 `:id` = 频道 slug（channelId）。

### GET /api/v1/client-channels
- **描述**: 列出全部分发频道（含密钥数量）
- **关联 FR**: FR-086
- **权限**: `channel.read` 或 `channel.write`
- **响应** (200):
  ```json
  [ { "id": 1, "channelId": "skyblock-s1", "name": "空岛一服", "description": "",
      "currentVersion": 0, "keyCount": 2, "createdAt": "datetime", "updatedAt": "datetime" } ]
  ```

### POST /api/v1/client-channels
- **描述**: 创建分发频道（每服一个）
- **关联 FR**: FR-086
- **权限**: `channel.write`
- **请求**: `{ "channelId": "skyblock-s1", "name": "空岛一服", "description": "可选" }`
- **响应** (201): 频道对象
- **错误**: 400 `INVALID_CHANNEL_ID`（slug 非法，须 `^[a-z0-9][a-z0-9-]{1,63}$`）| 409 `CHANNEL_EXISTS`

### GET /api/v1/client-channels/:id
- **描述**: 频道详情（含密钥元数据列表，无明文）
- **关联 FR**: FR-086
- **权限**: `channel.read` 或 `channel.write`
- **响应** (200):
  ```json
  { "id": 1, "channelId": "skyblock-s1", "name": "空岛一服", "description": "", "currentVersion": 0,
    "createdAt": "datetime", "updatedAt": "datetime",
    "keys": [ { "id": 10, "name": "正式包", "keyPrefix": "jmck_ab12", "revoked": false,
                "expiresAt": null, "lastUsedAt": null, "createdAt": "datetime" } ] }
  ```
- **错误**: 404 `CHANNEL_NOT_FOUND`

### PUT /api/v1/client-channels/:id
- **描述**: 更新频道名称/描述（channelId 不可改）
- **关联 FR**: FR-086
- **权限**: `channel.write`
- **请求**: `{ "name": "新名", "description": "新描述" }`
- **响应** (200): 频道对象
- **错误**: 404 `CHANNEL_NOT_FOUND`

### DELETE /api/v1/client-channels/:id
- **描述**: 删除频道及其全部拉取密钥
- **关联 FR**: FR-086
- **权限**: `channel.write`
- **响应** (200): `{ "message": "已删除" }`
- **错误**: 404 `CHANNEL_NOT_FOUND`
- **审计**: `client_channel.delete`

### GET /api/v1/client-channels/:id/keys
- **描述**: 列出频道下拉取密钥（仅元数据，无明文）
- **关联 FR**: FR-086
- **权限**: `channel.read` 或 `channel.write`
- **响应** (200): 密钥元数据数组（同详情 `keys`）
- **错误**: 404 `CHANNEL_NOT_FOUND`

### POST /api/v1/client-channels/:id/keys
- **描述**: 创建拉取密钥；明文随此响应一次性返回，**创建后亦可经 reveal 端点查看**（FR-192：密钥发出后永久使用）。`value` 可选——留空自动生成，填入则用作自定义密钥明文值（管理员自控这把永久 key）
- **关联 FR**: FR-086 / FR-192
- **权限**: `channel.write`
- **请求**: `{ "name": "正式包", "expiresAt": "2027-01-01T00:00:00Z", "value": "自定义值" }`（`expiresAt`/`value` 均可选）
- **响应** (201):
  ```json
  { "id": 10, "name": "正式包", "keyPrefix": "jmck_ab12", "revoked": false, "expiresAt": null,
    "createdAt": "datetime", "revealable": true, "key": "jmck_<明文>" }
  ```
  （`revealable`=后端是否存有可逆加密副本，配了 `JIANMANAGER_CLIENT_KEY_ENC_SECRET` 或 dev 态为 `true`，FR-192）
- **错误**: 404 `CHANNEL_NOT_FOUND` | 400 `INVALID_REQUEST`
- **审计**: `client_key.create`（detail 不含明文，含 `custom` 标记是否自定义值）

### PUT /api/v1/client-channels/:id/keys/:kid
- **描述**: 编辑拉取密钥（FR-192，见 ADR-044）。改名必填；`value` 可选——留空仅改名，填入则改值（重算 `KeyHash` 使鉴权切到新值 + 重写 `KeyEnc` 供查看）。**改值会使持旧值的已分发客户端失效**。取代原「轮换」（已删除）
- **关联 FR**: FR-192
- **权限**: `channel.write`
- **请求**: `{ "name": "灰度", "value": "新密钥明文", "expiresAt": "2027-01-01T00:00:00Z" }`（`value` 可空=只改名；`expiresAt` 不传=保持原过期时间，传 ISO 时间=设置过期时间，传 `null`/空字符串=清空为永不过期）
- **响应** (200): 同创建响应；改值时 `key`=新明文（回显供复制），仅改名/改过期时间时 `key` 为空串
- **错误**: 404 `CHANNEL_NOT_FOUND` / `KEY_NOT_FOUND` | 400 `INVALID_REQUEST`
- **审计**: `client_key.update`（detail 不含明文，含 `valueChanged` 标记是否改值）

### GET /api/v1/client-channels/:id/keys/:kid/reveal
- **描述**: 查看拉取密钥明文（FR-192，见 ADR-044）。密钥改可逆加密存储后管理员可随时查看明文 + 复制；鉴权仍只用哈希比对，行为不变。仅当后端存有可逆加密副本（`KeyEnc`）时可查看
- **关联 FR**: FR-192
- **权限**: `channel.read` 或 `channel.write`
- **响应** (200): `{ "key": "jmck_<明文>" }`
- **错误**: 404 `KEY_NOT_REVEALABLE`（存量老哈希密钥 / 创建时未配 `JIANMANAGER_CLIENT_KEY_ENC_SECRET`，明文不可找回；可经 PUT 改值为已知值后再查看）| 404 `CHANNEL_NOT_FOUND` / `KEY_NOT_FOUND`
- **审计**: `client_key.reveal`（detail 仅元数据 channelId/keyId，**绝不含明文**）
- **备注**: 频道详情/密钥列表的密钥元数据新增派生布尔 `revealable`（= 后端存有 `KeyEnc`），供前端对不可查看的老密钥禁用「查看」并提示；`KeyEnc`/`KeyHash` 本身不序列化

### DELETE /api/v1/client-channels/:id/keys/:kid
- **描述**: 吊销密钥（保留记录、标记 revoked，立即鉴权失效）
- **关联 FR**: FR-086
- **权限**: `channel.write`
- **响应** (200): `{ "message": "已吊销" }`
- **错误**: 404 `CHANNEL_NOT_FOUND` / `KEY_NOT_FOUND`
- **审计**: `client_key.revoke`

### GET /api/v1/client-channels/:id/updater-config
- **描述**: 按频道生成 `jm-updater.json`（FR-259，见 ADR-054）。返回完整配置字段，运营者直接下载放入整合包。FR-256 起不再含签名公钥（验签已去，信任靠 HTTPS + 拉取密钥鉴权，推翻 ADR-022/053）；`coreEndpoint` 配置字段已移除，楔子用 `endpoint + channel` 自动拼接 updater-core 端点。`endpoint` 按 CP 请求推断 API 根路径预填（可改，但必须保持 `/api/v1` 根路径，禁止填写 `/client-channels/...` 后缀）；`key` 留空占位由运营粘贴拉取密钥
- **关联 FR**: FR-259、FR-258
- **权限**: `channel.read` 或 `channel.write`（且需 `node.manage`）
- **鉴权**: **JWT，平台管理员**
- **响应** (200):
  ```json
  { "channel": "skyblock-s1", "key": "", "endpoint": "https://cdn.example.com/api/v1",
    "timeoutSec": 120, "telemetry": true, "bootConfirmSec": 30 }
  ```
- **错误**: 403 `FORBIDDEN`（非平台管理员）| 404 `CHANNEL_NOT_FOUND`

---

## 客户端分发 manifest 与制品（FR-087/088）

> **鉴权分两组、物理隔离（ADR-022/023、contract §4；信任模型见 [ADR-054](../adr/054-updater-arch-simplification.md)）**：
> - **发布/版本管理端点**（运营操作）：`/api/v1` JWT，**仅平台管理员**（同频道管理 FR-086）。`POST .../files`、`POST .../versions`、`GET .../versions`、`GET .../versions/:version`、`POST .../rollback`、`GET/POST .../updater-core/versions`、`PUT .../updater-core/selected`。
> - **消费端点**（玩家）：**拉取密钥**鉴权（请求头 `X-Client-Key`，无 JWT），与运营浏览器入口隔离。`GET .../manifest`、`GET /client-artifacts/:sha256`、`GET .../updater-core`。
>
> 理由：拉取密钥半公开（随整包分发必然泄露），用它鉴权「发布」=严重漏洞。FR-256 起去掉 manifest Ed25519 验签（推翻 ADR-022/053）——私钥在服务器上验签形同虚设（服务器被攻破即私钥泄露），信任靠 **HTTPS + 拉取密钥鉴权 + sha256 完整性校验**。**版本历史仅管理面可见，玩家侧只认 latest**（FR-088）。

### POST /api/v1/client-channels/:id/files
- **描述**: 上传客户端文件制品（入 FR-045 制品库 `type=client-file`，按制品自身 sha256 内容寻址去重）。返回的 `sha256` 即 manifest `files[].artifact.sha256`
- **关联 FR**: FR-087
- **权限**: `dist.publish` 或 `channel.write`
- **鉴权**: **JWT，平台管理员**（运营操作）
- **请求**: `multipart/form-data` — `file`（必）、`codec`（可，`zstd`|`none`）、`expectedSha256`（可，制品自身 sha256 校验）
- **响应** (201): `{ "sha256": "ef56…", "md5": "cd34…", "size": 45678, "codec": "zstd" }`（`md5` 供发布向导填 `file.md5`；codec=none 时制品即原始内容，`sha256`/`md5`/`size` 可直接作 `files[]` 的解压后字段）
- **错误**: 400 `INVALID_REQUEST`（缺 file）| 404 `CHANNEL_NOT_FOUND` | 422 `CHECKSUM_MISMATCH`
- **审计**: `client_file.publish`

### POST /api/v1/client-channels/:id/uploads
- **描述**: 大文件**分块上传**初始化（FR-251，增强 FR-088 单次上传）。声明文件总大小 → 建上传会话 → 返回 `uploadId` 与服务端敲定的 `chunkSize`/`chunkCount`（前端据此切片）。用于 4G+ 整合包，避免单请求超时、无进度、失败整传重来
- **关联 FR**: FR-251
- **权限**: `dist.publish` 或 `channel.write`
- **鉴权**: **JWT，平台管理员**（运营操作，与 `POST .../files` 同组）
- **请求**: `{ "filename": "pack.zip", "totalSize": 5368709120, "chunkSize": 8388608 }`（`totalSize` 必 >=0，**0=空文件**（整合包常见 `.gitkeep`/空配置）此时 `chunkCount=0`、无片可传、直接 complete 落空内容；`chunkSize` 可空，<=0 用默认 8 MiB，越界夹取到 [1 MiB, 64 MiB]）
- **响应** (201): `{ "uploadId": "a1b2…", "chunkSize": 8388608, "chunkCount": 640 }`
- **错误**: 400 `INVALID_REQUEST` / `INVALID_UPLOAD_INIT`（totalSize<0）| 404 `CHANNEL_NOT_FOUND`

### PUT /api/v1/client-channels/:id/uploads/:uploadId/chunks/:index
- **描述**: 上传第 `index`（0 基）个分片。**幂等**——重传同 index 覆盖，支持失败重试；分片先落临时文件再原子 rename，避免半写脏片被 complete 采纳
- **关联 FR**: FR-251
- **权限**: `dist.publish` 或 `channel.write`
- **鉴权**: **JWT，平台管理员**
- **请求**: body 为该分片**原始字节**（`application/octet-stream`，流式落盘、不缓冲整片进内存）；非末片须恰为 `chunkSize`，末片为末段余量
- **响应** (200): `{ "received": 12, "total": 640 }`（已收片数 / 总片数）
- **错误**: 400 `INVALID_REQUEST`（序号非法）/ `INVALID_CHUNK_INDEX`（越界）| 403 `UPLOAD_CHANNEL_MISMATCH` | 404 `UPLOAD_NOT_FOUND`（会话不存在 / 已过期）| 422 `INVALID_CHUNK_SIZE`（字节数不符）

### POST /api/v1/client-channels/:id/uploads/:uploadId/complete
- **描述**: 完成分块上传。校验分片齐全 + 总字节匹配 → 顺序拼装（`io.MultiReader` 流式，不额外落整文件）喂入 FR-045 制品库（同 `POST .../files` 的内容寻址 CAS）→ 返回与单次上传**逐字段一致**的结果 → 清理临时分片
- **关联 FR**: FR-251
- **权限**: `dist.publish` 或 `channel.write`
- **鉴权**: **JWT，平台管理员**
- **请求**: `{ "codec": "none", "expectedSha256": "ef56…" }`（**均可选**，请求体可空；codec 空补 `none`）
- **响应** (201): `{ "sha256": "ef56…", "md5": "cd34…", "size": 5368709120, "codec": "none" }`（同 `POST .../files`，即 manifest `files[].artifact.sha256`）
- **错误**: 403 `UPLOAD_CHANNEL_MISMATCH` | 404 `UPLOAD_NOT_FOUND` | 422 `UPLOAD_INCOMPLETE`（缺片）/ `INVALID_CHUNK_SIZE`（拼装总字节不符）/ `CHECKSUM_MISMATCH`（expectedSha256 不符）
- **审计**: `client_file.publish`（detail 含 `via: "chunked"`）

### DELETE /api/v1/client-channels/:id/uploads/:uploadId
- **描述**: 弃单——移除上传会话 + 清临时分片。幂等（会话不存在亦返回 204）。前端取消上传时调用；空闲超 1h 的会话由后台 TTL 自动回收，CP 重启清残留分片
- **关联 FR**: FR-251
- **权限**: `dist.publish` 或 `channel.write`
- **鉴权**: **JWT，平台管理员**
- **响应**: `204 No Content`
- **错误**: 403 `UPLOAD_CHANNEL_MISMATCH`（跨频道弃他人会话）

### POST /api/v1/client-channels/:id/files/precheck
- **描述**: 批量**秒传预查**（FR-346，增强 FR-250/251）。前端上传前算好各文件**原始内容** sha256，一个请求查 ≤500 个：命中制品库（发布链路恒 `codec=none`，`assets.sha256` 即原始内容 hash，见 spec §2 对齐语义）且 `size` 精确相等者返回与真上传**同构**的结果——前端跳过字节上传直接引用既有制品。命中 bump `last_used_at`；只读预查不产生审计。历史 `codec≠none` 制品天然不命中（其 sha256 为压缩态 hash），无错误引用风险
- **关联 FR**: FR-346
- **权限**: `dist.publish` 或 `channel.write`（且需 `node.manage`）
- **鉴权**: **JWT，平台管理员**（运营操作，与 `POST .../files` 同组）
- **请求**: `{ "files": [ { "sha256": "ab34…64hex", "size": 12345 } ] }`（1..500 项；sha256 大小写不敏感、归一小写；size ≥ 0）
- **响应** (200): `{ "results": [ { "sha256": "ab34…", "hit": true, "result": { "sha256": "ab34…", "md5": "…", "size": 12345, "codec": "none" } }, { "sha256": "cd56…", "hit": false } ] }`（与请求顺序对齐、等长；`result` 与 `POST .../files` 返回同构）
- **错误**: 400 `INVALID_REQUEST`（files 空 / sha256 非 64 hex / size<0）/ `BATCH_LIMIT_EXCEEDED`（>500 项）| 404 `CHANNEL_NOT_FOUND`

### POST /api/v1/client-channels/:id/files/batch
- **描述**: **小文件聚合上传**（FR-346）。一个 multipart 请求携带多个 ≤8 MiB 小文件（≤200 个 / 总 ≤32 MiB），替代逐文件三段分块协议；每项逐个喂入同一 CAS（`Ingest` 按声明 sha256 强校验 + 去重），结果与单次/分块上传**逐字段一致**。**fail-fast**：任一文件校验失败即中止返回错误，已入库的前序文件保留（CAS 无引用制品无害，重试整批即秒传）。>8 MiB 文件仍走 FR-251 分块协议
- **关联 FR**: FR-346
- **权限**: `dist.publish` 或 `channel.write`（且需 `node.manage`）
- **鉴权**: **JWT，平台管理员**
- **请求**: `multipart/form-data`，part 顺序强约束——首 part 字段 `meta`（JSON 数组 `[{ "filename": "a.jar", "size": 2048, "sha256": "ab34…64hex" }]`，sha256 必填），随后**恰好 len(meta) 个**字段 `files` 的 part 与 meta 同序（原始字节）
- **响应** (201): `{ "results": [ { "sha256": "ab34…", "md5": "…", "size": 2048, "codec": "none" } ] }`（与 meta 顺序对齐、等长）
- **错误**: 400 `INVALID_REQUEST`（multipart/meta 非法、首 part 非 meta、files part 数与 meta 不符）/ `BATCH_LIMIT_EXCEEDED`（>200 个 / 单文件 >8 MiB / 总 >32 MiB）| 404 `CHANNEL_NOT_FOUND` | 422 `CHECKSUM_MISMATCH`（字节与声明 sha256 不符，含长度不符）
- **审计**: `client_file.publish`（**每批 1 条**，detail 含 `via: "batch"`、`count`、`totalBytes`）

### POST /api/v1/client-channels/:id/versions
- **描述**: 发布版本并切 latest 指针。`version` 由服务端**单调递增分配**（防降级基准，contract §3），不接受客户端指定
- **关联 FR**: FR-087
- **权限**: `dist.publish` 或 `channel.write`
- **鉴权**: **JWT，平台管理员**（运营操作）
- **请求**:
  ```json
  { "files": [ { "path": "mods/foo.jar", "sha256": "ab12…", "md5": "cd34…", "size": 123456,
                 "sync": "strict", "platform": null,
                 "artifact": { "sha256": "ef56…", "size": 45678, "codec": "zstd" } } ],
    "managedDirs": ["mods", "config"],
    "cleanExclude": ["玩家mod", "custom-mods"],
    "agent": { "wedge": { "version": 3 }, "core": { "version": 5, "platforms": { "windows": { "artifact": { "sha256": "…", "size": 0, "codec": "zstd" } } } } },
    "note": "首发" }
  ```
  - `files` 必填且非空；`path` 须 POSIX 相对路径不逃逸；`sync∈{strict,once,ignore}`；`platform∈{null,windows,macos,linux}`；非 `ignore` 文件须带 `artifact.sha256`
  - `managedDirs`（FR-255 扩语义）：托管/自动清理目录，可含嵌套路径串（如 `config/foo`，客户端前缀匹配）；含哨兵 `"*"` 时语义 = 清空整个 gameDir（删清单未列的一切，玩家区 + `cleanExclude` 除外）；留空则不自动清理
  - `cleanExclude`（FR-255，可选）：运营自定义追加排除，命中前缀的路径永不删（叠加在玩家区 `PLAYER_ZONE` 之上）；不得为 `"*"`（与哨兵冲突）、不得路径逃逸；空则省略（`omitempty`，老 manifest JSON 不变）
- **响应** (201): `{ "id": 1, "channelId": "skyblock-s1", "version": 1, "note": "首发", "createdAt": "datetime" }`
- **错误**: 400 `INVALID_REQUEST` / `INVALID_VERSION_FILES`（清单非法，含具体原因）| 404 `CHANNEL_NOT_FOUND`
- **审计**: `client_version.publish`

### GET /api/v1/client-channels/:id/versions
- **描述**: 版本历史列表（版本号 DESC）。**仅管理面**——玩家侧只认 latest，不经此端点拉取任意版本（FR-088）
- **关联 FR**: FR-088
- **权限**: `dist.publish` 或 `channel.write`
- **鉴权**: **JWT，平台管理员**（运营操作）
- **响应** (200): `[ { "version": 2, "note": "…", "fileCount": 3, "createdBy": 1, "createdAt": "datetime", "isLatest": true }, { "version": 1, …, "isLatest": false } ]`
- **错误**: 404 `CHANNEL_NOT_FOUND`

### GET /api/v1/client-channels/:id/versions/:version
- **描述**: 版本详情（含完整文件清单 + 托管目录 + 自更新段），供管理台查看与回滚前确认（FR-088）
- **关联 FR**: FR-088
- **权限**: `dist.publish` 或 `channel.write`
- **鉴权**: **JWT，平台管理员**（运营操作）
- **响应** (200): `{ "version": 1, "note": "…", "createdBy": 1, "createdAt": "datetime", "isLatest": false, "managedDirs": ["mods"], "cleanExclude": ["custom-mods"], "files": [ { "path": "mods/foo.jar", "sha256": "…", "md5": "…", "size": 0, "sync": "strict", "platform": null, "artifact": { … } } ], "agent": { … } }`
- **错误**: 400 `INVALID_REQUEST`（版本号非法）| 404 `CHANNEL_NOT_FOUND` / `VERSION_NOT_FOUND`

### GET /api/v1/client-channels/:id/files/content
- **描述**: 按制品 `sha256` 读取 client-file 制品内容用于**管理台文本预览**（FR-214，复用 FR-213 共享文件浏览器预览发布草稿/版本文件）。**只读**。玩家消费端点 `GET /client-artifacts/:sha256` 走拉取密钥、与浏览器 JWT 入口物理隔离（ADR-022/023），管理台无拉取密钥不能复用之取内容预览，故补此 JWT 路径。降级由 `kind` 显式表达，前端据此渲染或降级（不可预览必可下载）
- **关联 FR**: FR-214 | **鉴权**: **JWT，平台管理员**（运营操作）
- **权限**: `dist.publish` 或 `channel.write`
- **查询参数**: `sha256`（必，制品自身 sha256 = `files[].artifact.sha256`）
- **响应** (200): `{ "kind": "text"|"binary"|"too-large", "content": "…", "size": 45678, "codec": "none" }`
  - `kind=text`：`content` 为 UTF-8 文本；`kind=binary`（含 NUL 或已压缩制品，本期发布恒 `codec=none`，`zstd` 等不在管理面解压）/`kind=too-large`（超 1 MiB 不读全量）：仅 `size`/`codec`，无 `content`，前端降级为「仅下载」
- **错误**: 400 `INVALID_REQUEST`（缺 sha256）| 403 `FORBIDDEN`（非平台管理员）| 404 `ARTIFACT_NOT_FOUND` | 410 `ARTIFACT_LOST`（外置对象已确认缺失，重传同内容可自愈）

### GET /api/v1/client-channels/:id/files/download
- **描述**: 按制品 `sha256` 下载 client-file 制品（**管理台**，FR-214）。与上同理：浏览器需一个 JWT 下载入口（含预览降级态的下载兜底），与玩家拉取密钥制品端点隔离。s3 制品 **CP 经 BlobStore 代理直流、不走 302**（浏览器 axios blob fetch 跨域跟随预签名 URL 会撞对象存储 CORS；管理面低频运维动作，CP 中继代价可接受，FR-347/ADR-073 决策 6）
- **关联 FR**: FR-214, FR-347 | **鉴权**: **JWT，平台管理员**（运营操作）
- **权限**: `dist.publish` 或 `channel.write`
- **查询参数**: `sha256`（必）
- **响应** (200): 制品二进制（`Content-Disposition: attachment`）。local 支持 `Range`（`http.ServeContent`）；s3 代理直流带 `Content-Length`
- **错误**: 400 `INVALID_REQUEST`（缺 sha256）| 403 `FORBIDDEN` | 404 `ARTIFACT_NOT_FOUND` | 410 `ARTIFACT_LOST`（外置对象已确认缺失，重传同内容可自愈）

### POST /api/v1/client-channels/:id/rollback
- **描述**: 运营回滚——取历史版本 `sourceVersion` 的内容，**以更高版本号重发为新 latest**（保持 `version` 单调，客户端按防降级正常前进、不被拒，ADR-022 §3 / contract §3）。不下发更低版本号
- **关联 FR**: FR-088
- **权限**: `dist.publish` 或 `channel.write`
- **鉴权**: **JWT，平台管理员**（运营操作）
- **请求**: `{ "sourceVersion": 1, "note": "可选，空则生成「回滚至 vN」" }`
- **响应** (201): `{ "id": 7, "channelId": "skyblock-s1", "version": 3, "sourceVersion": 1, "note": "回滚至 v1", "createdAt": "datetime" }`
- **错误**: 400 `INVALID_REQUEST`（缺/非法 sourceVersion）| 404 `CHANNEL_NOT_FOUND` / `VERSION_NOT_FOUND`
- **审计**: `client_version.rollback`

### GET /api/v1/client-dist/events
- **描述**: 拉取/下载明细检索（FR-093 全链路追踪；FR-249 错误追踪；FR-265 日志 Tab 兼容入口）。拉取失败（含 401 鉴权失败）也记录事件并带语义错误码 `errCode`。明细短保留（默认 14 天滚动清理）；发布事件审计见 `/audit`（`client_*.publish`/`rollback`）
- **关联 FR**: FR-093、FR-249、FR-265
- **权限**: `dist.publish` 或 `channel.write`
- **鉴权**: **JWT，平台管理员**
- **查询参数**: `channelId` / `machineId` / `ip` / `kind`(manifest|artifact) / `outcome`(success|failure，空=全部；failure⟺status≥400，success⟺0<status<400 含 200/206/304) / `errCode`(精确筛，如 `INVALID_CLIENT_KEY`) / `version` / `since`(RFC3339) / `until`(RFC3339) / `limit`(默认 200，上限 1000)
- **响应** (200): `[ { "id", "channelId", "machineId", "ip", "kind", "version", "artifactSha", "bytes", "status", "errCode", "errReason", "method", "path", "etag", "durationMs", "createdAt" } ]`（created_at DESC）。`errCode` 成功事件为空、失败事件填语义码（`INVALID_CLIENT_KEY`/`NO_LATEST_VERSION`/`ARTIFACT_NOT_FOUND`/`SIGN_KEY_NOT_CONFIGURED`/`CHANNEL_NOT_FOUND`/`INTERNAL_ERROR`）

### GET /api/v1/client-dist/events/search
- **描述**: 分发请求日志分页检索（FR-265）。在兼容 `/client-dist/events` 数组响应的基础上，提供日志 Tab 使用的分页对象，并支持运行态维度筛选。
- **关联 FR**: FR-265 | **鉴权**: **JWT，平台管理员**
- **权限**: `dist.ops.read`（且需 `node.manage`）
- **查询参数**: 兼容 `/client-dist/events` 的 `channelId` / `machineId` / `ip` / `kind` / `outcome` / `errCode` / `version`，并新增 `artifactSha` / `runtimeVersion` / `coreVersion` / `platform` / `lag` / `page`(默认 1) / `pageSize`(默认 100，上限 500)
- **响应** (200): `{ "items":[{ "id", "channelId", "machineId", "ip", "kind", "version", "artifactSha", "bytes", "status", "errCode", "errReason", "method", "path", "etag", "durationMs", "createdAt" }], "page":1, "pageSize":100, "total":1234 }`

### GET /api/v1/client-dist/events/:id
- **描述**: 单条分发请求脱敏详情（FR-265）。仅返回白名单请求/响应头；`X-Client-Key` 只保存 `present`/脱敏标记，绝不保存明文。
- **关联 FR**: FR-265 | **鉴权**: **JWT，平台管理员** | **审计**: `client_dist_event.detail`
- **权限**: `dist.ops.read`（且需 `node.manage`）
- **响应** (200): `{ "id", "channelId", "machineId", "ip", "kind", "version", "artifactSha", "bytes", "status", "errCode", "errReason", "method", "path", "etag", "durationMs", "createdAt", "requestHeaders":{}, "responseHeaders":{} }`
- **错误**: 400 `INVALID_REQUEST`（事件 ID 非法）| 404 `EVENT_NOT_FOUND`

### GET /api/v1/client-dist/realtime
- **描述**: 分发请求近实时聚合（FR-265 监控 Tab）。只统计 manifest/artifact HTTP 请求健康度，不混入客户端更新成功率或运行版本。
- **关联 FR**: FR-265 | **鉴权**: **JWT，平台管理员**
- **权限**: `dist.ops.read`（且需 `node.manage`）
- **查询参数**: `channelId`（可选）
- **响应** (200): `{ "summary1h":{ "manifestPulls", "artifactPulls", "errorRequests", "activeMachines" }, "requestRate24h":[{ "ts", "manifest", "artifact", "error" }], "recentErrors":[{ "id", "time", "channelId", "kind", "target", "ip", "status", "errCode" }], "topIps1h":[{ "ip", "count" }] }`

### GET /api/v1/client-dist/clients
- **描述**: 客户端运行态聚合（FR-265 客户端 Tab）。读取启动心跳最新态与 `client_telemetry` 更新结果；不承诺“在线客户端”。
- **关联 FR**: FR-265 | **鉴权**: **JWT，平台管理员** | **审计**: `client_dist_clients.query`
- **权限**: `dist.ops.read`（且需 `node.manage`）
- **查询参数**: `channelId`（可选）、`range`(`24h`|`7d`|`30d`|`90d`，默认 `7d`)
- **响应** (200): `{ "channelId", "from", "to", "summary":{ "recentStarted", "todayStarted", "recentStarts", "todayStarts", "updateSuccessRate", "updateFailureRate" }, "items":[{ "channelId", "machineId", "playerName", "ip", "platform", "javaVersion", "launcher", "coreVersion", "localVersion", "firstSeenAt", "lastHeartbeatAt" }], "runtimeVersionDist":[{ "version", "count" }], "coreVersionDist":[{ "value", "count" }], "platformDist":[{ "value", "count" }], "launcherDist":[{ "value", "count" }], "lagDist":[{ "lag", "count" }], "updateResultSeries":[{ "ts", "success", "failStatic", "rolledBack", "error" }] }`

### POST /api/v1/client-channels/:id/telemetry/heartbeat
- **描述**: updater-core 启动心跳（FR-265）。按 `channel_id + machine_id` upsert `client_runtime_states`，只更新运行态，不写 `client_telemetry`，因此不会污染更新成功率。`playerName` 优先兼容 `X-Player-Name`，为空时按 `channel + X-Machine-Id + X-Install-Id` 从 `client_security_profiles` 反查最近安全画像补全。
- **关联 FR**: FR-265 | **鉴权**: 玩家侧拉取密钥（`X-Client-Key`，必须属于该频道）
- **权限**: 客户端密钥（`X-Client-Key` + `X-Machine-Id`；`X-Machine-Id` 缺失则不入库）
- **请求头**: `X-Machine-Id`（必需，否则 best-effort 忽略心跳）、`X-Install-Id`（可选但推荐，用于关联安全画像）、`X-Player-Name`（兼容旧客户端，可选且不可信，仅用于观测与排障）
- **请求**: `{ "platform":"windows", "javaVersion":"17.0.10", "launcher":"HMCL", "coreVersion":"3", "localVersion":15 }`
- **响应**: `202 Accepted`
- **错误**: 401 `INVALID_CLIENT_KEY`

### GET /api/v1/client-dist/ip-rules
- **描述**: 列出分发端点 IP 防护规则（FR-096 L7 防护）
- **关联 FR**: FR-096 | **鉴权**: **JWT，平台管理员**
- **权限**: `dist.ops.write` 或 `dist.ops.read`
- **响应** (200): `[ { "id", "cidr", "mode"(deny|allow), "note", "createdBy", "createdAt" } ]`

### POST /api/v1/client-dist/ip-rules
- **描述**: 新增 IP 防护规则（运行时生效、入审计）。`mode=deny` 黑名单（deny 优先）；`mode=allow` 存在即白名单模式
- **关联 FR**: FR-096 | **鉴权**: **JWT，平台管理员**
- **权限**: `dist.ops.write` 或 `dist.ops.read`
- **请求**: `{ "cidr": "1.2.3.4 或 10.0.0.0/8", "mode": "deny|allow", "note": "可选" }`
- **响应** (201): 规则对象 | **错误**: 400 `INVALID_IP_RULE`（CIDR/mode 非法）
- **审计**: `client_ip_rule.add`

### DELETE /api/v1/client-dist/ip-rules/:id
- **描述**: 删除 IP 防护规则（运行时生效、入审计）
- **关联 FR**: FR-096 | **鉴权**: **JWT，平台管理员**
- **权限**: `dist.ops.write` 或 `dist.ops.read`
- **响应** (200): `{ "message": "已删除" }` | **错误**: 404 `IP_RULE_NOT_FOUND`
- **审计**: `client_ip_rule.remove`

### GET /api/v1/client-dist/protection-stats
- **描述**: 防护拦截计数（FR-096 可观测；内存计数、不写库）
- **关联 FR**: FR-096 | **鉴权**: **JWT，平台管理员**
- **权限**: `dist.ops.write` 或 `dist.ops.read`
- **响应** (200): `{ "denyBlocked", "rateLimited", "concurrencyLimited" }`

---

## 客户端分发防护中心（FR-264）

### POST /api/v1/client-security/hello
- **描述**: updater-core 启动早期上报安全画像。`machineId`、`installId`、`channel` 必填；`playerName` 来自 body 或 `X-Player-Name`，可为空且可伪造，仅作粗略排查线索。IP 临时封禁先于密钥校验生效。
- **关联 FR**: FR-264
- **权限**: 客户端密钥（`X-Client-Key`，须绑定 `body.channel`；machineId/installId 必填）
- **鉴权**: 玩家侧拉取密钥（`X-Client-Key`）
- **请求**:
  ```json
  { "channel":"skyblock-s1", "playerName":"Steve", "machineId":"m-1", "installId":"i-1",
    "coreVersion":"5", "wedgeVersion":"3", "manifestVersion":"12",
    "os":"windows", "osVersion":"10", "arch":"amd64", "javaVendor":"Temurin",
    "javaVersion":"17", "javaArch":"amd64", "launcher":"official", "locale":"zh-CN",
    "timezone":"Asia/Shanghai", "memoryTier":"4-8g" }
  ```
- **响应**: `202 Accepted`
- **错误**: 400 `INVALID_REQUEST` | 401 `INVALID_CLIENT_KEY` | 403 `IP_TEMP_BLOCKED` / `CLIENT_KEY_SUSPENDED`

### GET /api/v1/client-dist/security/overview
- **描述**: 防护中心安全总览（画像、风险事件、动作、活跃封禁等聚合）。
- **权限**: `dist.ops.read` 或 `dist.ops.write`
- **鉴权**: JWT，平台管理员
- **响应** (200): `{ "activeDownloads", "downloadBytesPerSecond", "abnormalRequests", "unauthorizedRequests", "forbiddenRequests", "rateLimitedRequests", "blockedIpCount", "throttledKeyCount", "protectedChannelCount", "topIps", "topKeys", "topChannels", "topPlayers" }`

### GET /api/v1/client-dist/security/events
- **描述**: 风险事件列表，按创建时间倒序。
- **权限**: `dist.ops.read` 或 `dist.ops.write`
- **鉴权**: JWT，平台管理员
- **响应** (200): `[ { "id", "subjectType", "subjectValue", "channelId", "machineId", "installId", "playerName", "ip", "keyId", "keyPrefix", "ruleCode", "severity", "scoreDelta", "action", "reason", "createdAt" } ]`

### GET /api/v1/client-dist/security/logs
- **描述**: 客户端分发安全全量日志详情，合并 security hello、风险事件、保护动作、分发请求日志、运行态心跳与更新遥测。管理台「客户端分发安全 / 日志详情」消费此接口。
- **权限**: `dist.ops.read` 或 `dist.ops.write`
- **鉴权**: JWT，平台管理员
- **查询参数**: `type`（可选，`hello|risk|action|request|runtime|telemetry`）、`channelId`、`machineId`、`playerName`、`ip`、`page`、`pageSize`（默认 50，上限 200）
- **响应** (200): `{ "items":[{ "id", "type", "title", "channelId", "machineId", "playerName", "ip", "status", "errCode", "createdAt", "detail" }], "total", "page", "pageSize" }`

### GET /api/v1/client-dist/security/profiles
- **描述**: 客户端安全画像列表，按最近出现倒序。
- **权限**: `dist.ops.read` 或 `dist.ops.write`
- **鉴权**: JWT，平台管理员
- **响应** (200): `[ { "id", "channelId", "machineId", "installId", "playerName", "keyId", "keyPrefix", "lastIp", "coreVersion", "os", "javaVersion", "riskLevel", "protectionState", "lastSeen" } ]`

### GET /api/v1/client-dist/security/ip-analysis
- **描述**: IP 剖析聚合，用于查异常来源 IP。
- **权限**: `dist.ops.read` 或 `dist.ops.write`
- **鉴权**: JWT，平台管理员
- **查询参数**: `limit`（默认 200）
- **响应** (200): `[ { "ip", "requestCount", "rejectCount", "invalidKeyCount", "notFoundCount", "rangeCount", "downloadBytes", "keyCount", "channelCount", "riskScore", "blocked", "lastSeen" } ]`

### GET /api/v1/client-dist/security/player-analysis
- **描述**: 玩家名剖析聚合。玩家名可伪造，不作为可信身份。
- **权限**: `dist.ops.read` 或 `dist.ops.write`
- **鉴权**: JWT，平台管理员
- **查询参数**: `limit`（默认 200）
- **响应** (200): `[ { "playerName", "installCount", "machineCount", "ipCount", "keyCount", "channelCount", "downloadBytes", "abnormalRequests", "riskScore", "lastSeen" } ]`

### GET /api/v1/client-dist/security/actions
- **描述**: 保护动作列表（IP 封禁、key 状态、频道保护等）。
- **权限**: `dist.ops.read` 或 `dist.ops.write`
- **鉴权**: JWT，平台管理员
- **响应** (200): `[ { "id", "targetType", "targetValue", "channelId", "action", "status", "reason", "auto", "expiresAt", "createdBy", "createdAt", "canceledAt" } ]`

### POST /api/v1/client-dist/security/ip-blocks
- **描述**: 手动临时封禁 IP。命中消费端点返回 `IP_TEMP_BLOCKED` + `Retry-After`。
- **权限**: `dist.ops.write`
- **鉴权**: JWT，平台管理员
- **请求**: `{ "ip":"192.0.2.1", "reason":"异常拉取", "ttlSeconds":3600 }`（也兼容 `durationMinutes`）
- **响应** (201): `ClientProtectionAction`
- **错误**: 400 `INVALID_REQUEST`

### POST /api/v1/client-dist/security/ip-blocks/:id/cancel
- **描述**: 取消 IP 临时封禁 / 处置动作，状态置 `canceled`。
- **权限**: `dist.ops.write`
- **鉴权**: JWT，平台管理员
- **响应** (200): `{ "ok": true }`

### POST /api/v1/client-dist/security/keys/:id/state
- **描述**: 切换拉取密钥安全状态：`normal` / `observe` / `throttled` / `suspended` / `revoked`。`suspended` 拉取返回 `CLIENT_KEY_SUSPENDED`。
- **权限**: `dist.ops.write`
- **鉴权**: JWT，平台管理员
- **请求**: `{ "state":"suspended", "reason":"异常拉取" }`
- **响应** (200): `{ "ok": true }`

### PUT /api/v1/client-dist/security/channels/:id/protection
- **描述**: 设置频道保护模式。频道只允许降速 / 降级保护，不做自动封禁。
- **权限**: `dist.ops.write`
- **鉴权**: JWT，平台管理员
- **请求**: `{ "mode":"protected", "reason":"异常流量" }`
- **响应** (200): `{ "ok": true }`
- **错误**: 404 `CHANNEL_NOT_FOUND`

### DELETE /api/v1/client-dist/security/channels/:id/protection
- **描述**: 清除频道保护模式，恢复 `normal`。
- **权限**: `dist.ops.write`
- **鉴权**: JWT，平台管理员
- **响应** (200): `{ "ok": true }`

### GET /api/v1/client-dist/security/groups
- **描述**: 安全分组列表。
- **权限**: `dist.ops.read` 或 `dist.ops.write`
- **鉴权**: JWT，平台管理员
- **响应** (200): `[ { "id", "name", "kind", "targetType", "enabled", "createdBy", "createdAt", "updatedAt" } ]`

### POST /api/v1/client-dist/security/groups
- **描述**: 创建安全分组。
- **权限**: `dist.ops.write`
- **鉴权**: JWT，平台管理员
- **请求**: `{ "name":"高风险 IP", "kind":"manual", "targetType":"ip", "rule":{}, "actionPolicy":{}, "enabled":true }`
- **响应** (201): `ClientSecurityGroup`

### PUT /api/v1/client-dist/security/groups/:id
- **描述**: 更新安全分组。
- **权限**: `dist.ops.write`
- **鉴权**: JWT，平台管理员
- **请求**: 同创建分组
- **响应** (200): `ClientSecurityGroup`

### DELETE /api/v1/client-dist/security/groups/:id
- **描述**: 删除安全分组。
- **权限**: `dist.ops.write`
- **鉴权**: JWT，平台管理员
- **响应** (200): `{ "ok": true }`

### GET /api/v1/client-dist/security/privacy-notice
- **描述**: 防护中心遥测告知文案。
- **权限**: `dist.ops.read` 或 `dist.ops.write`
- **鉴权**: JWT，平台管理员
- **响应** (200): `{ "requiredFields", "diagnosticFields", "notice", "retentionDays" }`

### FR-264 消费端错误码

| 错误码 | HTTP | 说明 |
|---|---:|---|
| `IP_TEMP_BLOCKED` | 403 | IP 被临时封禁，带 `Retry-After` |
| `CLIENT_KEY_SUSPENDED` | 403 | 拉取密钥暂停，带 `Retry-After` |
| `RATE_LIMITED` | 429 | per-key / per-channel 限速，带 `Retry-After` |
| `CHANNEL_PROTECTED` | 429 | 频道保护模式下制品下载降速 / 暂缓，带 `Retry-After` |
| `DOWNLOAD_CONCURRENCY_LIMITED` | 429 | 下载并发过高，带 `Retry-After` |
| `BANDWIDTH_LIMITED` | 429 | 字节配额受限，带 `Retry-After` |
| `ARTIFACT_NOT_ALLOWED` | 403 | 制品不在该 key 所属频道允许范围内 |

---

### GET /api/v1/client-dist/export
- **描述**: 导出当前请求筛选窗口的 KPI 汇总、分发请求事件或安全全量日志 CSV（FR-361）。
- **关联 FR**: FR-361、FR-356、FR-360 | **鉴权**: **JWT，平台管理员** | **审计**: `client_dist.export.csv`
- **权限**: `dist.ops.read` 或 `stats.read`
- **限流**: 按用户 ID（无则 IP）每分钟 1 次；超限返回 `429 RATE_LIMITED` 与 `Retry-After: 60`。
- **查询参数**:
  - `kind`（必填）：`stats-summary` | `dist-events` | `security-logs`。
  - 通用筛选：`channelId`、`range`（`24h`/`7d`/`30d`，统计汇总另支持 `90d`/`180d`）、`days`、`from`/`to`（RFC3339）。
  - 明细筛选：`errCode`、`outcome`（`success`|`failure`）、`ip`、`machineId`、`version`；分发事件另支持 `eventKind`（`manifest`|`artifact`）；安全日志另支持 `type`（`hello`|`risk`|`action`|`request`|`runtime`|`telemetry`）与 `playerName`。
  - `dist-events` / `security-logs` 时间窗不得超过 30 天，超窗返回 400。
- **响应** (200): `text/csv; charset=utf-8`；首字节 UTF-8 BOM，英文 camelCase 表头；文件名 `client-dist-{kind}-{yyyyMMddHHmmss}.csv`。
- **截断**: 数据行最多 10000 行；有更多匹配数据时响应头 `X-Export-Truncated: true`，CSV 末行写 `truncated=true`。
- **隐私**: `playerName` 最长展示 16 字符（前 15 字符 + `…`）；`machineId`/`installId` 为 `前6…后4`，过短为 `***`；不导出密钥明文、完整鉴权 Header 或敏感 request body。
- **错误**: 400 `INVALID_REQUEST` | 403 `FORBIDDEN` | 429 `RATE_LIMITED` | 500 `INTERNAL_ERROR`。

### GET /api/v1/client-dist/stats
- **描述**: 分发统计后台（FR-095）：只读聚合 FR-093/094/092 数据，按频道 + 时间窗
- **关联 FR**: FR-095、FR-356 | **鉴权**: **JWT，平台管理员**
- **权限**: `dist.ops.read` 或 `stats.read` 或 `channel.read`
- **查询参数**: `channelId`（频道）、`days`（窗口天数，默认 30，上限 365）
- **响应** (200): `{ "channelId", "days", "downloads":[{day,requests,bytes}], "versions":[{version,requests}], "results":[{result,count}], "successRate", "failureRate", "rollbackRate", "activeMachines", "topIps":[{ip,count}] }`
- **KPI 语义（FR-356）**: 本端点 `successRate`/`failureRate` 是 **HTTP 请求**成功率（`client_dist_events.status`），**不是**更新成功率；`activeMachines` 为近窗 machineId 去重，无 `activeMachinesExact` 标志，前端回退展示时不得标「精确去重」。更新侧率权威源见下方 observability `summary`。

### GET /api/v1/client-dist/observability
- **描述**: 客户端分发**观测数据底座**（FR-217，见 ADR-049；FR-265 修订指标边界）：消费后台离线卷积的小时级时序快照 `client_dist_snapshots`（源 FR-093 events + FR-094 telemetry），返**跨频道/单频道**的时序 + 区间分布聚合 + 汇总标量。与 FR-095 `/client-dist/stats`（单频道按日看板）并存不替代——本端点服务观测·分发监控页的跨频道/平台时序
- **关联 FR**: FR-217（消费方 FR-218/219）、FR-265、FR-356 | **鉴权**: **JWT，平台管理员** | **审计**: `client_dist_observability.query`
- **权限**: `dist.ops.read` 或 `stats.read`（且需 `node.manage`）
- **查询参数**: `channelId`（可，省略=**总**，跨频道合并含空频道桶）、`from`/`to`（可，RFC3339，同时给且 `to>from`）、`range`（可，无 from/to 时回退枚举 `24h`/`7d`/`30d`/`90d`/`180d`，默认 `7d`）
- **响应** (200):
  ```
  {
    "channelId", "from", "to",
    "series": [{ ts, manifestPulls, artifactPulls, downloadBytes,
                 activeMachines, updateTotal, updateSuccess, updateFailStatic,
                 updateRolledBack, updateError }],   // 按 ts 升序的小时桶；跨频道时同小时合并；缺数小时无点
    "summary": { manifestPulls, artifactPulls, downloadBytes,
                 updateTotal, updateSuccess, updateFailStatic, updateRolledBack, updateError,
                 successRate, failStaticRate, rollbackRate,
                 activeMachines, activeMachinesExact },   // activeMachinesExact: 区间在明细保留窗(14d)内=精确去重独立数 true；窗外=各桶人次求和近似 false（ADR-049 §4）
    "versionDist": [{ version, count }],     // 区间内跨桶合并、按 count 降序
    "platformDist": [{ os, count }],
    "lagDist": [{ lag, count }]              // current_version - toVersion，按 lag 升序
  }
  ```
- **KPI 语义（FR-356）**: `summary.successRate`/`failStaticRate`/`rollbackRate` 为 **更新遥测**率（`client_telemetry.result`，分母 `updateTotal`）；与 stats 的 HTTP 请求率严格区分。`activeMachines`+`activeMachinesExact` 为活跃客户端权威源。前端共享字典见 `apps/control-plane-web/src/lib/client-dist-kpi.ts` 与 `docs/specs/client-dist-kpi-semantics/spec.md`。
- **错误**: 400 `INVALID_RANGE`（from/to 非法或 `to<=from`，或 range 非枚举）| 403 `FORBIDDEN`（非平台管理员）| 500 `INTERNAL_ERROR`
- **说明**: 未知 `channelId` 返 200 空时序 + 零汇总（不 404，避免泄露频道存在性、便于前端统一空态）。machineId 客户端可伪造、不可信，仅统计近似（ADR-023）

### GET /api/v1/client-dist/updater-jars
- **描述**: 内嵌客户端更新器 jar 的版本与可用性（FR-107/352 接入引导与版本页旁路摘要，供前端展示 + 禁用缺失下载）
- **关联 FR**: FR-107、FR-352 | **鉴权**: **JWT，平台管理员**
- **权限**: `channel.read` 或 `channel.write`（且需 `node.manage`）
- **响应** (200): `{ "version": "0.1.0", "coreVersion": "1", "wedge": {"available": true, "size": 32768}, "core": {"available": true, "size": 1048576} }`
  - `version`: 展示用语义版本串
  - `coreVersion`: updater-core 单调整数版本，按字符串返回
  - jar 未内嵌时对应 `available=false`、`size=0`

### GET /api/v1/client-dist/updater-jars/:component
- **描述**: 下载内嵌更新器 jar（`component` ∈ `wedge` | `core`），供运营方接入（FR-107）。属管理面，走 JWT、不用拉取密钥
- **关联 FR**: FR-107 | **鉴权**: **JWT，平台管理员**
- **权限**: `channel.read` 或 `channel.write`（且需 `node.manage`）
- **响应** (200): jar 二进制（`Content-Type: application/java-archive`、`Content-Disposition: attachment; filename=...`）
- **错误**: 400 `INVALID_COMPONENT`（非 wedge/core）| 404 `JAR_NOT_EMBEDDED`（构建未 `make embed-client-updater`）

### GET /api/v1/client-channels/:id/manifest
- **描述**: 返回频道 **latest** 的 manifest（contract §2；FR-256 起去 `sig` 段不再验签，见 [ADR-054](../adr/054-updater-arch-simplification.md)）。只提供当前版本，不暴露历史。`agent.core` 由频道选定 updater-core 版本驱动（FR-259，见 ADR-054 修订 ADR-045）；无选定版本时回退手填透传（兼容）。`agent.wedge` 仍来自发布快照（楔子冻结、信息性）
- **关联 FR**: FR-087、FR-092（机器码登记）、FR-259（`agent.core` 由选定 core 版本驱动）
- **权限**: 客户端密钥（`X-Client-Key`，须绑定该频道；`X-Machine-Id` 可选）
- **鉴权**: **拉取密钥**（请求头 `X-Client-Key`，必）；`X-Machine-Id`（可，机器码统计/辅助限流）。**无 JWT**
- **机器码登记（FR-092）**: 鉴权通过后若 `X-Machine-Id` 非空，则 best-effort 登记入 `client_machines`（弱一致、失败不阻断）。机器码**客户端生成、不可信**，仅统计 + 辅助限流（限流主键 IP，FR-096），**不作授权依据**
- **响应** (200): contract §2 的 manifest（去 `sig` 段）
  - Headers：`ETag: "<version>"`、`Cache-Control: no-cache`（弱缓存，靠 ETag 命中省传输）
- **响应** (304): `If-None-Match` 命中 ETag（Not Modified）
- **错误**: 401 `INVALID_CLIENT_KEY`（无/无效/吊销/过期 key）| 404 `CHANNEL_NOT_FOUND` / `NO_LATEST_VERSION`（频道尚未发布版本）

### GET /api/v1/client-artifacts/:sha256
- **描述**: 按内容寻址下载客户端制品（zstd 压缩流或原文，按 codec）。制品跨频道共享，路径无频道段。鉴权/防护/限流/带宽检查全部通过后按 `Asset.StorageBackend` 分流（FR-347，见 ADR-073）：local → CP `ServeContent` 直出（如旧）；s3 → **302** 跳转对象存储预签名短时效 URL，字节流量不经 CP
- **关联 FR**: FR-087, FR-347, FR-349
- **权限**: 客户端密钥（`X-Client-Key`，任一有效密钥；`X-Machine-Id` 可选）
- **鉴权**: **拉取密钥**（请求头 `X-Client-Key`，必，任一有效密钥即授权）；`X-Machine-Id`（可）。**无 JWT**
- **响应** (200/206，local): 二进制制品；支持 `Range`（断点续传，206 部分内容）；强缓存（内容寻址不可变，`Cache-Control: public, max-age=31536000, immutable` + `ETag` 为内容 sha256）
- **响应** (302，s3): `Location=` SigV4 query 预签名 GET URL（TTL 取渠道 `presignTtlSeconds`，默认 600s）+ `Cache-Control: no-store`（短时效 URL 禁缓存）。updater 已 `followRedirects(true)` 自动跟随；**http↔https 跨协议不自动跟随**——部署要求 CP 与 S3 endpoint 同协议（ADR-073 决策 6）
- **错误**: 401 `INVALID_CLIENT_KEY` | 403 `ARTIFACT_NOT_ALLOWED` | 404 `ARTIFACT_NOT_FOUND` | **410 `ARTIFACT_LOST`**（完整鉴权后发现外置对象已确认缺失，明确终态；重传同内容可自愈）| 416（Range 越界，由 `http.ServeContent` 处理）| 503 `ARTIFACT_STORAGE_UNAVAILABLE`（s3 渠道失效/凭证解密失败，可重试语义）

### GET /api/v1/client-channels/:id/updater-core
- **描述**: 返回频道当前选定 updater-core 分发信息（FR-259，见 [ADR-054](../adr/054-updater-arch-simplification.md)）。楔子首次启动 / 后续启动只按 `version` 是否大于本地 `selectedVersion` 决定是否下载；这里的 `version` 是频道级递增分发版本，不等同于归档列表里的 jar 版本。切回旧 `sha256` 回滚时，后端仍会抬高分发版本，确保冻结 wedge 会下载目标旧 jar。返回格式冻结（spec §2.5.3），后续 CP 升级只能加字段不能删/改已有字段
- **关联 FR**: FR-259、FR-258
- **权限**: 客户端密钥（`X-Client-Key`，须绑定该频道）
- **鉴权**: **拉取密钥**（请求头 `X-Client-Key`，必）。**无 JWT**
- **响应** (200): `{ "version": 3, "sha256": "ab12…", "downloadUrl": "/api/v1/client-artifacts/<sha256>", "size": 2097152 }`（`version` 为频道级分发版本；`sha256` 才是实际 core jar 制品；`downloadUrl` 指向制品分发端点，可 Range 续传）
- **错误**: 401 `INVALID_CLIENT_KEY` | 404 `CHANNEL_NOT_FOUND` / `NO_SELECTED_CORE`（频道未选定 core 版本）

### GET /api/v1/client-channels/:id/updater-core/versions
- **描述**: 列出全部归档 updater-core 版本（含选定标记），供运营面板切换回滚（FR-259）
- **关联 FR**: FR-259 | **鉴权**: **JWT，平台管理员**
- **权限**: `dist.publish` 或 `channel.write`
- **响应** (200): `[ { "version": 2, "coreVersion":"0.1.0-SNAPSHOT", "displayVersion":"0.1.0-SNAPSHOT+abc123def456.dirty", "gitCommit":"abc123def456", "dirty":true, "buildTime":"datetime", "sha256": "ab12…", "size": 2097152, "createdAt": "datetime", "selected": true }, { "version": 1, "sha256": "cd34…", "size": 2048000, "createdAt": "datetime", "selected": false } ]`（`version` 是数字归档版本；`coreVersion/displayVersion/gitCommit/dirty/buildTime` 来自 jar 内元信息，旧 jar 可为空）
- **错误**: 403 `FORBIDDEN`（非平台管理员）| 404 `CHANNEL_NOT_FOUND`

### POST /api/v1/client-channels/:id/updater-core/versions
- **描述**: 手动上传 updater-core.jar hotfix，归档为 `client-updater-core` 制品；可选择上传后立即作为当前频道选定版本（FR-259 增强）。客户端下次启动按 updater-core 端点拿到该版本。
- **关联 FR**: FR-259 | **鉴权**: **JWT，平台管理员**
- **权限**: `dist.publish` 或 `channel.write`
- **请求**: `multipart/form-data`，字段：`file`（必填，jar 文件）、`version`（可选兜底；后端优先读取 jar 内 `META-INF/jm-updater-core.properties` / Manifest 元信息）、`select`（可选，`true`/`1` 表示上传后立即选用）。缺少元信息的紧急 hotfix jar 也允许上传。
- **响应** (200): `{ "version": 9, "coreVersion":"0.1.1-hotfix", "displayVersion":"0.1.1-hotfix+def456abc789", "gitCommit":"def456abc789", "dirty":false, "buildTime":"datetime", "sha256": "ab12…", "size": 2097152, "createdAt": "datetime", "selected": true }`
- **错误**: 400 `INVALID_REQUEST`（缺文件/文件不可读）| 403 `FORBIDDEN`（非平台管理员）| 404 `CHANNEL_NOT_FOUND`
- **审计**: `client_core.upload`

### PUT /api/v1/client-channels/:id/updater-core/selected
- **描述**: 切换频道选定的 updater-core 版本（一键回滚，FR-259）。后端写入目标 `sha256` 并维护频道级递增分发版本；客户端下次启动按 API 根 `endpoint` 自动查询 updater-core 端点，看到更大的 `version` 后下载目标 `sha256`，因此即使回滚到旧归档 jar 也会生效
- **关联 FR**: FR-259 | **鉴权**: **JWT，平台管理员**
- **权限**: `dist.publish` 或 `channel.write`
- **请求**: `{ "sha256": "ab12…" }`
- **响应** (200): `{ "ok": true }`
- **错误**: 403 `FORBIDDEN`（非平台管理员）| 404 `CHANNEL_NOT_FOUND` / `CORE_VERSION_NOT_FOUND`
- **审计**: `client_updater_core.select`

### POST /api/v1/client-telemetry
- **描述**: 客户端遥测上报（FR-094 / FR-360，contract §4.3）。**best-effort、202 不阻塞**；隐私可关在客户端（`telemetry:false` 整包不上报）
- **关联 FR**: FR-094、FR-360
- **权限**: 客户端密钥（`X-Client-Key` + Machine/Install Id；任一有效密钥）
- **鉴权**: **拉取密钥**（请求头 `X-Client-Key`，必，任一有效密钥）；`X-Machine-Id`（可但推荐）、`X-Install-Id`（可但推荐，用于关联安全画像）、`X-Player-Name`（兼容旧客户端，可选且不可信；为空时按 `channel + machineId + installId` 从安全画像补全）。**无 JWT**
- **请求**（缺字段不 4xx；旧客户端兼容）:
  - **required**：`channel`, `result`(success|fail-static|rolled-back|error), `fromVersion`, `toVersion`, `coreVersion`, `os`, `arch`, `durationMs`, `bootSuccess`
  - **diagnostic**：`javaVersion`, `javaVendor`, `launcher`, `locale`, `timezone`, `memoryTier`(le2g|le4g|le8g|gt8g|unknown), `error`?
- **响应** (202): 无体（落库失败不影响响应）
- **错误**: 401 `INVALID_CLIENT_KEY`
- **说明**: 明细表 `client_telemetry` 含 FR-360 新列；日聚合仍仅按 result，不按新维度打爆基数。管理端 `playerName`/`machineId`/`installId` 展示走脱敏（`privacy-mask`）。

---

---

## CLI 设备授权

| 方法 | 路径 | 请求与结果 |
| --- | --- | --- |
| POST | `/api/v1/oauth/device/code` | 可省略请求体或提交带可选 `deviceLabel` 的 JSON 对象。返回 `device_code`、`user_code`、`verification_uri`、`expires_in` 和 `interval`。JSON 不完整或字段类型错误时返回 400 和 `invalid_request`，不创建记录。 |
| POST | `/api/v1/oauth/device/token` | CLI 提交 `deviceCode` 轮询结果。缺少设备码时返回 400 和 `invalid_request`。 |
| POST | `/api/v1/oauth/device/authorize` | 登录后提交 `userCode` 和布尔值 `approve` 确认或拒绝授权。缺少用户码时返回 400 和 `INVALID_REQUEST`。 |

## OAuth 2.1 外部 MCP 客户端授权

外部连接器不能复用长期用户令牌；必须通过 Authorization Code + PKCE 获得短时 access token 与可轮换 refresh token。授权端点是浏览器导航入口：已验证回调地址后，授权成功、拒绝与授权协议错误都会通过浏览器重定向送回客户端；`/api/v1/oauth/authorize` 的 POST 仅供站内确认页携带用户登录态提交。

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/.well-known/oauth-authorization-server` | RFC 8414 授权服务器元数据 |
| GET | `/.well-known/oauth-protected-resource` | RFC 9728 受保护 MCP 资源元数据 |
| POST | `/api/v1/oauth/register` | RFC 7591 动态客户端注册 |
| GET | `/api/v1/oauth/authorize` | 浏览器授权入口；校验后进入站内登录/确认流程 |
| GET | `/api/v1/oauth/client-info` | 站内确认页按 client_id 回查受信任注册展示名 |
| POST | `/api/v1/oauth/authorize` | 站内确认页提交同意/拒绝；必须使用交互登录态，用户自助令牌不得代确认 |
| POST | `/api/v1/oauth/token` | 授权码兑换或刷新令牌轮换 |
| POST | `/api/v1/oauth/revoke` | RFC 7009 按 refresh token 撤销 |
| GET | `/api/v1/oauth/grants` | 当前用户查看已授权客户端 |
| DELETE | `/api/v1/oauth/grants/:clientId` | 当前用户撤销某客户端授权；未兑换授权码与刷新链同步失效 |

scope 只暴露 `mcp:read` 与 `mcp:write`。省略 scope 默认为 `mcp:read`：即使授权用户在面板内拥有写权限，OAuth 身份也只保留节点/实例/文件/Bot/观测读能力；`mcp:write` 才继承用户 RBAC 派生的写能力，且仍受实例与节点 scope 收敛。撤销授权是授权族级闸门：撤销后再用未兑换授权码、当前刷新令牌或轮换出的后继令牌建立新链都会被拒绝；已签发 access token 是无状态短时令牌，最长一小时自然过期。

## Agent 接入（FR-384 / FR-388 / FR-395）

Agent 使用独立 Bearer Token（明文前缀 `jmat_`），与人类 JWT 分离。策略真源在 CP：  
- **V1**（`policyVersion` 缺省或 1）：旧 `writeAllowlist` 精确语义，显式实例/节点 ID scope，**不**启用节点继承。  
- **V2**（`policyVersion=2`）：固定 capability 分组；节点 scope 单向覆盖该节点当前与未来实例；未知 capability/action 默认拒绝。  
契约表见 `docs/specs/agent-safety-gate/contract.md`；ADR 见 076/080。

### POST /api/v1/agent/tokens
- **描述**: 签发 Agent Token（明文仅此响应返回一次）
- **关联 FR**: FR-384 / FR-395
- **权限**: 平台管理员 JWT
- **V1 请求**（兼容；缺省 policyVersion=1）：
  ```json
  {
    "name": "ci",
    "scopedInstanceIds": [1],
    "scopedNodeIds": [1],
    "writeAllowlist": ["instance.life", "node.maintenance"],
    "ttlDays": 90
  }
  ```
  - `writeAllowlist` 缺省时默认 `instance.life` + `node.maintenance`；显式 `[]` 为只读。  
  - **不得**提交 `capabilities`。
- **V2 请求**（推荐；管理 UI 默认签发 V2）：
  ```json
  {
    "name": "cursor-dev",
    "policyVersion": 2,
    "scopedInstanceIds": [1],
    "scopedNodeIds": [2],
    "capabilities": ["node.read", "instance.read", "file.read", "instance.life", "observability.read"],
    "ttlDays": 90
  }
  ```
  - **必须**显式提交 `capabilities`（允许 `[]`）；服务端不隐式补能力。  
  - **不得**同时提交 `writeAllowlist`。  
  - 未知/重复 capability → 400。
- **响应** (201): `{ "token": { "id", "name", "tokenPrefix", "scopedInstanceIds", "scopedNodeIds", "writeAllowlist", "policyVersion", "capabilities": [], "expiresAt", "revoked", "createdAt", "createdBy" }, "plaintext": "jmat_..." }`
  - `capabilities` 恒为**数组**；V1 为空数组。
- **错误**: 400 | 403

### GET /api/v1/agent/tokens
- **描述**: 列出 Agent Token 元数据（无明文）；含 `lastUsedAt` 与 `callCount24h`（近 24h 调用次数，FR-390）
- **关联 FR**: FR-384 / FR-390 / FR-395
- **权限**: 平台管理员 JWT
- **响应** (200): `[{ "id", "name", "tokenPrefix", "scopedInstanceIds", "scopedNodeIds", "writeAllowlist", "policyVersion", "capabilities", "expiresAt", "revoked", "lastUsedAt", "createdAt", "createdBy", "callCount24h" }, ...]`
  - 旧字段 `writeAllowlist` 不删除；新增 `policyVersion`、`capabilities`（数组）。

### DELETE /api/v1/agent/tokens/:id
- **描述**: 吊销 Agent Token（立即失效）
- **关联 FR**: FR-384
- **权限**: 平台管理员 JWT

### GET /api/v1/agent/call-logs
- **描述**: 分页查询 Agent 调用流水（读+写 Ops 与 MCP tool）
- **关联 FR**: FR-390 / FR-395
- **权限**: 平台管理员 JWT
- **查询参数**:
  | 参数 | 类型 | 说明 |
  |---|---|---|
  | tokenId | uint | 按 Token 过滤 |
  | action | string | 如 `agent.whoami`、`agent.instance_start` |
  | client | string | `mcp` \| `jmagent` \| `curl` \| `unknown` |
  | success | bool | `true` / `false` |
  | from | string | RFC3339 或 `YYYY-MM-DD` |
  | to | string | RFC3339 或 `YYYY-MM-DD` |
  | page | int | 默认 1 |
  | pageSize | int | 默认 50，上限 200 |
- **响应** (200): `{ "items": [...], "total", "page", "pageSize" }`；`items[]` 字段含 `tokenId`、`tokenName`、`action`、`capability`、`client`、`transport`、`targetType`、`targetId`、`success`、`error`、`latencyMs`、`ip`、`createdAt`
  - `capability`：V2 记 action 对应能力（如 `instance.life`）；V1 写记 `legacy.instance.life` / `legacy.node.maintenance`，读记 `legacy.read`；会话事件可空。历史空值合法。
- **排序**: `created_at DESC, id DESC`
- **错误**: 400 参数无效 | 403 非平台管理员
- **客户端约定**: 请求头 `X-JM-Agent-Client: jmagent|mcp|curl`（长度 ≤32，未知/非法归 `unknown`）；`jmagent` CLI 默认发送 `jmagent`。仅**成功鉴权后**记流水；401 不刷库；策略 403 记 `success=false`。默认保留 14 天（启动时清理过期行）。

### GET /api/v1/agent/whoami
- **描述**: 查询当前 Agent 身份、策略版本、能力与 scope
- **关联 FR**: FR-384 / FR-388 / FR-395
- **权限**: Agent Token（`Authorization: Bearer jmat_...`）
- **响应** (200): `{ "kind":"agent", "name":"...", "tokenId":1, "policyVersion":1|2, "scopedInstanceIds":[], "scopedNodeIds":[], "writeAllowlist":[], "capabilities":[] }`
- **错误**: 401 Token 无效/吊销/过期
- **流水**: 成功鉴权后记 `agent.whoami`（FR-390）

### GET /api/v1/agent/nodes
- **描述**: 列出 scope 内节点
- **权限**: Agent Token；节点 scope 须非空且（V2）具备 `node.read`，否则 403

### GET /api/v1/agent/instances
- **描述**: 列出可访问实例；可选 `?nodeId=`
- **权限**: Agent Token
- **V1**: 仅显式实例 scope；空实例 scope → 403  
- **V2**: 显式实例 ∪ 授权节点上的当前实例；空 scope 且无节点继承 → 403；`nodeId` 仅作结果过滤

### GET /api/v1/agent/instances/:id
- **权限**: Agent Token（`AgentAuth` 中间件校验，scope 见 token 签发处）
### GET /api/v1/agent/instances/:id/metrics
- **描述**: 实例详情 / 指标
- **权限**: Agent Token（`AgentAuth` 中间件校验，scope 见 token 签发处）
- **V2 能力**: 详情需 `instance.read`；指标需 `observability.read`
- **错误**: 403 越权或不存在（Agent 面收敛为同一拒绝语义，不泄露存在性）

### POST /api/v1/agent/instances/:id/start|stop|restart
- **描述**: 实例生命周期
- **权限**: Agent Token（`AgentAuth`）+ `AuthorizeInstanceAction` 校验 token 能力/scope 与该实例归属
- **V1**: 写白名单 `instance.life` + 显式实例 scope  
- **V2**: 能力 `instance.life` + 显式实例或节点继承 scope；派发前锁内重验归属
- **错误**: 403 能力/scope 不足；kill **永不**对 agent 开放（未登记 action）

### POST /api/v1/agent/nodes/:id/maintenance/enter|leave
- **描述**: 节点维护模式
- **权限**: Agent Token（`AgentAuth`）+ token 能力/scope 校验该节点
- **V1**: 写白名单 `node.maintenance` + 节点 scope  
- **V2**: 能力 `node.operate` + 节点 scope
- **错误**: 403

### POST /api/v1/agent/instances/:id/business
- **描述**: Agent 侧业务下发（JBIS 透传）。让持 Agent Token 的程序（CLI / MCP 客户端 / AI 助手 / CI 脚本）在 token 的 scope 与能力内访问实例业务能力，而不必持管理员账密
- **权限**: 仅 V2 Agent Token（`AgentAuth`）。保留实例/节点 scope、基础 `instance.read` 和既有动作能力档；目标实例的服务端动作策略也必须明确许可。策略登记不改变令牌能力或 scope。
- **请求**: `{ "domain":"serverops", "action":"players", "payload":"{}" }`。`payload` 是不透明的 JSON 字符串；可选 `operationId`、`reason` 的写上下文语义与人类单发一致。旧 `write` 字段可传但忽略。
- **响应** (200): `{ "instanceId":3, "domain":"serverops", "action":"players", "available":true, "output":{...}, "error":"" }`。实例未运行 / 节点未连 / 域不可用 / Provider 失败一律 **200 + available=false + error**（降级不 5xx）
- **能力档映射**（`serverops` 域，唯一由 JM 维护动作表的域）:
  | 能力 | 典型动作 |
  |---|---|
  | `instance.read` | `status` `players` `whitelist` `settings.runtime` `config.list` `config.catalog` `config.read` `gamerule.list` `plugin.list` `world.list` `tick.samples` `chunk.heat` |
  | `instance.configure` | `setting.set` `config.set` `config.unset` `gamerule.set` `whitelist.update` `world.update` `world.save` `world.spawn` `world.border` `world.viewdistance` `server.save` |
  | `instance.command` | `command.execute` `server.broadcast` `server.title` `server.actionbar` |
  | `instance.write` | `world.create` `plugin.toggle` `chunk.forceload` |
  | `instance.destructive` | `world.unload` `player.action` `player.admin` `player.clear` |

  **未登记的动作一律拒绝**，持最高能力也不能放行。已登记的第三方动作仍须满足原有 `instance.destructive` 能力门槛，策略不从 manifest 自动推导 Agent 能力。
- **写通道**: 由服务端风险分类决定；`WRITE` 使用可信写信封，通用单发不执行未确认的 `DESTRUCTIVE`。客户端 `write` 不影响通道或审计。
- **V1**: 恒 403。V1 的两个白名单项表达不了业务动作粒度，否则「换个 Token 版本」就是绕过能力模型的路径。两个 action 也不进 `AgentOpsContract`
- **审计**: 成功/失败都记 `agent.instance_business_call`，`channel=agent`，并写结构化列 `domain`/`verb`（可按业务域筛选，不必 LIKE JSON）；**不记 payload/output**（ADR-106）
- **流水**: `agent_call_logs` 记**实际生效**的能力档
- **错误**: `401 UNAUTHORIZED`（缺/无效 Agent Token）；`403 FORBIDDEN`（V1、范围或能力不足，能力拒绝可带 `requiredCapability`）；`403 BUSINESS_ACTION_FORBIDDEN`（通用入口不允许该动作）；`400 INVALID_REQUEST`（参数或写信封非法）。
- **关联 FR**: FR-581 ｜ **关联 ADR**: 026 / 027 / 106 / [046](adr/046-business-action-authorization.md)

### GET /api/v1/agent/instances/:id/business/manifest
- **描述**: Agent 侧业务能力清单。只读发现，不派发到业务 Provider；清单中出现的动作不因此获得策略或 Agent 能力授权。
- **权限**: `instance.read`（且实例在 scope 内）；与人类侧 manifest 同权限面
- **响应** (200): 同人类侧 manifest 形状（`available` + `output.domains`）；不可用时 200 + `available=false`
- **错误**: 401 / 403
- **关联 FR**: FR-581

### 策略错误码（Agent）
| HTTP | error | 含义 |
|---|---|---|
| 401 | UNAUTHORIZED | 缺 Token / 非 jmat_ / 无效 / 吊销 / 过期 |
| 403 | FORBIDDEN | scope 外、能力不足、写白名单外、永久禁区、空 scope list、未知 action |
| 400 | BAD_REQUEST | 签发时 V1/V2 字段混用、未知 capability、参数无效 |

---

### 测试区租约（FR-616）

Agent Token V2 用 `instance.read` 查询，用 `instance.read` 和 `instance.life` 取得、恢复、续期或释放。写操作还要有对应工具本身的能力和每个目标的授权。所有范围均按控制面的实例字段解析。开启开发模式只改变原有审批行为，租约始终校验。

| 操作 | MCP | HTTP |
| --- | --- | --- |
| 查看占用 | `test_lease_status` | `GET /api/v1/agent/instances/:id/test-lease` |
| 申请 | `test_lease_acquire` | `POST /api/v1/agent/instances/:id/test-lease/acquire` |
| 恢复 | `test_lease_recover` | `POST /api/v1/agent/instances/:id/test-lease/recover` |
| 续期 | `test_lease_renew` | `POST /api/v1/agent/instances/:id/test-lease/renew` |
| 释放 | `test_lease_release` | `POST /api/v1/agent/instances/:id/test-lease/release` |

已发布拓扑生效后，`zone` 表示互斥范围。独立小区使用稳定编号，已合并的小区返回相同的 `route:<code>`，共享入口返回 `*`。调用方只能提供目标实例，不能指定分区键。发布新版本或执行回滚前应先释放正在进行的分区测试。

1. 传实例 `id`。默认锁定所在小区。共享入口自动覆盖整个命名空间。可显式传 `namespaceWide=true` 申请全区租约。显式全区查询、申请、恢复和续期会核对环境内全部受管实例的相应权限，权限收窄后持有人仍可通过有权访问的原实例释放。HTTP 查询用查询参数，变更用 JSON。申请和续期的 `ttlSeconds` 范围 60–7200 秒，默认 1800 秒。
2. 只有申请或恢复成功的响应带 `leaseKey`。同一令牌的其他会话无法从状态查询取得。MCP 变更传 `leaseKey`，HTTP 变更用请求头 `X-JM-Test-Lease`。上传签票和消费都校验，下载和普通状态查询不占用。保持会话私有，禁止写入仓库或日志。
3. 续租和释放使用相同范围。到期或换手需重新申请，旧审批不能复用。管理员可以通过登录会话查询 `GET /api/v1/gitops/test-leases`，用 `POST /api/v1/gitops/test-leases/:id/revoke` 和 JSON 字段 `namespace` 回收指定租约。这里的 `id` 是公开的 `leaseId`。已有操作进行中时需等待完成。

**任务中断后恢复一次**

- 在申请前，由调用客户端为本次任务生成 32 个随机字节，编码成 64 个小写十六进制字符，存入仅原任务可读、跨会话可用的密钥存储。申请和恢复时通过 HTTP 请求头 `X-JM-Test-Lease-Recovery` 注入，MCP 也使用该请求头。禁止放入工具参数、共用 Agent 配置、聊天、仓库、日志或代理请求头采集。未提供时仍可按旧流程申请，该租约不能自助恢复。
- 中断后用原实例和范围查状态。占用时返回 `remainingSeconds`（按到期及在途保护较晚者向上取整，在途心跳或续租会改变估算）和 `adminRevokePath`（仅管理员登录会话可 POST）。没有任务凭证时等待或请管理员核对并回收，不能仅凭公开编号或同一 Agent 身份移交。
- 使用原 Agent 令牌、实例和相同的 `namespaceWide`，MCP 参数为 `id`、`leaseId` 和可选的 `namespaceWide`，HTTP 则在路径给出实例 ID，JSON 体传 `leaseId` 和可选的 `namespaceWide`。不要传 `ttlSeconds` 或旧的 `leaseKey`。成功返回 200，结构与申请相同，保持原到期时间，换发新编号和密钥。旧密钥、旧审批及本次恢复凭证立即失效。恢复后如需再次绑定，请正常释放再申请。
- 参数格式错误返回 400，当前授权不足返回 403，凭证缺失或不符、租约失效、在途占用和范围冲突返回 409，服务不可用返回 503。

| 错误码 | 调用方处理 |
| --- | --- |
| `TEST_LEASE_REQUIRED` | 先申请再执行。 |
| `TEST_LEASE_BUSY` | 改选其他小区或等待释放，禁止连续重试。 |
| `TEST_LEASE_RECONCILE_REQUIRED` | 读取 `test_lease_status`。若 `reconcileRequired=true`，请使用全区租约重新预览并核对完整拓扑，回执确认后再继续。 |
| `TEST_LEASE_SCOPE_CONFLICT` | 检查标签和批量目标。跨区或共享入口需在所有相关小区空闲时申请全区租约。 |
| `TEST_LEASE_EXPIRED_OR_INVALID` | 停止当前写入并核对持有人或过期时间。 |
| `TEST_LEASE_INVALID_INPUT` / `TEST_LEASE_UNAVAILABLE` | 校验参数或等待控制面恢复，操作未获准。 |

## Agent 流式传输数据面（FR-397）

MCP 只承载小文本，大文件与二进制经票据换取的流式端点传输（控制与数据分离）。

| 路径 | 方法 | 说明 |
|---|---|---|
| `/api/v1/agent-transfer/upload` | PUT | 请求体为原始字节流；流式转发到 Worker（CP 内存 O(chunk)），覆盖已存在文件前自动改前快照 |
| `/api/v1/agent-transfer/download` | GET | 流式返回文件内容；带 `Content-Length` 供客户端校验完整性，任意大小不截断 |

- **鉴权**：**票据即凭据**，仅 `?ticket=<票据>`。本端点**不挂** Agent Token 中间件，也**不接受**任何路径/实例参数——授权上下文全部取自票据 claims，故无参数注入面（额外 query 被忽略）。
- **票据获取**：MCP 工具 `file_issue_transfer_ticket`（需 `instance.content` 能力 + 实例 scope），参数 `id`、`direction`（`upload`/`download`）、`path`。
- **票据性质**：HMAC-SHA256 签名（密钥自服务端主密钥域分离派生）、TTL 5 分钟、**一次性消费**，正文绑定 `tokenId`/`instanceId`/`direction`/`path`。
- **消费时重验**：签名 → 未过期 → 未被消费 → Token 未吊销 → 实例归属仍在授权范围 → 方向与端点匹配。
- **错误**：上述任一不符 → **403** + 统一中文 `票据无效或已失效`（不区分具体原因，避免泄露内部状态）。未配置服务端主密钥时端点关闭（**503**）。

## CP 内嵌 MCP（FR-389 / FR-395 / FR-489 / ADR-077/080/096）

Control Plane 内嵌 MCP 网关（最小 JSON-RPC over HTTP，无第三方 MCP SDK）。**路径写死**：

| 路径 | 方法 | 说明 |
|---|---|---|
| `/api/v1/mcp` | POST | Streamable HTTP 主路径，**无状态**：`initialize` 直接返回结果；每个请求独立鉴权与处理，**不读也不写** `Mcp-Session-Id`（请求携带旧值被忽略而非拒绝） |
| `/api/v1/mcp` | GET | **405** + `Allow: POST`（无会话可保活） |
| `/api/v1/mcp` | DELETE | **405** + `Allow: POST`（无状态端点无会话可终止；按 Streamable HTTP 规范建议回 405 而非落到通用 404） |
| `/api/v1/mcp/sse` | GET | SSE 兼容：建立 SSE 响应流，推送 `endpoint` 事件 |
| `/api/v1/mcp/message` | POST | SSE 配套消息口：`?sessionId=` 或 `Mcp-Session-Id` 头指定 **SSE 传输连接标识**（缺参 400；连接不存在 404 `CONN_GONE`；连接不属于当前 Token 403）；响应经 SSE 推送 |

- `tools/list` 将顶层资源主键 `id` 声明为最小值为 1 的整数。调用时请使用正整数。`agent_list_instances` 的可选 `nodeId` 也要求正整数，不筛选时请省略。
- **鉴权**：仅 Agent Token（`Authorization: Bearer jmat_...`）。人类 JWT **不能**充当 MCP 凭据（401）。
- **授权**：一律取**每请求重建的 principal**（`middleware.AgentAuth` → `Authenticate`），不再有会话内的 principal 快照——Token 吊销、scope 或能力调整在**下一个请求**即生效。
- **总览能力签发（FR-600 / FR-601）**：管理端 `GET /api/v1/agent/tokens/catalog` 和 Agent `GET /api/v1/agent/capabilities` 的 `groups` 提供 `system.read`（系统与集群总览）、`task.read`（任务简报）、`alert.read`（告警简报）三个独立只读选项。目录列出的是候选项，不表示已获授权。V2 旧 Token 不会自动增权；如需新增能力，应按最小范围重新签发，确认可用后再吊销旧 Token。受委托身份另受用户权限限制。
- **简报字段**：`list_tasks` 和 `list_alerts` 最多返回 50 条。任务 `title` 使用类型说明，标准 UUID 另返回 `taskId` 供独立授权的 `task_get` 使用，数字 `id` 保持不变。告警 `rule` 只提供规则编号，`message` 使用固定摘要。查询错误不返回数据库异常正文。
- **SSE 连接态**：仅**传输连接登记**（`/message` 必须把工具结果回推到 `/sse` 已建立的响应流），连接 id 沿用 `mcps_<hex>` 形态，连接断开即注销；它不是协议会话，不承载超时、并发上限或能力快照（ADR-096）。`/message` 对该 id 的校验只保证「连接存在且属于当前 Token」——不存在回 404 `CONN_GONE`（须重新连 `/sse`），不属于当前 Token 回 403。
- **工具目录**（全量注册，永久禁区不注册）：
  - 基础（FR-389/395）：`agent_whoami`、`agent_list_nodes`、`agent_list_instances`、`agent_get_instance`、`agent_get_instance_metrics`、`agent_get_instance_logs`、`instance_start`、`instance_stop`、`instance_restart`、`node_maintenance_enter`、`node_maintenance_leave`
  - `agent_get_instance_metrics` 可传布尔参数 `livePlayers`。默认按原探针优先级返回。传 `true` 时只使用本次 SLP 或 Query 的人数，普通响应增加 `onlinePlayersSource=direct`，缺测或旧 Worker 不支持时返回工具错误。私网摘要模式仍仅返回人数、人数可用性、内存与 TPS。
  - 节点/实例扩展（FR-396）：`node_get`/`node_get_metrics`/`node_check_docker`/`node_drain`/`node_list_archived`/`node_purge_archived`；`instance_search`/`instance_get_env`/`instance_list_crash_snapshots`/`instance_create`/`instance_provision_server`/`instance_import_inspect`/`instance_import`/`instance_clone`/`instance_rebuild`/`instance_update_config`/`task_get`/`instance_send_command`/`instance_batch`/`instance_kill`/`instance_delete`
  - 内容运维（FR-397）：`file_list`、`file_check_access`、`file_read_text`、`file_write_text`、`file_rename`、`file_chmod`、`file_delete`、`file_versions`、`file_diff`、`file_rollback`、`file_issue_transfer_ticket`、`config_discover`、`config_read`、`config_write_text`、`config_write_fields`、`config_cross_check`、`config_versions`、`config_diff`、`config_rollback`、`plugin_list`、`plugin_deploy_from_asset`、`plugin_toggle`、`plugin_delete`
  - Bot 舰队（FR-398，`bot.read`/`bot.manage`）：`bot_list`、`bot_get`、`bot_create`、`bot_set_behavior`、`bot_send_command`、`bot_delete`
  - 压测模板（FR-398，`bot.read`/`bot.load`）：`loadtest_template_list`、`loadtest_template_get`、`loadtest_template_create`、`loadtest_template_update`、`loadtest_template_delete`
  - 运行编排（FR-398，`bot.read`/`bot.load`）：`loadtest_run_create`、`loadtest_run_list`、`loadtest_run_get`、`loadtest_node_capacity`、`loadtest_run_preflight`、`loadtest_run_start`、`loadtest_run_stop`、`loadtest_run_retry_failed`
  - 观测报告（FR-398，`bot.read`；指标类 `observability.read`）：`loadtest_run_bots`、`loadtest_run_failures`、`loadtest_run_events`、`loadtest_run_metrics`、`loadtest_run_report`
  - 实例分组（FR-435，`instance.read`/`instance.write`）：`instance_group_tree`、`instance_group_members`、`instance_group_create`、`instance_group_update`、`instance_group_delete`、`instance_group_add_members`、`instance_group_remove_members`
  - 群组服与拓扑（FR-434，`instance.read`/`instance.write`）：`network_list`、`network_get`、`network_create`、`network_update`、`network_delete`、`network_add_members`、`network_remove_member`、`topology_get`、`registration_list`、`registration_create`、`registration_delete`
  - 标签与 Beacon 协同（FR-440/444，`instance.read`/`instance.write`）：`instance_update_tags`、`beacon_topology_status`、`beacon_topology_pull`
  - 整机快照（FR-466，`instance.read`/`instance.write`）：`instance_snapshot_list`、`instance_snapshot_create`、`instance_snapshot_rollback`
  - 运行期配额（FR-467，`observability.read`）：`instance_quota_status`
  - 二进制/Beacon 版本（FR-468，`instance.read`/`instance.write`）：`instance_binary_version_get`、`instance_binary_upgrade`、`instance_binary_rollback`
  - 崩溃诊断增强（FR-470，`observability.read`）：`instance_crash_trend`（既有 `instance_list_crash_snapshots` 同面）
  - 审批票据自查（FR-490~493，`instance.read`）：`approval_list`、`approval_get`、`approval_withdraw`
  - 审批与确认（FR-492、FR-601）：`productionApprovalRequired` 标明生产是否需审，`operation` 标明读写类型；`confirmField` 与可选的 `confirmFields` 描述精确确认。两者可能同时要求，不可仅凭 `approvalMode=confirm` 判断免审。实例强制结束与删除、清理归档节点、文件删除、快照回滚均要求授权和精确确认；开发模式可免平台出票，生产模式还须人工审批。`awaiting_approval` 只代表申请已受理，内置助手本人确认后也可能待审。
  - 自查限当前申请 Token；`approval_get`、`approval_withdraw` 以数字 `id` 查询。列表、详情和撤回返回票号、动作、目标、状态与时间等摘要，不展示冻结正文、任意执行结果或原始失败原因。下述文件传输凭据是成功详情的专用结果。
  - 需审工具的首段 JSON 保留 `status=awaiting_approval`、`requestId`、`ticketId` 和 `message`，增加 `executed=false`、`expiresAt`、`policy`、`canWithdraw` 与 `nextSteps`。申请已提交，操作尚未执行，请勿重复提交。`policy` 给出当前工具 `tool`、范围 `scope=jianmanager.mcp`、`mode=manual`、`devMode=false` 和来自审批目录的 `reason`。
  - `nextSteps` 是当前身份可用工具到调用参数的映射，例如 `{"approval_get":{"id":7},"approval_list":{},"approval_withdraw":{"id":7}}`。使用票据数字 ID 查询。原令牌无自查权限或由助手委托调用时映射为空。只有待审且未过期时可以撤回。撤回与审批冲突时返回 `isError=true`，在原归属和查询权限内读回最新状态并说明原因，不提取执行结果。
  - 直接分发的写工具保留原正文，`_meta["jianmanager/approval"]` 给出同一范围和工具的 `mode=direct`、`devMode` 与 `reason`（`not_required` 或 `server.dev_mode`）。授权、参数和精确确认仍生效。开发模式不审批外部服务请求，也不改变旧票据。直接调用查看 `isError` 和工具业务结果。审批票据的 `executing` 表示已批准，最终结果见 `succeeded` 或 `failed`。
  - 浏览器登录后通过 `GET /api/v1/approvals/own` 和 `GET /api/v1/approvals/own/:id` 查询本人申请，通过 `POST /api/v1/approvals/own/:id/withdraw` 撤回。非本人或无此票返回 404。非待审返回 409，过期返回 410，客户端重新读取本人票据。审批队列和决策接口继续按原权限校验。
- **实例日志查询 `agent_get_instance_logs`** 仅查询当前 Token 有权访问的实例 `id`，V2 需 `observability.read`。CP 联邦查询 Worker 的 VictoriaLogs，按时间倒序返回 `items`、`coverage`、`nextCursor`、`exhausted` 和 `sourceTag="federated"`。`exhausted` 表示当前视图的枚举是否结束，日志覆盖情况另见 `coverage`。
  - 首屏可选 `limit`（正整数，默认 50，超过 200 按 200 处理）、`from` 和 `to`（RFC3339，含起点、不含终点，可单独传入）、`filter`（LogsQL 过滤表达式，最多 8192 字节，不支持管道或注释）。例如 `{"id":1,"limit":2,"from":"2026-12-07T15:00:00Z","to":"2026-12-07T16:00:00Z","filter":"ERROR"}`。
  - `nextCursor` 非空时，用同一 Token 传 `{"id":1,"cursor":"<上一页的 nextCursor 原值>"}` 即可续页。省略的 `limit`、`from`、`to`、`filter` 沿用原视图，显式指定的条件须一致。更换实例、主体、查询条件或使用无效游标会报错。视图失效后需重新查询首屏。
  - `maxMessageChars` 仅对本次响应生效，每页都可独立指定。省略时保留完整 `message`，传入时须为正整数，非法值在日志查询前拒绝。按 Unicode 码点（Go rune）计数，截断时末尾的 `…` 计入上限，例如 `maxMessageChars=3` 将 `中英𠀀文日志1` 返回为 `中英…`。
- **审批执行结果回读（`approval_get` 的 `result` 字段）**：部分高危动作的价值不在「执行成功」，而在它产出的**一份只能用一次的凭据**——目前唯一实例是 `file_issue_transfer_ticket` 签发的传输票据（HMAC 签名、5 分钟 TTL、消费即失效）。执行器把这类产出写入票据的 `result_json`，申请人可经 `approval_get` 取回在 `result` 字段中。**限域口径与票据一致**：按 `TokenID` 严格归属，他人的票连存在性都不暴露，因此 `result` 不会成为绕过限域的新入口。约束如下：
  - 仅**执行成功**时写入结果；失败意味着产出未真正成立（票据可能签发了一半或根本没走到签发），写入等于给出一份假凭据。
  - 结果中的传输票据**过期时按同一份冻结参数自动重签**（响应带 `reissued=true`）。原因：票据 TTL 仅 5 分钟，而人工审批通常远超 5 分钟，只在执行瞬间签发一次会让 Agent 拿到手即失效；重签不重复走审批，因为动作、目标、参数均未改变，再批一次不带来任何新约束。
  - 重签失败时返回 `resultError` 说明原因，**不回退成已过期的旧票**——交出去只会诱导调用方撞一次 401，且让本该死掉的凭据继续流转。
  - 结果损坏时返回 `resultError` 但**不使整个查询失败**：票据状态本身仍需可见，否则申请人会误以为「没批」而重复提交。
- **Agent 专属动作（`AgentSubjectOnly`）**：少数 action 的产出物是**一把只能由 Agent Token 消费的凭据**，因此人类不可申请、不可代签。目前唯一实例是 `file_issue_transfer_ticket`——它签发的票据在 `Consume` 时会按 `claims.TokenID` 重建主体并重跑授权，人类没有 `TokenID`，硬造一个假身份恰是授权层明令禁止的做法；允许人类申请只会产出一张谁也消费不了的废票。约束落在两层：
  - **主闸（出票阶段）**：`InterceptForApproval` 在落票前校验，非 Agent 主体（`TokenID` 为空，含助手委托链）提交即被拒绝，**不产生待办票据**——避免批准人在审批中心看到一件注定失败的事。
  - **兜底（执行阶段）**：`loadTicketPrincipal` 对无 `tokenId` 的历史遗留票仍然失败关闭，且错误信息直指「该动作仅限 Agent Token 主体」。
  - **人类的正确做法**：审批中心的职责是**批准/驳回** Agent 的申请，而非自己申请票据；人类要传大文件直接用 `POST /instances/:id/files/upload`（流式 multipart，无字节上限，前端已有入口与进度条），无需经过审批。
- **FR-440 工具约定**：`instance_update_tags` 独立 action `agent.instance_update_tags`（V2 能力 `instance.write`，资源类型 instance，`V1Allowed=false`）。**三态语义**：参数缺省＝不改动、`tags: []`＝清空（落 `null`）、非空数组＝整体覆盖（不做合并）。补齐前 `instance_update_config` 未暴露 `tags` 字段，打标签只能绕开 MCP 走 HTTP、无法进 Agent 审计流水。
- **FR-443/444 工具约定**：`beacon_topology_status` 只读查询协同可用性（是否配置端点、是否开启拉取），`beacon_topology_pull` 手动触发拉取（首次须手动，避免自动建树与人工分组冲突）。二者均 `V1Allowed=false`。**兼容非依赖**：未配置 Beacon 端点时 `beacon_topology_status` 正常返回「未配置」，`beacon_topology_pull` 返回明确错误且**不改动本地任何数据**；推送方向失败只写审计、绝不阻塞本机操作。
- **FR-398/404 工具约定**：全部 `V1Allowed=false`（V1 Token 既不可见也不可调用），且不进 HTTP 契约投影（无对应 `/api/v1/agent/*` 端点）。`loadtest_run_create` 可选接收结构化 `scenario`，由同一服务链路解析、校验并冻结，不能绕过目标、执行节点 scope 或预检；省略时保持既有创建语义。运行类工具在目标实例之外逐一校验 executor 节点：启动方向（preflight/start/retry_failed）任一越界即整体拒绝；停止方向仍执行但在响应 `outOfScopeExecutorNodeIds` 中列出越界节点。`loadtest_run_preflight` 返回的 `planToken` 不透明、6 分钟 TTL，MCP 不解析/不重签/不缓存，仅原样回传给 `loadtest_run_start`；过期或容量世代变化由 service 中文错误引导重新预检。`bot_send_command` 成功语义严格限定为「已发送（`bot.chat` 调用成功）」（ADR-075）。危险操作 `bot_delete`/`loadtest_template_delete`/`network_delete` 要求 `confirmBotName`/`confirmTemplateName`/`confirmName` 精确等于真实名称。模板按平台级视角管理（持 `bot.load` 可管全部，ADR-080 附注）。
- **FR-433/434/435 工具约定**：群组服、实例分组与角色维护类工具同样 `V1Allowed=false`、不进 HTTP 契约投影，权限与实例分组同面（读 `instance.read`、写 `instance.write`）——这些操作改的是实例间归属与代理注册关系，不是实例内容，故不占用 configure/content 等更细能力。`instance_update_config` 的 `role` 参数取值 `backend`/`proxy`/`universal`/`beacon`，非法值在参数校验阶段即以中文错误拒绝（早于服务调用）。`network_delete` 需 `confirmName` 与目标群组名精确相符；`registration_create` 要求目标为 `role=proxy`、后端为 `role=backend`，注册成功会同步改写代理的配置文件。`topology_get` 一次返回全量代理及其注册关系 + 各群组成员归属，替代按代理逐个查询的 N+1；其 `networks[].memberInstanceIds` 只含与代理有注册关系的成员（拓扑图用于分层布局，非群组全量成员）。
- **FR-466 工具约定**：`instance_snapshot_list` 读（`instance.read`）；`instance_snapshot_create` / `instance_snapshot_rollback` 写（`instance.write`）。回滚是**可再回滚**的操作（后端强制先建 `pre_rollback` 快照），故不落 destructive；真正的破坏性动作（`DELETE /snapshots/:sid`，连带删除底层归档、HTTP 侧需 `instance.delete`）**不通过 MCP 暴露**。`instance_snapshot_rollback` 沿用 HTTP 侧 m-1 的确认要素：必须显式传 `confirmSnapshotId`（须等于目标快照 ID）或 `confirmName`（须与快照名完全相同）之一，缺省或与目标不一致即以中文错误拒绝——避免「脚本循环变量写错」直接覆盖生产实例数据。三者均 `V1Allowed=false`、`HTTPInContract=false`（HTTP 侧另有 `/instances/:id/snapshots`、`/snapshots/:sid/rollback`）。
- **FR-467 工具约定**：`instance_quota_status` 为观测聚合读（`observability.read`），不改实例。`V1Allowed=false`、`HTTPInContract=false`（HTTP 侧另有 `/instances/:id/quota`）。**能力面口径（M-2）**：本工具与 `instance_crash_trend` 走 `observability.read`，是其 HTTP 端点权限（`instance.read`）的**有意放宽**，与既有 `instance_list_crash_snapshots` 沿袭同一面——目的是让「纯观测 Token」无需持有实例读写能力即可读取配额与崩溃趋势；HTTP 侧仍按 `instance.read` 收敛，两侧差异以本节为准（不再视为漂移）。
- **FR-468 工具约定**：读 `instance.read`、升级/回滚 `instance.write`（改可执行内容但可一级回滚，比 destructive 轻）。升级/回滚都要求实例**已停止**（运行中返回中文错误），且都记 `binary_upgrade` 任务。三者均 `V1Allowed=false`、`HTTPInContract=false`（HTTP 侧另有 `/binary-version` 三端点）。
- **FR-470 工具约定**：`instance_crash_trend` 返回按 (天 × 根因) 聚合的趋势 + 同类聚合，来源是**独立汇总表**（`InstanceCrashStat`，不随 K=5 快照裁剪而丢失历史）；可选 `days` 默认 30、上限 365。`V1Allowed=false`、`HTTPInContract=false`（HTTP 侧另有 `/crash-trend`）。
- **代理探针检查** `probe_proxy_status` 需要 V2 `plugin.read` 和目标实例范围，参数为 `id` 和 `platform`（`bungeecord` 或 `velocity`）。返回 `instanceId`、`platform`、`jarSha256`、`revision`、`identityState`（`missing`、`present` 或 `invalid`）、`connected`、`changed`、`restartRequired`。磁盘身份与实时桥会话分别检查。
- **代理托管接入** `probe_proxy_enroll` 需要 V2 `plugin.write` 和目标实例范围，遵循测试租约与生产审批。在检查参数基础上提供 `mode`（`attach` 或 `reissue`）、`confirmInstanceName` 和 `expectedRevision`。后者原样传入检查返回的字符串，状态漂移后应重新检查。只向已有代理的 ServerProbe 数据目录写入托管身份，不上传插件、不重启实例、不向调用者返回凭据。操作后检查 `changed`，申请审批时以最终审批结果为准。
- **探针诊断**（`observability.read` 且实例在 scope 内）：`probe_tools` 保持 `{tools:[...]}` 形状，返回探针声明与 CP 允许名单（`IsReadOnlyProbeDiagnostic`）的交集。`probe_diagnose` 独立核验工具名在允许名单内（`ProbeInvocationDenial`；当前只按工具名，不按参数拒绝）。**Arthas 全族已放开**（含 `arthas_execute` 的任意命令、`arthas_redefine`/`retransform`/`revert`/`ognl`/`tt`、watch/trace 族的 `expression` 参数）——风险由 `observability.read` 能力 + 实例 scope + 调用流水审计承担；仍排除 `server_command`（任意控制台命令）、`gc_stats`、`jfr_stop`。开发模式（`server.dev_mode=true`）下门禁整体失效：`probe_tools` 不过滤、`probe_diagnose` 不做名单检查。<br>失败流水只记固定结果码，不存参数、回执或未脱敏错误。
- **tools/list**：按当前 Token 的能力与潜在可用 scope **动态裁剪**（V1 兼容解释器；V2 capability）。空能力 V2 仅见 `agent_whoami`。
- **tools/call**：无论是否出现在 list，均做最终授权；可信目标由 CP 解析；生命周期写操作使用 expected-node 派发。策略拒绝 → HTTP **200** + MCP `result.isError=true` + 中文 message（**不得 5xx**）。
- **错误语义**：`404 SESSION_GONE` 与超限 **429** 已随无状态化移除（无会话可失效、无并发配额可超）；无凭据 / Token 无效、吊销或过期仍 **401**，策略拒绝语义不变（见上条 `tools/call`）。
- **配置**：会话类配置项 `mcp.idle_timeout` / `mcp.absolute_timeout` / `mcp.max_global_sessions` / `mcp.max_sessions_per_token` **已随无状态化移除**（Streamable HTTP 无会话可超时或计数），配置结构、示例配置 `configs/control-plane.yml` 已同步移除，全仓已无这四项残留（`docker-compose.yml` 本就未配置这些键）。
- **流水**：tool call 记对应 Agent action 与 `capability`；`mcp.session.open/close/kick` 不再产生。

### GET /api/v1/agent/mcp/activity
- **描述**: 按 **Agent Token** 聚合窗口内的 MCP 活动（谁在用 MCP、最近何时用、用了什么、失败多少）。取代原「列出内存中的 MCP 会话」与「踢线」两个端点；数据源为 `agent_call_logs`（FR-390），不依赖进程内状态，故 CP 重启后视图连续。
- **关联 FR**: FR-489（数据源 FR-390）
- **权限**: 平台管理员 JWT（权限节点 `agent.mcp.read`，或 `agent.token.manage` —— 二者任一即放行，沿用原会话端点的权限门，本 FR 未改动）
- **查询参数**:
  | 参数 | 类型 | 说明 |
  |---|---|---|
  | window | string | Go duration 字符串，默认 `24h`；允许区间 **1h ~ 168h**，不可解析或越界回 400 |
- **响应** (200):
  ```json
  {
    "window": "24h0m0s",
    "generatedAt": "2026-09-28T12:00:00Z",
    "items": [
      {
        "tokenId": 7,
        "tokenName": "运维自动化",
        "tokenPrefix": "jmat_ab12",
        "lastActivityAt": "2026-09-28T11:59:00Z",
        "lastAction": "agent.whoami",
        "callCount": 128,
        "failureCount": 3,
        "clientIPs": ["10.0.0.5"],
        "clients": { "mcp": 120, "curl": 8 }
      }
    ]
  }
  ```
  - `items[]`：`tokenId`（uint）、`tokenName`（优先取 `agent_tokens` 当前值，Token 行被硬删时回退为流水里签发时的名称快照）、`tokenPrefix`（如 `jmat_ab12`，取自 `agent_tokens`）、`lastActivityAt`（窗口内最近一次调用）、`lastAction`（最近 action）、`callCount`（窗口内调用总数，含失败）、`failureCount`（`success=false` 条数）、`clientIPs`（来源 IP 去重升序）、`clients`（客户端标识 → 调用次数，键为 `X-JM-Agent-Client` 归一后的取值 `mcp`/`jmagent`/`curl`/`unknown`；客户端自报名不在白名单时计为 `unknown`，故 `claude-code` 一类自报名不会作为键出现）。
- **排序**: `lastActivityAt` 降序（同一时刻以 `tokenId` 降序兜底）；窗口内无调用时 `items`、`clientIPs`、`clients` 均为空形态而非 `null`
- **错误**: 400 `window` 非时长字符串或超出 1h~168h | 401 未认证 | 403 无权限 | 404 调用流水未启用 | 500 聚合查询失败
- **管理员干预**：无会话可踢——需要立即阻断某凭据时**吊销该 Token**，下一个请求即失效。

## 探针托管配置（FR-573 / 协议 FR-574）

托管模式下探针不再以本地 `config.yml` 为权威配置，而由控制面经插件桥下发。本组端点覆盖三层配置、
灰度下发编排与对账矩阵。

- **协议权威定义**：[specs/probe-managed-mode/spec.md](specs/probe-managed-mode/spec.md)（FR-574）——
  帧格式、载荷位置、字段语义与三档分级。改协议先改那份，本文只描述对外 HTTP 面。
- **运营面设计**：[specs/probe-managed-config/spec.md](specs/probe-managed-config/spec.md)（FR-573）。

**权限**：读写统一走 `instance.read` / `instance.write`。托管配置会改变所有被覆盖实例的运行行为，
与「改实例配置」同一风险档，故沿用既有权限节点，不新造。

**三个作用域**：`global`（全平台）→ `node`（某 Worker）→ `instance`（单实例），后者覆盖前者。
合并只在**扁平点分键**上进行（`aggregation.window` 是一个键，不与 `aggregation` 混淆）。

### GET /api/v1/managed-configs/catalog

- **描述**: 配置键目录——可视化编辑器的数据源。返回 68 个键（66 键权威表 + 2 个预定档键）的完整元数据。
- **响应**:
  ```json
  {
    "items": [
      {
        "key": "collect-period-ticks",
        "kind": "int",
        "group": "collect",
        "tier": "guarded",
        "title": "指标采集周期",
        "description": "多久采集一次指标。默认 100（约 5 秒）。调小会让指标更细但增加主线程压力。",
        "default": 100,
        "min": 20,
        "boundsHint": "过小会放大指标量并压主线程（下限 20 tick = 1 秒）",
        "unit": "tick"
      }
    ],
    "groups": { "collect": "采集节拍", "alert": "告警", "local": "仅本地可改（禁止远程写入）" }
  }
  ```
- **`kind`**（决定前端控件）: `bool`（开关）/ `int` `float`（数字输入）/ `string`（文本框）/ `stringList`（标签列表）/ `object`（结构化编辑器）
- **`tier`** 是**英文枚举** `forbidden` / `guarded` / `safe`，供机器判断。
  注意与错误文案里的中文档位（"禁止"/"危险"/"安全"）区分：中文给人看，英文给代码比较。
- **`min` / `max` / `boundsHint`**: 数值边界与越界时的中文理由，取自探针 `ConfigTier.BOUNDS`。
  越界值探针会整包拒绝，前端据此提前拦下并说明为什么不行。
- **`options`**: 枚举键的可选值。非空时前端渲染下拉而非自由输入，避免填出探针不认的值。
- **`fields`**: 仅 `object` 类型（目前只有 `alert.rules`），给出子字段结构供渲染规则编辑器。
  子字段的 `tier` 继承父键——它们本身不入定档表，档位由父键决定。
- **`groups`**: 分组中文名。由服务端维护而非前端 i18n：分组集合是后端定义的，
  两处维护必然漂移，而漂移的表现是界面出现一个没有标题的空组。
- **禁止档键也会返回**（`group=local`），前端渲染成只读展示。藏起来会让用户以为"没有这个配置项"，
  而真相是"存在但不能从这里改"——后者才是可解释的。
- **缓存**: 目录是编译期常量，前端 `staleTime` 设 30 分钟。

### GET /api/v1/managed-configs

- **描述**: 列出各层配置。不带 `scope` 时三层各取一次（前端一次拿全），带 `scope` 时只取该层。
- **查询**: `scope`（可选）= `global`|`node`|`instance`
- **响应**: `{ "layers":[{"id":1,"scope":"global","scopeRefId":0,"scopeName":"全平台","config":"{...}","version":3,"remark":"...","updatedAt":"..."}] }`
- **说明**: `config` 是该层的**增量**原文（不是合并结果）。要看合并结果用矩阵下钻。

### GET /api/v1/managed-configs/layer

- **描述**: 取单层配置。
- **查询**: `scope`（必填）、`scopeRefId`（node/instance 时必填）
- **响应**: 单层对象
- **错误**: 404 `NOT_FOUND`（该层尚未配置）。前端把 404 当作"这层为空、版本 0"处理。

### PUT /api/v1/managed-configs

- **描述**: 写入某一层（整体替换该层增量）。
- **请求**: `{ "scope":"instance", "scopeRefId":5, "config":"{\"collect-period-ticks\":40}", "expectedVersion":2, "expectedLayerIdentity":"<层 identity>", "remark":"..." }`
  - `config`：嵌套对象**文本**；显式 `null` 表示删除该键。
    服务端按 YAML 解析（YAML 是 JSON 的超集），因此历史 JSON 数据与前端产出的
    带注释 YAML 都能直接提交；前端编辑器保存的是 YAML。
  - `expectedVersion`：乐观并发基线，调用方看到的当前版本；`0` 表示「我认为这层还不存在」。不符返回 **409**。
  - `expectedLayerIdentity`：层身份令牌（层对象的 `identity`），与版本配对校验。
    删层重建会让版本撞回 `v1`，令牌不同才能识别「这不是同一个层」——基于已删旧层
    的草稿写入会被 409 拦下。`expectedVersion` 为 `0` 时必须为空串。
- **响应**: 保存后的层对象（`version` 已递增）。
- **错误**: 400 `INVALID_CONFIG`（JSON 非法 / 含禁档键）｜ 409 `VERSION_CONFLICT`（`expectedVersion` 或 `expectedLayerIdentity` 不符）
- **禁档键整包拒绝**: `bridge.*` / `metrics.*` / `mcp.*` / `web.*` 共 18 个键不得远程写入。
  探针本来也会拒，CP 提前拒是为了让错误出现在**保存时**而不是下发后——否则运维要到矩阵里才发现整批失败。
- **与探针 `baseVersion` 的区别**: `expectedVersion` 是"这层配置的代数"，探针的 `baseVersion`
  是它自己的版本序号，两者语义不同、不可互换。

### DELETE /api/v1/managed-configs

- **描述**: 删除某一层（回到"该层未配置"状态，即不参与合并）。
- **查询**: `scope`、`scopeRefId`
- **注意**: 删除层**不会**回滚已经下发到探针的配置；要让探针回到上一版请走 `POST /managed-pushes/rollback`。

### POST /api/v1/managed-configs/validate

- **描述**: 只校验不落库（前端保存预览、下发前复校共用）。
- **请求**: `{ "scope":"global", "scopeRefId":0, "config":"..." }`（`config` 为 YAML 或 JSON 文本）
- **响应**: `{ "Errors": ["键 \"bridge.token\" 属于禁止远程写入的监听面/凭证（整包拒绝）"] }`
  - 后端 `ManagedConfigPushValidation` 无 json tag，字段名即 `Errors`；`Errors` 为空数组即通过。
  - 前端把每条 `Errors` 按其中的键名匹配到具体字段，在输入框旁直接显示该键不通过，
    不必让用户去页面底部对照一份清单。

### POST /api/v1/managed-configs/impact

- **描述**: 影响预演——这次改动会影响多少台、指标量变成几倍、触及哪些危险档键。
- **请求**: `{ "scope":"instance", "scopeRefId":5, "config":"{\"collect-period-ticks\":20}" }`
- **响应**:
  ```json
  {
    "affectedInstances": 1, "totalInstances": 1,
    "guardedKeys": ["collect-period-ticks"], "forbiddenKeys": null,
    "metricMultiplier": 1,
    "defaultCollectPeriodTicks": 20, "effectiveCollectPeriodTicks": 20,
    "notes": ["触及 1 个危险档键（影响数据量/资源/观测覆盖）"]
  }
  ```
- **口径**: `metricMultiplier = 默认周期 / 生效周期`。周期减半 → 倍率 2（采集频率翻倍 → 指标量翻倍）。
- **注意**: `affectedInstances` 只计**探针适用**的实例；`totalInstances` 含不适用者，
  差额由 `notes` 解释（代理/Beacon/二进制不适用，会被跳过）。

### GET /api/v1/managed-pushes

- **描述**: 分页列出下发会话（下发历史的数据源）。
- **查询**: `status`、`keyword`（匹配 `scopeName` / `reason` / `operator`）、`page`、`pageSize`
- **响应**: `{ "items":[...], "total":3, "page":1, "pageSize":20 }`
- **说明**: 此前该路由漏注册，前端被迫降级为「只显示本次访问内创建或推进过的会话」，
  刷新即丢历史；现已补齐。

### POST /api/v1/managed-pushes

- **描述**: 创建下发会话并异步推进首批。成功返回会话，调用方无需另发 `start`。
- **请求**:
  ```json
  { "scope":"instance", "scopeRefId":5, "instanceIds":[], "batchSize":1,
    "failureRateThreshold":20, "ackTimeoutSec":30, "reason":"..." }
  ```
  - `instanceIds` 为空则按作用域自动展开（只取探针适用的**运行中**实例）。
  - `batchSize=0` 表示单批全量；`failureRateThreshold` 省略用默认 20，`0` 表示关闭熔断。
- **响应**: 会话对象（含 `configVersion`、`plannedCount`、`totalBatches`、冻结的 `values`/`removals`/`traced`）。
- **冻结语义**: 会话创建时把当时的合并结果**冻结**进会话。回滚重推的是这份冻结快照，
  而不是「按现在的层重新合并」——否则中间任何人改过层都会让"已回滚"与真实状态不符。
- **`configVersion`**: 会话级单调递增（取当前最大值 + 1）。它是 CP 的代数，不是探针的版本号。

### POST /api/v1/managed-pushes/:id/start

- **描述**: 仅在会话为 `running` 时启动推进循环。循环已运行时重复请求保持幂等。
- 会话不存在或不可见时返回 `404 NOT_FOUND`。已暂停、等待放行或已结束时返回 `409 PUSH_STATE_INVALID`。暂停后用 `resume` 继续，等待人工放行时使用 `release`。

### POST /api/v1/managed-pushes/:id/release

- **描述**: 放行下一批（观察窗后人工确认）。
- **理由**: 逐批人工放行是刻意的。探针配置推错会影响指标精度甚至采集频率，自动推进会让
  "先看一批效果"变成空话。
- **错误**: 409 `PUSH_STATE_INVALID`（当前批尚未全部终结 / 已无下一批 / 状态不允许该操作）

### POST /api/v1/managed-pushes/:id/pause ; /resume ; /cancel

- **描述**: 暂停推进（**不自动回滚**）/ 恢复 / 取消。
- **请求**: `{ "reason":"..." }`（`pause` 用）
- **注意**: 暂停只是停止推进，已经在探针上生效的配置不会因此改变。
- **`resume` 只接受 `paused`**: 熔断落的是 **`failed`（终态）**，不可 Resume——触发熔断的配置
  很可能就是问题本身，一键续推会把已验证的坏配置扩散到剩余批次。熔断后要推进，应改动配置后重建会话。
- **进程重启的收口**: 启动时把残留在 `running` 的会话置为 `paused`（`pauseKind=restart`），
  给运维留一条 Resume 通道。`awaiting_release` 不受影响（它本就是待人处理的静止态）。

### POST /api/v1/managed-pushes/:id/targets

- **描述**: 分页查该会话的逐台目标状态。会话不存在或不可见时返回 `404 NOT_FOUND`。可见会话暂时没有目标时返回空列表和 `total=0`。
- **注意**: 是 **POST**（与其余动作端点一致），不是 GET。
- **查询/请求体**: `state`、`batchNo`、`page`、`pageSize`
- **响应**: `{ "items":[{"instanceId":5,"instanceName":"lobby","state":"applied","desiredVersion":7,"baseVersion":6,"ackVersion":7,"errorKind":"","error":"","attempts":1,"pushedAt":"...","finishedAt":"..."}], "total":1 }`
- **目标状态**: `pending`（未轮到）→ `pushing`（已下发待回执）→ `applied`|`rejected`|`failed`|`timeout`；
  `skipped` 为非错误终态（实例未运行 / 不适用探针 / 实例不存在）。
- **错误分类 `errorKind`**: `VERSION_CONFLICT`（探针回 `rejected` 且错误以 conflict 开头）、
  `REJECTED`（其余整包拒绝）、`APPLY_FAILED`（探针应用失败）、`ACK_TIMEOUT`（下发后超时未回执）、
  `PROBE_UNREACHABLE`（节点/探针未连接，指令根本没送到）、`INSTANCE_OFFLINE`（实例未运行，跳过）、
  `PROBE_NOT_APPLICABLE`（不适用探针，跳过）、`CANCELLED_BY_USER`（会话被取消，未下发目标一并跳过）。
- **为什么 `conflict` 单独分类**: 版本冲突与协议错误的运维动作完全不同（前者重发，后者查探针）。
  注意 `conflict` **不是** `result` 取值，它是 `rejected` 的错误前缀。

### POST /api/v1/managed-pushes/rollback

- **描述**: 回滚——重推上一次 **completed** 会话的冻结快照。
- **请求**: `{ "sourceSessionId":12, "instanceIds":[], "reason":"...", "confirmed":true }`
- **必填**: `reason` 不可为空；`confirmed` 必须为 `true`（二次确认）。
- **响应**: 新建的回滚会话。
- **错误**: 400 `CONFIRM_REQUIRED`（`confirmed` 非 true / `reason` 为空）｜ 409 `PUSH_STATE_INVALID`（源会话未 completed）
- **重推的是「当时实际发出去的内容」**: 载荷取自源目标下发时留存的 `pushed_payload_json`（**每台各一份**），
  不按当前配置层重新合并——两次推送之间只要有人改过 global 层，重新合并出的就是一份从未在任何机器上
  生效过的配置，"回到上一次推送的状态"也就不成立。
  只复用内容（values/removals）：`configVersion` 是回滚会话新铸的版本、`baseVersion` 是该实例当前真实基线，
  原样复用旧版本号会让回执永远对不上。
- **不做自动回滚**: 配置错可能只是"指标不准"，而自动回滚会在没有任何人决策的情况下再次改动全平台。

### GET /api/v1/managed-matrix

- **描述**: 对账矩阵——"这台机器现在跑的是不是我要的那份配置"。
- **查询**: `nodeId`、`keyword`（实例名/UUID 模糊）、`consistency`、`connection`、`configuration`、`page`、`pageSize`
- **响应**:
  ```json
  { "items":[{
      "instanceId":5,"instanceUuid":"...","instanceName":"lobby","nodeId":1,"nodeName":"w1",
      "desiredVersion":7,"observedVersion":7,"mode":"managed",
      "connection":"connected","reportedConnection":"online",
      "cacheAgeSeconds":28,"lastError":"","reportedAt":"...",
      "consistency":"inSync","lastTargetState":"applied","lastPushError":"","configuration":"cp"
    }], "total":1 }
  ```
- **一致性四态**:
  | 判定 | 条件 |
  |---|---|
  | `failed` | 最近目标状态 ∈ {failed, rejected, timeout} |
  | `neverReported` | 状态行不存在，或 `config_version IS NULL` |
  | `inSync` | `COALESCE(desiredVersion, 0) = observedVersion` |
  | `drift` | 其余（有观测且不等） |
- **`null` 与 `0` 严格区分**：`desiredVersion=null` 表示**从未下发**（0 是探针首次托管前的合法版本号）；
  `cacheAgeSeconds=null` 表示**从未成功应用**（0 会被误读成"刚刚生效过"）。
- **两个连接态**：
  - `connection` 是**合成值**（`connected`/`degraded`/`unauthorized`/`disconnected`），桥断连即为 `disconnected`；
  - `reportedConnection` 是探针自报，取探针自己的词表：`online`/`degraded`/`unauthorized`/`disconnected`。
    **注意 `online` 对应合成值的 `connected`**——两套词表只有"在线"这一项拼写不同。
    断连时它会停在**过期值**，仅供排障。
  - 判在线一律用 `connection`：`config_state` 走同一条桥，断连时根本发不出去，
    只信自报会把"早就掉线"的实例显示成在线。
  - `unauthorized` 值得单独告警：它表示控制面拒了凭据，探针**不会**降级回文件配置
    （防认知分裂），等网络恢复也不会自愈，必须重新签发身份文件。
- **`configuration`**: `cp` = 下发过期望版本；`file` = 从未下发（探针仍按本地文件跑）。

### GET /api/v1/managed-matrix/summary

- **描述**: 矩阵汇总（页头计数与筛选芯片）。
- **响应**: `{ "total":120, "byConsistency":{...}, "byConnection":{...}, "byConfiguration":{...}, "crossMatrix":[{"configuration":"cp","connection":"connected","count":98}] }`

### GET /api/v1/managed-matrix/instances/:id

- **描述**: 单实例下钻，返回期望值、探针实际生效值、逐键来源和最近下发经历。实例不存在或不可见时返回 `404 NOT_FOUND`。
- **响应**: `{ "row":{...}, "desiredValues":{...}, "observedEffective":{...}, "traced":[{"key":"collect-period-ticks","value":40,"scope":"instance","scopeRefId":5,"version":2}], "recentPushes":[...] }`
- **用途**: 「期望 vs 观测」并排看，一眼定位是哪一层、哪一版把值改成了这样。

## 错误码

| HTTP | 含义 |
|---|---|
| 400 | 请求参数错误 |
| 401 | 未认证或 token 无效 |
| 403 | 无权限 |
| 404 | 资源不存在 |
| 409 | 资源冲突（如用户名已存在） |
| 422 | 业务逻辑错误（如配额超限） |
| 429 | 请求过于频繁 |
| 500 | 服务器内部错误 |

错误响应格式：
```json
{
  "error": "QUOTA_EXCEEDED",
  "message": "组配额已满：最大实例数 10",
  "details": { "maxInstances": 10, "currentInstances": 10 }
}
```


### MCP 运维总览与 action catalog（FR-600 / FR-601）

新增只读工具：`cluster_overview`、`list_tasks`、`list_alerts`、`system_overview`。Agent Token、OAuth 和助手委托统一按调用者 subject 计算：用户 RBAC 决定可见资源，持久化 Agent Token 的 instance/node scope 进一步取交集。任务与告警摘要分别需要 `task.read` / `alert.read` RBAC 节点；输出只包含有界聚合和固定摘要。

MCP `tools/list` 的 annotations 和助手工具目录由 `AgentActionDescriptor` 派生风险级别、审批模式、输出分类、资源类型、能力和所需 RBAC 权限。开发模式只跳过平台审批出票，身份、scope、能力、参数与危险操作确认仍生效。V2 的两项总览需要 `system.read`，任务与告警简报分别需要 `task.read` 和 `alert.read`，不是仅凭 `instance.read` 即可查询。`system_overview` 还需要用户同时具有任务和告警读取权限。

**MCP 只读输出**：`agent_list_instances`、`agent_get_instance`、`instance_search` 只提供实例标识、类型、状态、进程、端口、标签与能力等运维字段，不再返回工作目录、启动命令、搭建参数和原始环境。`instance_get_env` 遮盖敏感键和超过 64 KiB 的单值。`config_read`、`config_versions`、`config_diff`、`file_read_text`、`file_diff` 对正文、字段、校验信息、版本说明或差异中的常见凭据使用 `[REDACTED]`。文本识别不保证覆盖任意格式；遮盖结果仅供查看，不应作为原文回写。授权规则和接口路径不变。

### MCP 排查只读诊断（FR-611，开发中）

本批新增三个只读工具：`node_health_list`、`instance_health_list`、`instance_problem_summary`。三者均要求 `observability.read`，沿用统一调用者 subject、用户 RBAC 与 Agent Token 节点/实例 scope 交集；空 scope 不回退全量。显式目标越权与不存在目标统一为 `FORBIDDEN`，不提供资源存在性侧信道。

| 工具 | 输入 | 额外权限 | 输出上限 |
|---|---|---|---|
| `node_health_list` | `nodeIds?`、`status?`、`limit?`；目标最多 100 个，`limit` 默认 50、最大 100 | 无 | 最多 100 个节点摘要 |
| `instance_health_list` | `instanceIds?`、`nodeIds?`、`status?`、`limit?`；每个目标数组最多 100 个，`limit` 默认 50、最大 100 | 无 | 最多 100 个实例摘要 |
| `instance_problem_summary` | 必填 `instanceId`；`window?`（默认 `24h`，允许 `1h/6h/24h/7d`）、`includeTasks?`、`includeAlerts?`、各自 `*Limit?`（默认 10、最大 20） | `includeTasks=true` 需 `task.read`；`includeAlerts=true` 需 `alert.read` | 问题/任务/告警各最多 20 条；总响应最多 256 KiB |

`status=maintenance` 按节点的 `maintenance` 标记筛选，维护状态不替代心跳鲜度。联合查询时，令牌能力和用户当前权限必须同时满足所请求的每一项，缺权则拒绝整次请求。`problems` 超过 20 条时按原顺序保留前 20 条并置 `truncated=true`，任务和告警明细分别按各自上限返回。

响应只允许稳定 ID、名称、角色/状态枚举、健康级别、可用性、数值摘要、观测时间、固定问题码、计数和脱敏短摘要。缺测用 `available=false` 或 `null` 表示，不伪造零值。永不返回原始日志、完整堆栈、命令行、环境变量、凭据、玩家标识、宿主路径、任务载荷、告警正文或原始探针 JSON；短摘要白名单脱敏后最多 512 字节，超出预算以稳定顺序截断并置 `truncated=true`。

固定错误：`400 INVALID_REQUEST`（参数非法或超限）、`403 FORBIDDEN`（能力不足或目标越权/不存在）、`429 RATE_LIMITED`（只读诊断预算耗尽）、`503 OBSERVABILITY_UNAVAILABLE`（无法形成任何有效快照）、`500 INTERNAL_ERROR`（固定中文摘要，不回底层异常）。局部指标缺测不升级为整请求错误。MCP 策略拒绝仍返回 HTTP 200 + `result.isError=true`。

完整输入字段、脱敏清单与验收边界见 [FR-611 排查规格](specs/mcp-ops-governance/fr-611-diagnostics.md)。

### MCP 配置、文件、插件与密钥安全面（FR-612，开发中）

本 FR 继续使用 `POST /api/v1/mcp` 的 `tools/list` / `tools/call`，不新增任意路径 HTTP 入口。四类资源统一经过 `AgentActionDescriptor`、调用者 subject、用户 RBAC、Agent Token scope、输出投影和审计链路；V1 Token 不因新增能力自动增权。

| 资源域 | 只读能力 | 写/危险能力 | 现有或计划 action |
|---|---|---|---|
| config | `config.read` | `config.write`、`config.rollback` | `config_discover`、`config_read`、`config_write_text`、`config_write_fields`、`config_cross_check`、`config_versions`、`config_diff`、`config_rollback` |
| file | `file.read` | `file.write`、`file.destructive`、`instance.content` | `file_list`、`file_read_text`、`file_write_text`、`file_rename`、`file_chmod`、`file_delete`、`file_versions`、`file_diff`、`file_rollback`、`file_issue_transfer_ticket` |
| plugin | `plugin.read` | `plugin.write`、`plugin.destructive` | `plugin_list`、`plugin_deploy_from_asset`、`plugin_toggle`、`plugin_delete` |
| secret | `secret.metadata` | `secret.reveal` | `secret_metadata_list`、`secret_reveal`、`secret_reveal_consume`（FR-612 待登记） |

#### 请求与 CAS

写类 action 必须携带可信 `instanceId`、受控相对 `path`（如适用）、`reason`、`idempotencyKey` 以及适用的 `expectedRevision` 或 `expectedSha256`。客户端提交的 `nodeId`、绝对工作目录或任意 secret 路径不参与授权。服务端在同一锁/事务边界重读目标归属、版本、摘要和路径类型后才执行；基线不符统一返回 `409 CAS_CONFLICT`，不创建新版本、不落临时目标、不消费票据、不产生 Worker 副作用。路径拒绝 `422 PATH_NOT_ALLOWED`；格式/跨文件校验拒绝不得部分写入。

`config_read` / `config_diff` 返回脱敏正文或差异；`file_read_text` / `file_diff` 仍受文本与字节预算约束。`plugin_deploy_from_asset` 只能从已授权制品部署到受控插件目录，替换前同时校验制品摘要与目标 CAS。`file_issue_transfer_ticket` 继续遵守 FR-397：票据绑定 Token、实例、方向和路径，五分钟 TTL、一次性消费，数据端点只信票据 claims，不接受路径/实例参数。

#### 审批、确认与 secret reveal

只读 config/file/plugin action 与 `secret_metadata_list` 不因 FR-612 自动要求生产审批，但仍必须通过认证、scope、能力、路径和脱敏。配置/文件写入、回滚、传输票据、插件部署/禁用/删除和 `secret_reveal` 的审批模式必须在 catalog 登记；生产模式待审、驳回、撤回或过期均零副作用，审批服务不可用时失败关闭。开发模式只跳过出票，不跳过 scope、能力、参数、CAS、精确确认和审计。

`secret_metadata_list` 只返回引用、类型、版本、可用性和更新时间，不返回明文。`secret_reveal` 仅允许原 Agent Token 主体申请，并在生产模式完成平台审批和精确引用/版本确认；成功只签发短 TTL、单 Token 绑定的 `revealId`。明文仅由 `secret_reveal_consume` 成功消费一次后返回，随后立即失效；重复、过期、吊销、scope 变化或主体不符统一 `403`。明文不得进入普通 MCP 响应、审批结果、任务/告警、审计正文、日志、缓存或错误信息。

四类资源的输出均为固定字段摘要。config/file 正文、结构化字段、diff、版本说明和校验信息中的常见凭据使用 `[REDACTED]` 并标注 `redacted=true`；插件只回制品/插件标识、版本、摘要、状态和相对目录名；secret 普通响应永不回明文。遮盖副本不得直接作为整份回写输入。

FR-612 的验收必须覆盖能力目录与 RBAC 反向映射、所有写类 CAS 冲突零副作用、开发/生产审批差异、文件票据消费边界、插件目录/摘要校验、一次性 secret reveal 的单次消费与无持久化明文，以及隔离环境中的配置读写/回滚、文件票据、插件操作和 secret metadata/reveal 正负例。该规格不改变 GitOps FR-602～FR-610 的工作区、发布、漂移、回退或审批契约。
