# ARCHITECTURE — JianManager

> 本文档始终反映系统当前状态，不保留历史版本。历史决策见 `docs/adr/`。

---

## 1. 系统全景

### 私网管理入口

控制面通过可选的 HTTPS 监听器提供 Web 与 MCP。内网 DNS、WireGuard、主机防火墙及设备信任由部署方管理。本机 HTTP 仅用于回环管理。候选与当前入口共存，按 TLS 站点名、对端地址、Host、Origin 和路由用途选取权限。浏览器和智能体使用不同的来源策略。网络身份不代替应用授权。接入策略变更通知既有 SSE 连接退出，每次新调用重查策略。

根证书和当前入口配置随安装身份受保护地保存。站点证书在内存中签发。候选仅在内存暂存。控制面启动时核对绑定与根指纹，身份冲突时停止初始化。

### 同机 Web 引导（FR-646）

`jmctl` 用受管安装清单登记控制面与首个节点。入口限回环或显式私网来源，额外目的地址共享来源限制。控制面为同名节点签发一次性授权，仅在私有目录短期保存。安装目录中的 `jmctl worker enroll --local` 先核对服务归属、回环目标、TLS 指纹和有效期，然后通过原节点注册流程接入。网页与命令行不返回授权原文。节点使用本次安装独立的 TLS 证书，日志组件使用校验过的归档。普通安装与异机注册沿用既有流程。

### 多入口维护和退役（FR-641）

控制面持久化目标、入口和接收服的绑定摘要、路由以及每台实例的独占记录。每个步骤通过单据修订与忙碌状态防重入，并重新加载审批双方的资源权限。入口端使用本单标记关闭准入，转移到已登记目的地。服务端同时读取入口路由和后端进程回执，停止前由节点复验实时人数。重开时核验进程代次，完成时要求各入口收到新的目标连接。缺少路由、入口归属不明或人数不一致时停止推进。

退役使用节点本地全量快照。Worker 校验归档摘要并在自建临时目录试还原，再次校验，随后移除临时结果。解除注册前重复试还原。保留原目录，归档中记录原所属组。实例软删除、释放活跃组配额、更新单据和释放占用在同一数据库事务内完成。节点 RPC 与数据库之间仍有中断窗口。控制面启动时撤销中断操作的委托，递增修订，保留维护占用。归档任务转为待核对，通过只读回执确认结果后才能重新申请。持有归档副本时阻止节点下线，快照与底链受保留保护。

私网策略作用于工具发现、执行、返回与审批落地。模型和外部工具连接使用受保护的 HTTP 客户端，新请求逐次检查，包括已建立的连接。本机模式仅允许直接访问已准入的回环 IP。禁止外发模式限制 MCP 只读状态。此机制不能阻止其他客户端二次转发，也不会撤回已经发送的请求。

### 归档副本与故障恢复

控制面通过反向隧道把归档按块从源节点转交备用节点。节点按实例和备份标识定位文件，验证连续偏移和完整摘要，通过临时文件和无覆盖链接发布副本。复制完成后独立试还原。原机离线时，已复制的归档可在备用机的新目录重建。新实例先占用端口和配额，恢复完成前不可启动。自动拉起和路由需另行设置。服务端目录可能仍含插件凭据，复制前必须审核目标节点的数据访问权限。

### 专用入口维护

维护单独占后端和代理，变更由状态、修订、审批身份及目标绑定共同约束。请求经控制面和 Worker 隧道下发，入口插件持久化窗口归属，后端插件采集运行版本。面板用节点观测核对 JVM、时间、端口及人数。维护确认、独立批准、停止、全量备份、恢复、重新开放及实际进服各有独立证据。窗口只覆盖专用 test 实例，不接管共享拓扑。

离线发布冻结每个配置和 JAR 的原件与候选。执行人不得自批。运行校验失败时，恢复操作反向遍历原清单，核对现值只可能为原件或已尝试写入的候选。遇到其他内容、失去授权、入口不可信或存在玩家时保持关闭。恢复单有独立回执，原单保留失败。控制面重启后未确认的写操作进入待核对状态。

### 节点调度与离线来源

私网节点通过独立的 gRPC 通道发送心跳并维持反向隧道。两条连接的健康状态独立。隧道保活超时后重建连接，重新进行证书与节点认证。控制面只能通过已连接的反向隧道委托操作。离线目标保持原进度，恢复连接不会解除发布阻断。

只读镜像只解析受信任裸仓库的 main 和不可变 Git 对象，不发起远端请求。版本固定到来源修订与提交，选择每台实例自己的声明，复用配置校验和制品库。多节点按首台、节点轮转、批次上限生成计划。审批绑定顺序和差异，运行按原位置认领。调度任务只受理有明确执行时间和人工确认的一批 test 实例。反向回退继承复核要求，已回退的旧批次不能重新导出验收回执。

### GitOps 双面板与发布边界

开发测试和正式安装各自拥有控制面、数据库、数据目录、认证域、制品及 Worker。启动时先核验部署角色、Worker TLS 和数据库安装身份，再进行业务迁移及中断恢复。安装私钥只在本机，数据库记录身份摘要。新注册 Worker 持久化控制面地址及 TLS 信任信息。旧的非托管节点在升级后首次成功重连时固定绑定，升级前必须人工核对目标。详见[双面板安装](wiki/gitops.md#双面板安装)。

实例归属由部署配置和受控标签确定，名称只用于展示与原有路由标识。显式开发面板在启动时将演练清单与已有实例 UUID、环境及命名空间逐一核对。演练例外只适用于本次安装的普通实例运维，正式发布工作台继续按面板身份隔离。生产面板保护所有实例，包括尚未绑定环境的导入项。标签视图按请求计算，不向客户端分发演练清单。

受管基础配置更新沿用单文件接管与实例授权。面板在写事务外读取新 Git 文件和 Worker 摘要，避免占用写锁等待网络。进入事务后锁定来源与目标，校验已确认条目、实测摘要、实例代次与旧受管版本，通过条件更新切换期望值并重置漂移读数。此处只更新面板数据库。实服写入和生效仍由后续交付、回读与运行验收确认。

交付和运行观测分别保存。控制面复核冻结清单、实例范围、任务和逐文件事件，将核对记录与事件在同一事务追加。只在开发面板通过现有 Worker 反向隧道的 `SafeLifecycleService.Inspect` 请求互斥的 `observe_velocity` 或 `observe_backend`。节点在实例操作锁内核对守护进程记录、Java 进程身份和启动时间、同一状态查询连接的归属及文件读回。返回的 `velocity` 只含摘要、时间、端口和展示上限。后端观测 `backend` 返回文件及语义摘要、启动时间、端口、人数上限和公告摘要。比较前后两次采样和同一受管 JVM 持有的连接，允许启动时重排 properties。旧节点缺失观测时无法确认运行值。联合交付在审批前冻结实例身份、配置及插件锁。原快照继续约束停服前的读取，停服后仅接受原身份上增加一次修订的停服态，启动核对要求再增加一次修订。插件探针的实测结果与新进程及配置证据一起写入原批次回执。网络调用不占用数据库写事务，写入前还须重验当前绑定和进程代次。

开发测试面板用 Ed25519 签署已验证的 test 回执。staging 在人工复核与运行验证后生成自己的回执。正式面板仅接受 staging 回执。单管理员发布通过当前控制面的实例授权检查，审批与执行分开，执行时重新检查平台角色。正式端以本地信任的公钥核验签名、七天有效期、角色、配置变化和制品摘要。再从自己的 Git 绑定读取目标对应的已合入内容。批次持久化顺序、进度及子单，认领时比较摘要和位置，完成首台即暂停。控制面异常退出后，未确认操作须先核实。回退按逆序重建，检查当前文件仍是原单可解释的版本。


[停机端口变更](specs/instance-port-update/spec.md)沿用实例操作锁，在端口分配锁内检查同节点占用并按实例状态条件写入，释放分配锁后同步 Worker。文件变更独立使用配置版本接口。

```
浏览器 (React SPA, go:embed 嵌入 Control Plane)
    │ HTTP REST /api/v1/*  +  WS /ws/terminal（终端经 CP 中转，浏览器不直连 Worker）
    │ JWT 人类会话
    ▼
Control Plane (Go 单二进制)
    ├── 跨 Worker Bot 调度与 desired-state 真源（FR-351/ADR-074）
    ├── Agent 策略真源（FR-384~388 / FR-395 / ADR-076/080）：jmat_* Token + V1 写白名单 / V2 能力分组 + scope + 永久禁区
    ├── 内嵌 MCP 网关（FR-389 / FR-395 / FR-489 / ADR-077/080/096）：Streamable HTTP（**无状态**，不下发/不要求 `Mcp-Session-Id`）+ SSE 兼容（仅传输连接登记），`/api/v1/mcp`，每请求重建 principal 授权，tools/list 按能力动态裁剪
    │ gRPC —— 指令仅经 Worker 主动建立的「反向隧道」下发（Worker 零入站，ADR-081）
    ▲
    │ HTTPS + Bearer jmat_*（与人类 JWT 物理同端口、语义分离）
    ├── jm CLI（FR-385，脚本/CI，兼容 jmagent）
    └── ~~mcp-bridge~~（FR-386，**已退役@FR-392**；新接入用 CP `/api/v1/mcp`）
    ▼
Worker Node (Go) × 20~100
    ├── 游戏服进程管理 (direct/daemon/docker)
    ├── 守护进程 Wrapper
    ├── WebSocket 终端服务（仅本机回环；CP 经 TerminalSession gRPC 隧道桥接）
    ├── 插件桥反向 WS 服务 (/ws/plugin-bridge, 探针主动连入, token, FR-065/ADR-016)
    ├── Bot 容量/runtime 真源 → Go mcbot 子进程
    └── 指标采集（ServerProbe /metrics）
        ▲ HTTP GET /metrics (本机回环抓取)  +  ◀ 反向 WS (探针桥, 治理/事件通道)
        └── ServerProbe 探针 jar (运行于游戏服 JVM, FR-010 监控见 ADR-014, 治理桥见 ADR-016)

本机紧急（与 Agent 正交）：jmctl → daemon socket（FR-184/ADR-041；无 CP、无 jmat_）
本机部署（FR-621）
    jmctl ┬→ Windows SCM / 系统级或用户级 systemd → CP、Worker 独立服务
          ├→ 本机 IPC → 组件状态与 Worker 停机检查
          └→ 安装制品（官方 HTTPS 发行源或本地离线包）
```

## 2. 三进程模型

| 进程 | 语言 | 部署 | 职责 |
|---|---|---|---|
| Control Plane | Go | 1 个实例 | API、人类 JWT + Agent Token 鉴权、跨 Worker 调度与 desired-state 真源、仅反向隧道的 gRPC 客户端池、终端 WS 中转、前端静态文件 |
| Worker Node | Go | 20-100 个实例 | 反向隧道客户端、进程管理、Docker 管理、Bot 容量/runtime 真源、WS 终端本机桥 |
| Bot Worker | Go | 由 Worker 按需 spawn | mcbot 通过本机 gRPC 执行行为、脚本与场景。 |

旁路客户端（非常驻服务进程，不改三进程模型）：

| 客户端 | 语言 | 职责 |
|---|---|---|
| jm（兼容名 `jmagent`） | Go 独立二进制 | 经 CP HTTPS API 的脚本和日常运维入口（FR-385、FR-627） |
| IDE / MCP 客户端 | 任意 | 经 CP 内嵌 MCP（`/api/v1/mcp`，FR-389/489，ADR-077/096）持 jmat_ 调用：Streamable HTTP 无状态逐请求；SSE 兼容路径为长连 |
| ~~mcp-bridge~~ | ~~Go 独立二进制~~ | ~~旧 stdio 适配（FR-386，已退役@FR-392）~~ |
| jmctl | Go 独立二进制 | 本机安装与服务管理（FR-621 / ADR-123）、应急直连 daemon（FR-184 / ADR-041） |

## 3. 技术栈

| 层面 | 选型 |
|---|---|
| 后端语言 | Go 1.22+ |
| HTTP 框架 | Gin |
| 数据库 | SQLite(dev) / MySQL(prod) |
| ORM | GORM |
| 节点通信 | gRPC + Protobuf |
| 终端 PTY | creack/pty |
| Docker | docker/docker/client |
| 前端 | React 19 + Vite 6 + shadcn/ui + TailwindCSS |
| 前端状态 | TanStack Query + Zustand |
| 前端路由 | React Router 7 |
| 终端前端 | 实例控制台：DOM 虚拟日志列表 + 原生命令输入；xterm.js 仅保留遗留兼容渲染器 |
| 图表 | Recharts |
| 编辑器 | CodeMirror 6 |
| Bot 运行时 | Go mcbot |
| Bot IPC | gRPC Unix socket |
| 国际化 | i18next |

## 4. Control Plane 架构

```
┌─ 入口层 ────────────────────────────────────────────┐
│  main.go, router.go, grpc_client.go                 │
├─ 中间件层 ──────────────────────────────────────────┤
│  auth, context, audit, ratelimit, error              │
├─ 业务模块 ──────────────────────────────────────────┤
│  auth, user, group, node, instance, terminal,        │
│  file, bot, schedule, backup, monitor, template,     │
│  audit                                               │
│  群组服(V2): network · registration · config · jdk · clone │
├─ 基础设施层 ────────────────────────────────────────┤
│  database, config, logger, event, embed              │
└─────────────────────────────────────────────────────┘
```

### 目录结构

```
cmd/control-plane/main.go
internal/controlplane/
  config/                        # control-plane.yml 与环境变量覆盖
  database/                      # GORM 初始化、迁移与数据根解析
  gitops/                        # GitHub 配置源绑定、版本观测、轮询和通知验签（FR-589，ADR-117）
  middleware/                    # JWT、Agent Token、访问上下文、审计、限流、分发防护
  model/                         # 用户/组/节点/实例、agent_tokens、指标、任务、通知、客户端分发、业务事件等模型
  mcp/                           # 内嵌 MCP 网关（FR-389/489）：JSON-RPC、无状态 Streamable HTTP、SSE 传输连接登记、tools 映射
  router/                        # REST API：实例/节点/终端/文件/Bot/监控/客户端分发/业务域/agent/mcp 等
  service/                       # 领域服务；含 agent_token 策略引擎、terminal_proxy、business_events、client_*、metric/log/task/notification/selfupdate
  grpc/{pool,handler}.go         # Worker 连接池、注册/心跳/流式事件控制面
  embed/{static,probe,install_scripts,client_updater}.go # 前端、探针、安装脚本与客户端更新器内嵌
```

旁路二进制（monorepo `apps/`）：

```
apps/jm/          # 人类侧 CLI（原 jmagent；经 CP HTTPS + 用户令牌 jmut_）
# apps/mcp-bridge/  # 已退役（FR-392）；MCP 改 CP 内嵌 /api/v1/mcp
apps/jmctl/       # 本机部署、服务管理与实例应急 CLI（§6.7）
```

### 4.1 权限模型（RBAC）

基于「角色兼容位 + 可配置权限树 + 用户组隔离」的权限模型。用户组隔离见 ADR-004；权限树与六域导航见 ADR-089（FR-432/431）。

```
角色兼容位（users.role，JWT 声明）
  平台管理员 (role=10) → 短路全量权限，不可被用户覆盖降权
  组管理员   (role=1)  → 默认模板 group_admin（组内全权 + 管成员）
  组运维     (role=2)  → 默认模板 group_operator（实例操作，无成员管理/高危启动规格）
  组只读     (role=3)  → 默认模板 group_viewer（各类 read）
  组成员     (role=0)  → 默认模板 member（组内实例操作，兼容历史）
```

**权限树**（`service/permission_catalog.go`）：静态能力域目录 `platform` / `runtime` / `observability` / `distribution` / `agent` / `workspace`，节点形如 `instance.operate`、`rbac.manage`。有效权限：

```
effective(user) =
  if role==10 or 绑定 platform_admin: 全部节点
  else: 角色模板节点 ⊕ 用户覆盖(allow 加入, deny 永胜删除)
```

存储：`roles` · `role_permissions` · `user_role_bindings` · `user_permission_overrides`；启动时 seed 系统模板。

**授权链路（人类 JWT）— 三层门禁（ADR-089 / FR-432）**：

| 层 | 位置 | 职责 | 示例 |
|---|---|---|---|
| ① 路由节点 | `router.go` `RequireAnyPerm` / `permRead(...)` | 路由族能否进入 | `instances` 组要求 `instance.read`；`backups` 组要求 `backup.read`/`backup.write` |
| ② handler 能力节点 | `requireNodes` / `access.HasNode` | **写/危险操作**额外要写节点 | `Start`=`instance.operate`；`Delete`=`instance.delete`；`file.Write`=`file.write`；节点 `Drain`=`node.manage`（**不含** `node.read`） |
| ③ 组隔离 | `CanAccessInstance` / `CanManageGroup` / `AccessibleGroups` | 有节点也不代表能碰该资源 | 组外实例一律 404（存在性隐藏）；备份 Restore/Delete 按 backup→instance→group 收敛 |

```
请求 → JWTAuth → LoadAccess(Nodes+Groups)
     → 路由 RequireAnyPerm(读/写节点)
     → handler requireNodes(写节点)   // 写路径必须
     → 组级 CanAccessInstance/…       // 资源边界
```

1. `middleware.JWTAuth` → 解析 JWT，写入 `userId/role`
2. `middleware.LoadAccess` → `AuthzService.LoadUserAccess` 加载组关系 + **权限树节点集合**（`UserAccess.Nodes`）；`IsPlatformAdmin = role==10 || roleKey==platform_admin`
3. 平台级/业务路由挂 `RequireAnyPerm`；**写 handler 内再校验写节点**（仅有 `*.read` 的 `group_viewer` 不得启停/删实例/写文件/改备份）
4. 资源级仍用 `CanAccessInstance/CanManageGroup/CanAccessBot`
5. `GET /api/v1/auth/me` 返回 `nodes[]` + `roleKey` 供前端导航裁剪；管理面 `/api/v1/rbac/*`（`rbac.read`/`rbac.manage`）

**隔离规则**：
- 实例：通过 `group_instances` 关联判断归属；未分配组的实例仅平台管理员可访问
- 跨组隔离：组 A 成员不能读写组 B 的实例/文件/终端/Bot；未授权访问返回 404（避免泄露存在性）
- 节点管理：**仅** `node.manage`（超管默认全开）；`node.read` 只读列表/指标
- 用户组列表：仅超管或 `group.manage` 可见全平台组；`group.read` 按可访问组过滤
- 配额：创建实例时校验 `MaxInstances`/`MaxBots`/`MaxStorageMB`（0 表示不限）；`GET /groups/:id/quota` 返回用量

### 4.1.1 Agent 接入与策略真源（FR-384~388 / FR-395 / ADR-076/077/080）

Agent（IDE / 脚本 / CI）**不复用人类 JWT**，使用专用 Token（明文前缀 `jmat_`，库内只存 SHA-256）。

```
平台管理员 JWT
    │ POST /api/v1/agent/tokens 签发（明文仅一次）
    │ GET /api/v1/agent/mcp/activity 活动视图（按 Token 聚合，取代会话列表/踢线）
    ▼
agent_tokens 表
  · V1：scope 实例/节点 + write_allowlist + 过期/吊销
  · V2：policy_version=2 + capabilities + scope；节点 scope 单向继承实例
    │
    │ Bearer jmat_* → middleware.AgentAuth + CanDiscover / Authorize
    ▼
Agent 运维 API（/api/v1/agent/*）  +  内嵌 MCP（/api/v1/mcp）
    ▲                                    ▲
    ├── jm（CLI）                        │ ToolSpec → 同一 action 目录 / service
    ├── curl / 任意 HTTP 客户端          │ tools/list 按能力与潜在 scope 动态裁剪
    └── ~~（已退役 FR-392）mcp-bridge~~  │ tools/call 可信目标最终授权
                                         │ 会话：无（无状态，每请求重建 principal）
                                         │ 传输：Streamable HTTP 主 + SSE 兼容（传输连接登记）
```

**策略（CP 唯一真源，入口不得本地发明）**：

| 层 | 规则 |
|---|---|
| 策略版本 | `policy_version=1` 保留旧 `write_allowlist` 精确语义且**不启用**节点继承；`=2` 使用固定 capability 分组，节点 scope 单向覆盖该节点当前与未来实例 |
| V2 能力 | `node.read/operate/destructive`、`instance.read/life/command/provision/configure/content/destructive`、`file.read`、`bot.read/manage/load`、`observability.read`；未知 capability/action 默认拒绝 |
| 资源 scope | 实例 ID 显式白名单 ∪（仅 V2）节点 ID 下当前实例；越界 403；实例 scope 不反向授权节点 |
| 发现 / 执行 | `CanDiscover` 驱动 MCP `tools/list` 与契约枚举；`Authorize` 在可信目标解析后执行最终授权；生命周期写操作派发前锁内重验归属 |
| 永久禁区 | 用户/组/RBAC、Agent Token 管理、密钥/准入凭据明文、数据库浏览、自更新、平台设置永不进入 action 目录；实例删除/强杀/节点删除等须后续 FR 以 destructive 能力显式登记 |
| 调用流水 | `agent_call_logs.capability`：V2 记 action 对应能力，V1 记 `legacy.*` |
| 错误 | 401 无效/吊销/过期；403 策略拒绝（非 5xx 静默）；MCP tool 策略拒绝 → HTTP 200 + `isError=true` + 中文 |

**MCP 节点与实例全生命周期（FR-396）**：在 FR-395 能力策略闸内，把节点详情/指标/Docker/排空/归档清理与实例搜索/创建搭建/导入克隆/重建/配置/命令/批量/强杀/删除开放为强类型 MCP 工具；直接复用 CP service，不经本机 HTTP 回环。破坏性操作（kill/delete/purge）要求独立 destructive 能力 + 服务端精确确认参数（confirmInstanceName/confirmNodeName 与当前名称精确比对）。写操作派发前锁内重验实例归属（expected-node）。工具按域拆分 `tools_node.go` / `tools_instance.go` / `tools_provision.go`，`toolSpec.Exec` 注册表分发，骨架预留 `RequiresConfirm` 供后续 FR 复用。

**内嵌 MCP（FR-389 / FR-395 / FR-489 / ADR-077/080/096）**：模块 `internal/controlplane/mcp/`。Streamable HTTP 路径（`POST /api/v1/mcp`）**无状态**——不下发也不要求 `Mcp-Session-Id`，携带旧 session id 被忽略而非拒绝；每请求独立鉴权并取**每请求重建的 principal** 授权（Token 吊销/降权在下一个请求即生效，不存在快照窗口）。`GET /api/v1/mcp` 返回 **405**（无会话可保活），`DELETE /api/v1/mcp` 同样返回 **405** + `Allow: POST`（无会话可终止，按规范建议显式 405 而非通用 404）。**SSE 兼容路径保留**（`GET /api/v1/mcp/sse` + `POST /api/v1/mcp/message`），其连接态仅为**传输连接登记**——不是协议会话，不承载超时/并发上限/能力快照。原会话空闲与绝对超时、全局与每 Token 并发上限、会话列表/踢线、`SESSION_GONE` 与超限 429、`mcp.session.open/close/kick` 流水**已随无状态化移除**，配置项 `mcp.idle_timeout`/`absolute_timeout`/`max_global_sessions`/`max_sessions_per_token` 一并移除（配置结构、示例配置 `configs/control-plane.yml` 同步移除，全仓已无这四项残留；`docker-compose.yml` 本就未配置这些键）。运维视图随之从「会话维度」改为「Token 维度」：`GET /api/v1/agent/mcp/activity`，数据源为 `agent_call_logs`（跨 CP 重启连续）。人类 JWT 不能充当 MCP 凭据。`tools/list` 按 Token 能力与可用 scope 动态裁剪；`tools/call` 仍最终授权。

**MCP 运维总览与 action catalog（FR-600/601）**：`AgentPrincipal.SubjectUserID()` 统一 Agent Token、OAuth 与助手委托的用户主体；聚合查询按用户 RBAC 与持久化 Agent Token 的实例/节点 scope 取交集。`cluster_overview`、`list_tasks`、`list_alerts` 与 `system_overview` 只返回有界脱敏摘要。`AgentActionDescriptor` 继续作为 action/capability/resource 真源，并向 MCP annotations 与助手工具目录投影风险级别、审批模式和输出分类；V1 旧字段保持兼容。开发模式只绕过审批出票，不绕过认证、scope、能力或危险确认。

**审批与危险确认**：平台需审和目标确认相互独立。`productionApprovalRequired` 来自服务端审批登记，确认字段描述由同一动作目录提供。实例删除与强制结束、归档节点清理、文件删除、快照回滚在授权后核对确认，生产模式出票时冻结，执行器按当前目标复验。助手的本人确认不代表平台已批准，受理回执不代表执行成功。MCP 审批自查以原申请 Token 为边界，展示摘要不参与执行，冻结参数留给执行器。

MCP 申请回执只列出本调用方能使用的票据工具。待审、已批准执行中和最终执行结果独立展示。原令牌限域的自查与浏览器登录用户的本人申请分开取数。控制台「我的令牌 → 我的申请」使用 `/approvals/own`，审批中心按读取和决策权限显示队列与操作。撤回与批准竞争待审状态，冲突后重新读取所属票据。

**MCP 排查只读诊断（FR-611）**：在上述统一 subject 与 scope 链路之上增加 `node_health_list`、`instance_health_list`、`instance_problem_summary` 三个只读 action。三者复用 `observability.read`，问题摘要仅在调用方按需请求任务/告警时追加 `task.read` / `alert.read`；任何显式目标越权或不存在均使用相同 `FORBIDDEN` 语义。输出只保留稳定标识、状态、健康级别、可用性、固定问题码、计数和短摘要，严格限制目标数、条数与响应字节，不透传原始日志、堆栈、命令行、环境变量、凭据、玩家标识、路径、任务载荷、告警正文或原始探针 JSON。局部观测缺失以 `available=false`/`null` 表示，只有完全无法形成快照时才返回固定 `OBSERVABILITY_UNAVAILABLE`。

**MCP 配置、文件、插件与密钥安全面（FR-612，开发中）**：四类资源继续共用 CP 的 subject、RBAC、Agent Token scope、`AgentActionDescriptor`、审批和审计，不新增 HTTP 回环或任意节点路径入口。配置写入/回滚、文件写入/重命名/权限/删除、插件部署/切换/删除及大文件票据均按 `config.*`、`file.*`、`plugin.*` 与 `instance.content` 能力登记；secret 只登记 metadata 读取和 Agent Token 专属的一次性 reveal。写类 action 必须带 `expectedRevision` 或 `expectedSha256`，CP 在同一锁/事务边界重验目标归属、受控相对路径、版本摘要和精确确认，CAS 冲突统一零副作用失败；遮盖副本不得直接回写。生产模式的高危写操作与 reveal 先审批，开发模式只跳过出票，不跳过 scope、能力、CAS、确认和审计。secret 明文不进入普通响应、审批结果、任务/告警、审计、日志或缓存，只能由原 Token 在短 TTL 内消费一次；FR-612 的 action 名称、capability 和接口在实现与回归完成前不代表当前已上线能力。

**Agent 流式传输票据（FR-397）**：MCP 不承载大文件字节。Agent 经 `file_issue_transfer_ticket` 换取票据，再走 `PUT/GET /api/v1/agent-transfer/{upload,download}` 数据面（复用 FR-304 流式链路，CP 内存 O(chunk)，Worker 原子落盘）。票据为 HMAC-SHA256 签名（密钥自服务端主密钥域分离派生，与 Bot 计划令牌互不通用）、5 分钟 TTL、一次性消费，正文绑定 tokenId/instanceId/direction/path；消费时实时重验 Token 未吊销与实例归属。端点挂公开组（票据即凭据）且**不接受任何路径/实例参数**——授权上下文全部取自票据 claims，故无参数注入面；失效的所有形态归一为同一句 403 中文，不泄露内部状态。

**MCP Bot 舰队与压测编排（FR-398）**：`tools_bot.go` / `tools_loadtest.go` / `tools_loadtest_query.go` 开放普通 Bot 管理、压测模板 CRUD、运行编排与观测报告共 24 个工具，全部 `V1Allowed=false`、不进 HTTP 契约投影，复用管理面同一批 service 实例（不复制策略、不新增执行路径）。关键约束：

| 约束 | 落点 |
|---|---|
| 新资源类型 | `AgentResourceBot`（回落 Bot 所属实例）与 `AgentResourceBotRun`（目标实例 + executor 节点集合）；归属一律由 `AuthorizeBotAction` / `AuthorizeBotRunAction` 从 CP 数据库解析，不采信客户端传入的 instanceId/nodeId |
| 双重 scope | 运行类操作同时校验目标实例与**每一个** executor 节点；启动方向（preflight/start/retry）任一越界即整体拒绝、不静默缩减，停止方向仍执行但在 `outOfScopeExecutorNodeIds` 中列出越界节点 |
| planToken 不透明 | MCP 不解析、不重签、不缓存，只把预检返回的字符串原样回传给 `loadtest_run_start`；过期或容量世代变化由 service 中文错误原样返回并引导重新预检 |
| 命令成功边界 | `bot_send_command` 的返回文本与工具描述均只声明「已发送（`bot.chat` 调用成功）」，不宣称服务器已接受或业务已生效（ADR-075） |
| 危险确认 | `bot_delete` / `loadtest_template_delete` 要求 `confirmBotName` / `confirmTemplateName` 精确等于真实名称 |
| 模板所有权 | Agent 以平台级视角操作模板（等价 `isAdmin=true`、`userID=0`）：持 `bot.load` 即可管理全部模板，见 ADR-080 附注 |
| 体量护栏 | 明细分页沿用 `normalizeProjectionPage`（默认 20、上限 100）；CSV 报告超 512KiB 只返回摘要与分页引导，不截断正文；SSE 流不开放，流式观测用轮询代替 |

`jmctl` 管理本机服务，应急命令直连本机 daemon。Agent 面**必须**经 CP，以便鉴权、scope、审计 `actor_kind=agent`。契约与可证门禁见 `docs/specs/agent-safety-gate/contract.md` 与 CI job `agent-gate`（FR-388 / FR-395）。本机冒烟证据见 `.tmp/acceptance-agent-smoke-2026-07-23.md`。

### 4.1.2 鉴权全景（凭证 → 入口 → 判定）

> 本节是「系统内到底有哪几套鉴权、各自管什么」的单一入口。所有入口的判定共用同一批 service（`Authorize` / `LoadUserAccess` / `ApprovalService`），只有「凭证怎么来、在哪一层被校验」不同。

```
                                   ┌─────────────────────────────┐
   浏览器（运维）  ── JWT ──────────►│  protected 组               │
   用户脚本/CLI ── jmut_ ──────────►│  UserTokenAuth → JWTAuth    │──► Audit → LoadAccess
                                   │  → LoadAccess（jmut_ 收窄） │       └─ 路由 RequireAnyPerm（权限节点）
                                   └──────────────┬──────────────┘       └─ handler requireNodes / access.Can
                                                  │                      └─ 资源隔离 CanAccessInstance（组外 404）
                                                  ▼
                                   ┌─────────────────────────────┐
   Agent/CI     ── jmat_ ──────────►│  /api/v1/agent/*            │  AgentAuth → Authorize（capability+scope）
   MCP 客户端   ── jmat_ 或 OAuth ─►│  /api/v1/mcp                │  AgentAuth / OAuthAuth → 工具层 Authorize
                                   └──────────────┬──────────────┘
                                                  │
     自动化入口（仅这两类）──► 审批闸（approval）：需审 action → 出票 → 人类 approval.decide → 执行器
                              （dev_mode=true 整体让路；人类 protected 路由不走审批）

   混合鉴权面（机器与页面都能调）：/stats/*、/business/stream、/business/cursor
       middleware.BearerAuth：jmat_ → Agent 分支 │ jmut_ → 用户令牌分支 │ 其余 → JWT 分支
       （用户分支统一 loadUserAccess 收窄 + 可选 RequireUserNode + AfterUserAuth）

   终端浏览器 ── 一次性终端 token（30s，jti）──► /ws/terminal（CP TerminalProxy + Worker 二次校验，一次性消费）
   玩家客户端 ── X-Client-Key: jmck_ ─────────► /client-channels/:id/{manifest,updater-core}、/client-artifacts/:sha256
   一次性/签名票据（query token） ─────────────► /agent-transfer/*、/probe-artifacts|binary-assets|worker-assets|log-vl-assets 下载
   匿名公开面：/auth/login|refresh、/setup/*、/system/info、/oauth/register|authorize|token|revoke、/oauth/device、/.well-known/*、安装脚本、jmctl 下载、skill 文档

   gRPC（Worker → CP，WorkerService）：
     Unary/StreamNodeAuthInterceptor（统一）──► 除豁免（Register、ReportStartupProgress）外
       一律校验 metadata node-uuid + node-secret → 写 NodeIdentity 进 ctx → 各 RPC 从 ctx 读身份
     新节点准入：Register 首次注册凭 enrollment token（jmet_，一次性）；重注册凭 node-uuid+node-secret
     未注入 enrollment 校验器：仅 dev_mode=true 可自助注册；生产 fail-closed
   gRPC 反向隧道（CP → Worker 指令）：TunnelService.OpenReverseTunnel 专用校验（node-uuid+node-secret）
   传输安全：可配置 TLS 1.2+（CA/server_name 由 Worker 配置，CP 可配置可信私网 CIDR）；高风险备份/恢复/存储 RPC 仅允许 TLS、回环或显式可信网段，禁止明文降级。
   实例清单重推：注册成功与每次反向隧道建立都立即触发；同一节点已有重推运行时合并为一次后续补推。只对心跳兜底使用一分钟冷却，长期事件订阅仍只在首次连接时建立。
   节点诊断：CP → GetVersion(include_management=true) → Worker 本机只读归属检查 → 可选 WorkerManagement
```

| 凭证 | 前缀/形态 | 入口 | 校验点 | 有效期 / 吊销 |
|---|---|---|---|---|
| 人类 JWT | HS256（含 `auth_version`） | `protected` | `JWTAuth` → `LoadAccess` | 15m / 168h refresh；禁用或改密 bump `auth_version` |
| 用户自助令牌 | `jmut_` | `protected`、混合鉴权面 | `UserTokenAuth` + `LoadAccess` 内 `NarrowAccessForUserToken` | 默认 90d、上限 365d；可吊销 |
| Agent Token | `jmat_` | `/agent/*`、`/mcp`、混合鉴权面 | `AgentAuth` → `Authorize` | 默认 90d、上限 365d；可吊销；MCP 每请求重建 principal |
| OAuth 2.1 access | 短时 Bearer（HS256 子密钥） | `/mcp` | `OAuthAuth`（映射为 `AgentPrincipal`） | **access 1h；refresh 30d，可轮换、可撤销** |
| 终端一次性 token | HS256 + jti | `/ws/terminal` | `TerminalProxy` + Worker 二次校验 | 30s，一次性消费 |
| 拉取密钥 | `jmck_` | 客户端分发消费端点 | `VerifyKey` / `VerifyAnyKey` | 可设过期（可清空为永不过期）；可吊销/轮换 |
| 节点身份 | `node-uuid` + `node-secret` | gRPC metadata | 统一节点鉴权拦截器 | 长期；随节点删除 |
| enrollment token | `jmet_` | gRPC metadata | `Register`（消费）/`ReportStartupProgress`（只校验） | 默认 30min、上限 1d；一次性、可吊销 |
| 一次性/签名票据 | HMAC query token | 下载/传输数据面 | 各端点签名校验 | 5min / 一次性 / scope 绑定 |

**OAuth 2.1 外部 MCP 客户端授权**：外部连接器不能复用长期用户令牌，只能走 Authorization Code + PKCE（S256，强制）。授权码 60s 一次性；access token 是无状态 HS256 签名（密钥自 `jwt.secret` 派生，不复用）；refresh token 存库（SHA-256 哈希）并**轮换**（用一次即废，复用旧 refresh 会触发授权族级撤销）。scope 只有 `mcp:read` / `mcp:write`：省略即 `mcp:read`（只保留节点/实例/文件/Bot/观测读能力），`mcp:write` 才继承用户 RBAC 派生的写能力且仍受实例/节点 scope 收敛。用户可在「已授权客户端」页撤销（授权族级闸门）。详见 [API.md](API.md) 的 OAuth 2.1 章节。

### 4.2 Bot 目标实例与执行节点（FR-351 / ADR-074）

`Bot.InstanceID` 始终表示被测目标实例，也是权限、指标与可选 ServerProbe 观测的归属；`Bot.ExecutorNodeID` 表示实际运行 mcbot 的 Worker。所有 Bot 创建、删除、停止、行为、命令、状态刷新与事件订阅统一经 `BotExecutorResolver` 解析：`ExecutorNodeID` 非空时优先，否则回退 `Instance.NodeID`，既有普通 Bot 与 V1 压测会话保持兼容；`WorkerID` 仅用于兼容展示，不作路由真源。

Control Plane 负责发现发压节点、生成确定性分片、保存批次与 Bot desired generation，并以事务物化记录后异步派发；Worker 只执行 assignment，并以本节点 Bot Manager 的准入容量和 runtime 事件为真源。默认单 Bot Worker 容量仍为 50，不通过放大单进程容量实现 500 Bot；跨节点扩容不改变三进程模型，也不新增第四类服务。

Control Plane 启动时会为当前已连接 Worker 恢复持久化活动批次所需的 Fleet 订阅，Worker 重连/重注册回调也只恢复该节点的活动订阅。恢复动作先重建 `GetBotFleetSnapshot` → `StreamBotFleetEvents` 归真链路；FR-365 起完整 snapshot reconcile 会按 CP `desired_state` 创建缺失 running、停止 session 内 orphan，并以 10s/90s 新鲜度巡检收敛幽灵 `connected`（`STATUS_STALE`/`RUNTIME_MISSING`）。

## 5. Worker Node 架构

```
┌─ 通信层 ────────────────────────────────────────────┐
│  grpc_server, ws_server(/terminal, /plugin-bridge)   │
├─ 进程管理层 ────────────────────────────────────────┤
│  ProcessManager → IProcessCommand (策略模式)         │
│    Direct / Daemon / Docker                          │
├─ 守护进程 ──────────────────────────────────────────┤
│  socket_server, java_process, output_buffer,         │
│  pid_file, commands, frame                           │
├─ 终端与日志流 ──────────────────────────────────────┤
│  process stdout/stderr → WS terminal/log + gRPC events │
├─ Bot 管理层 ────────────────────────────────────────┤
│  bot manager, fleet 容量/runtime, 本机 gRPC, mcbot 子进程生命周期 │
├─ 指标采集 ──────────────────────────────────────────┤
│  collector, serverprobe(/metrics), heartbeat snapshots │
├─ 群组服层 (V2) ─────────────────────────────────────┤
│  config_engine(round-trip+schema+校验),              │
│  resource_alloc(端口池+工作目录), jdk_manager,        │
│  launch_spec(结构化启动组装)                          │
└─────────────────────────────────────────────────────┘
```

### 目录结构

```
cmd/worker/main.go           # 含 daemon 子命令分支（wrapper 模式）
apps/jmctl/                   # 本机管理入口，实例应急命令使用独立的 daemon 帧协议（§6.7）
internal/worker/
  config.go                                      # 加载 worker.yml + env 覆盖（FR-080）
  heartbeat/                                     # 心跳负载、任务快照与代理配置下发处理
  setup/                                         # 免配置首次上线向导（FR-222）
  register/{register,identity}.go                # 注册（带 enroll token）+ 本地身份持久化（FR-080）
  grpc/{server,*_ops,plugin_bridge}.go           # 生命周期/文件/归档/配置/Docker/备份/JDK/升级/搜索/探针等模块化 RPC
  process/{manager,command,direct,daemon,docker,images,preflight,detach*}.go
  daemon/{wrapper,conn*,pid_file,pid_alive*,buffer,frame}.go
  ws/{server,bridge}.go                          # 终端 WS 与探针桥 WS
  bot/{manager,grpc_transport,sharded}.go                           # Bot 子进程管理与 IPC
  metrics/{collector,serverprobe}.go             # ServerProbe /metrics 抓取与解析
  artifactcache/                                 # 节点服务端核心缓存（内容寻址）
  jdk/                                           # JDK 目录、下载与登记
  decompiler/ search/ storage/ taskreg/ embed/   # 反编译、全文索引、备份存储、任务注册、内嵌资产
```

### 5.1 节点接入与部署（一键安装 / enrollment，FR-080，见 ADR-020）

- **配置加载**：Worker 启动时经 `internal/worker/config.go`（viper）真正加载 `worker.yml`（CP gRPC 地址、WS 端口、data_dir、日志），`JIANMANAGER_` 前缀环境变量按路径覆盖。已有 `grpc.port` 读取时静默忽略，不再是 Worker 配置项。
- **免配置自启 setup（FR-222，见 ADR-051，改写 ADR-020 §2 单脚本写配置编排）**：「下载」（取二进制）与「上线」（写配置 + 注册 + run）解耦——Worker 入口 `runWorker` 加载配置前先自检「是否已配置」（`无 worker.yml/.yaml` **且** `无 <data-dir>/etc/node-identity.json`）。**未配置** → 进入 `internal/worker/setup`：有 TTY 交互逐项问 CP gRPC 地址 / enroll token / 节点名（可选端口、data_dir，给默认值）；无 TTY（CI/管道/systemd/Windows 服务）从命令行参数 + `JIANMANAGER_*` env 读，缺必填（CP 地址 / token）即 fail-fast（不卡住等输入）。setup 顺序：写 `worker.yml`（原子、复刻安装脚本字段、**enroll token 绝不写入**）→ 携 token 经 gRPC 首注册换身份 → 持久化 `node_uuid`/`node_secret` 到 `etc/node-identity.json`（0600）→ **转入正常 run**（内存构造配置 + 复用首注册身份，不重启进程、不重复注册）。**已配置**（有 yml 或有 node-identity，或显式传配置文件路径）→ 跳过 setup 直接 run（现状零变化）。新机器零脚本依赖即可上线，安装脚本（FR-223）退化为「取二进制 + 调 setup」。
- **enrollment token 准入**：新增节点凭 CP 签发的**一次性、限时** enrollment token 注册（取代 FR-004 的「无凭据自助注册」对新节点的开放）。token 经 gRPC metadata `enroll-token` 传给 CP 校验消费（不改 proto）；CP 只对「新节点首次落库」设门槛，已有身份的重注册不强制 token（不破网）。未注入 enrollment 校验器时仅 `server.dev_mode=true` 允许退化为自助注册；生产（dev_mode=false）未注入即拒绝新节点注册（fail-closed，避免装配漏注入静默变成开放注册）。
- **gRPC 统一节点鉴权**：CP 侧 gRPC server 挂 `UnaryNodeAuthInterceptor` / `StreamNodeAuthInterceptor`——`WorkerService` 中除豁免方法（`Register`、`ReportStartupProgress`，按自身规则判身份）外的 RPC 一律要求 metadata 携带有效 `node-uuid` + `node-secret`，校验通过后把节点身份写入调用上下文（`NodeIdentityFromContext`），各 RPC 从上下文读身份而不再各自查库比对；未登记的 WorkerService 方法默认被拒，新增 RPC 不会因漏写校验而开放。`TunnelService.OpenReverseTunnel` 仍由 `TunnelRegistry.StreamAuthInterceptor` 专用校验。
- **身份持久化**：注册成功换得的 `node_uuid`/`node_secret` 写入数据根 `etc/node-identity.json`（0600，含敏感 secret 不入日志）。Worker 重启优先读该文件复用既有身份走重注册，不重复消费已失效的一次性 token。CP 下发的 **WS 令牌密钥**（`wsTokenSecret`，FR-275/ADR-061）一并持久化于此：启动时仅使用该密钥构造终端/插件桥校验；注册/心跳下发变化时热更新并补写，空密钥时拒绝启动 WS 服务。
- **注册身份匹配（UUID 锚定，见 ADR-081）**：已存在节点重注册必须同时在 gRPC metadata 出示 `node-uuid` 与 `node-secret`；UUID 不存在、密钥错误或只提供其中之一均拒绝且不更新节点。两者都未提供时，仅可用有效 `enroll-token` 创建新节点；Host 和名称不再作为身份凭据。
- **节点名活跃唯一**：身份由 UUID 锚定，`name` 降为可变标签但活跃节点间唯一——`database.AutoMigrate` 对存量重名活跃节点先去重（追加 `-dup-<id>` 后缀）再建「部分唯一索引」（仅约束 `deleted_at IS NULL` 的活跃行），软删除节点可释放其名供新节点复用（见 ADR-039 §3）。
- **坏节点检测/修复（见 ADR-039 §2）**：`NodeRepairService` 提供检测疑似被串改/重名节点（只读诊断）、把被挤占机器作为新节点重新 enroll（轮换 UUID/secret）、清理孤立 JDK/实例引用；破坏性操作需二次确认（`confirm=true`）并入审计（FR-015/FR-059）。HTTP 入口见 API.md 节点修复章节（UI 入口随 FR-177）。
- **一键安装脚本**：`scripts/embed/install-worker.sh`（Linux/macOS）/ `scripts/embed/install-worker.ps1`（Windows）由平台分发，幂等完成「下载或拷贝二进制 → 写 worker.yml → 以 enroll token 首注册 → 可选注册 systemd / Windows 服务（开机自启、常驻自连）」。enroll token 仅经命令行/环境变量传入、绝不写入 `worker.yml`。FR-190 起添加节点一键命令默认签发 CP-local `/worker-assets/:version/{os}/{arch}/worker?token=...` 下载 URL 模板，脚本按运行时平台替换；`enroll.binary_url` 仍可显式覆盖，离线场景保留 `--binary` 本地二进制兜底。
- **CP 静态托管安装脚本**：脚本经 `go:embed` 内嵌进 CP 二进制（嵌入包 `scripts/embed`，`go:embed` 不允许 `..` 所以包与脚本必须同目录；该目录下的 `install-worker.{sh,ps1}` **既是真源也是嵌入输入，只有一份**，无需 `make embed-install-scripts` 同步、也无副本可漂移），CP 以**匿名**路由 `GET /install-worker.sh`、`GET /install-worker.ps1`（根路径、先于 SPA 回退）下发。一键命令 `curl <cp>/install-worker.sh | sh` 据此可拉（此前 CP 不托管这两路径致 curl 404、一键安装失败）。匿名安全：脚本无机密，准入凭据在命令参数里，与签发 token 的管理员 JWT 端点暴露面隔离。
- **面板「添加节点」向导**：CP `POST /nodes/enroll-token` 签发 token 并返回 Linux/Windows 一键命令 + `scriptBaseUrl`（CP 托管脚本基址），前端节点页展示一键命令（复制）+「手动安装步骤」分步兜底命令，供运维粘贴到目标机器执行。

## 6. 通信协议

### 6.1 gRPC（Control Plane ↔ Worker Node）

已有 BungeeCord 和 Velocity 的探针接入使用 WorkerService.ManageProxyProbe。控制面从授权目标解析实例、节点与本机桥端口，仅经反向隧道发送签发好的身份。Worker 校验平台配置、插件入口、实例归属和当前节点的桥签名，按检查版本原子写入。旧节点不回退到后端部署或通用文件写入。当前连接状态来自插件桥的实例会话表，磁盘写入不代表已建立新会话。


#### Worker 日志平台数据面（FR-473～484）

> **2026-11-01 重写**：本节整段按**当前真架构**重写。原表述里「cutover 默认关闭」「冷层搬运驱动器」
> 「HOT/COLD/Rehydrate 三份数据」「Runbook A/B/C 归属 FR-474/476/477」都已**整体废止**
> （cutover 随 CP `logs` 表下线、冷热分层废除、单 VL 取代三层命名空间、FR-474 已退役）。
> 旧文以折叠形式保留在本小节末尾 `<details>历史原文（已废止）</details>` 里，**不静默删除**。

**当前形态一句话**：一条实例日志只在**一处长期落地**（Worker 受管的**单个** VictoriaLogs，
180 天 / 100GiB 上限）；采集链路上其它一切都是**进程内瞬时结构**，唯一跨重启的采集侧持久面是
**采集游标**。

##### 介质归属（改任一部件前先看这张表）

| 部件 | 介质 | 重启后 | 依据/入口 |
|---|---|---|---|
| **VL 数据** | 磁盘 | ✅ 在 | 唯一可靠长期存储；**单 VL**，180d / 100GiB |
| **采集位点 registry** | 磁盘 | ✅ 在 | 每文件一条 `fingerprint → offset`（`log_tailer.registry_path`，默认 `var/log/tailer-registry.json`）|
| catalog journal | 内存 | ❌ 没了 | 分区记录由新采集器在**写成功时**补建（`logtail.PartitionEnsurer`），重启后靠重写重建 |
| 采集统计（lines/written/failed） | 内存 | ❌ 没了 | 每 60s 打一行读数；进程重启后归零 |

**代价如实记**（《2026-11-06 采集链路重建后的真实边界》）

- VL 数据根丢失 = 那段日志事实丢失；本地没有可供重建的第二份底本。
- **多行合并默认开启**（2026-11-08 起）：Java 堆栈会合并成一条事件，而不是逐行拆开。
  与 Filebeat / Fluent Bit **默认关闭**不同，这是刻意的——本平台采集对象确定（MC/BungeeCord），
  堆栈必然多行；实测 88673 行 Bungee 日志里 123 行续行，默认关时全部散成独立事件。
  默认规则同时覆盖 `[01:19:43]`（Paper）与 `18:12:59`（Bungee）两种前缀。
  关闭方式：`log_tailer.multiline.disabled: true`（留空 pattern 不等于关闭，那是"用默认规则"）。
  **代价**：超过 `max_lines`（默认 500）的续行会被丢弃——该计数已接入采集读数
  （`multilineDroppedTotal`），非零即表示日志在采集侧被截断。
- **不回答“数据完不完整”**：没有四水位、没有缺口账本、没有投递证据、没有遮拦（pause/resume）。
  投递失败只做统计与告警，**不重投**（用户裁定：“日志不重要，投递失败就失败了，做好提示消息就行”）。
  因此重启后至多**重复投递**一段（按 registry offset 续读，允许重复、不丢）。
- **不采 gz 归档**（`log_tailer.include_gzip` 默认 false）；存量的历史 `.gz` 不会自动进平台。
- **不追踪身份冲突**：冲突计数/放弃裁定/清空动作的前提都已不存在。
- **不做归档回灌**（手动/定时都没有）：新采集器要么直接读 gz（在线径内），要么不读；
  没有“待导入队列”这个概念。

##### 数据面边界

- **CP 业务库不存日志行**：`logs` 表已删（2026-10-29）。实例行由 Worker 的单 VL 持有，CP 负责授权、联邦查询和流桥接；CP 自身进程日志另落本机轮转文件。
- **Worker/VL 只监听 localhost**，CP→Worker 只走 ADR-081 反向隧道；浏览器**不得**直连 Worker/VL。
- **实例历史查询**：Search/Stats/Fields/Facets/Streams/兼容 Tail/Export 使用 Query View、Catalog owner、PublishedProjection 与 coverage/quality，原始用户过滤不能扩大授权目标与 `[from,to)`。
- **实例持续订阅**：独立 `LogTailLive` → CP `/logs/federation/live` → fetch SSE，冻结授权实例集合，持续接纳其新流与新 UTC 日；不持有历史 Worker view/read pin，不用实时流证明历史完整性，见 [ADR-110](adr/110-native-instance-log-tail-stream.md)。
- **节点/平台进程日志**：只读普通文件尾部（最多 200 行 / 64 KiB），日志中心复用文件窗口，不接 VL；窗口内筛选与快照刷新不能冒充全历史检索、精确总量或实例原生流。

##### 落地包与边界（2026-11-01 现状）

| 层 | 包 / 资产 | 对应 FR | 当前实现与验收边界 |
|---|---|---|---|
| 共享类型与事件身份 | `internal/worker/logs/logtypes` | FR-473 | 事件身份/内容哈希契约不变；~~账本~~ 已随采集链路重建删除（2026-11-06） |
| 归档导出 | ~~`internal/worker/logs/archive`~~ | ~~FR-501~~ | **已删除（2026-11-10）**：`archive_copy` 导出链随 `archive` 整包（20 文件/6733 行）一并移除——真机无归档目的地（`worker.yml` 无 `log_archive` 段），该路径从未启用 |
| 采集器（新） | `internal/worker/logs/{tailer,logtail}` | FR-475 | **当前唯一采集链路**。对齐 Fluent Bit / Filebeat：prospector（glob）→ harvester（每文件一个）→ registry（fingerprint→offset）。见下方小节 |
| 行解析与字符集 | `internal/worker/logs/logtail`（`parseline.go`）/ `normalize`（charset） | FR-475 | 级别/时刻提取的**唯一实现**；字符集解码复用 `normalize.CharsetDecoder`（auto 粘滞按源） |
| 保留策略 | ~~`internal/worker/logs/retention` + `apps/worker/log_retention.go`~~ | ~~FR-501~~ | **已删除（2026-11-10）**：保留执行器（Driver/Mover/Sweeper/ArchivePurge/VLDeleter，8332 行）移除。**到期处置现由 VL 自治**：`-retentionPeriod=180d` + `-delete.enable`，不经应用层编排。仍在生产的纯数据模型与工具已迁到 `internal/worker/logutil`（Policy/Trigger/ParseTTL/LogLevelController） |
| VL 运行时 | `internal/worker/logs/vlsup` | FR-476 | 资产 v1.52.0、localhost、auth、supervisor + 15s 看护（见下一小节） |
| Partition Catalog | `internal/worker/logs/catalog` | FR-477 | 纯逻辑 + **内存 journal**；permit/lease/pin 保留。~~lifecycle 迁移状态机~~ 已删除（2026-11-10） |
| Deep Archive | ~~`internal/worker/logs/archive`~~ | ~~FR-478~~ | **已删除（2026-11-10）**：整包移除，无残留 |
| Worker 查询 | `internal/worker/logs/query` + `grpcmap/grpcsvc` | FR-479/557/559 | 历史查询逐源固定 view + budget + read pin；新增兼容 `LogTailLive` 逐条桥接 VL 原生尾流，结构化 fields 贯通 wire |
| CP 联邦协调 | `internal/controlplane/logcoord` + 反向隧道适配 | FR-480/558/559 | 扇出、合并、复合游标、覆盖/质量；高级 filter-only 预算与认证 SSE 有独立约束 |
| 入库切换 | ~~`log_cutover.go` + `log_legacy.go` + DualPath 门面~~ | ~~FR-481~~ | **已下线（2026-10-29）**，**FR-481 已退役（2026-11-01）**：随 CP `logs` 表删除，切换两侧不再存在。残留的 `model.LogCutoverState` 表与 `LogCutoverReadiness` RPC 只是**兼容壳**，无任何开关消费者 |
| 进程日志文件窗口 | `apps/*/process_log.go` + `taillog` + 诊断 HTTP / Worker `PullSelfLog` | — | CP/Worker 各自轮转落盘；仅平台管理员读取最多 200 行 / 64 KiB，窗口内筛选，无 VL 查询 |
| 前端日志工作台 | LogsPage、LogTimeline、TextLogWorkbench、LogFieldExplorer | FR-482/557/558/559 | 固定视口、原生选区、字段/数值分析、高级过滤和有界跟随；组件/自动化证据与真实浏览器、部署、性能验收分开 |
| proto | `proto/worker.proto` Log* | FR-473/557/559 | 加性 `metric_field`、结构化 fields 与 `LogTailLive`；原 `LogTail` 及兼容壳保留 |

##### durable outbox r4 / r8d 私有轮尾

**durable outbox r4（本地候选已实现，联合验收中）**：生产 Worker 组合根内部 `Options.DeferredDelivery=true`，
独立 Manager 默认 `false`、同步兼容；不新增进程、RPC、产品键、SQLite schema、WAL 格式或预算。
新事件耐久入原 WAL，有界调度只合并 source-key；actual-set 中的活 WAL 子集必须有实际 plan 回执，
已回收 immutable 历史另按固定原行界与摘要证明，不能因历史不在 WAL 就跳过活成员资格。
hint 保原 full actual-set digest/cut/成员/历史证明，不常驻正文；每源 guard、局部 lease/原子条件回收
和 Stop 真 join 分离采集状态锁与网络。协议与公共测试 fixture 六字段修正的限域见
[共享契约](specs/worker-log-platform-contract/spec.md#durable-outbox-r4本地候选已实现联合验收中)。

> **2026-11-01 注意**：r4 正文里的「SQLite 回执 / schema」指的是 **WAL 落盘时代**的投递回执；
> WAL 改纯内存 + 索引库改 `:memory:` 后，这些回执是**进程内**的。历史验收结论（旧 v8 全门/双短/live）
> 只属其原 source，不能核销本候选。

**r8d 私有轮尾**：生产 deferred=true 的轮尾 best-effort 元数据走既有后台通道，不改 strict 新批
actual-plan 完成门。WAL 短锁私有全 Fields 快照与同 plan 身份相绑定，live 精确歧义回退正文，
无 EventID 全局缓存。以 [共享规格](specs/worker-log-platform-contract/spec.md#durable-outbox-r8d单次受控耐久门通过联合验收中) 为准。

##### 功能落地 ≠ 生产验证（三层口径）

PRD 里的 ✅ 只表示**代码与回归已落地**，不代表生产跑过。日志域按三层区分：

| 状态 | 含义 | 日志域实例 |
|---|---|---|
| 生产在用 | 真跑着、有真实数据 | 采集/VL/联邦查询/日志中心（19 个实例日志全走 FILE_PRIMARY） |
| ~~生产已启用但未触发~~ | ~~装配好了，路径一次没走过~~ | ~~**FR-510 磁盘缓冲**~~ → **2026-11-06 已整体删除**。原因：`spool` 只有写端、没有读端（`Peek`/`PeekEvents`/`Ack` 包外零调用），写进去永远不会被重投；`spoolConsumerReady` 本就是 `false` 常量，装配层拒绝挂载，而生产配置写着 `enabled: true` ⇒ 每次启动白报一条 ERROR。**教训**：「装配好了但没触发」不等于「能用」——本条曾以「未被证明」记在这里，实际是「读了代码就知道永远不可能生效」 |
| 代码可落地但生产未启用 | 有实现有测试，无使用场景 | **FR-511 HTTP 日志接收**：`worker.yml` 里 `PUSH_ONLY` 出现 0 次 ⇒ `/insert/jsonline` 对任何请求返 404；仅在 FR-480 双节点验收里被真用过 |

##### 未达标/未验收（不得当成已完成）

- **浏览器首屏与站内导航**采用独立的 250ms 中位数预算。早期测量的站内点击中位数为 391ms，整页加载为 691ms。
  已登录时并行准备外壳和目标路由，等待超过 150ms 即交回原有加载界面。首页仅在网络和空闲条件允许时预取服务器列表模块，
  预取不读取实例数据。助手面板、命令面板、操作弹窗和行内图表按使用时机加载。采样范围与复现方式见[贡献指南](CONTRIBUTING.md)。
- **FR-498** 的 250ms 指标按 FAST 日志联邦查询 p95 验收，仍待目标规模环境验证。
  **9×30min 长稳窗仍未完成**，具体有两层障碍：
  ① 长跑时若出现规模化「不可裁定身份冲突」，旧实现逐条 WARN 会把日志写满
  （2026-11-01 曾观测到 727MB / 180 万条、4.4GB / 1108 万条）；
  **但该现象的触发条件在后续复现中无法重建**（当前 HEAD 三轮重跑均为 0 条；段级全量扫描 311 万事件、0 冲突），
  原因未知、**不作为任何结论的依据**；
  ② 即使按 §7.10 给该留痕加了节流汇总（防御性：万一再现，日志不应把磁盘写满），
  **根因仍未定位**——必须从「同一对字节位置被解析两次且内容不同、长度相等」这个唯一形态重建现场。
  结论：**放大不会再写满磁盘，但 9×30min 仍不能以「已通过」口径宣称**——
  参见 [log-startup-reconcile §7.10/§7.12](specs/log-startup-reconcile/spec.md)。
- **FR-497**：60 源重启 ≤60s / 随机强杀 100 次未完成验收。
- 各 spec 分散是**已知痛点**：完整缺口清单见 [§10.1 日志规格索引](#日志规格索引fr--spec--现状)
  与 `worker-log-platform-contract/spec.md` 的「收口声明与延期专项」节。

<details>
<summary>历史原文（已废止，2026-11-01 折叠）</summary>

**状态（2026-10-25）**：Shared Contracts 基线已冻结（FR-473，ADR-094 accepted）；既有 CP/Worker 联邦、采集、Catalog、受管 VL、归档与管理面已装配，当前受管 VL 资产基线仍为 v1.52.0，~~cutover 默认关闭~~。历史验收记录见 [受控验收记录](specs/worker-log-platform-contract/acceptance-record.md)，不因本批回归修复而删除，也不能作为本批全部通过的证明。旧 v8 已完成多项组件及双 60 源 30s 各 64000 条责任对账、非空同 view 查询/统计/导出和真后端 Chromium 指定短场景，仅保留为其原 source 的真实结论。当前 r028 代码修复及已覆盖功能回归收口、完整质量门相对基线通过（余留 CFR 条件未测及 lint 存量），最新 live 原 scope 已完成但不扩大覆盖；250ms 首屏、原 9×30min 长窗、追加最终 ACKLoss、严格完整 Worker 静默 766 与 Worker fileCPU 诊断作为延期专项，仍未达标/未执行/未验，不再阻塞本次功能修复提交，范围见 [收口声明](specs/worker-log-platform-contract/spec.md#2026-10-25-功能修复收口与延期专项)。各门绑定各自输入，不挪旧源证据；准确结果统一见 [验证状态](specs/worker-log-platform-contract/spec.md#2026-10-24-验证状态r028性能-hold)，不称全部验收或生产投产。目标与待验收边界以 [Shared Contracts 修复批次](specs/worker-log-platform-contract/spec.md#2026-10-22-修复批次范围与验收) 及各模块规格为准，未核对实现和测试的接口/性能不标已完成。

**2026-10-02 成本治理与生命周期轮（ADR-098/099）**：采集侧新增 `sampling`（等级过滤/同源同消息高频抑制/每源预算/风暴自动降级，全部默认关且抑制以「汇总事件」承接、不变量 R 区间守恒）；保留侧新增 `retention`（分级档位 + 源级覆盖 + 白名单过滤器 + VL 删除执行器）与~~冷层搬运驱动器~~（`apps/worker/log_retention.go` 生产适配层，周期调度、首轮立即执行、年龄+磁盘水位取先到）；投递路径消除每批 3 次 O(段总行数) 全量遍历（尾段快路径，同规格夹具批耗时 −82%、吞吐 +68%、达成率 0.555→0.93）；`log_capacity.max_wal_bytes` 由 0（不限）改为有限默认 512MiB（显式 0 仍合法但启动点名）；`log.level`/`log.format` 补上装配点。规则与口径见 ADR-098/099。

目标架构采用 Worker 本地日志数据面（受管 VictoriaLogs，下文简称 VL，选型见 ADR-094；发行资产审批见 FR-476） + CP 联邦查询：Worker 可在受管数据根保持~~VL HOT/COLD/Rehydrate 数据~~、WAL、采集账本、Partition Catalog、canonical projection manifest/checkpoint、冲突和受管 Raw；这些数据属于 Worker-owned 日志数据，不是 CP 业务数据库。~~Worker 本地 SQLite 仅保存日志元数据，不能成为第二个全文检索引擎。~~

> 废止原因（2026-11-01 追记）：
> - **cutover 已整体下线**（CP `logs` 表已删，2026-10-29），开关与其两侧代码都不存在 → 不再有「默认关闭」这回事。
> - **冷热分层已废**：`retention.NewDriver` 的 mover 生产传 `nil`，只余 `archive_copy` / `blocked` 两种动作。
> - **HOT/COLD/Rehydrate 三份数据 → 单 VL**：cold / rehydrate 两个 namespace 已删，DR 不再靠搬运，靠 VL 自身 180d/100GiB。
> - **本地 SQLite 已不是「仅保存元数据」**：索引库整体改 `:memory:`，磁盘上不存在这个库。

</details>


Control Plane 仍是浏览器唯一入口、用户授权真源和联邦协调器；CP 业务 SQLite/MySQL、权限数据和 ADR-013 指标时序仍只由 CP 读写。CP→Worker 日志 RPC 只经 Worker 主动建立的 ADR-081 反向隧道，Worker/VL 只监听 localhost。Search/Stats/Fields/Facets/Tail/Rehydrate/Export 使用 FR-473 Query View、Catalog owner、PublishedProjection 和 coverage；浏览器不得直连 Worker/VL。该边界对应已 accepted 的 ADR-094。~~Worker 生产组件级 Runbook A/B/C 分别归属 FR-474/476/477 开发验收，不是契约冻结前置。~~ **2026-11-01 改**：FR-474 已退役，Runbook 归属现为 FR-476/477；契约冻结仍不以前置 Runbook 为准。

**durable outbox r4（本地候选已实现，联合验收中）**：生产 Worker 组合根内部 `Options.DeferredDelivery=true`，独立 Manager 默认 `false`、同步兼容；不新增进程、RPC、产品键、SQLite schema、WAL 格式或预算。新事件耐久入原 WAL，有界调度只合并 source-key；actual-set 中的活 WAL 子集必须有实际 SQLite plan 回执，已回收 immutable 历史另按固定原行界与摘要证明，不能因历史不在 WAL 就跳过活成员资格。hint 保原 full actual-set digest/cut/成员/历史证明，不常驻正文；每源 guard、局部 lease/原子条件回收和 Stop 真 join 分离采集状态锁与网络。归档采样前原子 reservation 保 Busy 无 sampler 副作用，同对象 CAS 只回退未接收段、关闭 reader，新尾可提交。协议与公共测试 fixture 六字段修正的限域见 [共享契约](specs/worker-log-platform-contract/spec.md#durable-outbox-r4本地候选已实现联合验收中)；旧 v8 全门/双短/live 仅属旧 source，不能核销本候选新全仓、raw Worker/Search、双短/live 或正式性能。

**r8d 私有轮尾**：生产 deferred=true 的轮尾 best-effort 元数据走既有后台通道，不改 strict 新批 actual-plan SQL 完成门。WAL 短锁私有全 Fields 快照与同 plan BodyJSON/身份相绑定，live 精确歧义回退正文，无 EventID 全局缓存；正文/ACK/PP 条件及 RPC/schema/产品配置/预算均不变。run8 的一次门限通过、旧失败/HOLD 历史和未测项以 [共享规格](specs/worker-log-platform-contract/spec.md#durable-outbox-r8d单次受控耐久门通过联合验收中) 为准；旧 r4/v8 文段仍属原时点，新 live 未跑，不写新 UI hash PASS。

**既有落地包与本批修复边界（2026-10-22）**：

| 层 | 包 / 资产 | 对应 FR | 当前实现与验收边界 |
|---|---|---|---|
| 共享类型与账本 | `internal/worker/logs/logtypes` | FR-473/474 | 共享类型与事件契约。原并列的 `ledger` 包已随旧采集链路删除 |
| 事件体存储 | ~~`internal/worker/logs/eventstore`~~ | FR-484 | **已删除（2026-11-03 退废）**：canonical 事件体（tmpfs 段 + MANIFEST + 重建写入链）整体移除，VictoriaLogs 成为唯一事实源。当前不存在“本地事件副本”这一层，详见 [日志说明书](LOGS.md) |
| 采集通道 | `internal/worker/logs/{tailer,logtail}` | FR-474/475 | **当前采集实现**：`tailer` 做路径发现与 registry 位点，`logtail` 做逐行解析/多行归并/归一与 NDJSON sink。旧的 `{acquire,pipeline,ingest}` 三包已于 2026-11 前整体删除（WAL → VL 直投）；旧述“`deliverCtx` 只做去重→规范化→写段→写 VL”已不存在。详见 [日志说明书](LOGS.md) |
| 归一化 | `internal/worker/logs/normalize` + 生产 pipeline | FR-475 | 既有归一化与事件身份/内容哈希契约不变；逻辑 Multiline 字节/行数有限默认修复中，独立库零值与显式合法限制保持 |
| 采集侧成本策略 | `internal/worker/logs/sampling` | FR-498 配套 | 四类策略默认关，抑制折叠为汇总事件，不变量 R 与 default-deny 缺口判据不放宽；历史变异见 [成本规格](specs/log-cost-governance/spec.md) |
| 保留与分层策略 | ~~`internal/worker/logs/retention` + `apps/worker/log_retention.go`~~ | ~~FR-477/501~~ | **已删除（2026-11-10）**：执行器移除。到期由 VL 自治（`-retentionPeriod=180d`）；纯数据模型迁至 `internal/worker/logutil` |
| VL 运行时 | `internal/worker/logs/vlsup` | FR-476 | 既有资产/localhost/auth/supervisor 保留；typed 资源模型、诊断脱敏与退出事实、固定客户端/readiness 恢复及实际准入正在联合接线复验 |
| Partition Catalog | `internal/worker/logs/catalog` | FR-477 | permit/lease/pin 保留；~~lifecycle 迁移状态机~~ 已删除（2026-11-10） |
| Deep Archive | ~~`internal/worker/logs/archive`~~ | ~~FR-478~~ | **已删除（2026-11-10）**：整包移除（含 `archive_copy` 的 Provider 抽象）。旧述「Registry/Rehydrate 保留」与早前的「已退役」均已被本次删除取代 |
| Worker 查询 | `internal/worker/logs/query` + `grpcmap/grpcsvc` | FR-479 | 既有 Log RPC 已接线；完整逐源固定 view、真实租约/TTL/read pin、故障分页和全请求预算联合修复中 |
| CP 联邦协调 | `internal/controlplane/logcoord` + 反向隧道适配 | FR-480 | 既有 Assemble 与授权保留；真实首屏 Worker view、顶层覆盖/截断、整请求预算与当前页导出修复中 |
| 入库切换 | ~~`log_cutover.go` + `log_legacy.go` + DualPath 门面~~ | FR-481 | **已下线（2026-10-29）**：随 CP `logs` 表废弃删除，切换的两侧不再存在 |
| 进程日志诊断 | `apps/*/process_log.go` + `router/diagnostics_log.go` + Worker `PullSelfLog` | — | CP/Worker 进程日志自轮转落盘，面板经 `/diagnostics/log` 读尾部；不存储、不检索 |
| 前端日志面板 | LogsPage、联邦 API/helper、运行时与停机历史 | FR-482 | 前端 DOM/mock/类型/lint/build/Chromium 与独立复核通过；后续 Go 同源正式资产的真后端 Chromium 已验证 1800 行 scope 的分页/三范围、半开窗、abort/失败及迁移 409 不假成功，非生产/性能完成 |
| proto | `proto/worker.proto` Log* | FR-473 | 既有消息契约不变，本批不新增 Worker Export 或跨节点即时释放 RPC |

**数据面边界**：CP 业务库不保存日志行（`logs` 表已删）。实例日志使用 Worker 单 VL；平台 CP 与节点 Worker 自身日志使用各自的普通轮转文件。CP 对实例只做授权、联邦查询与原生流转发，对进程文件只拉有界尾部；日志中心不把文件源转存 VL。历史 VL 中的静态 `node:` 源不作为当前 Worker 文件窗口的真源。禁止把组件测试全绿当作真实 Worker/VL/浏览器联合验收。

**受管 VL 的运行期自愈（`internal/worker/logs/vlsup/guardian.go`）**：Supervisor 过去只在**启动路径**做一次孤儿回收，运行期没有探活——`reconcileExitedLocked` 只把账面改成 FAILED，不会拉起进程，于是 VL 因 OOM 或段损坏崩溃后采集与查询长期降级，直到人工重启 Worker。看护协程按 15s 周期判活（只读进程退出状态，不碰磁盘也不发 HTTP），仅重启「此前健康」的实例：本代进程须已稳定存活超过 30s 稳定窗口，启动即崩/秒退按启动失败处理、不进重启循环（那属于启动路径的存活窗口与资产校验，放进来会自激成「启动失败 → 看护重启 → 再失败」）。失败按 5s→10s→20s→40s→80s 指数退避、单次封顶 5min，连续 5 次即熔断并 ERROR 告警 + 状态暴露（`RestartAttempts`/`RestartsSuspended`/`LastRestartError`），只有「重启后稳定存活超过窗口」才清零计数——启动成功不清零，否则「启动即崩」的循环永远打不满上限。显式 Start/Stop 与看护重启共享一把操作锁并以 epoch 判先后：人工动过实例即放弃本轮自愈，人工 Start 一次则重新武装已熔断的实例。默认开启，`JIANMANAGER_DISABLE_LOG_VL_GUARDIAN=1` 关闭（与 `JIANMANAGER_DISABLE_JDK` 同口径，不为开关扩配置结构）。**判据只看进程存活、不把 HTTP `/health` 纳入重启条件**：健康语义与「进程活着」是两件事（契约 §5.3），把健康探测塞进重启判据会让「进程活着、正在重建索引」被误判成崩溃并杀掉——宁可晚一点恢复，也不放大故障。

**实例日志源的路径发现（FR-502）**：实例活动日志的物理路径**不再硬编码**为 `WorkDir/logs/latest.log`，而是按**采集规则**解析——规则表内置四条（`bukkit`＝`logs/latest.log`+`logs/*.gz`、`bungee`＝`proxy.log.0`+轮转产物、`waterfall`、`velocity`），未知或空 key 回退 bukkit。规则名由 CP 按实例 `role` + `launch_spec.coreKind`（**优先**）+ `launch_spec.coreJar`（历史数据回退）推导（`deriveLogRuleKey`）。**为什么必须优先 coreKind**（2026-10-20 补记）：一键搭建统一把核心落盘为 `server.jar`，jar 名不携带核心类型；只看 jar 名会让重建后的代理仍按 bukkit 规则采集，即本项要修的生产缺陷静默复现。判定顺序为 `waterfall → velocity → bungee`（Waterfall 是 BungeeCord 的分支，jar 名可能同时含两者字样，须优先识别）经 `CreateInstanceRequest` 增量字段 `log_rule_key` 下发（同消息的 `log_relative_path` 是**预留**字段：CP 当前没有生产者，面板的实例级路径覆盖走心跳 `log.acq.path_overrides`），覆盖创建/重连重推/更新/补端口四条路径。**路径覆盖的实际优先级（高 → 低）：CP 心跳 `path_overrides` > 节点侧 `log_sources` 配置 > proto `log_relative_path` > 规则默认**——心跳覆盖在登记时无条件压过其余来源（`internal/worker/logs/ingest/instances.go`），即两处都配了同一实例的路径时以 CP 侧为准，节点侧 `worker.yml` 的显式 path 会被静默压过。**路径一律相对实例 WorkDir 且不得逃出**（2026-10-19 用户裁定「限定在工作目录内」）：`path_overrides` 的值在 CP 写入侧即拒绝绝对路径与折叠 `..` 后的逃逸，Worker 登记时（`validateInstanceRelativePath`）独立再校验一次，`instanceLivePath` 解析时还有一道兜底——越界值回退规则默认而非直通。理由是 CP 与 Worker 分属不同信任域，放行绝对路径等于允许把任意实例的日志源指向宿主机任意可读文件（`/etc/shadow` 之类）并入库。规则随实例绑定持久化（`instance_binding.rule_key`/`relative_path`，历史库经 `addColumnIfMissing` 幂等补列，旧行零值即回退 bukkit）。规则升级走「源位置不变则平滑重建」语义：`sameSourceIdentity`（WorkDir/TargetID/Generation/Mode）判定源身份未变时才允许，且重建时**段落起点锚到文件末尾**（不重读既有内容，避免重复导入）；源位置类变更仍按原保护拒绝。详见 [规格](specs/log-acquisition-rules/spec.md)。

**归档导入开关口径（FR-503/504）**

> **2026-10-30 整体下线**：gz 归档采集已按用户裁定删除（「只需要读取日志然后往 vl 塞，
> 有就有没有就算了」）。下面这段描述的开关与周期**仍在配置面上存在，但已无消费者**：
> `ImportArchivesNow` 恒返回 `(0,0,nil)`，`discoverSourceArchives` 已删，
> `log.acq.gz_import_enabled` / `log_ingest.archive_scan_interval` 打开与关闭不改变任何行为。
> 保留配置键是为了不破现有的 worker.yml 与心跳协议。下文为**下线前口径**的历史参考。

`log.acq.gz_import_enabled` 是 gz 导入**总开关**——关闭 = 折算出的定时扫描周期一律为 0（不启用定时归档扫描），**手动导入入口不受影响**；它**不停**常驻采集轮的自动发现（FR-474 的既有承诺：新接管源先导入历史再给当前段分配位置，停掉会造成静默的历史缺失）。`log.acq.gz_scan_interval` **空/0 = 未配置** → Worker 回落 `worker.yml` 基线 `log_ingest.archive_scan_interval`（协议上 0 只表示未配置，「关闭」只由总开关表达；写入侧禁止配 0/负数）。因此**默认（周期空）⇒ 回落内置基线的周期 0 ⇒ 不扫描**——与开关默认取值无关；要显式停扫描请关总开关，而不是清周期。**该键的校验面已前后端同源**：除「空 / 正 duration / 非全零」外还限上下界——上界 `math.MaxInt32` 毫秒（约 24.85 天：下发载体是 int32 毫秒，更长会截断成负数被当「未配置」，或截成错值被照用）、下界 1ms（不足会被截断成 0 = 未配置）；前端保存草稿时即按同一阈值在本地拦下并给出「调大 / 调小」可区分的提示，不再等到提交后 422 只报「保存失败」。`0s` 仍按「零周期非法」单独提示、不混入越界文案（零周期是语义非法，不是长度问题）。

**归档发现的缺省口径（FR-503）**：显式 `archive_glob`（规则表下发或 `worker.yml` 写死）**逐字使用**、不做扩展——写了 `logs/*.gz` 就只发现 `*.gz`。缺省（空）时在历史的「活文件同目录 `*.gz`」之外，再发现**与活文件同前缀的无扩展名数字轮转**（`proxy.log.1`、`proxy.log.2`……）：BungeeCord 的轮转产物正是纯文本无扩展名，导入侧早已按文件头识别（`DetectArchiveFormat` 分流到纯文本、账本登记 `rotated_text`）；规则表的 `bungee` 条目已显式给出 `proxy.log.[1-9]*`，故实例绑定的 bungee 源一直可达，**落到缺省分支的源**（`worker.yml` 的 `log_sources` 条目等）此前却只有 `*.gz` ⇒ 该形态**永远进不了候选**，形成「能力已有、发现不到」的静默缺口。判据为「同前缀 + 纯数字后缀 + 普通文件 + 路径 ≠ 活文件」：同前缀把范围收敛到同一逻辑源的轮转族（不纳入同目录其它 `*.log`，避免与实时 tail 抢同一份字节），纯数字后缀天然排除 `proxy.log.0.lck`、`.bak` 与日期名而不必另立黑名单；活文件按**路径**排除（log4j 形态活跃文件是 `proxy.log`、java.util.logging 形态活跃文件就是 `proxy.log.0`），活文件名本身不带数字后缀时再排除 `proxy.log.0`（那是 JUL 的当前文件）。目录不存在按「没有归档」处理，只有目录真正不可读才登记 `ARCHIVE_DISCOVERY_FAILED` 缺口。

**采集索引与查询一致性**：旧 JSON 迁移绑定原始字节 SHA-256、映射版本与 meta 进度凭据，分块数据/进度同事务提交；启动循环续跑 `Incomplete`，全量逐值校验及来源复核后才归档旧 JSON，非空无凭据不一致库拒绝覆盖。全表读取共用一个只读事务的 WAL 快照。锁外持久化计划携快照顺序令牌，提交门内整份拒绝过期计划（包括根行及剪枝），部分提交同样推进接纳门槛。本地 SQLite 新增 `recovery_audit` 与 `materialization_attempt`：后者保留按源/日/窗/代次核算的物化预留、失败和实际成本，不随活动引用裁剪归零（**2026-10-29**：前者已随受管恢复分段废除而删除 —— `Open` 会幂等 `DROP TABLE recovery_audit`；同批 `source_wal` 表也已删除，WAL 改纯内存队列，reclaim 改按 `REQUEST_DONE` 证据推进）。物理映射、已确认指纹与实际 ACK 证明的持久化模型原见 FR-496 索引规格；**该规格连同 SQLite 索引库已整体退废（索引改 `:memory:`，FR-496 已废弃）**。只读 JSON 导出不含这两张历史表，不是完整备份；旧 JSON 回退仅为备份时间点受控恢复，不能承诺旧二进制直接读取新元数据或迁移后增量无损降级。

> **2026-10-30 重大变更：索引库改纯内存（`:memory:`），事件段改 tmpfs。**
>
> 用户裁定：「现在不做任何的索引 账本落盘 因为是机械盘 性能不行」。
> 生产机 `/dev/sda7` 是**机械盘**（`ROTA=1`），fsync 在这里是寻道+旋转惩罚，
> 而索引库（生产已 344MB + 4MB WAL）与事件段（≈300MiB NDJSON）都在投递热路径上写。
>
> | 数据 | 介质 | 重启后 |
> |---|---|---|
> | 采集索引库 | `:memory:` SQLite（`stateindex.OpenInMemory`） | **没了** |
> | canonical 事件段 | `/dev/shm/jianmanager-events`（`eventstore.MemoryRoot`） | **没了** |
> | WAL | 纯内存队列（满了丢最旧） | **没了** |
> | **采集游标** | 磁盘 `var/log/ingest.cursor`（每源一行，≈2KB，**不 fsync**） | **在** |
> | VL 数据 | 磁盘 `var/log/vl/hot/data` | **在** |
>
> ⇒ 上面那段描述的「旧 JSON 迁移 / 启动续跑 `Incomplete` / 全表读取共享 WAL 快照 /
> 只读 JSON 导出 / 旧 JSON 回退」**全部失去对象**（磁盘上已没有索引库）。
> `worker log-index-export` 子命令保留但**总是返回说明性错误**，不再假装成功。
> 上述迁移与快照语义仅作**历史参考**，现行细节见
> 索引规格已随 FR-496 退废而归档（原 `log-index-sqlite` spec 已删除）。
>
> **代价（必须知道）**：进程重启后索引、事件段、WAL 全部归零。
> 「VL 数据根丢失后从事件段重建 projection」这个能力**不再存在**（详见 ADR-095 追记）。

**续读物理/逻辑定位（模型已扩展，适配与采集复验中）**：`Segment.PhysicalStart` 与 `PhysicalMappingKnown` 把逻辑 `StartPos` 映射到文件偏移，真实 0 与旧状态缺证据分开。`ConfirmedFingerprint` 绑定分段身份、逻辑/物理采点、窗口与摘要；旧 `PositionsFingerprint/PositionsFingerprintAt` 保留兼容，但不能自动升级成可信绑定，更不能把逻辑投递水位直接用于物理 Seek。新增字段须经索引双向映射并在二启/三启保持，不造兼容证据；旧缺证据的具体续读/重锚路径仍在联合修复验收。准确字段、读取字节限与归档三态原见 FR-474 采集规格；**该规格已随旧采集链路删除而归档**，当前采集实现见 [日志说明书](LOGS.md)。

**纯截断重写按 reanchor 处置（不是轮转）**：`copytruncate` 这类「同 inode、前缀仍是已投递字节、size 回退到游标之前」的重写，此前走轮转语义（游标归零、登记 `latest→latest.1` 关联、不记缺口）⇒ 已投递内容被重新赋予更高的逻辑位置、以不同 `event_id` 二次投递，而账本显示零缺口（查询侧看不出重复、账本也自认一致）。现改走 reanchor 同族：锚到 EOF、禁止回头重读，缺口按**真实损失** `[Durable, logicalPos)` 登记（照搬 `[cursor, size)` 会被夹平成零长度），已全部确认落库时不记缺口——否则一次无损截断会因 `FILE_REWRITTEN` 不在自动消解名单内把源永久阻塞。四条判据须同时成立才判为截断，否则仍走轮转：size 回退、非 inode 替换（inode 变了是真正的同名替换，旧内容还在轮转目标上）、**没有可接管的轮转目标**（copytruncate 的未读尾部已被复制到 `rotateTo`、由 ArchiveImporter 接管，此时按缺口报就是假缺口）、残留前缀与首次观察到的身份前缀逐字节相同（前缀已变是「换内容从头写」，跳过即静默丢内容）；拿不到物理身份时不判定，宁可沿用轮转语义，也不把真轮转的新文件当旧内容静默跳过。同尺寸的「保头吞尾」重写仍由进程内尾窗指纹链负责。

**发布恢复边界**：静默遗留 pending 由常驻对账按实际 UTC 日内容级确认或预算化续修，不依赖新日志；全部日未确认时保持 pending，清除须复核发布版本/authority/attempt，旧完成不能清新尝试。微投影 64 代阈值按本批实际日检查，到限单代 Replace 写完整 canonical 日集，保留旧历史。既有处理游标逐源完成后推进，不能按候选数抢先跨过未处理源；详细语义原见采集规格（已归档）；当前链路见 [日志说明书](LOGS.md)。

**热层可发布窗口（2026-10-21 生产缺陷修复）**：VL 对**超出 `-retentionPeriod` 的数据点返回 HTTP 200 但静默丢弃**（已实测：写 45 天前数据得 `200`、随后查询 `0` 行；写当天数据得 `200`、查询 `1` 行）。若不设窗口，重建会把历史天重放成「`status:200, verified:N` 的假成功」，随后逐字段校验恒 `rows:0` ⇒ `not fully visible before deadline` ⇒ `PublicationPending` 永久为真 ⇒ 重试到上限后「已停止自动重试」，且对账每轮又把该天判成 `observed < expected` ⇒ 无限重新登记重建。故新增集中判定（`ingest/hot_retention_window.go`），判据保守：**只有该天整天都早于 `now - retention` 才判超窗口**，跨越边界当天仍按可发布处理；`retention<=0`/空串/脏串一律不启用过滤（零值保持改动前行为，避免「没配就误滤正常数据」）。窗口在**四处**统一应用：重建面（不写、不校验、不计入已发布）、对账期望集（不计入 `MissingDays`，如实进 `Report.BeyondHotRetention`）、pending 确认的缺失天、**投递路径**（`writeProjectionDay` 入口单天阑，适用于归档导入批次）。全部天超窗口时给明确终态：清 `PublicationPending` + WARN，**绝不解算缺口**（缺口继续对用户可见）。**发布语义（2026-11-02 简化后）**：投递路径只做到「写段 → 写 VL」，不再有逐字段校验与 publish（以 VL 的 HTTP 结果为准）；而**重建路径仍保持**「写 VL → 逐字段校验 → 通过才 publish」——不这样重建会把历史天重放成永久 pending。超窗口天既不生成代次也不宣称已发布。保留期由 `log_vl.retention_period` 经 `Options.HotRetention` 注入（空串回退 `vlsup.DefaultRetentionPeriod`）。**已知边界**：若 VL 由外部部署且 retention 与配置不一致，窗口会偏大或偏小（偏小 ⇒ 多发几次无用重建；偏大 ⇒ 少量仍会被继续重试），属配置一致性风险，不引入数据错误。

**日志投递路径（2026-11-02 简化后现状）**：当前实现是 `tailer` 发现路径 + `logtail` 逐行读取与归一 → NDJSON → `InsertJSONLines` 直写 VL。**本段旧述已全部失真，保留仅作历史对照**：`deliverCtx`（335 行/179 分支）已随旧链路整体删除；“写本地磁盘段”已不存在（无事件副本）；`projection_generation` 过滤已去掉。

**已删除**（投递路径上永久不再运行）：代次取名/预留与 `projection_generation` 标签、发布快照 `publishSnapshot`、`PublicationPending` 发布确认链、整窗重发与 `replace` 分支、增量尾部快路径、物化预算 `reserveMaterialization`、`activeTails` 活跃代次簿记、投递路径上的逐字段校验，以及 closed/debt/verified 三层账。

**语义损失（已知情、已接受）**：① 不再维护「哪段数据已完整发布」（完整性面板/缺口欠账视图不再完整）；② 投递失败→重读重投，但重读也拿不到（文件已轮转）时**数据会静默丢失**，不再有缺口记录；③ WAL 是纯内存队列，重启不保留未投递数据，可靠性由「持久化 cursor + 至少一次重读」承担（对齐 Filebeat `queue.mem` + registry）。

**仍保留的红线**：VL 里查不到的字节绝不因为「本地段有」而算作已落库证据；同 `event_id` 不同内容（被篡改）**不算可见**（逐字段比对）；缺口消解仍要求**原因白名单 + 连续覆盖**两重判据。详见 [简化规格](specs/log-delivery-simplification/spec.md)。

**联邦完整性与位置凭据**：Worker/CP 在读取前分配整请求扫描额度（默认 32 MiB），子调用只能使用正数预留；范围扇出截断及顶层 partial 原因不能被逐目标成功覆盖。同时间戳页边界未完整时仅补取窄时间组，证据不足不得推进跨缺失组 cursor。`LogSearchResponse.ingest_position_gaps` 独立返回人工永久放弃位置：proto 仅追加真实 `log_source_id=7/source_generation=8`，RPC/版本不变；HTTP 位置无损字符串、Worker 身份取可信路由，旧 Worker 未知字段省略，不参与 coverage/quality/Export。详见 [API](API.md) 与 [协调器规格](specs/cp-log-query-coordinator/spec.md)。

**查询质量标记口径（`DuplicateQuality`）**：单 range 路径与合并路径现在对「同 `EventID`、异 canonical hash」给出一致结论——检出异哈希即降级 `unresolved`，两条歧义副本都保留给上层归因；同 id 同哈希的纯重复仍按去重丢弃且**不**降级（普通重复不该把导出封掉）。此前单 range 路径按 `EventID+hash` 去重后恒报 `exact`，于是同一份数据经合并路径报 `unresolved`、经单 range 路径报 `exact`，而 CP 导出门禁只认 `unresolved`/`conflict` ⇒ 歧义数据被放行导出。

**日志保留、分层与成本治理（现状 → 目标形态，ADR-098/099）**

> **2026-11-01 废止说明**：下表的「热层/冷层」两层模型**不再成立**——冷热分层 2026-10-29 整体废除，
> `apps/worker/main.go` 的 `retention.NewDriver(…, nil, …)` mover **恒为 nil**，cold / rehydrate 两个
> namespace 已删。因此表中「默认动作=搬运 COLD」「冷层 730d」「`move_to_cold` 排在首位」「按 namespace
> retention」这几条都**不描述当前代码**。当前真实保留形态：**单 VL，180d / 100GiB**；到期分区只可能
> 落 `archive_copy`（需配目的地，默认关）或 `blocked`（保留原物、不删）。余下的成本治理 / 采样 / 观测面
> 口径仍有效。下表作历史参考保留，**不得当作现状引用**。

| 维度 | 当前实现与修复边界（2026-10-22） | 产品决策与未完成范围 |
|---|---|---|
| 热层保留 | native HOT 默认已集中为 `120d`，产品窗口仍 `90d`；启用分层须另有正的复制校验/恢复 SLA、日界/周期余量及实际接收端。显式旧 HOT-only 有限 TTL 不改写，关闭策略只告警风险；装配回归中 | 产品 HOT **90 天**；按级别独立停留尚受下述日分区粒度限制。native 120d 的有限余量不是永久副本保证 |
| 冷层保留 | `retention.Policy.ColdRetention` 默认 730d（声明与校验）；`log_retention.cold_retention` 与受管 VL 的**按 namespace retention** **已接线** | **730 天（2 年）**：VL + 大容量盘，**所有级别统一**；由受管 COLD 的 `-retentionPeriod` 执行 |
| 到期动作 | 默认动作=搬运 COLD（复用 `ROUTING_FROZEN→…→CLEANED`），搬运失败=保留原物+告警、零删除；删除需 `discard` + `sweep.vl_sweep` 双闸且受管 VL 需 `-delete.enable`，**默认全关**。次序固定为 `move_to_cold → archive_copy → discard → blocked`（导出判在删除之前）。次选 `archive_copy` **已闭环**：导出+三重校验通过且三闸全开时，先把 Catalog 权威态迁到 `ARCHIVED`（`Owner=archive` + 归档证据：provider kind / object prefix / manifest 回读 sha256 / coverage / 归档时刻 / 迁移前快照），**再**由生产 `Remover`（`lifecycle.RemoveArchivedPartition`：先 detach 再删日分区目录）回收热层；删除失败回滚为 HOT 并恢复原投影（查询能力不丢）；删除前 Catalog 复核「该日无 HOT 残留 + 证据完整 + 无在途写许可 + 无活跃读取」。查询面：未恢复的归档分区显式降级 `LOG_COVERAGE_ARCHIVE_MISSING`/`ARCHIVE_NOT_RESTORED`，无可读 range 时返回 `LOG_ARCHIVE_MISSING`（不是空成功）；已恢复（对齐投影）按 `archive` tier 走 Rehydrate 客户端。导出目的地支持 `local`（默认）/`s3`/`minio`（配置 `log_retention.archive_copy.{provider,root,endpoint,bucket,region,prefix,access_key,secret_key,use_ssl}`，目的地不完整则启动即拒）：s3/minio 复用 FR-478 已真机验过的 SigV4 `archive.RemoteS3Provider`（纯标准库 path-style，底层 `internal/worker/storage/s3.go`），对象键布局与本地完全同构，不新造协议也不新造凭证模型；构造失败只降级导出器（不装出口 ⇒ 到期分区落 blocked 保留原物）而不让 Worker 启动失败。**归档对象保留** **已接线**（ADR-098 第 7 条决策）：`log_retention.archive_object_retention.{enabled,retention,sweep_at_hour}`，默认关/空/3；启用但保留期为空 ⇒ 启动即拒。次序与热层回收同构：`MarkArchiveObjectPurgeRequested`（落 journal）→ 逐对象 `Delete` → 全部成功才 `MarkArchiveObjectsPurged`，任一失败 `RollbackArchiveObjectPurge`（尝试次数不清零）。**复用同一套三闸**（未全开时连候选都不枚举）。清除前置：证据完整 + 热层已回收 + 无待恢复标记 + 无活跃租约 + 无本地已恢复投影。终态取 `ArchiveEvidence.Purged/PurgedAt/PurgeReason`（**不新增 Owner 取值**：那会让十余处 `Owner == hot/cold/archive` 的 switch 落 default，把「数据不在」伪装成「另一个存储层」）。查询面用**新**原因 `ARCHIVE_PURGED` + 新错误码 `LOG_ARCHIVE_PURGED`，不复用 `LOG_ARCHIVE_MISSING`（那是「去 rehydrate」，已清除后是死路），也不返回空成功。**未做**：长期吸存；真机长窗与 S3/MinIO 目的地的对象删除未验 |

| 分层驱动 | `retention.Driver` **每日固定时刻调度**（`log_retention.trigger.sweep_at_hour`，默认 3 点、进程本地时区）+ 启动首轮立即执行；触发口径年龄 + 磁盘水位**取先到**（磁盘触发 min_age=7d）；`log_retention.trigger.*` 配置面 **已接线** | 不变（即目标形态） |
| 实例本地 gz | 无吸存能力；平台不删实例本地任何 `.gz`。**旧述“轮转尾部由 ArchiveImporter 解析”已失真**：ArchiveImporter 已整体删除（2026-11-03），当前由 `tailer` 路径发现 + `logtail` 直接读取（含 BungeeCord 式纯文本 `proxy.log.N`；能否采到历史取决于 `read_from_head`，见 [日志说明书](LOGS.md)） | 以**文件身份、压缩态**吸存到冷层：只归档文件、不解析、不入事件流；幂等去重由系统负责；**本地 gz 一律不动** |
| 对象存储 | ~~FR-478 Deep Archive / Rehydrate~~ **已删除（2026-11-10，整包移除）**；真机 RustFS 验收记录属历史 | **第一阶段不上**；作为第 3 档（异地/超长期/合规）能力位与后续评估位 |
| 采集侧成本 | `Config.SamplingPolicy → ingest.Options.Sampling → Manager → 每源 Pipeline` 已接线，四类策略**默认全关**；抑制以汇总事件承接（不变量 R），恢复重投不重复采样 | 不变（默认关即目标姿态） |
| 单位成本 | 投递路径 O(段总行数) 遍历已消除（−82% 批耗时 / +68% 吞吐 / 达成率 0.555→0.93）；新鲜度换成本的分段批拉经实测收益为零、**不做** | 成本可见性平台化（每源 GB/天、ms/行），供预算化运营 |
| 平台配额 | 机制侧有"每源预算"（默认关）；`GroupQuota` 无日志量维度 | **先可见性、后强制**：用量报表先落地，强制档位（复用 `EnforceMode` 三档）后置 |
| 观测与关联 | `/metrics` 已接线（**17 条序列**：11 条保留/搬运含 3 条 `archive_copy` + 6 条事件段回收）；`log.level`/`log.format` 已装配（装配点是 `slog.LevelVar`），并**已提供运行期调级入口** `/debug/log-level`（GET 读 / POST 改，改级别不重启；只调等级不改格式、不持久化、仅影响本进程 handler）；无 trace/correlation 字段 | FR-485 其余观测项补齐（state 尺寸与增速、persist 写字节/秒、单源积压与暂停时长、投递失败率分类、退避次数、慢 SQL、节点 iowait、比率触发）；**轻量 correlation id** 贯通 CP→Worker→事件字段（不引入 OTel collector；correlation 不得进 `stream_fields`） |

**TTL 与资源边界**：native TTL 的参数和余量校验共用批准版本解析，产品 TTL 的分钟/永久保留语义分开；准确单位、精度、新默认及兼容规则见 [运行时规格](specs/worker-victorialogs-runtime/spec.md)。启层才要求受管接收路径与正的复制/恢复 SLA；关闭策略的合法 HOT-only 保留有限原生淘汰风险，删除三闸不能禁止 VL 自身 TTL。冷层按整物理日未完成批次 Resume，不能因 Owner 已切 COLD 或正常 pending 永久跳过；retention 关闭时单协程有限批恢复既有 Frozen 日的接线已完成组件复验，不新 Start namespace、不新开搬运策略；调度/取消与真实 FileJournal/DayManager 组件绿不等于完整 Worker/双 VL 联合验收。cache、Go 软限制、RSS、磁盘和全局预留是不同量，零值未配上界不等于默认拒绝全部工作，也不等于已强制全局预算；unknown 与已知停机 0 分开，实际准入保留有界 WAL 排空。实例本地 `.gz` 不动、生产删除三闸默认关的边界不变。

**已知边界**：日分区 `(namespace, utcDay)` 内混着所有级别，而搬运的最小粒度是"一天"，因此**按级别的 TTL 无法在热层独立生效**（`HotWindow()` 取显式热层窗口）；真正的独立分级需要把级别分流到不同存储命名空间，属后续评估项（与"低价值等级路由独立流"同类改动）。**未决策项**：分级验证（低价值级别"只存不验"）会削弱逐字段校验的证据链，需单独评估，ADR-099 不承诺。

**日志运行时管理面的裁定与审计纪律（FR-503/504）**：`resolve-gaps`、`clear-identity-conflicts`、`import-archives`、`migrate-partition` 入口先取得可审计操作人，再做相应目标检查，成功时由 CP 主动记录 `targetType=node`、路由节点 ID 与 detail 中的 operator；不依赖通用中间件，也不把失败写成成功。`migrate-partition` 实际按同 Worker 整物理 UTC 日迁移，入口 namespace 不隔离同日成员，因此当前在 RPC 前要求**平台管理员主体与原 `node.manage`**，并保留操作者、namespace 格式/节点绑定检查；仅入口实例组授权不足以授权整日。成功审计为 `node.log_partition.migrate`，含 `migrationScope=physical_utc_day`、入口 namespace、UTC 日及目标层。普通 runtime control 的原节点权限不连带收紧；COLD 可直接查询，不等同需恢复的 DEEP。该越权迁移/数据面扰动反例已完成定向红转绿，不能扩大为内容泄露、删除或整体验收结论。`clear-identity-conflicts` 记录 `node.log_ingest.clear_conflicts` 与实际清理/跳过源；`resolve-gaps` 只为显式单源人工放弃记录 `node.log_ingest.abandon_gap`，空键自动解算不伪造人工裁定。端点参数、精确检查顺序与错误以 [API](API.md) 为准。

Protobuf 定义位于 `proto/worker.proto`，包含：

- **Worker 日志 RPC**：历史查询包含 `GetLogCapabilities`、`LogCreateView`、`LogSearch`、`LogStats`、`LogFields`、`LogFacets`、`LogStreams`、`LogStreamFieldNames`、`LogStreamFieldValues` 和兼容 `LogTail`。新增 `LogTailLive(LogTailRequest) returns (stream LogEvent)` 专供 VL 原生持续尾流，保留旧 LogTail 的有界批次行为以兼容混版。`LogStatsRequest.metric_field` 与事件结构化 fields 加性传递，不新增 Worker Export RPC。runtime 管理与已退役的归档/迁移兼容声明不表示对应运行能力仍存在。
  **⚠ proto 已声明但 Worker 无实现（调用得 Unimplemented）的 4 个**：`LogCutoverReadiness`、`LogResolveIngestGaps`、`LogImportArchives`、`LogClearIdentityConflicts`——它们随对应能力下线（cutover 下线 / ArchiveImporter 删除）而失去运维对象，proto 声明作为历史保留。CP 侧零生产调用（仅测试替身）。**下文关于 `LogImportArchives` 形态与 HTTP 转发的描述属已下线能力的历史记录，不要当作现役功能。**
  受管 VL 未就绪时仍返回 `LOG_UNSUPPORTED`/`LOG_NOT_READY`，不得把空响应视为完整结果；CP 侧 `logcoord.Assemble` 和节点 runtime/archive 管理面使用反向隧道。节点级 runtime 管理面的 HTTP 端点见 API.md「Worker 日志平台」。
- 生命周期：Register, Heartbeat (双向 stream)
  - `Register` 的身份匹配经 gRPC metadata 携带 `node-uuid`/`node-secret`（重注册必须同时出示）或 `enroll-token`（新节点准入），均不改 proto；Host 和名称不再作为身份凭据（ADR-081）。
  - `RegisterResponse` 携带 `ws_token_secret`（FR-275，见 ADR-061）：CP↔Worker 专用 **WS 令牌密钥**（只签终端/插件桥令牌，与签用户会话的 `jwt.secret` 隔离，Worker 永不持有后者）。首注册与重注册均下发；Worker 持久化到 `etc/node-identity.json` 并热应用到 WS 校验。CP 侧密钥三轨：显式 `jwt.ws_secret` > 生产 autogen 持久化 `<dataRoot>/etc/ws-token-secret.key`（0600）> dev 回退 `dev-secret-change-me`；若既无本地持久化值也未收到响应值，Worker 拒绝启动 WS 服务。
  - `Heartbeat` 必须携带 `node-secret` metadata；CP 在处理首条负载前按 `node_uuid` 校验 secret，并将 UUID 绑定到整条流。无凭据、未知节点、凭据不匹配或流内 UUID 改变一律拒绝且无状态副作用（ADR-081）。认证通过的负载携带节点指标（CPU/内存/磁盘/累计网络字节/`load_avg1` 系统负载，FR-062）与 `instance_metrics`（每实例 ServerProbe 快照：TPS/MSPT/在线/堆/线程/CPU/uptime + 分世界负载，FR-060）；CP 经 `IngestHeartbeat` 落库为时序样本。`process_metrics`（受管实例进程 TOPN 快照）逐进程携带 `cpu_available` / `rss_available`，区分真实零值与读取失败；旧 Worker 不上报时按 false 处理，CP 聚合和配额巡检必须把未知维度保守按缺测，不能把 0 当回落证据。
  - `Heartbeat` 还加性携带 `tasks`（`TaskSnapshot`：task_id/state/progress/error/result/recent_log_lines，FR-183/ADR-040）——Worker 把运行中长任务（如 JDK 安装）的进度随心跳上报，CP 经 `TaskService.IngestSnapshots` upsert `Task` + 幂等追加 `TaskLog`，并在任务**首次进终态**时触发副作用（jdk_install 成功落 `NodeJDK` + 发成功站内信，失败发失败站内信）。日志行编码为 `<绝对序号>\t<正文>`，跨周期重叠窗口按绝对序号去重
  - **实例状态双向对账**：`Heartbeat.instances`（`InstanceState`：uuid/state + 可选 `pid`，FR-326）既服务**正向对账**（CP 以 Worker 为真源：本节点 DB 为 RUNNING/STARTING/STOPPING 但本拍未上报者置 STOPPED，语义不变），也服务**反向对账**（FR-326，见 ADR-079）：Worker 有、CP 无记录（软删视为无）→ `OrphanRuntimeTracker` 记 `orphan_runtimes`（pending→宽限后 confirmed；默认 `auto_dispose=false` 只列表/日志，管理员 `POST /orphan-runtimes/:uuid/dispose` 或开启自动后下发 `DisposeOrphanRuntime`）。老 Worker 不填新字段 / 未注入 Tracker 时反向路径关闭、不崩；**不重建 CP 实例、不改写正向语义**
  - `HeartbeatResponse` 加性携带 `ws_token_secret`（FR-275，见 ADR-061）：WS 令牌密钥每拍随心跳下发，Worker 比对「值变化」才热更新终端/插件桥校验并补写身份文件——CP 轮换密钥后 Worker 不重启即自愈（≤1 心跳周期）
  - `HeartbeatResponse` 加性携带 `proxy_url`/`proxy_no_proxy`/`proxy_generation`（出站代理可视化下发，FR-185/ADR-043）——CP 据「节点 custom ? 节点值 : 全局默认」算每节点**期望出站代理**，每拍随心跳响应下发；Worker 仅当 `proxy_generation`（期望代理配置的 FNV 哈希）变化时才 `httpclient.New` 重建出站持有者（`httpclient.Provider` 原子替换，避免每拍重建），新 client 注入到各下载点（JDK/CFR/自更新/服务端 jar）即时生效。真相源 = CP DB（`nodes.proxy_*`），Worker **不落盘**，重连/重启由后续心跳天然重发；下发为空回退本地 `worker.yml`/env。CP 自身出站代理由设置面板 `proxy.url`/`proxy.no_proxy`（settings DB 覆盖）管控、运行时重建，且作为各节点默认代理（优先级 settings DB > yaml > env）
- 实例操作：CreateInstance, StartInstance, StopInstance, RestartInstance, KillInstance, SendCommand, GetInstanceStatus, ListInstances, DisposeOrphanRuntime, InspectManagedProcess, TerminateManagedProcess
  - `CreateInstance` 除 `start_command` 外携带 `stop_command`（优雅停止命令，CP 按实例角色派生：backend/universal=`stop`，proxy=`end`），由 daemon wrapper 在优雅停止时写入进程 stdin；并携带 `probe_port`（CP 分配的 ServerProbe 端口，daemon 模式透传到 wrapper→PID 记录，供 Worker 心跳自采与重启恢复，FR-060）；以及 `graceful_stop_timeout_seconds`（CP 从平台设置 `graceful_stop.timeout` 取生效值随启动下发，daemon 透传到 wrapper 做超时强杀兜底，FR-063；值在启动时定型，对设置变更后新启动的实例生效）。同 UUID 幂等重注册会刷新启动命令、JDK、环境变量与 autoRestart；运行中的 daemon 不被打断，旧 strategy 标记过期，正常 Stop→Start 或 Restart 前重建并采用最新规格（FR-233）。docker 模式（FR-078，ADR-019）额外携带 `image`（容器镜像引用）与 `port_mappings`（容器端口↔宿主端口，宿主端口来自 FR-032 端口池），Worker 启动容器前据 `image` 自动拉取缺失镜像
  - `DisposeOrphanRuntime`（FR-326，Worker 侧实现）：CP 反向对账确认后下发；Worker Kill 进程树（若在跑）+ 移除注册 + `ReapDaemonForDelete` 清 PID/sock，**不删工作目录**。老 Worker `Unimplemented`，CP 记失败不崩
  - `InspectManagedProcess` / `TerminateManagedProcess`（FR-407/408）：仅面向受管实例当前根 PID 与子进程树。Worker 每次 RPC 都从 Manager 读取实例状态与根 PID、实时遍历树并校验目标 PID membership；PID 不在树内、实例未运行或目标是根进程（PID 级处置）时拒绝。根进程停机继续走实例级 stop/restart/kill 状态机；非根子进程可 `terminate`（温和终止，不支持的平台返回 UNSUPPORTED）或 `kill_tree`（强制终止目标子树）。CP 只通过实例 ID 鉴权后委托 Worker，不提供任意 OS 进程枚举或控制。
- Docker 镜像管理（FR-078，ADR-019）：ListImages, PullImage, RemoveImage
  - CP 不直连 Docker，节点级镜像列出/拉取/删除经 Worker 委托（守架构边界）；`ListImages` 在节点 Docker 不可用时回 `docker_available=false`，CP 据此提示安装 Docker
- 实例事件流：StreamInstanceEvents (server stream)
  - 同一流承载两类事件：`state_change`（状态转换）与 `stdout`/`stderr`（进程输出）。Worker 进程输出回调分流为「WS 终端广播 + 事件流上报」两路，互不阻塞。CP 侧 EventService **不再落库**（CP `logs` 表已删除，2026-10-29）：实例日志由 Worker 采集进 VL，CP 只经 `/logs/federation` 联邦查询；EventService 把两类事件都经 SSE 推前端。实例日志入库级别：优先解析行内结构化 `level=`（Go slog / logrus 等）；无结构化级别时 stderr→error、stdout→info（与前端控制台解析同源）
- 崩溃快照上报：`ReportCrashSnapshot`（FR-313；CP 侧实现，Worker 调用，与注册/心跳同信道）——进程非正常退出（退出码≠0 或 RUNNING/STARTING 态意外退出）时 Worker 组装崩溃现场（退出码/信号/时长 + 终端环形缓冲尾部 200 行/64KB）异步上报，凭 `node_uuid+node_secret` 鉴权且实例须属于该节点；CP 落 `instance_crash_snapshots` 并同事务按实例滚动只留最近 5 条。上报失败（网络/老 CP `Unimplemented`）Worker 记日志丢弃不阻塞状态机；daemon 模式退出码经 wrapper 控制通道事件帧（`TypeEvent`+`java_exit` JSON）上抛，老 wrapper 不发帧、老 Worker 忽略未知帧，新旧互不炸。**FR-470 起**同一事务内再同步执行根因归类（`crashdiag` 纯函数规则引擎，产出根因/指纹/证据/置信度并回填分类列）并 upsert 一条日粒度统计 `instance_crash_stats`——统计独立于 K=5 裁剪，趋势因此完整；docker 容器被 cgroup OOM killer 杀掉时（`State.OOMKilled`，退出码恒 137 且宿主侧无信号）Worker 补 `killed` 信号，使归类能判 `oom`。**统计 upsert 失败不回滚现场**：崩溃现场不可重放，故只降级该条的趋势计入（可由 `reclassify` 幂等补跑），现场与分类结果照常落库
- Linux daemon 的 PID 记录保存实例组标识、OOM 计数基线与启动预算。Worker 在 wrapper 回收、接管连接断开和启动恢复清理前核实计数。确认同一代实例被内核杀死后，先写入 PID 目录的 `<uuid>.oom.json`，再将摘要纳入上面的快照。身份初始化阶段每实例暂存最新一条，节点注册完成后交给上报器。未核实的 SIGKILL 保留原有启发式诊断，不生成内核证据。
- 实例工作目录占用：`GetInstanceResourceSnapshot`（FR-399；CP 侧调用，Worker 实现）响应 FR-467 起新增 `work_dir_bytes` / `work_dir_available`——运行期配额强制的磁盘维度与进程指标**不同源**（看目录树大小而非 RSS），故独立采集（独立 10s 超时预算，不拖垮 3s 的进程快照）且有独立可用标记：统计失败时 CP 需明确「磁盘维度不可用」，不能把 0 当成「没占空间」（0 在配额判定里等于未超限，会静默放过超配额实例）
- 压测资源请求显式设置 `omit_work_dir=true`，只读取进程树。配额调用保留默认值，继续统计目录占用。旧 Worker 忽略该字段。
- 文件操作：ListFiles, ReadFile, HashFile, WriteFile, UploadFile (client stream), DeleteFile, RenameFile（跨目录即移动）, DownloadFile (server stream), DownloadArchive (server stream), SearchFiles
  - `HashFile`（FR-468 §2.5）在 Worker 本地流式读盘算文件的 SHA-256，**只回传摘要**：供版本漂移检测比对「工作目录里实际文件」与绑定摘要，用于发现人工同名覆盖。**不复用 `ReadFile`**——后者带 10MiB 截断，对二进制会得出「前 10MiB 的摘要」这种看似成功实则错误的结论，且为校验把数十 MB 搬回 CP 纯属浪费带宽。`max_bytes>0` 时超限直接回 `too_large`（不计算），读盘错误落在 `error` 字段而非 gRPC error，使 CP 能把「文件不在/没权限」当成漂移信息呈现
  - `ReadFile` 是**在线编辑器**读取能力，带 10MiB 护栏（超限截断；前端另有大文件/二进制预览拦截）。**下载不得复用 ReadFile**——曾因下载端点借用它导致超限大文件被静默截断（详见 `DownloadFile`）
  - `DownloadFile` 单文件**原样分块流式**返回（~64KiB 分片，首帧携带文件总大小），任意大小不截断；CP `FileHandler.Download` 先收首帧再写响应头（打开失败/越界/目录/老 Worker 无本 RPC 时仍能返回 JSON 明确错误而非半截文件），并以首帧总大小设 `Content-Length`——流中途失败即字节数不符，客户端按下载失败处理。老 Worker（无本 RPC）明确报错引导升级，**不回退会截断的 ReadFile**
  - `WriteFile` 是实例工作目录内受限写入能力（在线编辑器小文本保存用，unary 受 64MiB 单消息上限约束）。**上传不得复用 WriteFile**——曾因上传端点全量缓冲 + 复用它导致大文件被拒收、反向隧道下双侧内存整块缓冲（FR-304）
  - `UploadFile` 单文件**client-stream 流式上传**（FR-304，与 `DownloadFile` 对称）：首帧携带 `instance_uuid+path`、后续帧纯内容（~64KiB 分片）；Worker 同目录临时文件接收、收完 `os.Rename` 原子覆盖目标，中途任何失败删临时文件不动既有目标；响应回报 `bytes_written` 供 CP 完整性比对。**零帧即关流约定返回业务级失败（无副作用）**，CP 借此逐次探测老 Worker（返回 `Unimplemented`）并回退 `WriteFile` unary（≤64MB，超限明确报错引导升级）。CP 上传 handler 流式读 multipart（目标路径经 query 参数先行）不整块缓冲；FR-052/053 插件单发与批量扇出部署经同一 `uploadToWorker` 统一入口走本 RPC，老 Worker 自动回退，不为插件部署另设 RPC
  - `DownloadArchive` 把选中的文件/目录（目录递归，仅常规文件）即时打包为 zip 边遍历边分片流式返回（每条目经 `validatePath` 防越界/zip-slip，~32KiB 分片，不缓冲整包）；CP `FileHandler.DownloadArchive` 逐帧 `Recv` 写响应并 `Flush`，转为 HTTP `application/zip`（批量下载，FR-070）。资源管理器树内拖拽「移动」复用 `RenameFile`，无独立 move RPC
  - `SearchFiles` 对实例工作目录做全文搜索 / 文件名快速打开（FR-074，见 ADR-017）。索引是 **Worker 本地派生资产**（落数据根 `var/index/<instance-uuid>/`，**不进 CP 数据库**）：Worker 每实例持有一份倒排索引（token→文件集合）+ 文件指纹表，查询前按指纹比对增量更新（增/改/删）再倒排取候选、候选内精确行扫描；`mode=filename` 走文件名子串匹配（行号 0）。CP 仅经 gRPC 转发查询、不持有索引
- **单消息尺寸上限统一（FR-305）**：CP↔Worker 反向隧道两方向共用 **64MiB** 单一真值（`internal/platform/grpcmsg.MaxMessageBytes`）。grpctunnel 不受理 grpc.ServerOption（原天花板为 4GB 硬编码），由 `grpcmsg.WrapRegistrar` 在注册层以双向拦截器（请求进 handler 前、响应发送前 `proto.Size` 判限）施加守卫，超限一律 `ResourceExhausted`+中文引导。大载荷一律走流式 RPC（UploadFile/DownloadFile/DownloadArchive）；`DeployServerProbe` 现只传 CP-local URL、SHA-256 与版本，不再承载 jar 字节。
- 归档浏览与反编译（FR-075；见 ADR-018）：ListArchiveEntries, ReadArchiveEntry, DecompileClass
  - `ListArchiveEntries`/`ReadArchiveEntry` 用 Go `archive/zip` **只读**列举/读取 jar/zip 内部条目（不起进程、零落盘，条目名经 zip-slip 校验，条目数/单条目字节有上限超出截断，内容嗅探 NUL 判二进制）；`DecompileClass` 经实例绑定 JDK（或系统候选 JDK / `JAVA_HOME` 兜底）**受控 exec** CFR 单 jar 把 `.class`/`.jar`（或 jar 内某 `.class` 抽临时文件）反编译为 Java 源码——CFR 仅静态分析字节码、不加载/运行目标代码，`context` 超时 + 输入体积上限 + 输出截断 + 失败/降级以 `success=false`+结构化 error 返回（不抛错）。CP 加性端点 `GET .../files/archive/entries`、`GET .../files/archive/read`（octet-stream + `X-Truncated`/`X-Binary` 头）、`POST .../files/decompile`，均复用文件「查看」级权限。CFR 分发：配置路径 > 内嵌（`make embed-cfr`，gitignore 不入库）> 数据根缓存 `var/tools/cfr-<ver>.jar` > Maven Central 按需下载（sha256 pin）
- 终端令牌由 Control Plane 签发。Worker 保留 `IssueTerminalToken` 接口并返回 `FailedPrecondition`。
- 实例状态、环境、资源、文件和配置接口在目标实例不存在时通过 gRPC 返回 `NotFound`。已停止实例仍可查询，运行时环境标记为不可用。带业务结果的操作继续使用响应中的 `success` 和错误详情。
- Bot 基础操作：CreateBot, DeleteBot, ListBots, SetBotBehavior, SendBotCommand, StreamBotEvents；Control Plane 统一经 `BotExecutorResolver` 路由到 `ExecutorNodeID ?? Instance.NodeID`，目标实例与实际执行节点可不同（ADR-074）。旧 `StreamBotEvents` 继续服务普通 Bot 兼容事件，但不是 Fleet runtime、批次 `connected_count` 或停止完成的真源
- Bot Fleet（FR-351/352/399，加性协议，见 [ADR-074](adr/074-bot-distributed-load.md)）：`GetBotCapacity` 返回 ready/legacy/max/active/connecting、`capacity_generation`、worker epoch、bot-worker 版本/feature、**bot-worker RSS**、Go Worker 自身 RSS 与事件循环 p95；`GetInstanceResourceSnapshot` 按受管实例根 PID 聚合完整子进程树的 RSS/CPU/运行时长，缺失时给出可识别 unavailable 原因，不用零值冒充。`ApplyBotBatch` 每批最多 50 个 assignment，携 `batch_id`、`idempotency_key`、期望容量世代并返回逐 Bot accepted/skipped/error 回执；`GetBotFleetSnapshot` 建立完整 runtime 基线；`StreamBotFleetEvents` 持续发送 `runtime_snapshot | action_event`；`SignalBotActions` 每次最多 100 个通用动作信号并逐项回执。`BotAssignment.scenario_json` 承载 CP 已冻结的单 Bot 场景信封 `{seed,botOrdinal,runDeadlineUnixMs,scenario:{key,steps}}`，并与 `cohort_key`、`resume_step_id`、`connect_not_before_unix_ms`、`correlation_seed` 一并下发；`runDeadlineUnixMs` 以 `max(session.startedAt, connectNotBefore)` 为稳定基准，加上所属 cohort 全步骤的 duration/timeout、重试次数、退避与有界重生回跳预算，最后一个 Bot 仍获得完整观察窗；Worker 与 Bot Worker 不解析 YAML、不重新分组
- Bot 通用命令编排（FR-369，见 [ADR-075](adr/075-bot-command-orchestration.md)）：在 `WorkerService` 上加性新增 `ApplyBotCommandSchedules` / `ReleaseBotCommandSchedules` / `CancelBotCommandSchedules`，每批最多 100 个 Bot 项；逐项结果固定 `accepted|rejected|unknown`，最终 occurrence 终态仍只经 `StreamBotFleetEvents.action_event` 回传。Worker 通过本机 gRPC 下发、放行、取消计划；mcbot 回传逐条执行结果。变量白名单仅 `botName`/`botOrdinal`/`cohortKey`/`runId`/`actionRunId`/`correlationToken`，CP 在 Apply 前冻结 occurrence plan 并按固定算法复算 jitter 偏移，Worker/Bot Worker 不再展开模板。`bot_stress_sessions.command_schedule_snapshot` 与 `bot_load_command_checkpoints` 持久化冻结计划与 occurrence 账本（稳定键 `runUuid+botUuid+stepId+commandId+occurrence`）。
  - 每个 `sessionUUID + executor node` 只有一条活动订阅；首次订阅与每次断流重连都严格先取 snapshot baseline、再开 stream。订阅槽带独立 generation，旧流迟到的 runtime 事件在进入协调器前丢弃，避免覆盖新 baseline；已经接收并进入统一 action 队列的事件跨 generation 排空，不能因切代永久丢失
  - 普通 stream 事件必须按 desired generation、configHash、Bot Worker epoch generation 与 eventSeq 单调前进；完整 baseline 仍校验执行节点、session、desired generation 与 configHash，但允许用当前子进程的较低 epoch 重置旧基线。空 snapshot 同样是有效完整基线：活动 Bot 缺失项收敛为 `disconnected`，已有停止意图时收敛为 `stopped`，并重算批次 `connected_count`
  - `capacityGeneration` 只在 max/features、Worker/Bot Worker epoch 或 admission ready/unavailable 等**容量语义**变化时递增；active/connecting 只是即时利用率快照，不单独使 planToken 失效
  - `BotFleetEvent.action_event` 由 CP `ScenarioActionEventService` 接入，先经 `ActionResultService` 按执行节点、session、Bot 与 desired generation 强校验并写入 `bot_load_action_results`：V2 `correlationToken` 必须非空且为 UUID，非法 start/finish/barrier 在落账与屏障冻结前拒绝；actionRunId 幂等创建 running，首个终态条件更新胜出，重复/迟到事件不改账本；result JSON 最大 16KiB，超限改存带 `truncated/originalBytes/preview` 的可识别元数据。Worker gRPC 层为 action-event 维护当前进程内、非持久化的有界压缩 journal：按 `actionRunId` identity 只保留最新 running/waiting 或首个 terminal，容量上限 60,000 条；新订阅按接收序号 replay 后再接 live。Worker 进程重启后 Bot desired 集合由 CP reconcile 恢复（FR-365）；action journal 本身仍不落盘。`barrier-arrived` 再进入 `BarrierCoordinator`，兼容外部动作信号由 `ActionSignalRouter` 经 `SignalBotActions` 投递。ADR-075 起，`send_command` 的通用成功只表示客户端发送成功；路由、参数、传输或发送失败仍记动作失败，ServerProbe/TPS/MSPT 不参与通用命令结果。
- 探针部署：`ArtifactPackage/Source/Version` 叠加在既有 CAS 上（FR-409/411、ADR-083/085）。CP 手动同步 GitHub Releases 或由平台管理员按顺序提交 `version` 后提交本地 JAR；上传接口直接流式写入 CAS，不经 multipart 临时文件或完整内存缓冲，并以文件字节数实施 64 MiB 上限。来源由版本记录关联的 SourceID 判定，避免共享 CAS asset 混淆来源。版本按全局→Worker→实例解析；`DeployServerProbe` 只下发 CP-local 下载 URL、摘要、版本和生成的 config.yml。Worker 拉取到临时文件、校验后原子替换 `plugins/ServerProbe.jar`。不再分发 `libraries_zip`，游戏服首启自行联网解析依赖；实例更新只在下次重启生效。
- 插件桥（FR-065；见 ADR-016）：StreamPluginEvents (server stream，CP 订阅某实例/全部探针经反向 WS 上报的事件流 connected/disconnected/heartbeat/玩家事件)、SendPluginCommand（CP 经 Worker 向探针下发治理/查询指令）、QueryServerState（查询子服全状态骨架）。地基阶段真实承载 connected/disconnected/heartbeat 与通道层，业务事件/治理执行语义留 FR-066/067
  - **JBIS 业务动作授权（[ADR-046](adr/046-business-action-authorization.md)）**：由 CP 在既有身份、权限和目标范围内，按实例 ID 与精确 `domain.action` 查可信 `READ` / `WRITE` / `DESTRUCTIVE` 策略；第三方条目来自启动 YAML 的 `business_action_policy`（`instance_id`、`domain`、`action`、`risk`），默认未登记，不因 manifest 或探针重连变化而受信。客户端 `write` / `actionRisk` 不选择通道；批量票据绑定签发者、目标集合、动作和风险，对账仅允许明确 `READ`。清单发现和平台诊断继续走专用入口；MCP 探针诊断在实例范围与观察权限下仅允许 CP 核实的只读工具，远端声明不增加权限。Worker/探针协议不变；CP 只识别授权等级和可信写信封，不解释或存储插件业务内容。
  - **JBIS 业务事件汇聚上行（FR-122；见 ADR-027/028）**：同一条 StreamPluginEvents 流复用承载 `domain` 非空的业务域事件（PluginEvent 的 `domain`/`dedup_key`/`raw_json` 字段，Worker 透传不消费语义）。CP 侧 `PlayerEventService` 据 `domain` 分流：玩家/监控事件走在线名册 + SSE，业务事件交 `BusinessEventService` 按 (domain,node_uuid,zone_id,dedup_key) 去重落 `business_events` 通用信封；经济域(`economy`)再解析信封维护 `economy_balance_mirrors`(node→zone 维度、seq 单调)+`economy_ledger_entries`(node→zone→ledger 幂等审计)。探针侧由 mce `PlayerEconomyChangeEvent`/`PlayerEconomyCatchupEvent` 折算上报（覆盖 web 后台/跨服一切余额变更），currencyId Int→identifier 折算保证跨服聚合不串味。CP 插件无关、只认信封
- **CPU 窗口采样**：一个 Worker-owned `CPUSampler` 维护累计计数基线并发布窗口差分快照，collector/register/Heartbeat/`GetNodeMetrics` 仅读，不能相互推进基线。CPU/iowait 为 0..1，CP iowait 时序转为 pct；预热、无增量、计数或时钟回退、读取失败均无效，现有 RPC 标量只能零降级，不能把该零宣称有效测量。普通 iowait 阈值告警按节点 UUID + 既有时序别名读取近期 pct，缺失/过期跳过，不伪造触发或恢复；不新增 Node 字段或 RPC。
- 指标：`GetNodeMetrics` 采集 Worker 所在节点 CPU / 内存 / 磁盘实时快照；`GetInstanceMetrics` 由主进程注入推送快照读取器，按实例 UUID 读取与心跳共用的托管指标快照；快照缺失或经桥断开/实例下线作废后，按 `probe_port` 抓 ServerProbe `/metrics`，并保留既有 SLP/Query 基础信息及系统进程资源回退（**RCON 已退役（FR-067/ADR-016）**——探针未就绪时富指标 N/A，不再回退 RCON）。`GET /api/v1/nodes/:id/metrics` 节点面板端点优先经已连接 Worker 主动拉取，连接池暂无该节点时回退 CP 中最新心跳快照；实例实时面板继续按需 `GetInstanceMetrics` 拉取；**历史时序**（FR-060）由 Worker 心跳推送 `instance_metrics`，二者互补。FR-400 在同一已认证反向隧道 Heartbeat 追加 `managed_runtime`：只读上报 Go Worker 与已运行共享 Bot Worker 的 RSS/CPU、Bot 聚合运行态、真实 `bot_capacity_max` 和观测时间；容量未就绪、缺失或无效时保持 `null` 并附原因。不得调用会拉起 Bot Worker 的 RPC，也不扫描任意 OS 进程。CP 仅保存 Node 当前快照，首页经管理员 `GET /metrics/resource-attribution` 聚合鲜节点、RUNNING 受管实例树和进程 TopN；CPU 首帧/PID 切换为空值，陈旧超过 90 秒不伪装成实时。FR-401 的 `BotRuntimeMetricSampler` 只读取该已认证快照，每 30 秒写入 ADR-013 node scope 时序；离线/陈旧/不可用字段写 `NULL` 断点，查询经 `/metrics/bot-runtime` 由节点、实例或压测会话解析关联节点并始终标明共享语义，不新增 Worker RPC、端口或数据库直连。FR-402 的 `PlatformObservabilityService` 仅用有界集合查询构造平台管理员首页读模型：鲜活节点资源、节点/实例健康、未解决告警、进行中/失败任务与共享 Bot 观察值；每类列表上限 5，跨节点事件循环 P95 取可用节点最大值。该端点不做逐项查询、绝不触发 Worker RPC，普通成员不请求也不渲染管理员区块。FR-406 把 `/monitor` 收口为平台/节点/实例观测入口，默认选中对比指标并复用 FR-400/401/402 与进程 TopN 数据；FR-407 在实例维度新增受管进程详情读模型，结合 `process_metric_snapshots` 最近窗口输出带样本数、窗口和数值证据的诊断标签；FR-408 的 PID 级处置只开放非根子进程并要求前端 DangerConfirm 与后端 `confirm=true`，审计 detail 不记录完整命令行、环境变量或密钥。
- 玩家管理：SendPluginCommand（FR-067/ADR-016；CP 经 Worker 反向 WS 向探针下发踢/封/解封/白名单治理指令，探针经服务端 API 执行；在线列表经探针事件聚合）。**RCON 路径已退役**，`ExecRconCommand`/`rcon_client` 移除；探针未连入时优雅降级
- 配置 (V2)：ListConfigFiles, ReadConfig, WriteConfig, ListConfigVersions, RollbackConfig
  - 代理注册同步按代理串行读取注册关系。控制面核对平台和配置文件后，只合并路由。Worker 在目标路径写锁内核对 `WriteConfigRequest.expected_base_sha256`。字段缺省保持原有行为，显式空串要求文件不存在，其他值必须匹配原文件 SHA-256。冲突返回 `CAS_CONFLICT`，不产生快照或覆盖。原有 `expected_hash` 仍用于写后读回校验。旧 Worker 不识别写前条件，滚动升级时建议先更新 Worker。
- 运行时 (V2)：ListJDKs, InstallJDK, RemoveJDK, JDKCatalog, ProbeJDK, ScanRuntimes, ProbeRuntime, InstallRuntime, RemoveRuntime, GetPMConfig, SetPMConfig, ListGlobalPackages, InstallGlobalPackage(异步任务), RemoveGlobalPackage, DownloadCore, InstallForgeServer, ListArtifactCache, EvictArtifactCache, ClearArtifactCache, SetArtifactCacheCap, BrowseDir
  - `ProbeRuntime`：仅探测指定 JDK 目录或 Java 可执行文件，失败时返回 `valid=false` 和原因。
  - `ScanRuntimes`：扫描常见 JDK 目录，按托管根和控制面登记路径标记 `already_registered`。
  - `InstallJDK` 携带 `mirror_base`（CP 从平台设置 `jdk.mirror.<vendor>` 取生效值后下发；Worker 用它构造下载 URL，使运行时配置的镜像源真生效，FR-033/FR-063；为空回退 Worker 本地 env/官方默认源）
  - `InstallJDK` 加性携带 `task_id`（FR-183/ADR-040）：非空时走**异步**——Worker 登记内存任务表、`go` 后台下载（带字节进度计数）、RPC 立即返回 `task_id`（不再阻塞最长 20min），进度/日志/终态经心跳 `tasks` 上报，CP 据终态落 `NodeJDK` + 发站内信；为空回退同步路径（向后兼容）
  - `InstallJDK` 加性携带 `version`（FR-178）：非空时 Worker 经 **foojay disco API** 按具体版本解析下载源；为空取该大版本最新 GA
  - `JDKCatalog`（FR-178）：Worker 经 foojay disco `/packages` 查某发行版可选具体版本（扩厂商至 Liberica/Microsoft/Semeru/GraalVM… + 保留 Temurin/Corretto/Zulu 直链回退），CP 代理喂前端版本选择器；`buildDownloadURLV` 在 `internal/worker/jdk/foojay.go` 统一「直链回退 vs foojay 解析」分流
  - **节点制品缓存**（FR-178/330，`internal/worker/artifactcache`）：`DownloadCore` 改为**内容寻址缓存命中复用**——按 `sha256` 命中即从 `var/artifact-cache/` 秒拷到实例工作目录（免网络、`touch` lastUsed），未命中下载校验后存入缓存再拷；`sha256` 为空的源（Sponge Maven 等）按 `core|mcVersion|build` **组合键**入缓存/反查命中（FR-330：CP 先把 latest 解析为具体构建再下发键成分；BungeeCord latest 无构建号不参与组合键，不冻结 latest 语义）。**命中时全量校验缓存内容 sha256，损坏条目作废并回退下载**；**同缓存键并发 DownloadCore 单飞**——领队独下、其余等待后从缓存秒取，同核心并发搭建只走一次网络；provision 任务 stage 按响应 `cache_hit` 区分「缓存命中/下载完成」文案。**范围写死：仅服务端核心 jar，不缓存插件/其它下载路径**。`ListArtifactCache`/`EvictArtifactCache`/`ClearArtifactCache`/`SetArtifactCacheCap` 经 CP 端点（仅平台管理员 + 审计，CP 用 asset 表按 sha256 补全 name/version）管理这份缓存（条目带「核心」类型徽章）；容量上限 `artifact_cache.max_bytes`（worker.yml + CP 运行时下发）触发按 `lastUsedAt` 升序 LRU 淘汰；写用临时文件 + 原子 rename 并发安全
  - **SpongeForge 安装**（FR-046）：`InstallForgeServer` 仅服务 `coreType=spongeforge`，Worker 在实例工作目录下载 Forge installer 到 `.jianmanager/forge-installer.jar`，使用实例绑定 JDK 执行 `--installServer`，再把 SpongeForge universal jar 写入 `mods/SpongeForge.jar`；CP 仍先创建 `type=minecraft_java` / `role=backend` 实例。现代 Forge 以 `LaunchSpec.JavaArgFiles=["user_jvm_args.txt", "libraries/net/minecraftforge/forge/<forgeVersion>/{win,unix}_args.txt"]` 结构化启动，`CoreJar=forge-<mc>-<forge>-server.jar` 仅保留为兼容元数据；旧布局仍兼容根目录 `forge-*-server.jar`。该 RPC 不暴露任意路径写入能力，所有产物限制在实例工作目录内
  - `BrowseDir`（FR-178）：只读列出节点某绝对路径下的子目录（空路径返回盘符/根），经 CP 端点 `GET /nodes/:id/browse`（仅平台管理员、防穿越）供前端 JDK 路径登记目录选择器逐级浏览
- 复制 (V2)：CloneWorkDir（本机复制源工作目录到目标，排除运行态文件）
- 导入 (FR-302)：`InspectServerDir`（探测现成目录的核心 jar / 内嵌 JDK / `server.properties` 端口 / eula，守卫路径绝对存在且非托管区内已有实例目录）；`ImportServerDir`（`migrate` 模式实际搬迁=同盘 `os.Rename` 优先、跨盘递归拷贝+数量字节校验后清源；`in_place` 模式 no-op 回原路径）。落地 ADR-007 预留的「导入已有目录」高级模式，见 `docs/adr/`（导入例外与就地删除守则）
- 删除清理：RemoveInstance（CP 删除实例时移除 Worker 注册表条目、删除工作目录与派生搜索索引）。运行中/启动中/停止中的实例先经 CP 同步 Stop 编排收敛；节点记录缺失、节点离线或 Worker 未连接时中止删除并保留 CP 记录，只有在线 Worker 明确清理成功后才删实例记录，防止节点进程/目录成为无主孤儿。`RemoveAll` 仅限托管区（数据根 `var/servers`）内，托管区外（历史手填绝对路径、**FR-302 就地导入实例**）跳过目录删除并经 `work_dir_skipped` 回报；就地导入实例 CP 侧亦显式下发 `SkipWorkDir`（双保险），但仍须成功清理 Worker 注册后方可删除 CP 记录
  - 搭建子服/代理由 Control Plane 编排：分配端口/目录 → CreateInstance → DownloadCore 或 InstallForgeServer → WriteConfig，不另设通用 worker 端 Provision RPC
- 备份 (V2)：CreateBackup, RestoreBackup, TestStorageBackend（FR-056/057/152）
  - Worker 把工作目录打 tar.gz 落数据根 `var/backups/<instanceUUID>/`，据 base_manifest 做增量差异，始终回传完整文件清单供 CP 维护链/基准
  - 恢复按链顺序（全量基 + 各增量）回放；远程后端（S3/SFTP/WebDAV）由 Worker 持 CP 下发的 StorageBackendSpec 直传/拉回，凭证由 CP 从 `${ENV_VAR}` 解析后下发（Worker 不读环境/不碰 DB）
  - `TestStorageBackend` 仅做连通性与容量探测：CP 选择在线 Worker 下发已保存的后端规格，Worker 侧用同一 `internal/worker/storage` 抽象执行 `Ping`/`Stat`。S3/WebDAV/SFTP 通过小对象写入→读取→删除验证读写权限；失败以业务错误码回 CP，HTTP 层仍返回 `ok=false` 供前端行内展示。

### 6.2 WebSocket（浏览器 ↔ Control Plane，Worker 仅本机回环）

终端经 CP 代理桥接，Control Plane 签发一次性 30s token 鉴权。token 用 **WS 令牌密钥**签发/校验（FR-275，见 ADR-061）：CP 与 Worker 共享的专用密钥（经注册/心跳自动下发，见 §6.1），与签用户会话的 `jwt.secret` 隔离：

```
Browser → Control Plane (POST /instances/:id/terminal/token)
  → 返回 {token, wsUrl}（wsUrl 指向 CP 代理端点 /ws/terminal）
Browser → CP (/ws/terminal?token=xxx) → CP 校验 → TerminalSession（反向隧道）→ Worker 本机回环 WS
  → Worker 独立校验同一 token → 双向终端流（browser ↔ CP ↔ worker 桥接）
```

**空闲保活（FR-140）**：CP 与浏览器一侧、Worker 本机终端桥都装 WS ping/pong 心跳；CP→Worker 段由 gRPC/反向隧道传输层保活。空闲终端（如 Paper 长时间无输出）经反向代理/LB 时不会被中间层按空闲超时（常见 60s）断连；同时据读超时检测真正的死连。

消息格式：

```json
// Worker → Browser
{"type":"stdout","instanceId":"xxx","data":"..."}
{"type":"stderr","instanceId":"xxx","data":"..."}
{"type":"state","instanceId":"xxx","state":"RUNNING"}
// CP 代理 → Browser（错误分支，FR-276）：Worker 以 401/403 拒绝令牌时给定向诊断
{"type":"state","state":"error","code":"WORKER_TOKEN_REJECTED","data":"终端令牌被 Worker 拒绝（HTTP 401）：该节点的 WS 令牌密钥与平台不一致。…"}

// Browser → Worker
{"type":"stdin","instanceId":"xxx","data":"..."}
{"type":"resize","instanceId":"xxx","cols":120,"rows":40}
```

### 6.2.1 监控探针 ServerProbe（Worker 抓 `/metrics`，FR-010 / ADR-014）

ServerProbe 是第三方监控探针（TabooLib，单 jar 多端 Bukkit+BungeeCord），作为 FR-409/411 的首个通用制品包接入既有 CAS。
CP 管理 GitHub Releases（线上拉取）和本地上传两种来源的版本元数据；管理员可手动同步线上正式 Release，或按 `version` 在前、`file` 在后的 multipart 契约上传不超过 64 MiB 的 JAR。上传版本直接流式缓存入 CAS，来源标签由版本记录判定；发布二进制不携带 ServerProbe 子模块、源码、jar 或运行库缓存。
建服 provision 时按全局默认 → Worker 默认 → 实例显式版本解析目标，经 gRPC `DeployServerProbe(download_url, sha256, version, config_yaml)` 通知 Worker。Worker 只从 CP-local 下载端点拉取 jar，校验摘要后原子写入实例 `plugins/`。
CP 不再预置 TabooLib/Kotlin 运行库。游戏服第一次启动时由 ServerProbe 自行联网解析依赖；无外网或依赖源不可达时探针可能无法启动，这不阻断核心游戏服创建。

Folia 区域负载独立于全局 tick 与世界统计。Worker 将探针已有区域读数投影为有界的 `ObservedRegionSnapshot`，通过 `GetInstanceMetrics` 返回；心跳只携带已有的有界快照，不主动探测或建立区域历史表。托管模式不开放 HTTP 监听，推送中缺少区域字段时，仅响应监控页显式请求，经当前实例的反向桥补读固定的 `server_status`。此类同步回执不扇出到普通事件流。控制面仅输出[区域聚合字段](specs/folia-observed-region/api.md)，不转发原始回执或中心区块坐标。

实例监控页的探针深诊是独立的用户会话读取路径。浏览器请求固定分类，控制面验证实例可见性和各类别权限，通过已有 `SendPluginCommand` → 本机 Worker → `core.mcp` 处理目录和只读查询。浏览器不接触探针地址或 Agent 凭据；开发模式不改变这条路径的分类限制。回执按同步请求关联，超时迟到的诊断回执也不写入普通事件流。控制面仅返回[按类型裁剪的结果](specs/serverprobe-diagnostics/api.md)，专用审计只记目标和分类结果，跳过通用请求体捕获；不增加持久表或新的监听端口。

每实例系统分配一个 probe 端口（默认 29940 段，同节点唯一）；config.yml 仅开启 `/metrics`、绑定 `127.0.0.1`、监听分配端口。
Worker 抓取链路完全在本机回环、无对外网络面、无 token：

```
provision / 实例切换 → CP DeployServerProbe(download_url+sha256+version+config)
                     → Worker 从 CP 拉取并原子写 plugins/ServerProbe.jar + plugins/ServerProbe/config.yml
GetInstanceMetrics(req) → Worker → HTTP GET http://127.0.0.1:<probe_port>/metrics → 解析 serverprobe_* → 富指标
                                  ↓ 探针未就绪/抓取失败
                                  富指标 N/A（RCON 已退役 FR-067/ADR-016，不再回退）
```

同一抓取链路有两个驱动方：**实时面板**由 CP 按需 `GetInstanceMetrics` 拉取；**历史时序**（FR-060）由 Worker 心跳 tick 自抓本机各 RUNNING 实例 `/metrics`，装入 `Heartbeat.instance_metrics` 上报，CP 分级降采样落库。probe 端口经 `CreateInstance.probe_port` 下发并持久化到 daemon PID 记录，Worker 重启可恢复自采。

被抓取的关键指标（解析后透传给 CP/前端）：

```
serverprobe_tps{window="1m"}                → TPS
serverprobe_mspt_seconds{quantile="avg"}    → MSPT（毫秒）
serverprobe_players_online                  → 在线人数（代理端回退 proxy_players_online）
serverprobe_heap_used_bytes / max_bytes     → 内存 used/max
serverprobe_threads                         → 线程
serverprobe_process_cpu_cores               → JVM 进程占用的逻辑核数
serverprobe_snapshot_timestamp_seconds      → 原始采样时间（秒）
serverprobe_uptime_seconds                  → 运行时长
serverprobe_world_{loaded_chunks,entities,tile_entities}{world=}  → 按世界负载
```

探针用进程 CPU 时间增量除以单调时钟增量，经托管桥的 `processCpuCores` 或 HTTP 端点上报。Worker 再按宿主逻辑核数换算。旧 JMX 值可能使用配额分母，新 Worker 忽略 `cpuLoad` 和 `processCpuLoad`。实时查询回退到容器 CPU 增量与系统总增量之比，或以 200 毫秒窗口计算进程占比。心跳与实时查询通过可选字段 `process_cpu_fraction` 传递，缺测时历史记为空值，实时接口返回 `cpuAvailable=false`。

托管帧用 `timestampMs` 标记原始采样时间。Worker 拒绝倒序推送，取用快照时按 90 秒检查时效。新探针重复发送同一快照不会续期。旧帧没有原始时间时按外层的发送时刻或节点接收时刻判断，旧 HTTP 端点只能按抓取时间判断。保留旧版本的区域诊断降级语义。

### 6.2.2 插件桥反向 WebSocket（探针 ↔ Worker，token，FR-065 / ADR-016）

在 `/metrics` 只读抓取之外，ServerProbe fork 还经**反向 WebSocket** 主动连入本机 Worker，建立实时双向通道（治理/事件/在线更新/全状态查询的地基）。探针只与本机 Worker 通信，绝不直连 CP/DB/gRPC。与 `/metrics` 抓取并存互补：前者只读拉指标，后者双向承载事件与指令。

- 端点：Worker 暴露 `GET /ws/plugin-bridge`，与 `/ws/terminal` 并列、同一 WS 监听端口。
- 方向：探针**主动反向连入** `ws://127.0.0.1:<wsPort>/ws/plugin-bridge?token=<jwt>&instance=<uuid>`（本机回环，零额外对外网络面）。
- 鉴权（实例级 token，用 **WS 令牌密钥**签发/校验，FR-275/ADR-061——不再复用签用户会话的 `jwt.secret`）：CP 为实例签发 HS256 token（claims `instanceId`+`scope=plugin-bridge`，长 TTL 等效实例生命周期），随探针 config 的 `bridge:` 段下发；Worker 校验**签名 + `scope==plugin-bridge` + token 内 `instanceId == query.instance`** 后建会话，仅握手校验一次。密钥轮换会使已下发探针 token 失效，需经 FR-068 在线更新/重建服重发探针配置。
- 会话表：Worker 维护「实例 UUID → 探针会话」，同实例单活动会话、**新连顶替旧连**；连接/断开冒泡 `connected`/`disconnected` 事件经 gRPC `StreamPluginEvents` 到 CP。
- 心跳与重连：探针周期发 `ping`、Worker 回 `pong`，Worker 读超时判定断线；探针断线后自身指数退避重连（初始 ~1s，上限 ~30s）。
- 探针侧载体：ServerProbe fork core 模块 `BridgeClient`（IOC `@Service`，`@PostEnable` 起 `@PreDestroy` 停），JDK 8 兼容、零三方依赖的最小 RFC 6455 客户端（`MinimalWebSocketClient`）。

```
建服 provision → CP 签发 plugin-bridge token → 写入探针 config.yml 的 bridge 段（url+instance+token）
探针启用 → BridgeClient 反向连入 ws://127.0.0.1:<wsPort>/ws/plugin-bridge?token=&instance=
  → Worker 校验 token + 建会话(单活动顶替) → 回 welcome
  → 探针发 hello + demo connected 事件；周期 ping/pong 心跳；断线指数退避重连
上行：探针 →(WS) Worker →(gRPC stream StreamPluginEvents) CP →(SSE /instances/:id/players/events) 浏览器
下行：浏览器 →(HTTP) CP →(gRPC SendPluginCommand) Worker →(WS) 探针
```

**实时玩家事件（FR-066，见 ADR-016）**：探针监听玩家进出与跨服路由经反向 WS 上报，Worker 解析结构化字段（玩家名/UUID/消息/子服/from·to）填充 `workerpb.PluginEvent` 冒泡到 CP；CP 侧 `PlayerEventService` 订阅各 Worker 的 `StreamPluginEvents`，维护「实例 UUID → 实时在线名册」（connected 重置、player_join 加入、player_quit 移除、cross_server 更新所在子服、disconnected 清空），并经 SSE `/instances/:id/players/events` 推给前端（首帧 `init` 含连接状态 + 名册快照，之后 `player` 增量）。
- 子服端载体：ServerProbe fork `platform-bukkit` 的 `BukkitPlayerEventListener`（`@SubscribeEvent` 监听 PlayerJoin/Quit/AsyncChat，本子服视角）。
- 代理端载体：`platform-bungee` 的 `BungeePlayerEventListener`（监听 PostLogin/ServerSwitch/PlayerDisconnect，给出精确跨服路由 from→to）。
- 二者经 core `BridgeClient.emitPlayerEvent` 出口上报；插件桥开关关闭（独立使用探针）时不上报。

> 地基阶段（FR-065）打通通道层（会话/握手/心跳/connected·disconnected 冒泡 + proto 一次铺齐）；实时玩家事件采集（FR-066）已落地（见上）；治理执行与 RCON 退役（FR-067）已落地，在线更新（FR-068）复用本通道、不再改 proto。

#### 安全停服服务（FR-623）

节点在已有反向隧道注册独立的 `worker.SafeLifecycleService`。[ADR-125](adr/125-guarded-daemon-stop.md) 规定其失败边界。`Inspect` 返回已核实的业务进程代次和当前状态，`Stop` 额外校验实例 UUID、端口、代次、操作号与有效期。节点和本机守护进程均拒绝过期操作。回执来自正常退出后写入的 PID 凭据，控制链路不使用普通停服的强杀逻辑。详见 [协议](../proto/safe_lifecycle.proto)。

### 6.2.3 探针托管配置（协议 FR-574 + 运营面 FR-573）

> 本节讲 CP 侧如何接入与运营托管探针。**协议权威定义**（帧格式 / 载荷位置 / 字段语义 /
> 三档分级）在 [specs/probe-managed-mode/spec.md](specs/probe-managed-mode/spec.md)，
> 改协议先改那份；运营面设计与联调结论在
> [specs/probe-managed-config/spec.md](specs/probe-managed-config/spec.md)。

托管模式下探针**不再以本地 `config.yml` 为权威配置**：它按身份文件启动，配置由 CP 经插件桥热下发。
独立模式（无身份文件）行为完全不变——这是 ServerProbe 作为厂商中立独立产品的前提，
JM 只是首个控制面对接方。

**三层配置与合并**：`global` → `node` → `instance`，后者覆盖前者。合并只在**扁平点分键**上进行
（与协议 `values` 逐字一致）；每层先展平再合并，否则 `aggregation` 与 `aggregation.window`
会变成互不相干的键。分级复用协议既有的 66 键三档与 18 个禁档键（`bridge.*`/`metrics.*`/`mcp.*`/`web.*`），
**不重新定义键表**——两处规则各自演进必然漂移。

**下发编排**：会话冻结当时的合并结果 → 逐批下发 → 等 `config_applied` 收敛 → 人工放行下一批。

```
CP: POST /managed-pushes（冻结 values/removals/逐键来源）
 start → 逐台 pushOne：标记 pushing(baseVersion=探针上次回执版本) → SendPluginCommand(wait=false)
探针: 应用 → 自检 → applied|failed|rejected → 上行 config_applied(payload 段)
CP: PlayerEventService 分流 → ManagedPushService.ConsumeConfigApplied → 目标终态
    超时未回执 → expireStaleTargets 判 timeout；失败率超阈值 → 熔断暂停
```

三个易错点，均已由测试钉住：

- **版本双层语义**：会话 `configVersion` 是 CP 的代数（单调递增）；下发的 `baseVersion` 必须取
  探针上一次 `config_applied` 回报的版本（探针自己的序号）。混用会让探针整包拒绝。
- **下发不等待**：用 `wait=false`。探针应用可能跨多个 tick，同步等待会把它拖成 gRPC 超时，
  于是"已应用"被误报成"未回执"。
- **回执载荷在 `payload` 段**：`{"type":"event","event":"config_applied","instance":...,"payload":{...}}`。
  与 `metric_snapshot` 同构。把整帧当载荷解析会让 `configVersion` 恒为 0、所有回执被判 failed。

**状态消费与连接态**：`config_state` 周期上报落「每实例最新状态」（覆盖式，不是历史）；
`connected`/`disconnected` 事件落桥连接判定。矩阵的连接维度以**桥事件**为准，不以探针自报为准——
`config_state` 走同一条桥，断连时根本发不出去，只信自报会把"早就掉线"的实例显示成在线。

**两套连接态词表**（易错）：探针上行是 `online`/`degraded`/`unauthorized`/`disconnected`，
CP 合成值是 `connected`/`degraded`/`unauthorized`/`disconnected`——**只有"在线"拼写不同**。
`SynthesizeManagedConnection` 必须显式归一 `online → connected`，否则该值落进 fallback，
在当下侥幸正确但白名单残缺（任何新状态都会被静默记成"在线"）。

**对账矩阵**：单条 SQL 用两个 LEFT JOIN（每实例最近目标 + 最新状态）把一致性判完，
分页与总数交给数据库。四态判定：`failed`（最近目标失败类）→ `neverReported`（无观测）→
`inSync`（期望=观测）→ `drift`。`null` 与 `0` 全程严格区分：
`desiredVersion=null` 是"从未下发"（0 是首次托管前的合法版本号），
`cacheAgeSeconds=null` 是"从未成功应用"（0 会被误读成"刚刚生效过"）。

**配置编辑面（可视化）**：`GET /managed-configs/catalog` 暴露 68 个键的编辑元数据
（类型 / 分组 / 档位 / 中文名 / 说明 / 默认值 / 数值边界 / 枚举候选），前端按 `kind` 选控件，
把"手写 66 个点分键"变成按分组渲染的表单。三条不变量：

- **元数据表与定档表键集合必须一致**（双向比对，有单测）。缺一即两种缺陷：界面上看不见
  （用户以为不能配）或能编辑却被拒（用户白填）。
- **`tier` 必须是英文枚举** `forbidden`/`guarded`/`safe`，不能是中文。中文进协议字段会让
  调用方只能硬编码中文比较——曾经的缺陷正是这样让禁止档键渲染出了可编辑控件。
- **禁止档键列出但只读**：藏起来会让人以为"没有这个配置项"，真相是"存在但不能远程改"。

**页面结构**：三个动作（改配置 / 看对账 / 翻历史）收敛为**单页 3 Tab**，挂两级路由
`/probe/managed`，Tab 状态进 URL query（可分享）。被收进来的两个页面复用而非重写；
旧路径 `/managed-configs`、`/managed-matrix` 保留为重定向。

### 6.2.4 QQ 网关出站 WebSocket（CP ↔ 开放平台，FR-495）

FR-494 的 `qq` 通道是纯出站 HTTP 投递（`ChannelNotifier.Send`，token 按 `appId` 缓存）；FR-495
另起一条 CP 直连开放平台的**出站** WSS 长连接，只为接收 `GROUP_ADD_ROBOT` 入群事件、
终结手抄 `group_openid`。保持 CP 纯出站——不监听端口、不做被动回复、不读群聊内容。

- 建连：`GET {baseUrl}/gateway`（`QQBot {token}` 鉴权）拿 `wss://…` → 拨 WSS →
  收 Op10 Hello 取 `heartbeat_interval` → 发 Op2 Identify
  （`token: "QQBot {AccessToken}"`、`intents: 33554432`（`1<<25 GROUP_AND_C2C_EVENT`）、`shard: [0,1]`）→
  收 READY 存 `session_id`（内存持有用于 Resume；落库仅作状态审计——进程重启不读回，重启后必然走 Identify）。
- 心跳：按 `heartbeat_interval` 发 Op1（`d` = 最新 `s` 或 null），收 Op11 ACK；
  ACK 超时立即断开连接（否则读循环仍阻塞在 `ReadMessage`，状态会假报 connected）。
  重连指数退避（初值 1s、上限 5min、加抖动），连接成功（READY / RESUMED）即复位退避档位；
  短时断线发 Op6 Resume（`token` + `session_id` + `seq`），收 RESUMED 继续。
- 会话失效自愈：收到 Op9 Invalid Session（`d=false`）、关闭码 4006/4007、或 Resume 后未收到
  RESUMED 时，清空 `session_id` 与 `seq`，下一轮改走 Op2 Identify——否则会拿陈旧会话无限 Resume，
  外部表现为「连接看似正常、状态黄灯，但永不再收到入群事件」。
- 致命关闭（停止重连并置 `error`，人工介入信号）：4014（intent 无权限，
  错误信息明确指向 `1<<25` 权限申请）、4914（下架）、4915（封禁）。
- 可重试失败的可见性：凭证错误、`/gateway` 获取失败、拨号失败、Hello 异常、
  Resume/Identify 发送失败，都把原因写入 `last_error` 并保持 `connecting`——
  退避前**不清空**该字段。否则「机器人不存在 / 密钥错误」这类最常见的配置错误
  在控制台只表现为永远「连接中」，运维只能翻服务器日志。
- 事件：只处理 `GROUP_ADD_ROBOT`（`group_openid` / `op_member_openid` / `timestamp`，
  按 `group_openid` upsert 入 `qq_discovered_groups`）；其余事件收下即丢（debug 日志）。
- 已知限制：事件落库在 WS 读循环内**同步**执行。若 DB 慢查询持续超过 `heartbeat_interval`，
  会推迟 ACK 消费并被判为心跳超时，触发一次多余重连（Resume 补发事件，不丢数据）。
  入群事件频率极低（日均个位数），故当前不做队列化；事件量上升时应改为异步入队。
  无群列表接口补偿——CP 离线窗口的入群永久丢失；网关断开不影响 `qq` 通道投递。
- 密钥：默认机器人 = 首个启用的 `qq` 通道，`appSecret` 从其 `${ENV}` 引用服务端解析；
  分享/群列表/状态三端点响应永不含 `appSecret`。
- 生命周期：`QQDiscoveryService.Start/Stop`（stopCh 模式，与 `AlertEvaluator` 同类），
  随 CP 启停但不阻塞启动（网关不可达时后台重试）；WSS 库复用 `gorilla/websocket v1.5.3`，零新增依赖。

```
运维点分享二维码 → 手机 QQ 扫码 → 机器人被拉进群
开放平台 →(WSS Dispatch GROUP_ADD_ROBOT) CP QQDiscoveryService → upsert qq_discovered_groups
前端通道表单 → 扫码绑定（q.qq.com 绑定页）→ 自动填充 appId / ${QQ-<appId>} / user_openid → ChannelNotifier.Send 经 HTTP 投递（单聊；群聊路径已下线：平台拒绝群主动消息 40034105）
```

### 6.3 守护进程二进制帧协议

Worker Node 与 daemon wrapper 子进程之间通过二进制帧协议通信。
传输层跨平台：Linux/macOS 用 **Unix Socket**（`<pidDir>/<uuid>.sock`），Windows 用 **Named Pipe**（`\\.\pipe\jianmanager-<uuid>`，基于 `npipe`）。

该 socket 的本机访问方有二：常态由 **Worker Node** 连接（`daemonStrategy`）；CP/Worker 不可用时由 **jmctl 紧急控制台 CLI**（本机运维工具，见 §6.7 / ADR-041）应急直连。二者均仅限本机；浏览器/网络永不直触守护进程 socket（架构不变量）。

```
帧结构 (8 字节头 + 可变载荷):
┌─────────┬──────┬──────┬───────────┬───────────────────┐
│ Channel │ Type │Flags │  Length   │     Payload       │
│  2 B    │ 1 B  │ 1 B  │   4 B    │   0 ~ 4 MB        │
└─────────┴──────┴──────┴───────────┴───────────────────┘

Channel: STDIN(0) STDOUT(1) STDERR(2) CONTROL(3)
Type:    DATA(0x01) COMMAND(0x02) RESPONSE(0x03) HEARTBEAT(0x04)
Flags:   bit0=compressed(zlib)
```

#### daemon wrapper 生命周期（ADR-003）

- **进程隔离**：Worker spawn 独立 wrapper 子进程（复用 worker 二进制的 `daemon` 子命令，配置经 `JM_DAEMON_WRAPPER_CONFIG` 环境变量传递），wrapper 通过 `SysProcAttr{Setsid}`（unix）/ `CREATE_NEW_PROCESS_GROUP`（windows）脱离 Worker 进程组。Worker 退出/重启时 wrapper 继续运行。
- **角色**：wrapper 作为 Java 游戏服进程的父进程，负责启动/指数退避重启 Java、监听 socket、与 Worker 双向帧通信、维护 PID 文件。
- **stdio 转发**：Java 的 stdout/stderr 由 wrapper 编码为 `ChannelStdout/Stderr` 帧发给 Worker，Worker 的 `daemonStrategy.readLoop` 解码后桥接到 `onOutput`（→ WebSocket 终端）；Worker 下发的 stdin/控制命令通过 `ChannelStdin/Control` 帧发给 wrapper。
- **控制命令**（`ChannelControl` + payload 文本）：`stop`（优雅停止）、`kill`（强制）、`ping`（心跳，回 `pong`）。
- **优雅停止命令按角色派生**：收到 `stop` 控制帧后，wrapper 向进程 stdin 写「关服命令」——MC 后端用 `stop`、代理（BungeeCord/Waterfall/Velocity）用 `end`（代理不认 `stop`，误发会挂到超时才强杀）。该命令由 CP 按实例角色派生、经 `CreateInstance` 的 `stop_command` 字段下发并烤进 `WrapperConfig`；为空时回退 `stop`。超时（`JIANMANAGER_GRACEFUL_STOP_TIMEOUT`，默认 30s）仍未退出则强杀兜底。
- **重启前等待上一代退出（预算耗尽即拒绝启动）**：daemon 策略 `Start` 前按 PID 文件等待上一代 wrapper/Java 完全退出（`WaitForPriorExit`），避免快速 stop→start 时旧进程仍占监听端口/socket 导致新进程端口冲突崩溃（`exit status 1`）。等待预算 = 优雅停止超时（默认 30s，平台设置 `graceful_stop.timeout` 随启动下发的生效值，见上条）+ 收尾余量 10s，下限 15s；`JIANMANAGER_START_WAIT_PRIOR_EXIT_TIMEOUT` 优先覆盖（供测试/集成缩短）。**预算耗尽而上一代仍存活时返回 `ErrPriorExitTimeout` 并拒绝启动**——`Stop` 只下发停止帧、不等进程退出，而强杀兜底（默认 30s）长于旧实现的固定上限 15s，此时"仍继续启动"会让第二个 wrapper/Java 与仍在关服的旧进程并存：新进程抢端口秒崩、旧进程继续用旧配置跑满兜底时长，而 `Manager.Restart` 已返回成功（实例 153 / `beacon-main` 真机实证：`等待上一代进程退出超时，仍继续启动 wrapperAlive=true javaAlive=true` 后 4 次 `exitCode=1`，旧 wrapper 30s 后才退出）。现在改为显式失败，由 `startLocked` 置 CRASHED 并透出原因——宁可保留仍在服务的旧进程并报失败，也不新旧并存。CP 侧配套：重启委托的 RPC 超时按生效优雅停止超时放大（≤30s 基线 + 60s 余量，单实例与批量路径同源），避免长关服实例在链路中途被判超时并误标 CRASHED。
- **PID 文件与 socket 的归属清理**：wrapper 退出时只清理**仍指向自己**的 PID 记录与对应 socket 文件——wrapper 与实例不是一对一（快速 stop→start 会换新 wrapper，旧 wrapper 可能晚于新 wrapper 才退出），无条件清理会把新 wrapper 刚写入的记录与它正在监听的 socket 一并抹掉，使新实例既无法被 PID 文件发现（等待逻辑会误判「上一代已清理」）也无法按路径拨通。
- **启动前的 socket 纵深防御**：上一段的等待只以 PID 文件为依据，而记录可能缺失/损坏（旧 wrapper 被强杀未及清理、记录被误删）；daemon 策略 spawn 新 wrapper 前再按 socket 实探一次（连续两次可拨通才判真，避开上一代收尾的瞬时窗口），能拨通即拒绝启动——宁可本次失败，也不允许两个 wrapper 并存抢同一实例。
- **自动重启前的归属校验**：wrapper 在 Java 退出后决定是否自动重启前，先确认 PID 记录仍指向自己；已被新 wrapper 接管即放弃重启并收摊（脱离控制的旧 wrapper 再拉起 Java 只会造出平台无法寻址的第二个进程——真机现象：手动 stop 之后 daemon 又把进程自动拉起过一次）。
- **停止先禁用自动重启**：`Stop` 在 stop 控制帧之前先下发 `disable_restart`。wrapper 的自动重启判定基于启动期快照的 `AutoRestart` 与粘性开关，若不禁用，Java 先于 stop 生效而退出时它仍会按策略把 Java 拉起来。禁用是粘性的、但只作用于当前 wrapper：下次启动会 spawn 全新 wrapper（`autoRestartOff` 默认 false），不污染后续运行。
- **失败原因不被心跳抹平（`status_reason_source`）**：`instances.status_reason` 双语义混用——既是 CP 写入的生命周期失败原因（「重启前同步最新启动规格失败，已取消重启」等），又是健康巡检降级信号。心跳同步只可清空/覆盖**自己写的**原因：心跳写原因时标记来源为 `worker`、清空时附加同条件，CP 写原因时把来源复位为空串。健康墙的 degraded 统计按同一口径只计入来源为 `worker` 的行，避免「RUNNING + CP 失败原因」被算成假死降级。与之配套：`spawnDelegate` 在控制面进入关闭流程时返回 false，start/stop/restart/kill 据此**明确报错**（旧实现丢弃该返回值并 `return nil`，调用方拿到「成功」而 Worker 侧一步未执行、实例停在过渡态）。
- **强制终止杀整树**：`daemonStrategy.Kill`（重启/强制终止路径）除发 `kill` 控制帧外，兜底用 `taskkill /T` 终止 wrapper→cmd→Java 整棵进程树；不可只杀 wrapper PID，否则 Windows 上 Java 孤儿化继续占监听端口，紧接的 `Start` 会因端口被占而 `BindException` 崩溃。
- **PID 文件恢复**：wrapper 写 `<pidDir>/<uuid>.pid`（JSON：wrapper pid、java pid、socket 地址、instance uuid）。Worker 启动时 `Manager.RecoverDaemonInstances` 扫描 PID 文件，wrapper pid 存活则 reconnect socket 恢复管理。**两阶段**（2026-11-03 可用性修复）：同步只做「快速首拨」（每条记录拨一次，可达者当场登记），首拨失败者转**后台**按 `recover.retry_backoff`（默认 1s/2s/4s/8s/16s/32s/64s ≈127s）继续有界重试——等待不再阻塞启动主流程，运行期孤儿扫描器因而不会被重试拖到 127s 后才启用。wrapper 存活但 reconnect 拨号失败时（FR-325 / ADR-093）：重试耗尽但 wrapper 仍存活**只告警 + 落审计、保留 PID 文件、不杀**（`alive_unreachable`）；wrapper 已死、仅剩 Java 时才进入孤儿处置，且**任何强杀前**必须通过 `verifyProcessOwnership` 归属复核，复核不过同样只告警不杀。启动路径本身不杀任何进程（FR-471）——强杀能力仅在显式 `orphan_scan.dispose_policy=auto` 的周期扫描中，且须过同一复核。**`orphan_scan.auto_adopt=false` 时处置同样降级**（组合风险修复）：开关关闭使未纳管进程对不被收养，因而也不在受管集合中，会被运行期扫描的 direct 相判为无主进程；此时若 `dispose_policy=auto` 照旧 `killTree`，等于用处置策略绕过运维「这些进程我来管」的明示意图。故本轮由第 0 相发现的未纳管活进程对（PID 或工作目录双口径命中）在 auto 档一律降级为 warn：只落 WARN + `orphan.scan_dispose_blocked`（`reason=auto_adopt_disabled`、`effectivePolicy=warn`、success=false），不处置；已纳管实例与 `auto_adopt=true` 的行为完全不变。详见 `docs/specs/auto-adopt-orphans/spec.md` §2.5。
- **wrapper 已死而 Java 仍活时同样按孤儿处置（FR-436）**：wrapper 是 Java 的唯一受管入口，它一死就再没人能 stop 那个 Java（socket 随之消失、reconnect 无从谈起）。旧逻辑见到 wrapper 不存活便直接删 PID 文件——活着的 Java 从此不可发现：继续占服务端口与 Paper `session.lock`，面板却因实例已从注册表消失而显示 STOPPED，实例再也起不来（真机事故：控制面重启后 63 个实例集体失联，日志可见「daemon wrapper 已不存活，清理残留」却对应着仍在监听的 Java）。现先看 Java 是否还活，活则复用 FR-325 同源的强杀链路；wrapper 确已消失时跳过对它的杀树与存活复核——避免对已死 PID 刷无意义告警、且其 PGID 可能已被系统复用而误杀无关进程。
- **优雅退出**：daemon 模式下 `Manager.StopAll` 只断开与 wrapper 的连接，不杀游戏服（direct 模式才终止进程）。
- **Worker 重启后 wrapper 存活（FR-341，落地 ADR-003 承诺）**：daemon wrapper 须在 Worker 升级/崩溃/`systemctl restart` 后存活、由恢复的 Worker 经 socket 重连接管（即上条「PID 文件恢复」的 reconnect 分支，而非「清理残留」）。真机验证曾因三处叠加缺陷 wrapper 全被杀、只命中「清理残留」，已各个击破：① wrapper 的 stdout/stderr 是父 Worker 建立的 OS 管道，Worker 死后写 fd 1/2 触发 SIGPIPE、被 Go 运行时对标准流的默认动作终止——wrapper 启动即 `signal.Ignore(SIGPIPE)`（Unix，见 `daemon.IgnoreBrokenPipe`；Windows 无此语义为空操作），改为 EPIPE 丢弃不崩；② systemd worker 单元默认 `KillMode=control-group` 会连坐 SIGKILL cgroup 内经 setsid 脱离的 wrapper——单元改 `KillMode=process`（`install-worker.sh` + CP 内嵌副本，仅向主进程发信号，`install_scripts_test.go` 守护）；③ Worker 收到 SIGTERM 时先在 5 秒上限内关闭本地 WS 服务，再停止本地管理器；不再存在入站 gRPC server 的优雅停止等待。删除运行中实例仍强杀两棵进程树（上条 FR-310），与「重启存活」正交。
- **运行期 cgroup 边界（FR-500、FR-617）** Linux systemd 服务下，daemon 实例使用 Worker 单元同级的 `jianmanager-daemons/<uuid>`。有硬限时 Worker 先准备空叶组并用 `CLONE_INTO_CGROUP` 在该组创建 wrapper，失败即拒绝。只有显式关闭内存守卫且没有硬限时才沿用自迁失败仅告警的兼容行为。接管旧进程保留既有迁移与归属检查。旧实例缺少本代预算和可用的启动规格时，节点在管理器锁外复核进程记录、控制连接、同代进程归属和专属叶组硬限。只有核验成功才按该上界计算剩余增长量。Worker 关闭仍只断开连接，显式停止、删除按既有进程组和 PID 语义处理。首次建连延迟时，Worker 在快速连接窗口后复用接管重试间隔，核对运行代号、实例、wrapper PID、控制地址和可用的工作目录信息，不进入孤儿处置流程。见 [进程隔离](adr/097-daemon-cgroup-isolation.md) 和 [内存准入](adr/122-daemon-memory-admission.md)。

direct 启动的进程按代记录退出信号。停止或重启须等待进程退出和输出流收尾。Java 实例优先通过控制台发送配置的停止命令。Unix 下启动时建立独立进程组，超时后按组终止。未确认退出时保留实例句柄，禁止直接删除工作目录。Linux 进程排行使用内核 comm，读取失败时跳过该进程。

#### docker 容器化实例生命周期（ADR-019，FR-078）

- **管理方式**：`dockerStrategy`（`process/docker.go`）作为 `IProcessCommand` 第三种实现，Worker 经本机 Docker Engine API（`github.com/moby/moby/client`，`FromEnv` 自动发现守护进程）管理容器，不叠 daemon wrapper（隔离由 Docker 守护进程提供）。CP 不直连 Docker，所有容器/镜像操作经 gRPC 委托 Worker。
- **容器模型**：一个实例 ⇄ 一个容器，命名 `jianmanager-<uuid>`；`tty=false` + 三路 attach（stdin/stdout/stderr）。`Start` 前若本地缺镜像则 `ImagePull` 拉取，随后 `ContainerCreate`→`ContainerAttach`→`ContainerStart`。
- **工作目录/端口**：系统分配的实例工作目录（ADR-010 数据根的宿主绝对路径）bind-mount 到容器 `/data`，使文件/备份/配置走同一套宿主路径；端口经 `PortBindings` 把容器内端口（MC 约定 25565）发布到宿主端口（FR-032 端口池分配），不引入新网络面。
- **资源限额（FR-079）**：CP 在实例模型/API 中持久化 `cpuLimit`（核数）、`memLimitMb`、`diskLimitMb`，创建/编辑时 `0`、负值或留空均归一化为无显式上限；启动下发经 `CreateInstance` proto 传给 Worker。这些字段不参与 daemon 的预算和硬限。Worker `dockerStrategy` 只把 CPU / 内存写进真实 Docker `HostConfig.NanoCPUs` / `HostConfig.Memory`，Docker stats 优先按容器 cgroup 口径回报 CPU% / 内存实际值 / 内存上限。磁盘限额在当前 bind-mount 工作目录模型下无法可靠强制，故仅持久化与前端展示，不向 `HostConfig.StorageOpt` 假装注入。
- **stdio**：容器多路复用输出经 `stdcopy.StdCopy` 解复用为 stdout/stderr 路由到 `onOutput`（→ WS 终端 + 日志采集 FR-049）；终端输入与优雅停止命令经 attach 连接写入容器 stdin。
- **状态机/重启**：容器退出由 `ContainerWait` 异步监听，非正常退出回写 CRASHED 并触发指数退避重启（与 direct 策略一致，统一在 Manager 层记账）。`Stop` 先经 stdin 下发停止命令再 `ContainerStop`（宽限期后 SIGKILL）；`Kill` 用 `ContainerKill`+`ContainerRemove` 确保端口/卷彻底释放。
- **JDK**：docker 模式不注入宿主 JDK（JAVA_HOME/PATH），JDK 随镜像提供（ADR-008 的 JDK 注入对 docker 不适用）。

独立的安全停服控制帧 `safe_stop <进程代次> <操作号> <有效期毫秒>` 只适用于提供 `java_run_id` 的后端。守护进程核对代次、运行态、输入通道与截止时间，退出成功后写入 `safe_stop_id`。两个字段均为可选的非凭据 UUID。

### 6.4 Bot Worker gRPC

Worker 直接 spawn Go mcbot，通过本机 Unix domain socket 上的 gRPC 通信。契约为 `proto/botworker.proto` 的 BotWorkerService。每个分片拥有独立的 worker epoch、世代和 socket，流断开后按既有退出路径恢复。stdout/stderr 仅用于诊断日志，Fleet ownership、场景信封、动作账本与容量收敛保持不变。

`StreamEvents` 首包为就绪事件，后续传递心跳、状态、动作与错误。创建、停止、动作信号和快照查询走独立的一元 RPC，Worker 在进程内关联回执并清理超时请求。创建准入不代表连接成功，`GetFleetSnapshot` 的结果由一元 RPC 返回。信号与动作使用会话、Bot、代次、动作、步骤和关联令牌匹配，避免迟到事件推进错误的动作。

每次启动都会递增本片的进程代次。拨号超时只约束建流，事件流随子进程存活。启动失败时先收回本次子进程，再允许下一次启动。快照失败保留原缓存，只有有效的完整快照可以替换它。

Worker 按来源分片校验事件和 Fleet 归属。节点容量对外报告分片代次的最大值，进程内订阅和幂等缓存使用代次之和感知任一分片重启。旧进程的迟到事件不能覆盖当前状态，也不能关闭新订阅。

同一分片的订阅可跨进程重启复用。退出时只淘汰该代及更早的普通状态与心跳，后续代次继续投递，动作回执仍可靠传递。

创建、停止和命令计划按 Bot 归属路由。仅重放已获准入的配置。传输结果未知时保持原路由，避免重试时在另一片重复创建。在线与连接中的 Bot 均占用容量，批次内只为新增占用预留名额。子进程退出会清空 runtime/容量缓存、关闭就绪信号并让 `StreamBotFleetEvents` 以 unavailable 退出，后续 Fleet RPC 懒重拉新 child。Worker gRPC 层另维护按 Bot、worker epoch 与 child generation 绑定的 Fleet ownership 账本：Fleet Apply 与 legacy Create/Delete 串行，ownership 存在时旧接口不得越过 Fleet 修改；停止逐项 accepted 或 already-stopped 后才释放，子进程世代变化时旧 ownership 与幂等缓存失效，相同 idempotencyKey 必须在新 child 重新下发。普通 legacy Bot 与 Fleet Bot 因此在同一进程内隔离，旧 `StreamBotEvents` 不承担 Fleet 生命周期收敛。

Bot 场景保持 **Control Plane 单点解析**（FR-274/352/404）：新会话的 `scenario` 可提交 Scenario V2 JSON 对象或 YAML/JSON 字符串，两种输入都解析为显式 Go DTO、走同一 validator，并冻结为规范 JSON `ScenarioSnapshot`。MCP `loadtest_run_create.scenario` 将结构化对象原样交给同一创建链路，不另设解析或授权旁路。CP 按 seed 与稳定 Bot ordinal 确定性分配 cohort，把单 Bot `{seed,botOrdinal,scenario:{key,steps}}` 信封写入 Fleet assignment；Worker Node 只透传规范 JSON。旧 `orchestrationYaml` 与无编排 `behavior` 仍保留，CP 尽力转换为单 cohort V2 snapshot；转换失败时继续走原 `orchestrated`/legacy 行为，不覆盖原 YAML、不破坏既有会话。完整 Scenario V2 字段与动作语义见 [FR-352 规格](specs/bot-scenario-engine/spec.md)，跨节点执行边界见 [ADR-074](adr/074-bot-distributed-load.md)。

#### 6.4.1 分布式压测预检与执行（FR-351 / ADR-074）

- `GET /api/v1/bots/load-nodes?instanceId=` 返回目标实例权限作用域内的发压节点容量摘要；CP 的 `BotLoadCapacityDirectory` 并发聚合 Worker `GetBotCapacity`，单节点超时 3 秒、并发上限 16、缓存最长 15 秒，并合并 DB 中未完成批次占用与 CP 进程内 60 秒软预留。软预留是派生状态，CP 重启可丢失，**不写数据库**。
- `POST /api/v1/bots/stress-sessions/:id/preflight` 按可选执行节点和每节点连接速率生成确定性轮转分片；单批 ≤50，容量不足仍返回 200 且 `ready=false`。ready 时服务端持久化 allocation plan，签发短期 `planToken`，客户端不回传或修改计划正文。
- `POST .../:id/start` 校验 planToken、容量世代和即时节点可用性，在单事务中创建/恢复 `bot_load_batches` 与 Bot desired 记录；事务提交后才异步 dispatch，HTTP 返回 202，不等待 accepted 或 connected。各批独立回写，单节点失败不回滚其他成功批次，也不会把未获准入回执的 Bot 计为 accepted；`connected_count` 只随可信 Fleet runtime 的 connected 进入/退出原子增减，并在完整 baseline 后按 Bot 真状态重算。
- 新会话订阅的第一帧只接收已观测成员，避免与首次派发重复创建。恢复订阅仍按快照补建缺失成员。单体 Bot 超过 10 秒未刷新判过期，批次成员使用 25 秒以容纳 10 秒的上报周期，明确的离线事件立即生效。批次在线计数随状态在同一事务中更新，详情与报告按同一组成员汇总。
- FR-399 的 `BotLoadMetricSampler` 每 5 秒以 `bot_load_batches` 确定本会话执行节点，写入 executor 与 `targetLegacy.targetResource` 资源样本；容量目录只提供当次 Worker 读取，历史曲线只以样本表为真源。资源未知统一写 JSON `null` 与 `unavailable` 原因。终态报告按阶段跳过前三帧、以第 4 帧为 baseline，分别给出实测峰值和 25% 安全余量建议。目标 SSH 主机为 64 GiB 时，报告要求保留 8 GiB 系统内存；不满足该约束、500 connected Bot、10 个实际执行节点或既有 verdict 时，只能声明最大稳定实测规模。
- 压测目标为代理时，`GetInstanceResourceSnapshot` 按需设置 `include_proxy_players`。Worker 在锁外用一秒总预算读取登记端口，采集期间实例或端口变化则丢弃结果。每轮同一代理只采一次。新节点缺测仅可回退到最近 5 秒内的心跳，旧节点沿用原时效，保留实际采集时间。普通 `GetInstanceMetrics` 另以可选字段 `direct_online_players` 传递本次直探值，不改变默认来源优先级。
- `POST .../:id/stop` 先持久化 stopped desired generation，再按实际执行节点分组、每 50 条异步停止并返回 202。响应与逐项 accepted 都只表示停止意图/命令已接受，不伪造 Bot runtime `stopped`；会话保持 `waiting_runtime`，直到 `StreamBotFleetEvents` 的 stopped/not-found 事件或完整 baseline 缺失项收敛确认真实退出，才将批次/会话标为 stopped。RPC 拒绝或归真失败保留错误态和可诊断原因，不伪报完成。
- 旧 V1 会话仅在 count≤50、仍是旧字段形态且目标节点即时容量足够时，允许空 body start 由服务端内部生成单节点计划；旧配置可继续显式使用 `auth=offline`。只要出现 scenario/loadProfile/cohorts/executor pool 等 V2 专属字段，就不再属于 V1 兼容形态，缺 `planToken` 返回容量计划已变化并要求重新预检。

#### 6.4.2 场景执行、屏障与动作信号（FR-352）

- **Bot Worker 执行器**：每个 Bot 至多一个 `ScenarioRunner`，由 FleetController 的单一集中 scheduler 与旧行为共同驱动，不为每 Bot 创建无界 interval。Runner 统一持有当前 step/attempt/deadline/cancel token/锁定实体，切步前 dispose 旧动作并清理 pathfinder goal 与 timer；终态只上报一次 `action-event`。
- **动作能力**：Runner 已实现 `wait_spawn`、`roam_in_area`、`send_command`、`wait_probe_event`、`barrier`、`move_to_and_wait`、`find_entity`、`attack_until`、`wait`、`respawn_and_rejoin`；原生 mcbot 运行时额外支持 `bot_op`（原版操作统一入口）与可选背包/窗口状态摘要。漫游目标由 seed+botOrdinal+stepId 确定性生成；移动需在半径内稳定后才推进；`attack_until` 支持锁敌、追击、节奏、确定性随机重选、`searchArea` 搜敌，以及死亡后的单次 `respawn()`→新 spawn 恢复。`minClientAttackAttempts` 只记录本地攻击调用活跃度，不替代可信 damage/kill/窗口断言，也不作为服务端伤害证据。真实移动、寻路与服务端伤害证据仍须真机验证。
- **动作结果口径**：复用 §6.1 已定义的 `ActionResultService` 账本，不另建平行事件流；终态错误码冻结为 `CONNECT_TIMEOUT`、`CONNECT_ENDED`、`PATHFINDER_UNAVAILABLE`、`PATH_NOT_FOUND`、`MOVE_TIMEOUT`、`TARGET_NOT_FOUND`、`ATTACK_ASSERTION_UNMET`、`ATTACK_ACTIVITY_UNMET`、`RESPAWN_LIMIT_EXCEEDED`、`PROBE_EVENT_TIMEOUT`、`BARRIER_TIMEOUT`、`ACTION_CANCELLED`、`ACTION_INTERNAL_ERROR`。`GET /api/v1/bots/stress-sessions/:id/actions` 只读投影该账本，支持 `botUuid`/`stepId`/`status` 分页过滤，`result` 仅透传合法回执原文。
- **屏障协调**：`BarrierCoordinator` 以 `runUuid+stageIndex+cohortKey+barrierKey+round` 为内存作用域，跨进程映射 proto `session_uuid`；数字 runId 仅用于数据库/API 引用。首次进入同时冻结 Bot UUID/current desired generation 与唯一 absolute deadline；后续 Bot 即使因不同到达时刻上报不同本地 deadline，也不能改变该 scope 的截止时间。到达按 Bot+generation 幂等，支持 all/count/percent（百分比向上取整）。正常达阈值时 `releaseAtUnixMs` 始终不晚于冻结 deadline；动态 lead 为 `min(1s, timeoutBudget/4, remaining)`，剩余时间小于冻结 lead 时立即释放，且预调度旧回执不能确认新的立即 releaseAt。
- **信号路由**：`ActionSignalRouter` 只路由仍为 running 且 run/Bot/actionRunId/correlationToken/generation 完整匹配的动作；等待动作与 Bot executor/generation 通过每 500 项一次的批量 JOIN 查询解析，禁止逐 Bot preload。按当前 `ExecutorNodeID`（为空回退目标实例节点）分组后，节点间最多 16 路并发、节点内每 100 项串行分块；一个节点 3 秒超时不会阻止其他节点立即收到，receipt 始终按原输入 index 返回。Worker 的 accepted/skipped/error 逐项保留；节点调用失败、缺失回执和单项错误均标为可重试，重试复用稳定 signalId。HTTP `POST .../signals` 以 `botUuid`+`stepId` 定位 running 动作后复用同一路由器，等待动作不存在返回 404。
- `barrier-arrived` 使用既有 `BotActionEvent.result_json` 承载 stage/cohort/barrier/round/release/deadline，不修改 proto。达到阈值后发 `barrier-release`（`round+releaseAtUnixMs`）；`release-arrived` 在冻结 deadline 前按动态 lead 预投递、统一以 deadline 释放，Runner 在同毫秒先执行已接收的屏障动作再裁决 timeout。`fail` 同样提前投递内部字符串信号 `barrier-fail`（`round+failAtUnixMs`，不改 proto），Bot Worker 到冻结 deadline 产出 `timed_out/BARRIER_TIMEOUT`；deadline 后慢到达同一已超时 scope 的 Bot 会立即收到同一关联失败信号，不再等待自己的本地 timeout。仅 accepted 或无错误 skipped 才从 pending delivery 移除；重复、迟到、重连和终态后重放均幂等。
- 内置纯数据预设 `tower-defense-core-v1` 生成 20% lobby（wait_spawn→roam observation）与 80% combat（wait_spawn→send_command→room_joined→barrier→game_started→move+area probe→attack observation）Scenario V2。固定随机种子、`RoomKey`、带 `{{roomKey}}` 与 `{{correlationToken}}` 的进房命令、主城/战斗坐标与半径、区域标识、怪物类型和锁敌半径均须由调用方参数提供；构建期校验 RoomKey 后只烘焙 `{{roomKey}}`，运行期关联占位符继续保留。通用 Scenario V2 没有 roomKey 值来源，提交未绑定 `{{roomKey}}` 会在 CP 创建期按叶子 path 拒绝，而不是拖到 mcbot 执行时报内部错误。

ServerProbe 仍只与目标实例**本机 Worker**通信（`/metrics` 回环抓取 + `/ws/plugin-bridge` 反向连接），不因 Bot 在其他 Worker 执行而跨节点直连；浏览器仍只访问 Control Plane。真实 ServerProbe 场景事件与塔防插件适配不属于取代 FR-353 的 FR-358，未来如需接入必须作为独立可选适配器，不改变 ADR-075 的通用命令成功语义。FR-352 当前只完成 fake/自动化关联验证，不宣称真 MC、真实 pathfinder 或 500 Bot 场景通过。

### 6.5 客户端 OTA 公网分发端点（玩家 updater ↔ Control Plane，FR-087 / ADR-022/023）

Control Plane 新增一类**面向玩家公网**的 HTTP 分发端点（客户端 OTA 更新器拉取，非浏览器）：

- **消费端点（玩家，`X-Client-Key` 拉取密钥鉴权）**：`GET /client-channels/:id/manifest`（latest manifest，FR-256 起去签名不再验签，见 [ADR-054](../adr/054-updater-arch-simplification.md)，ETag/304）、`GET /client-channels/:id/updater-core`（楔子拉取 core 版本信息，FR-259）、`GET /client-artifacts/:sha256`（client-file 制品内容寻址下载，`http.ServeContent` 支持 Range/206）、`POST /client-channels/:id/telemetry/heartbeat`（FR-265 启动心跳，写运行态不写更新结果）。挂公网 `api` 组（仅限流、无 JWT）。
- **发布端点（运营，JWT 平台管理员，与 FR-086 频道管理同组）**：`POST /client-channels/:id/files`（上传制品入 FR-045 制品库 type=client-file）、大文件分块上传 `POST/PUT/DELETE /client-channels/:id/uploads/...`（FR-251，init→chunk→complete→abort，喂同一 CAS）、上传增效 `POST /client-channels/:id/files/precheck` + `POST /client-channels/:id/files/batch`（FR-346，批量 sha256 秒传预查命中免传 + ≤8 MiB 小文件聚合上传，落同一 CAS；上限 500 hash/次、200 文件且总量 ≤32 MiB/批）、`POST /client-channels/:id/versions`（发布版本、单调递增、切 latest 指针）、`POST /client-channels/:id/updater-core/versions`（手动上传 updater-core.jar hotfix，归档为 client-updater-core，可立即选为频道 core）。

**发布编排前端流程（`ClientPublishPage`，FR-191 独立路由页 → FR-250 延迟批量上传 → FR-346 上传增效）**：选文件/拖拽（散文件 + **文件夹** `webkitGetAsEntry` 递归保相对路径 + zip 前端 fflate 解包 + `webkitdirectory` 选择器）后文件以浏览器内 `File` **本地暂存**（草稿仅 File + name/size/相对 path，**无 sha256**）；文件树/路径/sync/platform 编排、删除全在本地零网络；点「发布」才调用 `lib/efficientUpload.ts`：本地 name+size 去重 → 安全上下文（HTTPS/localhost）下用 WebCrypto 串行计算 ≤256 MiB 文件的原始内容 sha256，普通 HTTP 无 WebCrypto 时仅对 ≤8 MiB 聚合小文件使用无依赖 JS SHA-256、较大文件直接分块 → hash 按 ≤500 项分批预查（命中免传；预查失败降级为 miss，不阻断发布）→ miss 中 ≤8 MiB 且有 hash 的文件按 ≤200 个且总量 ≤32 MiB 贪心装箱走聚合端点，较大或未 hash 文件走 FR-251 `uploadFileChunked`（有 hash 时 complete 携 `expectedSha256`）→ 聚合批与分块任务共用并发 4 的任务池，进度单调、不 NaN、支持取消，失败停批并保留草稿可重试 → 得各 sha256/md5/size 组 `ManifestFile[]` → `POST .../versions`。**选文件/拖拽/发布前删除的文件从不上传**；纯编排逻辑位于 `lib/client-publish-wizard.ts`、`lib/clientUploadPlan.ts` 与 `lib/efficientUpload.ts`。上传 codec=none（本期不压缩）。

**鉴权与信任分层（ADR-022/023；信任模型见 [ADR-054](../adr/054-updater-arch-simplification.md)）**：拉取密钥**半公开**（随整包分发必泄露），仅作鉴权路由 + 吊销、**不作内容可信依据**；内容可信靠 **HTTPS + 拉取密钥鉴权 + sha256 完整性校验**（FR-256 起去掉 manifest Ed25519 验签——私钥在服务器上验签形同虚设，推翻 ADR-022/053）。消费端点与运营浏览器 JWT 入口、发布端点**物理隔离**；L7 防护（限流以 IP 为主）见 ADR-023。manifest 格式见 `docs/specs/client-distribution/contract.md`。**拉取密钥可查看 / 永久使用（FR-192/ADR-044）**：拉取密钥**发出后永久使用**（随整合包分发、所有后续更新都依赖它）。鉴权仍只用 `key_hash` 比对，另存 AES-256-GCM 可逆加密副本 `key_enc`（主密钥 env 注入优先，未配则自动生成并持久化，失败时降级为不可查看但不阻断鉴权），平台管理员经 `GET .../keys/:keyId/reveal`（+ 审计 `client_key.reveal`）查看明文。运营操作面：创建可填自定义值（留空自动生成），`PUT .../keys/:keyId` 改值/名称（改值重算 `key_hash` + 重写 `key_enc`，审计 `client_key.update`）；**不提供轮换**（换 key 会使已分发客户端断更，与永久使用矛盾）；吊销保留并强警告。可查看与拉取密钥「半公开、非信任根」的真实信任级一致。

**L7 应用层防护（FR-096 + FR-264，见 ADR-023）**：消费端点（manifest / updater-core / 制品 / security hello）与运营浏览器 JWT 入口隔离，并叠加两层防护。Gin 未配置受控反向代理时显式不信任转发头，IP 策略、审计与限流只使用直连地址；如部署在反向代理后，必须显式配置受控代理 CIDR。第一层 `ClientDistGuard` 提供 IP 黑白名单（`client_ip_rules`，deny 优先、有 allow 即白名单模式）、per-IP 令牌桶限流与全局并发信号量，命中拒 403/429；限流桶数量有上限，单个 IP 不能占满全局并发槽，内存计数器经 `GET /client-dist/protection-stats` 可观测。第二层 `ClientDistSecurityService` 提供单节点源站安全防护：IP 临时封禁（`client_protection_actions`，`status=active|expired|canceled`，命中先于密钥校验返回 `IP_TEMP_BLOCKED` + `Retry-After`）、per-key / per-channel 限速、制品下载并发与字节配额、key 状态机（`normal / observe / throttled / suspended / revoked`）、频道保护模式（只能降速 / 降级，不封禁频道）和制品授权收紧（只能拉所属频道 latest/回滚窗口/选定 updater-core 引用的 sha，越权返回 `ARTIFACT_NOT_ALLOWED`）。Range 下载仍由 `http.ServeContent` 支持 206，但拒绝 multi-range，小 Range 会进入风险事件。缓存即防护（ETag/304 + 内容寻址强缓存，CDN 前置）。**L3/L4 容量型 DDoS 靠 CDN/Anycast/云清洗，不在 JM**。

**启动安全画像与客户端分发安全（FR-264）**：updater-core 启动早期调用 `POST /client-security/hello`，body 上报 `playerName`（来自 `jm-updater.json`，承认可伪造，仅作粗略参考）、`machineId`、`installId`、频道、core/wedge/manifest 版本与 OS/Java/launcher/locale/timezone/memoryTier 等粗粒度环境特征。CP 写入 `client_security_hellos` 明细，并按 `(channel_id, machine_id, install_id)` upsert `client_security_profiles`；非法玩家名等写 `client_security_risk_events`。后续遥测与心跳不强制携带 `X-Player-Name`，只需稳定标识 `X-Machine-Id` + `X-Install-Id` + 拉取密钥，CP 写入 `client_telemetry` / `client_runtime_states` 时优先兼容 header，缺省从最新安全画像反查玩家名。管理台独立 `/client-dist-security` 页面命名为「客户端分发安全」，不触碰发布页，消费 `/client-dist/security/*` 聚合端点展示安全总览、异常请求、全量日志详情、客户端画像、IP/玩家剖析、封禁与降级管理、安全分组；隐私告知不再作为独立 Tab 展示。

### 6.6 客户端 OTA 更新器（玩家侧两件套纯 JVM jar，`client-updater/`，FR-089/090/091 / ADR-021）

启动器经 `-javaagent:wedge.jar=<gameDir>` 注入。**楔子（wedge，Java 8，~30KB 稳定件随基础包分发，代码冻结见 [ADR-054](../adr/054-updater-arch-simplification.md) §4）** premain 自定位、读同目录 `jm-updater.json`、**gradle-wrapper 模式**：只接受 API 根 `endpoint`（如 `/api/v1`），据 `endpoint + channel` 自动拼接 updater-core 端点并拉取 updater-core jar（JDK 原生 `HttpURLConnection` + `MessageDigest` SHA-256 校验，本地 `.jm-updater/core/` 保留 3 版用于回滚）→ 以独立 `URLClassLoader` **内存加载** selected core（不锁原 jar）→ 反射 `Core.run(ctx)`（入口签名冻结 `Core.run(Map<String,String>)`，ctx 含 `configJson` 原文透传供 core 后续扩展解析不改楔子）→ 同步等待 + 超时，全程 **fail-open**（任何异常都放行游戏）。楔子**永不接触 manifest**。**updater-core（Java 8，兼容低版本游戏 JVM；fat jar 自含 zstd-jni，~2MB 去掉 BouncyCastle）** 拉 manifest（不再验签）→ 文件级 reconcile（增量/减量、托管区/玩家区隔离、**流式下载 + sha256 完整性校验 + HTTP Range 断点续传**，FR-257；FR-098 起本地旧文件 hash 命中时优先应用 manifest 可选 zstd patch，失败回退完整 artifact）→ 端点不可达 **fail-static** 带本地版本放行。HTTP 用 `HttpURLConnection`（Java 8 无 `java.net.http`）。两件套包名 `top.wcpe.mc.jm.updater.{wedge,core}`。

**清理范围 manifest 字段（FR-255，增强 FR-191/088）**：manifest `managedDirs`（托管/自动清理目录）支持嵌套路径串（如 `config/foo`，客户端前缀匹配）；含哨兵 `"*"` 时语义 = **清空整个 gameDir**——删除清单未列的一切，**除**内置玩家区安全清单 `PLAYER_ZONE`（`saves/ screenshots/ logs/ crash-reports/ options.txt` 等纵深防御永不删）+ 运营自定义追加排除 `cleanExclude`（`string[]`，命中前缀永不删，叠加在 `PLAYER_ZONE` 之上）。`cleanExclude` 空则省略（`omitempty`，老 manifest JSON 不变、向后兼容，schemaVersion 维持 1）。删除判定：`isUnderManaged && !isPlayerZone && !isExcluded` 才删。发布页 meta 步提供目录树勾选（由草稿文件派生）+ clean-all 开关 + 自定义排除标签输入；clean-all 发布强制 `DangerConfirm` 二次确认。

**楔子自动拉 core + N-1 回退（FR-258，取代 FR-091 core 自更新；见 [ADR-054](../adr/054-updater-arch-simplification.md) §3）**：整合包只带 ~30KB wedge.jar，首次启动楔子按 API 根 `endpoint` 自动查询 updater-core 端点（CP 返回选定分发信息 `{version,sha256,downloadUrl,size}`；`version` 为频道级递增分发版本，`sha256` 为实际 core jar）→ 下载 core jar → SHA-256 校验 → 存入 `.jm-updater/core/<sha>.jar` 标记 pending；`CoreSelector.select` 状态机据 `<gameDir>/.jm-updater/core/state.properties`（`selected/prev/pending/tried`，wedge↔core 共享格式）跑选择：首次加载 pending=**trial** 并起 **boot-confirm 看门狗**（daemon 存活 `bootConfirmSec` 即建 `pending.confirmed`）；下次启动若 pending 已 tried 且无 confirmed（判定上次崩溃/早退）→ **回退 N-1**（弃 pending、留 selected）；已确认 → **promote**（selected=pending、旧 selected 降 N-1）。本地保留最近 3 个 core jar 超出自动清理最老。**运营面板一键切换选定 core 版本**（FR-259）：CP 归档多版本、运营切「Core 版本」Tab 选定 → 服务端维护频道级递增分发版本；客户端下次启动按 endpoint 自动查询，看到更大的 `version` 后下载目标 `sha256`，因此切回旧归档 jar 回滚也会生效。`failedVersion` 记录某版 trial 失败后不再重试（避免 boot-loop）。运营整体回滚见 FR-088（服务端以更高 version 重发）。

**客户端信任模型：HTTPS + 拉取密钥鉴权（FR-256，见 [ADR-054](../adr/054-updater-arch-simplification.md)，推翻 ADR-022/053）**：FR-256 起去掉 manifest Ed25519 验签——旧方案把签名私钥放在服务器侧，服务器被攻破即可能伪造签名，验签付出的复杂度（BouncyCastle 14MB、密钥管理、配置面）换来的安全保障在实际部署下不成立。信任模型简化为：**拉取密钥鉴权**（防外人乱拉、区分频道、可吊销，ADR-022 决策 1 不变）+ **HTTPS 传输**（防中间人）+ **sha256 完整性校验**（防下载损坏，非信任校验）。`jm-updater.json` 的 `signPublicKey`/`signKeyId` 字段废弃。`GET /client-dist/sign-key` 端点删除（FR-248 面板公钥展示随验签一起作废）。`GET /client-channels/:id/updater-config` 保留但只返回 API 根 `endpoint`（不再含签名公钥，也不再含 `coreEndpoint` 配置字段）。updater-core.jar 从 ~16MB（含 BC）降到 ~2MB。

**updater-core 归档多版本 + 运营面板可选（服务端，FR-259，见 [ADR-054](../adr/054-updater-arch-simplification.md) §3，修订 ADR-045）**：CP 每次 `make embed-client-updater` 时新 core jar 入库归档为 `client-updater-core` 制品类型（多版本不覆盖，归档版本号递增），而非 ADR-045 的「单版本内嵌自动驱动」；平台管理员也可在频道「Core 版本」Tab 手动上传 updater-core.jar hotfix，经 `POST /client-channels/:id/updater-core/versions` 归档为同一制品类型，并可立即选为该频道版本。updater-core.jar 构建时内嵌 `META-INF/jm-updater-core.properties` 与 Manifest 元信息（`version/gitCommit/dirty/buildTime`）；CP 归档时优先读取并写入资产 metadata，Core 版本页展示 `displayVersion` 与 commit/dirty，缺少元信息的紧急 hotfix jar 仍可直接上传。运营经频道详情「Core 版本」Tab 列出归档版本、一键切换频道选定版本（`ClientChannel.SelectedCoreSHA256`），页面同时展示最新归档与当前选定状态。updater-core 查询端点返回频道选定 `sha256` 及 `ClientChannel.SelectedCoreVersion` 分发版本供楔子自动拉取；分发版本与归档版本解耦，回滚旧 `sha256` 时仍递增。manifest `agent.core` 段保留但信息来源改为该查询端点（不再驱动 core 自更新）。`/client-artifacts/:sha256` 端点扩展支持 `client-updater-core` 类型分发 core jar。为避免误删导致楔子拉不到 core，制品库删除会保护内置来源 `client-updater-core` 与任何频道当前选定的 core 归档（返回 `ASSET_IN_USE`）。楔子（wedge）仍内嵌单版本固定（~30KB，代码冻结）。接入指引（FR-107）只读展示内嵌更新器版本。

**机器码身份（FR-092）**：updater 生成稳定、跨平台、不可逆的机器码（多硬件/环境特征组合 SHA-256，首次计算后持久化于 `<userHome>/.jm-updater/machine-id` 保稳定容错），随 manifest/制品请求经 `X-Machine-Id` 携带；CP 在 manifest 拉取时 best-effort 登记入 `client_machines`。**客户端生成、不可信**——仅统计 + 辅助限流，不作信任/授权依据（限流主键为 IP，ADR-023）。

**`.jmpack` 容器（FR-097，已废弃）**：FR-256 起连同验签一起删除——散文件下载更优（见 [ADR-054](../adr/054-updater-arch-simplification.md)）。`JmPack.java` / `JmPackService` / `POST .../pack` 端点均已删。

**遥测（FR-094）**：updater reconcile 后 best-effort `POST /client-telemetry`（拉取密钥 + `X-Machine-Id` + `X-Install-Id`，兼容可选 `X-Player-Name`，**202 不阻塞**）上报结果/版本/环境(os/java/启动器粗粒度)/耗时/bootSuccess；**隐私 opt-out**（`jm-updater.json` `telemetry:false` 关闭），仅环境粗粒度 + 不可逆机器码 + 通过安全画像反查的客户端声明玩家名，不收集敏感数据。CP 落 `client_telemetry`（明细短保留）+ `client_telemetry_daily`（按 result 日聚合），供 FR-095 成功率/回退率。端点挂 FR-096 守卫。

**统计后台（FR-095）**：`GET /client-dist/stats?channelId=&days=`（平台管理员）**只读聚合** FR-093/092 请求数据（不引入新表）——下载量趋势/版本分布（`client_dist_daily`）、请求成功/失败分布、活跃机器码数/来源 IP Top10（`client_dist_events` 近窗）。FR-265 起，频道工作台「统计」Tab 只看分发 HTTP 请求历史统计，不再展示更新成功率、运行版本、平台或滞后分布。

**观测数据底座（FR-217，见 ADR-049；FR-265 修订口径）**：`ClientDistObservabilityService` 后台 goroutine（每 10min，复用 scheduler 式 ticker，同 `MetricService`）**离线**把保留窗内的 `client_dist_events`+`client_telemetry` 卷积为按**频道×小时桶**的快照 `client_dist_snapshots`（幂等 upsert、重算近 48h 完结桶纳延迟明细、单档小时桶留 ≥180d 自清），与玩家热路径的写时聚合（`*_daily`）**解耦**。查询端点 `GET /client-dist/observability`（平台管理员 + 审计）返**跨频道/单频道**时序 + 区间分布聚合 + 汇总率；**machineId 去重口径**：桶内精确计数，跨区间在明细保留窗(14d)内回查明细做精确去重（`activeMachinesExact=true`）、窗外退化为各桶人次求和近似（`false`），不谎报精确独立数。聚合落 CP（架构不变量：Worker 不直连 DB）。

**客户端分发观测四 Tab（FR-265）**：管理台 `/client-dist-monitor` 标题统一为「客户端分发观测」，同页拆 **统计 / 监控 / 日志 / 客户端** 四个 Tab，并建立清晰数据边界：统计 / 监控 / 日志只消费 `client_dist_events` 与 `client_dist_daily`，分别看请求历史统计、近实时健康度和脱敏明细；客户端 Tab 消费 `client_runtime_states` 最新心跳与 `client_telemetry` 更新结果，展示运行版本 / core 版本 / 平台 / 启动器 / 滞后分布与更新结果趋势。启动心跳 `POST /client-channels/:id/telemetry/heartbeat` 只 upsert 运行态，不写 `client_telemetry`，因此不会污染更新成功率；页面文案只称「近 5 分钟启动客户端 / 今日启动客户端」，不承诺真实在线。**（FR-430 起该页并入下方「客户端分发运维」，`/client-dist-monitor` 保留为重定向。）**

**客户端分发信息架构合并（FR-430 / ADR-088）**：客户端分发由**三页收敛为两页**——「客户端分发」（`/client-channels`，作者/发布侧，不变）+「客户端分发运维」（`/client-dist-ops`，观测 + 研判处置合并，7 Tab：总览 / 统计 / 实时监控 / 全量日志 / 机器·客户端 / 画像 / 处置）。原「客户端分发监控」四 Tab 与「客户端分发安全（防护中心）」八 Tab 按语义重组进这 7 个 Tab（`seg` 分档：实时监控 `seg=live|events`、画像 `seg=client|ip|player`、处置 `seg=actions|groups`），能力零丢失。`request` 类日志的两套 UI（监控页加厚请求表 vs 安全页聚合 `request` 类）合并为「全量日志」Tab 双视图：`type=request` 走 `useClientDistEventSearch` + 脱敏详情，`type!=request` 走 `useClientDistSecurityLogs`（服务端聚合 6 类）。旧路由 `/client-dist-security`、`/client-dist-monitor` 保留为**透传 query 的参数翻译重定向**（`ClientDistRedirect` + `normalizeOpsTab`，`<Navigate replace>`），冻结 query 键新增 `type`/`seg`。`/client-channels` 与 `/client-dist-ops` 补 `RequirePlatformAdmin` 路由守卫（旧重定向路由不包）；页面 B 文案全量抽取到新命名空间 `clientDistOps.*`（zh/en）。**后端零改动**，全部端点复用。

**接入指引 + 内嵌更新器 jar（FR-107/259）**：CP 经 `go:embed` 内嵌 wedge.jar（~30KB）+ updater-core.jar（`make embed-client-updater` 注入，CP 启动时自动归档入库供楔子拉取），经平台管理员端点 `GET /client-dist/updater-jars[/:component]` 下载 wedge（管理面 JWT，不用拉取密钥）。管理台频道详情「接入指引」Tab 面向**运营方**一页拿齐：下载 wedge.jar + 该频道**专属可复制** `jm-updater.json`（channel/API 根 endpoint/密钥占位，FR-259 起不再含签名公钥与 coreEndpoint 配置字段；可从频道密钥列表选择一把 revealable 密钥并自动填入明文，复制与下载同源）+ 启动器 `-javaagent:jm-updater\wedge.jar` 参数（相对路径推荐）+ 放置步骤 + 行为说明（fail-static/fail-open/进度窗/与 authlib-injector 共存）。updater-core 不在整合包内——楔子首次启动按 endpoint 自动拼接端点并拉取，运营可在「Core 版本」Tab 切换回滚。纯运营面、不改 OTA 协议/manifest/客户端 jar。

### 6.7 jmctl 本机管理与应急控制台（`apps/jmctl/`）

#### 受管安装和服务（FR-621，[ADR-123](adr/123-jmctl-local-management.md)）

- 轻量版在线安装按正式版本从官方 HTTPS 发行源获取 `manifest.json` 和所选制品，也可读取本地目录。full 单文件直接读取内嵌制品。安装前核对平台、版本、大小与 SHA-256。发行清单描述制品，本机 `install.json` 记录部署和组件归属，二者用途不同。
- 受管安装默认写入当前用户的数据目录，允许指定独立安装根。Windows SCM 和 Linux 系统级或用户级 systemd 分别托管 CP 和各 Worker。程序按版本存放，工作目录、配置和数据根按组件隔离。安装落盘、服务注册、进程启动、管理员初始化和节点接入分别判断。管理员在面板创建，节点身份由 Worker 持久化，反向隧道仍由 Worker 发起。
- 本机管理使用 Windows 命名管道或 Linux Unix 域套接字（`internal/localipc`），不增加 HTTP 端口。Worker 停机按目标和运行代次预检、准备、取消或提交。服务状态无法证明接管完成或负载为空。实机验证范围见[验收矩阵](specs/jmctl-local-management/spec.md#5-验收矩阵)。
- 已有身份的 Worker 在注册重试期间提供受限本机管理。节点就绪同时核对实例接管结果，Bot 状态单独报告。受管 direct 进程在 Linux 以进程组、在 Windows 以 Job 核验退出。daemon 的应急连接继续核对原进程和受信任的版本归属。
- 在节点重启与升级交接时，旧代提供需保活实例的 UUID、守护和业务 PID、运行代次。新代逐项回报实际接管记录。切换前后记录不符时报告部分完成，不以空表判定成功。Docker 启动记录和归属标签用于离线重连期的负载核验。合并进程组证据时保留其他已知进程的退出要求。
- 面板与维护入口使用同一受管 SQLite 布局。导入使用不读取当前进程环境的面板配置解码器，按旧服务环境重新核对实际库。旧标记、受保护暂存区及目标清单属于同一导入操作。停止或导入被中断时，续办重新校验目标和各阶段证据。
- 同一部署的写操作按安装根互斥。安装清单记录暂存和发布进度，快照恢复在首次替换前保留恢复记录。恢复未结束时，服务入口和其他写操作都会拒绝继续。按账户保存的目录索引只帮助发现候选，不能代替清单或服务归属检查。
- 整套服务操作先预览。停机预检区分 daemon 接管、direct 进程、Docker 容器和 Bot 分片。Worker 核对 Bot 心跳、分片代次和会话集合，按分片停止连接，复核清空并等待原进程退出。影响不明时拒绝继续。
- 受管服务禁用旧自更新和回滚路径。`jmctl` 先核对制品和停机计划，按 CP、各 Worker、根工具顺序切换，定向操作仅处理选中组件。程序回退保留业务数据。旧部署只读发现，须单独确认停用旧启动方式后导入独立目录。
- 账号管理由本机已校验的 CP 子命令执行。配置写入限制在端口和日志字段。停机备份和恢复在文件层核对部署、版本、摘要与身份绑定，不查询业务表。日常操作见[本机管理手册](wiki/cli.md)。

#### 实例救援（FR-184，[ADR-041](adr/041-jmctl-emergency-console.md)）

CP 与 Worker 同时不可用时，操作者仍可用 `jmctl` 直连存活的 daemon wrapper（§6.3）的本机 socket，查看控制台、发送指令或停止指定游戏实例。

- 救援路径使用 `internal/worker/daemon` 的帧协议，无需下载制品、登录面板、读取业务库或联系 Worker 服务。
- 按目标 Worker 的数据根查找 `var/servers/<uuid>.pid`，核对 wrapper 是否存活。无安装清单时仍可显式指定 `--data-dir`，兼容 `--pid-dir` 和 `JIANMANAGER_DATA_DIR`。
- **命令集**（被帧协议界定）：`list`（非交互列本机全部 daemon：UUID/存活/wrapper·java PID/工作目录）、`emergency [--instance <uuid 前缀>]`（交互终端：无参数列存活实例供选择，`Dial` socket 后 Stdout/Stderr 帧实时流到终端、键入行作 Stdin 帧发入、`Ctrl+C` 发 Control 通道 `stop`、2 秒内连按两次发 `kill`、daemon 退出自动退出）、`stop <uuid 前缀>` / `kill <uuid 前缀>`（单发后退出）。所有 `<uuid>` 参数支持**唯一前缀补全**（类 docker/git 短 ID：唯一匹配自动选定、多匹配列候选报错、无匹配报错）。**实例应急命令不做 restart/创建**（启动命令派生属 Worker 职责，ADR-008，jmctl 无 launch spec）。
- 按 ADR-041 §3，实例应急命令依赖宿主机对 daemon socket 的访问权限。浏览器和网络客户端不能直连该 socket。

## 7. 数据库模型

### ER 关系

```
User ──M:N──▶ Group (GroupMember)
Group ──1:N──▶ GroupQuota
Group ──M:N──▶ Instance (GroupInstance, UNIQUE instance_id)
Node ──1:N──▶ Instance
Instance ──1:N──▶ Backup / Schedule / Bot / BotStressSession
Bot ──N:1──▶ Node (executor_node_id, 可空；为空回退目标 Instance.node_id)
BotStressSession ──1:N──▶ BotLoadBatch ──1:N──▶ Bot
BotStressSession ──1:N──▶ Bot (stress_session_id, 可空)
BotStressSession / Bot ──1:N──▶ BotLoadActionResult (action_run_id 唯一)
Backup ──N:1──▶ Backup (parent_id, 增量备份链, V2)
Backup ──N:1──▶ BackupStorage (storage_id, 远程存储位置, V2)
Instance(proxy) ──M:N──▶ Instance(backend)   # V2 ServerRegistration: alias/priority/forced_host
Network ──M:N──▶ Instance                    # V2 NetworkMember（非独占软标签）
Node ──1:N──▶ NodeJDK                         # V2
Node ──1:N──▶ NodeRuntime                     # V2 FR-298（只读历史登记）
Instance ──1:N──▶ InstanceConfigVersion       # V2（仅配置文件，FR-031）
Instance ──1:N──▶ FileVersion                 # V2（任意文件改前快照，FR-051）
AuditLog ──N:1──▶ User
Task ──1:N──▶ TaskLog                          # V2 FR-183（任务滚动日志, ADR-040）
Task ──N:1──▶ User (created_by, 归属/收件人)    # V2 FR-183
Notification ──N:1──▶ User (user_id, 收件人)    # V2 FR-183（站内信, ADR-040）
AlertRule ──1:N──▶ AlertEvent
AlertRule ──N:M──▶ AlertChannel               # V2 channel_ids(JSON 软引用, FR-085 通知路由)
QQGatewayConnection ──1:N──▶ QQDiscoveredGroup  # FR-495（逻辑归属 source_app_id → app_id，无硬外键；通道存 openid 字符串副本，删群不级联）
```

### 核心表

| 表 | 关键字段 |
|---|---|
| users | uuid, username, password(bcrypt), role(0/1/10), mfa_secret, status |
| groups | uuid, name, description |
| group_members | group_id, user_id, role(0=member/1=admin) |
| group_quotas | group_id(UNIQUE), max_instances, max_bots, max_storage_mb |
| nodes | uuid(UNIQUE，身份锚定键，ADR-039), name(活跃唯一：部分唯一索引 `uniq_nodes_name_active` WHERE deleted_at IS NULL，软删可释放名), host, grpc_port, ws_port, secret, status(0/1/2), maintenance(bool, cordon 维护模式，与在线/离线正交), os, arch, cpu_cores, memory_mb, disk_total_mb, load_avg1(V2, 系统负载, FR-062), managed_runtime_observed_at、bot_capacity_max(均为当前受管运行时快照，NULL=缺测)、bot_capacity_unavailable_reason(FR-400), proxy_mode(inherit/custom, 出站代理模式, 默认 inherit, FR-185/ADR-043), proxy_url(节点自定义代理, 仅 custom, 含凭据/API 脱敏), proxy_no_proxy(节点自定义免代理列表, 仅 custom), last_heartbeat, runtime_synced_at(V2, FR-301, 上次运行时库存从 Worker 同步成功时间——JDK syncFromWorker 成功即刷新, NULL=从未同步, 运行时资产页「上次同步」锚点), deleted_at |
| instances | uuid, node_id(FK), name, type, role(proxy/backend/universal/beacon, V2；后三者非群组服角色，FR-433 支持经 API 变更), process_type, status, import_state(搬迁中 pending / 未确认 failed / 已就绪为空), start_command, work_dir(系统分配), env_vars(JSON), auto_start, auto_restart, jdk_id(FK, V2), launch_spec(JSON: jvm_args/core_jar/args/omit_nogui, V2), image(docker 模式镜像引用, FR-078), container_id(docker 模式最近容器 ID), cpu_limit/mem_limit_mb/disk_limit_mb(docker 资源限额，0=不限制，磁盘仅展示), throttle_cpu_limit/throttle_mem_limit_mb(FR-467 throttle 档登记的**待收紧限额**，0=无；启动容器时生效限额取 min(配置限额, 待收紧限额)——cgroup 限额只能在创建容器时注入，不落库这个意图就等于限流永不发生), forwarding_secret(V2, Velocity 转发), proxy_online_mode(V2, 代理正版校验), server_port/query_port, probe_port(V2, ServerProbe /metrics 端口, 29940 段), mc_*, tags(JSON), work_dir_in_place(FR-302, 就地导入标记=工作目录在托管区外、删除不删原目录) |
| group_instances | group_id, instance_id(UNIQUE) |
| instance_group_nodes (V2, FR-165) | uuid, name, parent_id(自引用 FK, NULL=根), sort, marker（最多 16 字符的展示标记）, deleted_at（实例组织分组树节点，邻接表表达多级嵌套；正交于用户组/网络群组，仅组织归类，ADR-033）；INDEX(parent_id) |
| sidebar_free_layouts | id, user_id, payload, created_at, updated_at。UNIQUE(user_id) 保证每位用户只有一份侧栏自由布局。payload 保存版本和有序的实例、文件夹及置顶项，布局不授予实例访问权限。 |
| instance_group_members (V2, FR-165) | group_id(FK instance_group_nodes), instance_id(FK)；UNIQUE(group_id, instance_id)（实例-组织分组 M:N，一实例可属多组；删组只解绑、不删实例） |
| instance_crash_snapshots (FR-313) | instance_id(FK, INDEX), occurred_at, exit_code(无法获知=-1), signal(Unix 信号名；Windows/非信号退出为空), duration_ms, tail_output(TEXT, ≤200 行/64KB Worker 侧截取), root_cause(varchar(32), INDEX；FR-470 根因枚举 oom/port_in_use/class_not_found/jvm_args/permission/segfault/corrupt_data/unknown；旧行为空), signature(varchar(255), INDEX；FR-470 归一化同类指纹), evidence(TEXT；命中证据原文 JSON 数组), confidence(float；归类置信度 0~1)（进程非正常退出现场；Worker 经 ReportCrashSnapshot 上报，写入同事务同步分类 + 按实例滚动只留最近 5 条，删实例级联清） |
| instance_crash_stats (FR-470) | instance_id(FK), bucket_day(char(10)，日粒度 UTC), root_cause(varchar(32)), signature(varchar(255)), count；UNIQUE(instance_id, bucket_day, root_cause, signature)（崩溃趋势汇总：**独立于 K=5 滚动裁剪**，每次快照入库 upsert 一条计数，使「连崩 >5 次照样看得到趋势」；日粒度使行数有界 = 实例数 × 天数 × 根因数，超 `crash.stat_retention_days`(90) 由后台巡检裁剪） |
| instance_binary_bindings (FR-468) | instance_id(FK, UNIQUE), current_asset_id(INDEX；0=无制品库版本，即 url/node_file 来源), previous_asset_id(0=无可回滚), current_filename, current_sha256, current_version, previous_filename, previous_sha256, start_command_at_binding（实例 ↔ 二进制版本的绑定：版本真源仍是制品库 asset（内容寻址），本表只记「该实例当前跑哪个 asset」；**重建读此绑定冻结版本**，不再重解析来源（ADR-090 补记），受控升级/一级回滚在此换绑定） |
| instance_snapshots (FR-466) | uuid(UNIQUE), instance_id(FK, INDEX), name, kind(manual/pre_rollback/scheduled), state(pending/running/completed/failed/rolled_back；仅 completed 与 rolled_back 可作回滚目标), root_backup_id(FK backups, INDEX), binary_name/binary_sha256(快照时刻启动二进制指纹), config_hash/config_summary(启动命令+环境变量摘要), triggered_by, triggered_by_rollback_id(该快照由哪次回滚触发，形成「回滚 → 退回」链), size_mb, failure_reason, note, deleted_at（整机快照 = 时间点语义的整机可回滚点，底层指向一条**全量** Backup 复用既有归档/回放；回滚前强制建 pre_rollback 快照，且 pre_rollback 不受条数裁剪。底链可用性 `rootBackupState` / `notRollableReason` 为**读时派生不落库**——底链会被人工删除或并发清理改变，持久化只会得到陈旧值，而陈旧值正是「列表显示可回滚、点击报找不到」的成因） |
| bot_stress_sessions | uuid, instance_id(FK), name, name_prefix, status(pending/running/stopped/error), bot_count, behavior, config(JSON), orchestration_yaml(TEXT), orchestration_summary(JSON), allocation_plan(TEXT，服务端保存的确定性分片正文；不由客户端回传), scenario_snapshot(TEXT/JSON，FR-352 已冻结的规范 Scenario V2 运行快照), succeeded, failed, last_error, started_at, ended_at |
| bot_load_batches (FR-351) | uuid, stress_session_id(FK), executor_node_id(FK), ordinal, planned_count/accepted_count/connected_count/failed_count, state(planned/dispatching/running/stopped/failed), idempotency_key, connect_start_at, connect_interval_ms, last_error, started_at, ended_at；UNIQUE(stress_session_id,ordinal)，单批 planned_count≤50 |
| bot_load_action_results (FR-352) | stress_session_id(FK), bot_id(FK), cohort_key, step_id, action_run_id(UNIQUE), attempt, status(running/succeeded/failed/timed_out/cancelled), error_code(冻结枚举), message, duration_ms, correlation_token(INDEX), started_at, ended_at, result_json(≤16KiB，超限带截断元数据)；仅记录动作开始与首终态，不逐条追加普通挥击 |
| bots | uuid, instance_id(FK，目标实例/权限归属), stress_session_id(FK，可空), executor_node_id(FK，可空；为空回退目标实例节点), load_batch_id(FK，可空), name, status, desired_state(running/stopped，FR-365 CP 期望态), reconnect_count(累计自动重连，FR-365), worker_epoch/worker_epoch_generation, last_event_seq, last_seen_at/connected_at, desired_state_generation(协议 generation 唯一映射，不另建 generation 列), config_hash, cohort_key, last_error, config(JSON), behavior, worker_id(仅兼容展示) |
| world_backup_policies | instance_id(UNIQUE), revision, enabled, storage_id, world_dirs, plugin_dirs, password_env, interval_minutes, keep_last, next_run_at, last_success_at |
| world_backup_runs | run_id(UNIQUE), instance_id(FK), task_id, revision, trigger, state, snapshot_id, file_count, total_bytes, added_bytes, retention_state, error_code, started_at, finished_at |
| backups | uuid, instance_id(FK), name, file_path, file_size_mb, type(0/1), mode(0 全量/1 增量, V2), status(0/1/2/3), **origin(空=普通备份 / snapshot=快照底链)**, parent_id(FK self, 备份链, V2), manifest(JSON 文件清单, V2), storage_id(FK, V2), storage_key(远程对象键, V2), checksum/checksum_algo(归档完整性, FR-171)。`origin=snapshot` 的备份被 `backup.retention_days` **豁免**（其生命周期由 `snapshot.retention_days` 独占管理），否则默认 14 天会先于快照的 30 天裁掉底链，使快照全部变成指向软删行的死链 |
| process_metric_snapshots | node_uuid, instance_uuid, pid, name, cpu_percent, rss_bytes, cpu_available, rss_available, read_bytes_per_sec, write_bytes_per_sec, user, command_summary(截断脱敏), sampled_at（受管实例进程 TOPN 短期快照，按 48h TTL 清理，FR-170；cpu_available/rss_available 区分真实零值与采集失败，存量行默认 false 并按缺测处理；FR-407 诊断仅读最近窗口样本，不新增长期明细表） |
| backup_storages | name, active_name_key（仅活跃行保存名称并唯一，软删清空）, type(local/s3/sftp/webdav), endpoint, bucket, region, prefix, access_key_env(${ENV_VAR}), secret_key_env(${ENV_VAR}), use_ssl, last_test_at/last_test_ok/last_test_message（FR-057/FR-152；backupCount/usedBytes 从 backups 聚合） |
| schedules | uuid, instance_id(FK), name, cron_expr, action, payload, enabled |
| schedule_execution_logs | schedule_id(FK), action, status, error, started_at, finished_at |
| alert_rules | uuid, name, trigger_type(V2: metric/instance_crash/node_offline/log_keyword/player_event/backup_failed), level(V2: info/warn/critical), target_type, target_id, metric, operator, threshold, duration_sec, keyword(V2 日志关键字), event_match(V2 玩家事件子类型), channel_ids(V2 JSON 路由通道), dedup_window_sec(V2 去抖), silence_start/silence_end(V2 静默窗口 HH:MM), notify_recover(V2), notify_type, notify_target（FR-011 兼容但仅 `${ENV_VAR}` 引用，API 不回显）, enabled |
| alert_events | rule_id, target_id, level(V2), trigger_type(V2), dedup_key(V2 去抖键), value, message, count(V2 聚合计数), resolved, fired_at, last_fired_at(V2), resolved_at, acknowledged/acknowledged_by/acknowledged_at(V2 确认), read(V2 站内已读) |
| alert_channels (V2) | uuid, name, type(webhook/email/dingtalk/wecom/feishu/discord/telegram/qq/inapp), enabled, config(JSON, 凭证子字段 ${ENV_VAR} 引用, FR-085) |
| qq_discovered_groups (FR-495) | group_openid(UNIQUE, 通道 targetId 抄此值), op_member_openid(拉群操作人), first_seen_at, last_seen_at(重复进群刷新), source_app_id(发现该群的机器人, 逻辑归属无硬外键) |
| qq_gateway_connections (FR-495) | app_id(UNIQUE, 按机器人单连接), status(connected/connecting/disconnected/error), last_event_at, last_error(4014 时明确指向 1<<25 intent 权限), session_id(READY 后保存, Resume 用, API 不回显) |
| metric_series (V2) | node_uuid, instance_id, scope(node/instance/world), metric_key, world, unit, last_seen_at; UNIQUE(node_uuid,instance_id,scope,metric_key,world)（时序序列维度，FR-060/ADR-013） |
| metric_sample_raw (V2) | series_id(FK), ts, value(NULL=缺测)；留 ~48h |
| metric_rollup_5m (V2) | series_id(FK), bucket_ts, avg/min/max/last/count；留 ~30d |
| metric_rollup_1h (V2) | series_id(FK), bucket_ts, avg/min/max/last/count；留 ≥1y |
| templates | uuid, name, type, description, start_command, default_work_dir, download_url, config_files(JSON) |
| audit_logs | user_id, action, target_type, target_id, detail(JSON), ip, failed(bool，零值=未失败), error(varchar 512)（FR-321：失败操作也留痕并带响应错误内容；FR-172 分页 envelope 走服务端 total；NDJSON 导出按批次流式输出白名单字段，`audit.export` detail 仅记录格式、过滤摘要与成功/失败状态） |
| networks (V2) | uuid, name, description（非独占软标签） |
| network_members (V2) | network_id(FK), instance_id(FK)（M:N，一个子服可属多群组） |
| server_registrations (V2) | proxy_id(FK), backend_id(FK), alias, priority, forced_host, restricted, enabled；UNIQUE(proxy_id, alias) |
| node_jdks (V2) | node_id(FK), vendor, major_version, version, arch, path, managed(下载/登记) |
| node_runtimes (V2, FR-298) | 仅保留历史扩展运行时登记，供跨节点库存只读展示；JDK 继续使用 node_jdks，任何历史 Node.js 行不参与当前 Worker 或 Bot 运行。 |
| managed_config_layers (FR-573) | scope(global/node/instance), scope_ref_id(global=0、node=nodes.id、instance=instances.id), scope_name(冗余可读名，列表免逐行 JOIN), config(增量 JSON 原文，显式 null=删键), version(写入代数，乐观并发基线), identity(层身份令牌，删层重建不复用，与版本配对校验防旧草稿盖新层), remark, created_by, created_at, updated_at；UNIQUE(scope,scope_ref_id)（**增量**不是全量：节点层只写自己关心的键，不被全局层后续变更覆盖成快照；逐键来源据此可查） |
| managed_push_sessions (FR-573) | kind(push/rollback), scope, scope_ref_id, scope_name, config_version(CP 侧代数，单调递增，**不是**探针版本), values_json/removals_json/traced_json(**冻结快照**，回滚重推它而非按现层重新合并), reason, operator, batch_size(0=单批全量), failure_rate_threshold(默认 20，0=关闭熔断), ack_timeout_sec(默认 30), status, pause_kind/pause_reason, break_reason/break_threshold/break_observed, planned/applied/failed/timeout/skipped/pending_count, current_batch/total_batches, source_session_id, confirm_token, created_by, started_at/finished_at |
| managed_push_targets (FR-573) | session_id(FK), instance_id, instance_uuid, instance_name, node_id, batch_no, state(pending/pushing/applied/rejected/failed/timeout/skipped), desired_version(本次目标版本), base_version(下发时用的探针基线，取自上次回执), ack_version(探针回执确认的版本), planned_payload_json(创建会话时冻结的合并载荷，随批推进防中途改层渗入), pushed_payload_json(实际发出载荷，回滚回放源), effective_json(探针回报的生效值), error_kind/error(分类见 API 文档), attempts, pushed_at, finished_at；UNIQUE(session_id,instance_id) |
| managed_instance_config_states (FR-573) | instance_id(UNIQUE), instance_uuid, config_version(探针观测版本), effective_json(探针生效值), cache_age_seconds(**NULL=从未成功应用**，0=刚刚生效过), mode(managed/standalone), reported_connection(**探针自报**，词表 online/degraded/unauthorized/disconnected，断连后为过期值), bridge_connected(桥事件判定), effective_connection(合成值，矩阵连接维度**以此为准**), capabilities_json, last_error, reported_at, bridge_updated_at（每实例"最新状态"覆盖式，不是历史） |
| safe_releases (FR-624) | id(首次审批单), operation_id(唯一), active_instance_id(可空唯一), instance_id, actor, approval_id, plan_json, phase, state, version, pause_requested, recovered, dispatch_until_ms, last_error, new_process_id, new_run_id, created_at, updated_at。操作号贯穿排空与恢复，状态和版本条件更新，控制面启动后把中断的执行转为暂停 |
| gitops_sources (FR-589) | id(单例主键 1), revision, owner, repo, branch, enabled, poll_seconds, token_env, webhook_env, state, sync_trigger, last_attempt_at, last_success_at, commit_sha, tree_sha, last_error_code, retry_at(上游限流截止时间) |
| gitops_observations (FR-589) | id, owner, repo, branch(保留大小写), commit_sha, tree_sha, observed_at，UNIQUE(owner,repo,branch,commit_sha) |
| release_artifact_locks (FR-599) | id(字符串主键), digest, entries(文本，新锁保存 `{schema:2,ownerId,entries}`，最多 60 KiB), available, created_at；旧锁不改写 |
| release_manifests (FR-599) | id, revision, source_commit, source_tree, environment, artifact_lock_id, config_digest, artifact_lock_digest, target_snapshot_digest, digest, state, created_by, created_at, supersedes_id；UNIQUE(created_by,digest) |
| delivery_batches (FR-605) | 联合交付在配置批次上增加 jar_lock_id、jar_lock_digest、jar_plugin、jar_version、jar_sha256、jar_baseline、jar_receipt。jar_baseline 仅在控制面内部用于审批后复核 |
| release_operations (FR-602/605) | 单实例候选和原件、环境、绑定摘要、申请人与复核人、过期时间、父单、终态回执和待回写标记。版本内容不随列表返回 |
| gitops_workspace_commits (FR-602) | 新增 changed_files、snapshot_digest。仅记录该次提交包含的文本和 JAR 摘要声明，二进制按内容寻址存储 |
| gitops_rollback_orders (FR-605) | id, created_by, idempotency_key, request_digest, environment, target_ids_json, source_manifest_id, target_manifest_id, history_digest, history_delivery_id, jar_lock_id, jar_lock_digest, git_commit, replay_manifest_id, replay_digest, delivery_id, state, failure_code, approval_state, approval_revision, approved_by, approved_at, approval_comment, cancel_reason, created_at, updated_at。UNIQUE(created_by,idempotency_key) |
| gitops_rollback_targets (FR-605) | id, order_id, instance_id, state, reason, failure_code, updated_at。UNIQUE(order_id,instance_id) |
| instance_config_versions (V2) | instance_id(FK), file_path, content, author, created_at |
| file_versions (V2) | instance_id(FK), file_path, content_hash, content(base64,二进制安全), size, author_id, rollback_of_version_id, created_at；INDEX(instance_id,file_path)（FR-051 通用文件改前快照） |
| assets | type(core/plugin/image/video/archive/blob/client-file/client-pack/client-core/client-updater-core), name, version, filename, sha256(寻址+去重键), md5, size, content_type, source_url, metadata(JSON), storage_state(hot/archived/external/**lost**；lost=索引存在但外置对象缺失，FR-349), storage_backend(local/s3), storage_channel_id(FK artifact_storage_channels，0=本地/无渠道；位置由记录自述，FR-347), ref_count, rel_path(相对数据根=跨后端存储键), created_at, last_used_at；UNIQUE(type,sha256) |
| artifact_catalog_versions | artifact_type(core/plugin), asset_id(FK), package_key, source_key, version, version_digest/identity_digest, registration_method, registered_by, registered_at；逻辑版本以规范化身份+摘要唯一，登记引用阻止资产删除（GitOps 制品目录） |
| artifact_storage_channels | name(UNIQUE), type(local/s3), endpoint, bucket, region, prefix, access_key_enc/secret_key_enc(AES-256-GCM 可逆加密，复用 FR-192 KeyEncryptor), use_ssl, presign_ttl_seconds(默认 600，[60,3600]), active(全表恰一条，写路径路由开关), builtin(内置「本机存储」不可删不可编辑), last_test_at/last_test_ok/last_test_message（FR-347，见 ADR-073；与备份域 backup_storages 独立） |
| artifact_migrations (FR-348) | task_id(UNIQUE，1:1 关联 tasks), target_channel_id(INDEX), total, migrated, failed, skipped, created_at, updated_at（一次存量迁移任务的登记与实时四计数；计数不塞 Task.Result/Detail，保证失败与中断时仍可精确查询） |
| artifact_migration_failures (FR-348) | task_id(INDEX), asset_id, sha256, filename, size, reason(TEXT), created_at（逐制品失败明细，按任务隔离保留；前端查询最多展示 500 条，总数看 artifact_migrations.failed） |
| artifact_reconcile_runs (FR-349) | channel_id, channel_name(快照), status(running/succeeded/failed), triggered_by(manual/scheduled), started_at/finished_at, index_count/object_count/matched_count/missing_count/orphan_count, error_message, created_at（逐 S3 渠道对账运行记录） |
| artifact_reconcile_diffs (FR-349) | run_id, channel_id, kind(missing/orphan), asset_id/sha256, object_key, size, last_modified, status(open/resolved), resolved_at, resolved_action(marked_lost/cleaned/stale), resolve_error, created_at（差异快照与显式处置状态） |
| artifact_reconcile_settings (FR-349) | id=1, enabled(default true), interval_hours(default 24，[1,720]), next_run_at, updated_at（定期对账单行设置） |
| logs (FR-049) | source(instance/control_plane/worker), level(debug/info/warn/error), instance_id, instance_uuid, node_id, stream(stdout/stderr), message, time；复合索引 (source,time)/(level,time)/(instance_id,time)/(node_id,time)，关键字检索走 message 列谓词 |
| ban_records (V2) | uuid, player_name, reason, scope(network/instance/global), scope_id, target_uuids（已封禁）, uncertain_target_uuids（结果待核对）, unbanned_target_uuids（已解封，三列均为可空 JSON 实例 UUID 列表，仅内部核对）, operator_id(FK), active, created_at, unbanned_at（玩家封禁台账，FR-054；保留历史治理记录，解封置 active=false 保留历史） |
| platform_settings (V2) | key(PK), value, updated_at（平台配置 DB 覆盖层，仅存被显式覆盖的白名单键；生效优先级 DB 覆盖 > 环境变量 > YAML 默认，FR-063/ADR-015）。network 类键 `proxy.url`（敏感脱敏）/`proxy.no_proxy` 为 CP 全局出站代理（FR-185/ADR-043），保存即重建 CP 出站持有者并作为各节点默认代理（优先级 settings DB > control-plane.yml > env）。FR-326 加性键 `instance_reverse_reconcile.grace_period`（默认 10m）/`instance_reverse_reconcile.auto_dispose`（默认 false）护栏读侧即时生效。FR-405 的 `platform.public_base_url` 是后续所有绝对链接的唯一 HTTP/HTTPS 公共基址，`invite.smtp.*` 用于受控邀请；SMTP 密码只存 `${ENV_VAR}` 引用且读取时脱敏 |
| user_invitations (FR-405) | email, token_hash（SHA-256，UNIQUE，不存明文）, token_prefix（识别用、不对外）, role（固定 member）, expires_at, created_by_id, used_at, revoked_at, email_sent_at, email_delivery, created_at, deleted_at；管理员签发，公开接受端以条件更新原子消费，失效状态统一拒绝 |
| orphan_runtimes (V2, FR-326) | uuid, node_uuid, instance_uuid, worker_state, worker_pid, status(pending/confirmed/disposed/cancelled), first_seen_at, last_seen_at, disposed_at, dispose_mode(auto/manual), last_error（无主运行时反向对账跟踪：Worker 有、CP 无记录；宽限+默认不自动杀；见 ADR-079） |
| self_update_check_caches (FR-186) | id(固定=1, 单行覆盖), result_json(上次成功 CheckResult 的 JSON blob, 整段存不拆字段以免随 CheckResult 演进迁移、反序列化缺字段降级), source(更新源标识冗余, 诊断用), checked_at（系统更新页检查结果服务端缓存；GET /self-update/check 返此缓存不触发 live、refresh 成功后 upsert 覆盖、刷新失败不清，进页即显 + 后台静默刷新，增强 FR-182） |
| tasks (V2, FR-183) | task_id(UNIQUE, UUID 业务键), node_id, instance_id(FR-319 provision 任务关联实例，启动闸据此拦在途搭建), kind(jdk_install/runtime_install/pkg_install/provision/import/clone/backup_create/backup_restore/artifact_migrate), state(pending/running/succeeded/failed/canceled), progress(0~100), title, detail, error, result(成功结果 JSON), created_by(发起人/归属), created_at, updated_at（全局任务中心：长任务进度经心跳 upsert 或 CP 侧直写，终态触发副作用，ADR-040）。**长操作任务化（FR-323）**：CP 侧长操作（一键搭建 / 导入 migrate 搬迁 / 克隆拷贝 / 备份创建恢复）经共享底座 `TaskService.RunAsync`（CreateTask→后台 goroutine→SetStage 阶段进度→MarkSucceeded/Failed→终态站内信，业务副作用如 statusReason/Backup record 状态由 work 自负）统一纳入任务中心——提交秒回 `{…, taskId}` 不阻塞（搬迁/拷贝/打包可数十分钟），进度/失败在任务中心可见；就地导入（O(1) 无拷贝）保持同步。**制品存量迁移（FR-348）**使用 `kind=artifact_migrate/node_id=0` 的 CP 本地任务；因发起时必须同步落 `artifact_migrations` 登记，采用手写 `CreateTask→建登记→goroutine→MarkRunning/终态` 生命周期而不走 `RunAsync` |
| task_logs (V2, FR-183) | task_id, seq, line, ts；UNIQUE(task_id, seq)（任务滚动日志；心跳带绝对序号，幂等追加去重） |
| inbox_marks / inbox_preferences | 每位用户的事项版本、归档状态和预览订阅。任务通过 approval_id 与审批执行关联，站内信通过可空唯一 delivery_key 防重复投递 |
| alert_readers | 用户与事件联合主键，记录个人已读时间。既有告警的已读标记保留为迁移基线 |
| notifications (V2, FR-183) | user_id(收件人), level(info/success/warning/error), title, body, task_id(关联任务,可空), read_at(NULL=未读), created_at（站内信：任务完成/失败投递，归属隔离）。**统一通知中心（FR-216，ADR-048）只在读侧聚合**：`NotificationFeedService` 查询时把本表（按用户）+ `alert_events`（全局）合并为一条通知流（`source` 判别 message/alert、级别就近映射），**不新建表、不双写**；写入源不变，标记已读下推各源 |
| client_channels (FR-086/193/259/264) | channel_id(slug, UNIQUE, 对外标识/URL 段), name, description, current_version(latest 内容版本指针，0=未发布，FR-088 编排), pinned_core_version(已废弃：FR-259 起改 selected_core_sha256 驱动 coreEndpoint，本列不再使用、json 不暴露，见 ADR-054 修订 ADR-045), selected_core_sha256(FR-259: 频道选定 updater-core 归档 sha256), selected_core_version(FR-259: 频道级 core 分发版本；楔子只按它递增判断是否下载，回滚旧 sha 时也递增), protection_mode/protection_policy_json/protection_updated_at(FR-264: 频道保护模式，只允许降速/降级), created_at, updated_at, deleted_at（客户端分发频道，每服一个，ADR-022/054） |
| client_pull_keys (FR-086/192/264) | channel_id(所属频道 slug), name, key_hash(明文 SHA-256, UNIQUE, **鉴权依据**), key_enc(明文 AES-256-GCM 可逆加密副本, base64(nonce‖密文), **不序列化给客户端**；FR-192/ADR-044), key_prefix(识别用前缀), revoked, expires_at, last_used_at, security_state/throttle_policy_json/security_note/security_updated_at(FR-264: normal/observe/throttled/suspended/revoked 状态机), created_at, revoked_at（拉取密钥，半公开凭据；鉴权用哈希比对，另存可逆加密副本供管理员查看明文，env 注入加密密钥未配则不写 key_enc、密钥不可查看；吊销或 suspended 即鉴权/拉取受限，ADR-022/ADR-044） |
| client_versions (FR-087/088) | channel_id(所属频道 slug), version(单调递增, UNIQUE(channel_id,version)), files_json(文件清单快照), managed_dirs_json(托管目录), clean_exclude_json(运营自定义排除, FR-255), agent_json(core 段, 可空；其 agent.core 自 FR-259 起由频道选定 core 版本驱动（ADR-054 修订 ADR-045），无选定版本时回退此手填透传/省略), note, created_by, created_at（版本快照，全保留供运营回滚/diff；manifest 即时组装，FR-256 起不再签名，回滚=以更高 version 重发旧内容，ADR-022/054） |
| client_machines (FR-092) | channel_id + machine_id(UNIQUE 组合), hit_count, first_seen, last_seen（客户端机器码登记，manifest 拉取时 best-effort upsert；机器码客户端生成**不可信**，仅统计+辅助限流，不作授权依据，ADR-023） |
| client_dist_events (FR-093/249) | channel_id, machine_id, ip, kind(manifest/artifact), version, artifact_sha, bytes, status, err_code(FR-249 语义错误码，成功空/失败填码，index), duration_ms, created_at（拉取/下载明细，**短保留**+滚动清理；按 IP/机器码/频道/版本/时间/**成功失败(outcome)/错误码**检索；FR-249 起拉取失败含 401 鉴权失败也记录事件，defer 前置到鉴权前捕获最终 status/errCode） |
| client_dist_daily (FR-093) | day + channel_id + version + kind(UNIQUE 组合), requests, bytes（按日聚合，**长保留**、写时增量 upsert；供下载量趋势+版本分布，FR-095） |
| client_ip_rules (FR-096) | cidr, mode(deny/allow), note, created_by, created_at（分发端点 IP 防护规则，运行时可改+入审计；deny 优先、有 allow 即白名单模式，ADR-023） |
| client_telemetry (FR-094) | channel_id, machine_id, player_name, ip, result, from_version, to_version, os, java_version, launcher, duration_ms, boot_success, error, created_at（客户端遥测明细，**短保留**+滚动清理；仅环境粗粒度+不可逆机器码/玩家名，隐私可关；player_name 不可信，仅排障） |
| client_telemetry_daily (FR-094) | day + channel_id + result(UNIQUE 组合), count（遥测按 result 日聚合，**长保留**；供更新成功率/回退率趋势，FR-095） |
| client_security_profiles (FR-264) | channel_id + machine_id + install_id(UNIQUE 组合), player_name/player_name_norm(玩家名仅粗略参考、可伪造), key_id/key_prefix, first_seen/last_seen/last_ip, core_version/wedge_version/manifest_version, os/os_version/arch, java_vendor/java_version/java_arch, launcher/locale/timezone/memory_tier, risk_score/risk_level/protection_state, labels_json（启动安全画像最新态，供防护中心剖析） |
| client_security_hellos (FR-264) | channel_id, machine_id, install_id, player_name, accepted, err_code, ip, key_id/key_prefix, user_agent, payload_json, created_at（updater-core 启动安全画像上报明细；缺必填 400、不落画像最新态） |
| client_security_risk_events (FR-264) | subject_type/subject_value, channel_id, machine_id, install_id, player_name, ip, key_id/key_prefix, rule_code, severity, score_delta, action, reason, detail_json, created_at（风险事件明细，记录非法玩家名、小 Range、异常请求等可解释事件） |
| client_protection_actions (FR-264) | target_type(ip/key/channel), target_value, channel_id, action(temp_block/key_state/channel_protection/…), status(active/expired/canceled), policy_json, reason, auto, expires_at, created_by, created_at/updated_at/canceled_at（IP 临时封禁、key 状态与频道保护动作；active IP 封禁先于密钥校验生效） |
| client_security_groups (FR-264) | name(UNIQUE), kind(manual/rule), target_type, rule_json, action_policy_json, enabled, created_by, created_at/updated_at（防护中心安全分组配置） |
| client_security_counters (FR-264) | scope + key + bucket(UNIQUE), value, updated_at（安全计数/配额桶辅助） |
| client_runtime_states (FR-265) | channel_id + machine_id(UNIQUE 组合), player_name, ip, platform, java_version, launcher, core_version, local_version, first_seen_at, last_heartbeat_at, created_at/updated_at（客户端最新启动运行态；启动心跳只 upsert 此表，不写 client_telemetry；machine_id/player_name 不可信，仅统计/联动筛选） |
| client_dist_snapshots (FR-217/265) | channel_id + bucket_ts(UNIQUE 组合, **频道×小时桶**), manifest_pulls, artifact_pulls, download_bytes, active_machines(桶内 machine_id 去重), version_dist/platform_dist/lag_dist(JSON map), update_total/success/fail_static/rolled_back/error（**观测时序快照**，后台离线把 client_dist_events+client_telemetry 卷积而来，与写时聚合解耦；单档小时桶留 ≥180d；供观测·分发监控页跨频道/平台时序，ADR-049） |
| business_events (FR-116/122) | domain + node_uuid + zone_id + dedup_key(UNIQUE 组合, 至少一次投递去重), action, instance_uuid, operator(FR-121 回填), payload_json(信封原文), occurred_at, created_at（JBIS 通用业务事件信封表，**插件无关汇聚底座**；探针经反向 WS 桥上报的业务域事件按节点与分区隔离的幂等键 insert-or-ignore 落库，新增域无需改表，**不降采样不丢**，ADR-028） |
| economy_balance_mirrors (FR-122) | node_uuid + zone_id + player_name + currency(UNIQUE 组合, **node→zone 维度**), currency_id, balance(字符串 BigDecimal), last_seq(单调推进游标), last_ledger_id, last_entry_type, occurred_at, updated_at（经济结构化镜像最新余额；按 ledger 事件 seq 单调推进，跨区/跨节点同名玩家独立不串味/不重复计数；汇聚镜像非真源，ADR-028） |
| economy_ledger_entries (FR-122) | node_uuid + zone_id + ledger_id(UNIQUE 组合, 去重锚点), instance_uuid, player_name, currency, currency_id, entry_type, signed_amount(字符串), balance_after(字符串), seq, occurred_at, created_at（经济变更/操作审计，结构化专表 append-only；与 business_events 并存供高效查询/对账，业务数据**不降采样不丢**，ADR-028） |

### 数据库切换

```yaml
database:
  driver: sqlite
  dsn: data/jianmanager.db
  # driver: mysql
  # dsn: "user:pass@tcp(127.0.0.1:3306)/jianmanager?charset=utf8mb4&parseTime=true"
```

SQLite 驱动为 glebarez/sqlite（纯 Go），连接池**收敛为单连接**（`SetMaxOpenConns(1)`，FR-318）：该驱动 COMMIT 因 SQLITE_BUSY 失败时事务保持打开、且不实现 `driver.Validator`/`SessionResetter`，多连接下自身锁竞争会把带打开事务的连接毒化回池（此后抽到即报 `cannot start a transaction within a transaction`，直到重启）；CP 是数据库唯一读写方（见架构不变量「数据所有权」），单连接消除自库锁竞争即消除毒化前提，代价是库访问串行化（SQLite 写本就单写者，规模内可接受）。MySQL 不受此限，池参数走驱动默认。

MySQL 8 需支持函数索引。设置 `JIANMANAGER_DATABASE_DRIVER=mysql`，并通过 `JIANMANAGER_DATABASE_DSN` 指定已建好的业务库（推荐 `utf8mb4`）；入口会启用时间解析。切换驱动只在目标库执行迁移，不会复制 SQLite 数据。节点活跃名、助手活跃运行与幂等键、待确认票据、待审批票据及任务互斥组与幂等键共七条条件唯一约束，SQLite 使用部分索引，MySQL 在原键后追加条件命中时为 `1`、否则为 `NULL` 的函数键。MySQL 的 OAuth 索引变更先于授权族回填事务执行，避免 DDL 隐式提交影响数据回填。

隔离迁移回归：仅在显式设置 `JIANMANAGER_TEST_MYSQL_MIGRATION=1` 时运行 `TestMySQLMigrationRestartCycles`。`JIANMANAGER_TEST_MYSQL_DSN` 须通过独立实例的 Unix 套接字指向新建、以 `jm_migration_test_` 开头的空库；测试会构造旧数据并验证三次重新连接迁移，试验库由环境提供方回收。

### 数据库资源管理器（FR-084）

Control Plane 持有数据库唯一读写入口，浏览器与 Worker/Bot 均不直接连接数据库。FR-084 在该边界内新增只读资源管理器：`DBBrowseService` 复用当前进程的 `*gorm.DB`，通过 GORM migrator 枚举表/列，通过白名单校验后的 `db.Table(name)` 执行分页 `SELECT`。表名、排序列、过滤列必须命中元数据白名单；过滤值参数化绑定，不拼接用户输入；列名命中密码、密钥、token、secret、node_secret 等敏感片段时由服务端替换为 `******` 后再返回。该能力无写入、迁移、导出、执行 SQL 入口，REST handler 全部挂平台管理员权限组并返回 401/403 对齐其他平台级资源。

## 8. 前端架构

顶栏根据可用空间切换工作区按钮和紧凑菜单，复用同一权限过滤结果。任务直达列表，通知锚定铃铛预览。安装检查与版本说明分别由账户菜单和更新入口访问。节点首次注册后立即发起首个心跳，后续沿用既有周期。

专用内网部署在 `/setup` 进行管理员创建、本机 Worker 一次性授权、访问策略、GitOps 与确认。非必需项可以跳过。只读 Git 镜像可按需启用 CP 内置拉取任务，本地密钥与密文分开保存。HTTPS 私网入口沿用候选验证和证书续签。HTTP MCP 仅在显式开启后按允许来源和令牌权限工作。

版本说明在构建时从 CHANGELOG 生成离线纯文本。新增正式版本需在 `releaseGuides.ts` 中按倒序登记版本与引导步骤，无需新设置的版本也需登记空列表。新增步骤须配中英文说明、操作方法和站内目标。构建检查缺失的日志和版本决策。用户阅读标记写入已有审计记录，重看指引不修改运营设置。

### 8.1 技术栈

| 层面 | 选型 |
|---|---|
| 框架 | React 19 |
| 构建 | Vite 6 |
| 路由 | React Router 7（懒加载） |
| 服务端状态 | TanStack Query（SWR + 缓存 + WS 驱动失效） |
| 客户端状态 | Zustand（auth / theme / sidebar） |
| UI 组件 | shadcn/ui + Radix |
| 样式 | TailwindCSS 4 |
| 终端 | DOM 虚拟日志列表 + 原生命令栏（xterm.js 仅遗留兼容） |
| 图表 | Recharts |
| 编辑器 | CodeMirror 6 |
| 国际化 | i18next |

### 8.2 全局布局（运维控制台 Shell）

> 当前方向（FR-267~272，见 ADR-055/056/057；顶栏贯通 FR-334/ADR-071）：控制台外壳从功能域导航进一步收敛为 **平台 → 节点 → 服务器** 资源主轴，外壳为 **T 型**——整宽顶栏在上（品牌区 + 面包屑 + 搜索、集群状态、任务、通知、账户），其下「侧栏 + 工作区」一行。`JianManager` 品牌固定在顶栏左端品牌区（宽度与侧栏同步、右缘对齐连线），主题入口固定在侧栏底部。左侧导航只放跨服务器或平台级入口（平台首页 / 服务器 / 群组网络 / 观测 / 平台管理）。原页眉节点作用域下拉已随顶栏贯通下线（ADR-071），其 `selectedNodeId` 数据面保留、改由全部服务器页自带节点筛选驱动，仍联动命令面板实例结果与创建实例默认节点。单服能力默认归入 `/instances/:id` 的服务器统一控制台；FR-166 可组合画布、FR-167 超级工作台、FR-168 导播台作为高级拼屏/监看能力保留，不作为单服默认入口。

小屏下桌面侧栏隐藏后由 `MobileConsoleNav` 接管主导航：底部固定显示高频分组，点击分组在底部上方展开同一套 IA 的入口列表，避免手机端失去导航能力。群组网络入口中 `/networks` 使用精确匹配，`/networks/topology` 不再同时点亮「分组管理」。桌面侧栏折叠/展开使用受控宽度动画，抽屉关键帧保持在边界内并以静止态结束，避免越过停止线后回弹。

实例详情按账号、实例和视口分别记忆图表开关，运行中的实例在桌面默认展开，窄屏默认紧凑。工作区只持久化页签、分栏比例和展示偏好。路由入口用 React Router 数据路由器承载原有子路由，统一在离开实例详情前读取热缓存内的未保存状态，工作区内切服不重复询问。命令及配置草稿留在保活组件内，登记表只记录脏态。浏览器刷新及关闭采用原生离开提示。

桌面实例工作区使用同层网格排列左右两栏。主栏继续用 `tab`、`section`，右栏用 `side` 保存以逗号分隔的页签键，首项为当前页签，`sideSection` 只记录右栏当前二级分区。两栏共享能力过滤与排序偏好，同一个页签只挂载一次。跨栏移动只调整网格位置，当前可见的两页同时取数，其他页沿用 Activity 隐藏保活。窄屏只显示主栏。

实例页签的用户偏好只保存在浏览器本地，并按 access token 的 claims user id 隔离；显式 `?tab`/资源分段深链优先于偏好，裸实例入口才使用“跟随上次”或“固定默认页签”。侧栏和列表入口不复制偏好判定，统一进入实例页解析器；终端继续复用既有 Worker 反向 WebSocket、一次性 token、历史回放和 keep-alive，会话协议不因视觉布局变化而改变。

桌面侧栏和手机运维抽屉共用服务器资源面板。手机只在切换到「服务器」时挂载面板，避免与隐藏的桌面侧栏重复取数。组织目录用 `instanceGroupId` 请求当前子树的有界窗口，搜索时临时取消目录条件，按 `q` 全局查询。清空搜索后恢复路径。窗口上限为 100 台，仅对已加载的成员排序和筛选。自由模式保留个人拖动顺序。

侧栏将分组方式与筛选、排序分开。卡片、悬停详情、状态筛选和异常优先排序共用实例状态映射。仅对运行中的实时实例显示在线人数与资源指标，置顶快照保留历史标识，节点离线不推断关机。单层分段和分组树在同一虚拟列表中渲染，折叠状态的键按维度区分。节点与群组使用各自的编号，多群组成员按拓扑顺序取首个群组。控制面将当前调用者可见的实例投影加入群组成员匹配范围，覆盖通用实例、配套服务和未注册后端，保留代理注册关系。成员变化后，管理台更新拓扑和受影响的实例查询。标签使用标签值，未分组使用独立键，避免同名或翻译变化导致折叠状态串用。分组树中每个实例只显示一次。仅在当前目录子树内可达的直接成员关系中选择归属，优先采用用户的组内置顶。优先级相同时选最深分组，同深度按接口返回顺序取首个。组头计数与列表共用归属结果。未筛选且窗口截断时，计数使用分组接口返回的可见成员编号，排除全局置顶，避免把窗口外的成员误报为空。跨组拖放一次更新该实例的组内置顶偏好，保留其他分组的成员关系。环境展示优先读取标准标签，兼容旧导入数据。

实例页头的指标条默认收起。终端工具栏、命令栏和专注终端底栏共用会话管理器的连接状态。底栏只订阅当前面板的实例。状态订阅按实例登记，面板晚于底栏建连或会话释放后重建时仍能收到更新。只读原因与启动操作由实例状态决定，断线时暂停可写终端的直接发送和历史重发。字号快捷键只在日志视口内处理。

实例监控统一使用 `?tab=monitor&section=metrics|server|diagnostics`。旧页签 `metrics` 和 `process` 映射到指标趋势，`health` 映射到服务端状态，切换分区保留其他查询参数。实例停止、崩溃或损毁后，页头和监控摘要收起实时采样，保留健康状态、监听端口和能力画像支持的历史曲线。探针版本选择与更新位于 `?tab=settings&section=probe`，监控页不请求探针更新状态。进程核对入口位于状态栏上方，结果待确认时禁止重复启动和重启。

单实例「插件」与「配置」使用同一实例的配置发现结果。仅对能明确匹配的插件显示配置入口，由实例页传递本次打开的相对路径，配置页核对发现结果后选中。独立「配置」页签复用 `ConfigFileEditor` 与 `ConfigVersionDrawer`，切换文件前检查草稿，保留原文和字段补丁两种保存方式，不改变「文件配置」浏览器或「设置 → 关键配置」的归属。

登录后默认进入「运维控制台」Shell（`DashboardPage`，见 ADR-009 / FR-037 / FR-061）：外壳为 **T 型**——整宽顶栏在上、其下「侧栏 + 工作区」一行（顶栏贯通 FR-334/ADR-071）。下图为早期布局示意（logo 尚画在侧栏顶、含已下线的节点作用域下拉，均以下方正文为准），当前实现已按 FR-267~272 收敛到平台 → 节点 → 服务器主轴、并按 ADR-071 将 logo 抬入整宽顶栏品牌区：

```
┌────────────────┬─────────────────────────────────────────┐
│  JianManager ◧ │ 域›面包屑          [🔎 搜索 ⌘K] 徽标 ✉ 🔔 账户│  ← 全局顶栏（FR-162 / 右对齐 FR-179）
│ ┌────────────┐ ├─────────────────────────────────────────┤
│ │ 总览        │ │                                         │
│ │ ▾ 集群      │ │   工作区                                 │
│ │  节点 实例  │ │   · 点实例 → 该实例控制台（输出/输入分离） │
│ │  [全部节点▼]│ │   · 其余导航 → 按路由渲染对应页面          │
│ │  ● Survival│ │   · 未开终端 → 空状态                     │
│ │ ▾ 观测      │ │                                         │
│ │ ▾ 运营      │ │   （侧栏可折叠为 3.5rem 仅图标轨）        │
│ │ ▾ 系统      │ │                                         │
│ │  ·平台与维护│ │                                         │
│ │  ·账户与审计│ │                                         │
│ ├────────────┤ │                                         │
│ │ ●● ☀  主题  │ │  ← 全局主题切换（Jian绿/青绿 + 明暗，FR-164）│
│ │ vX.Y · 许可 │ │                                         │
│ └────────────┘ │                                         │
└────────────────┴─────────────────────────────────────────┘
```

- **工作区与侧栏** 使用 `lib/console/workspace-navigation.ts` 描述「服务器运维」「观测与自动化」「GitOps」「运营与分发」「平台管理」。桌面顶栏与手机底栏按权限显示工作区，侧栏与移动端菜单展示对应分组。深链仍受路由和服务端权限检查。
  - **GitOps** 以 `/gitops` 进入当前账号的首个可见页面。「来源与编辑」包含配置源、工作区、导入预览。「实例配置」包含受管文件、插件配置和配置漂移。「发布与回退」包含制品版本、发布清单、交付批次和历史回退。清单、批次与回退单使用独立详情路由，按单据编号关联，见[页面索引](wiki/pages.md#gitops)。
  - **服务器**组展开 = 全部服务器、跨服玩家、Bot 总览、节点、超级工作台、导播台。服务器选择不依赖常驻实例树，主要走全部服务器页、节点页、命令面板搜索与 `/instances/:id` 深链。
  - **常驻服务器列（FR-293，增强 FR-240，`SidebarServerList`）**：「选择服务器」按钮（`ServerSelector`）下方常驻两区 = 收藏（置顶）+ 最近打开（LRU ≤8，已收藏去重）；行 = 状态点 + 名称（title 含节点名），点击进该服控制台并计入最近，行内星标可收藏/取消。与选择器弹窗共用 localStorage（`server-selector.favorites` / `server-selector.recent`），读写收敛 `components/console/server-selection.ts` 共享 store（模块级订阅 + `useSyncExternalStore`），弹窗、常驻列与直接路由进入实例（`InstanceConsolePage` 记入最近）三路互通；状态点数据走列表内 id 的低频合并查询（60s，复用 `['instances', id]` 同源端点），不为侧栏引入高频轮询；双空显示引导文案，折叠图标轨态不渲染。
  - **群组网络**组展开 = 网络拓扑（`/networks/topology`）与分组管理（`/networks`）。`/networks` 精确匹配，避免拓扑页同时点亮两个入口。
  - **观测 / 平台管理**承载跨服务器能力：观测组 = 监控总览、日志中心、统计分析；平台管理 = 模板、客户端分发、客户端分发运维（`/client-dist-ops`，FR-430 由原「客户端分发监控」观测页与「客户端分发安全/防护中心」合并为 7 Tab）、运行时资产、存储、备份仓库、全局备份、任务中心、定时任务、通知中心、用户、用户组、审计、设置、许可、数据库、系统更新等平台级页面。`/players`、`/bots`、`/backups`、`/schedules` 均进入统一导航真源，桌面侧栏、移动导航与命令面板同步可达（FR-272）。
  - **可折叠图标轨（FR-131）**：可折叠为 `3.5rem` 仅域级图标轨（浏览器 100% 缩放、默认根字号下为 **56 CSS px**；设备像素截图不替代 CSS 宽度口径）。hover tooltip 显 label；折叠态域图标直接导航到该域第一个有权限的子路由，Logo / `PanelLeftOpen` 负责显式展开。导航区滚动条隐藏但保留滚动（`.scrollbar-none`）。折叠态 / 分组折叠态 / 选中节点持久化 `localStorage`（`stores/console.ts`：`sidebar.collapsed` / `sidebar.collapsedGroups` / `sidebar.selectedNodeId`）。
  - **品牌区折叠/展开（FR-181，增强 FR-131；顶栏贯通 FR-334/ADR-071 后迁至顶栏品牌区）**：logo（品牌图标 + `JianManager` 文字）整体为一个 `<button>`，点击复用 `console.toggleSidebar` 收缩/展开；折叠态仅图标仍可点回展开。`aria-label` 描述「将发生的动作」（展开态=收起 / 折叠态=展开，纯函数 `sidebar-logo.ts:logoToggleLabelKey`）。展开态品牌区右侧另有 `PanelLeftClose` 显式收起按钮、折叠态导航区顶部有 `PanelLeftOpen` 展开按钮，均调同一 action。
  - 底部（FR-164/FR-132）：**全局主题切换器** `ThemeSwitcher`——主题色圆点（Jian 绿默认，兼容旧 `indigo` 存储值 / 青绿第二主题）+ 明暗（lucide 图标 + dropdown 三态直选）；语言与侧栏折叠控件，运维区另有工具菜单。版本与许可入口集中在「关于」页；退出登录已迁至顶栏账户菜单（FR-162）。切语言同步 `<html lang>` 见 `i18n`。
- **顶栏（FR-162，重排 FR-179，顶栏贯通 FR-334/ADR-071，`ConsoleHeader`）= 横跨整宽的全局顶栏**（T 型外壳：顶栏在上、其下「侧栏 + 工作区」一行；简约扁平、层次/间距精修）：
  - **左** = 品牌区 + 统一面包屑（FR-134，`BrandSegment` + `PageBreadcrumb` + 纯函数 `lib/breadcrumb.ts`）：品牌区（logo + 折叠开关）宽度经 CSS（`.jm-brand-segment`）与侧栏同步收放、右缘与侧栏右缘对齐连成一条竖线，顶栏下缘 = 侧栏上缘，左上角交界处合为连续横竖线（消除原侧栏 logo 区与页眉两条错位分割线的台阶）；其右为面包屑，按资源主轴渲染「平台 › 节点 › 服务器」或页面轨迹，父级可点跳转、末级加粗，打开服务器统一控制台时末级补服务器名。面包屑容器 `flex-1 min-w-0` 占据剩余宽度并可截断，把右侧操作区推到右缘（窄屏防翻屏）。原节点作用域下拉（FR-268）已下线，`selectedNodeId` 数据面保留（见本节方向段）。窄屏（<sm）侧栏隐藏，品牌区随之隐藏，顶栏回落为「面包屑 + 操作区」满宽。
  - **右（操作区，靠右对齐，FR-179）** = 常驻搜索框 + 集群概览徽标 + **统一通知铃铛**（FR-216）+ 账户菜单。槽位顺序 / 响应式可见性逻辑下沉纯函数 `components/console/header-layout.ts`（`HEADER_RIGHT_SLOTS`/`slotVisibility`/`searchBoxClass`，vitest 覆盖）：
    - **搜索框**已接入全局命令面板（`CommandPalette`）：点击或 `Ctrl/⌘+K` 打开，单输入框同时消费 `GET /instances/search` 的服务端实例搜索，并按统一导航真源 `flatNavItems(role)` 检索当前角色可达页面（另含节点与操作命令）；由 FR-162 的居中铺中部改为**靠右固定上限宽度**（`w-40 lg:w-52 xl:w-60`，ADR-071 尺寸下调）紧贴操作图标，窄屏（<md）隐藏。
    - **集群状态** 使用单一入口。展开后再读取节点和实例详情。页眉铃铛只统计待办，任务入口仅显示活动事项数量。个人偏好和刷新入口在账户菜单中。
    - **消息与任务** 见 [ADR-127](adr/127-operations-inbox.md)。控制面按稳定编号关联审批、执行任务和批次。最近七天及未结束事项按需加载，历史记录沿用原业务接口。每分钟补查近一天内缺失的终态站内信，每轮最多 100 条，不会重放实例操作。
- **右 = 工作区（路由页面 + 服务器统一控制台，FR-166/269）**：
  - 点实例 → 直接导航到 `/instances/:id` 并打开**服务器统一控制台**（`InstanceConsolePage`）：固定分区为概览 / 控制台 / 文件配置 / 监控 / 玩家 / 插件 / 备份定时 / 业务 / Bot，激活分区写入 `?tab=`，刷新可还原；顶部状态条提供运行态、节点、端口、在线玩家、TPS/MSPT 与启动 / 停止 / 重启 / 强杀 / 打开终端等操作。FR-166 可组合卡片画布仍保留为超级工作台 / 导播台等高级拼屏能力，不作为单服默认入口。
    - **概览排障布局**：概览为纯监控观测面——先指标（KPI 单行填充），随后最近日志与 TPS/MSPT 双纵轴曲线左栏、动态与告警时间线右栏双栏布局（lg 起分栏，行动态再长也只在栏内滚动）。配额与二进制版本两个**设置操作面**独立成「设置」页签（settings 能力全画像声明，含未知回退，任何实例可见）；配额收为单行摘要，来源/限流边界/待收紧/进程内作用域保留在可展开详情。最近日志复用已有实例 VL 联邦快照，以最多 30 行、200px 滚动区展示最新信息，加载/失败/部分覆盖与空态明确分离；只在概览活动时刷新，查看日志深链限定当前实例。卡片/列表和详情横幅共享启动/停止、待确认、确定失败语义，不编造游戏就绪进度。
  - **控制台 keep-alive 与跨服热缓存**（FR-295/296/414，见 ADR-067）：`/instances/:id` 不再直接挂 `InstanceConsolePage`，而由跨服热缓存宿主 `InstanceConsoleCache` 渲染——默认保活最近 6 个服、按实际可见终端数动态提升且硬上限 12（LRU，`lib/console-hot-cache.ts` 纯逻辑），每个成员一份 `<Activity mode>` 包裹的控制台，命中热集切 `visible` 瞬时呈现、未命中入列、超容按淘汰偏好（先无草稿者，草稿由 `lib/console-draft-registry.ts` 登记）整体卸载释放；配合 `Workspace` 把 `/instances/*` 路由 key 归并为固定值，实例间切换不触发路由级 remount。单服内部 9 个页签访问过即以 `<Activity mode="hidden">` 保活（DOM/本地状态保留、effects 卸载 → 隐藏页签轮询自动暂停），切回瞬时。**终端连接抽为模块级单例 `lib/terminal-session-manager`**（组件订阅制：行缓冲与 WS 常驻管理器，组件/页签卸载只解绑渲染层不断连；重连退避 FIX-B、一次性 token 现取 FR-140、401 诊断 FR-276 语义原样迁入），热集成员用 `pin`/`markVisible`/`markHidden` 联动——hidden 成员 WS 保持连接、闲置超 5 分钟自动断连降级、切回自动重连；LRU 淘汰 / 离开控制台 / 登出（`disposeAll`）即整体释放。**独立表面（FR-166 画布卡片 / FR-168 导播台）仍卸载即释放**（`release` 受 `pinnedIds` 约束，非 pin 即 dispose，ADR-035 资源模型不变）。
  - **统一卡壳** `WorkspaceCard`：grip 拖拽手柄（`draggableHandle=".workspace-card-grip"`，仅按住卡头 grip 才移动，卡内终端/编辑器交互不被吞）+ 实例·功能标签 + 全屏（临时最大化单卡）+ 关闭。卡 resize / 全屏切换后派发 `window` resize，触发终端 `fit` 与编辑器 relayout。
  - **惰性挂载**（承 ADR「未挂载卡不建 WS」）：仅渲染当前画布上的卡片，故终端 WS / metrics 轮询只对画布上的卡建立；未加入画布的功能不预渲染。
  - **预设（个人级 localStorage）**：命名保存画布布局（纯函数 `lib/workspace-preset.ts` 序列化/校验/规整 + `lib/workspace-card.ts` 卡片类型目录，vitest 覆盖）。内置「快捷预设」= **运维台**（默认：大终端 + 状态 + 资源）/ 纯终端 / 资源；用户可「另存为」自定义预设、删除。画布/卡片/预设运行态由 `stores/workspace.ts`（Zustand，按实例 id 记忆，各卡自管 dirty）承载，**不进 URL**（与 `console.ts` 的侧栏/选中态分离）。`/instances/:id` 由 `InstanceDetailPage` 直接挂载服务器统一控制台；需要拼屏时从超级工作台或导播台进入画布能力。
  - **文件**段 = 共享资源管理器 `components/explorer/ResourceExplorer`（FR-070）：左懒加载目录树（`FileTree`）+ 右目录内容（`FileList` 多选/右键/拖拽源）/ CodeMirror 编辑器（`editor/CodeEditor`，多格式高亮 + Ctrl+S 拦截保存接 FR-051 历史）。交互全集（新建文件夹/重命名/删除/剪切复制粘贴/树内拖拽移动/拖拽上传/单文件流式与多选 zip 批量下载/shift·ctrl·全选多选）抽为纯函数（`selection`/`clipboard`/`paths`/`language`，vitest 覆盖）；删除/回滚走 `DangerConfirm`（FR-059），历史版本经右侧抽屉 `VersionDrawer`。`ResourceExplorer` 接受可选 `config` 能力注入（编辑器插槽 / 左栏插槽 / 配置版本抽屉），不注入即为纯文件资源管理器。**此组件为 FR-071/073/074/075/082/083/084 复用地基**。归档浏览/反编译（FR-075）叠加为右栏互斥面板：`FileList` 双击/右键按 jar/zip→`ArchiveViewer`（内部条目子树 + 点文本条目只读查看 + 点 `.class` 触发反编译）、`.class`→`DecompileViewer`（只读 Java 源码），与文本编辑器三者互斥占用右栏；API client `api/archive.ts`，只读端点不触碰写操作。
  - **共享文件浏览器** `components/file-browser/FileBrowser`（FR-213）：**展示型、数据源经 props 注入、不耦合具体后端**的只读浏览组件——左目录树/列表（`FileBrowserTree`，支持「懒加载分层」与「扁平全量+`tree.ts` 建树」两形态）+ 右内容预览（`FilePreview` 复用 `editor/CodeEditor` 只读多格式高亮；二进制/超大/错误**显式降级**为「不可预览+下载兜底」）。数据/下载/操作全经 `FileBrowserSource`/`FileBrowserAction` 契约注入（组件主体不 import 任何后端 api）；实例工作目录适配器见 `file-browser/sources/instanceSource`（二进制=NUL 字节、超大=1 MiB 阈值判定）。实例「资源卡片」（`console/InstanceResourceCard`）= 「管理」Tab 全功能 `ConfigExplorer`（能力不减）+「文件」Tab 纯文件 `ResourceExplorer`（通用 `fileVersions` / diff / 回滚生产入口，FR-204）+「浏览」Tab 共享 `FileBrowser`；客户端分发文件预览（FR-214）复用同一组件喂 manifest 数据源（`sources/clientDistSource`，经管理面 sha256 端点读已上传制品文本）。**发布编排页（FR-250）尚未上传时的内容预览另有 `sources/localDraftSource`**——直接读浏览器内 `File` 文本（同一 NUL/1 MiB 降级口径），零网络、无 sha256 依赖。
  - **配置**段 = `components/config-explorer/ConfigExplorer`（FR-071）：**复用 `ResourceExplorer`** 并注入配置能力——打开文件改用 `ConfigFileEditor`（schema 表单/文本双模式 + 跨文件校验 + Ctrl+S 存**配置版本**，FR-031；文本模式复用共享 `CodeEditor` 多格式高亮）；左栏顶部 `FavoritesBar`（收藏书签存 `localStorage`，纯函数 `favorites.ts` + 已发现配置面板 `GET /configs/discover` 递归全部配置，分组纯函数 `discover.ts`）；历史经 `ConfigVersionDrawer`（FR-031 配置版本/diff/回滚）。树/列表本身呈现工作目录全部文件，满足「目录树呈现自动发现的全部配置」。原独立三栏 `ConfigEditor` 已移除。
  - 其余路由在工作区按路由渲染。**总览页（`OverviewPage`）** = 环形仪表盘 + 跨节点聚合历史曲线（FR-060：总 CPU/内存/在线玩家）+ 异常实例 / 近期任务 / 活跃告警三栏一屏速扫（各最多 5 条、独立加载/空态/错误降级，FR-271）+ 虚拟渲染密集实例表（mock 模式 1000+ 服务器时仅渲染可视窗口）；**节点页（`NodesPage`）**：未选节点时显示集群指标、运行概览、筛选和默认卡片墙；保留显式 `?layout=list` 表格、活跃/归档切换与分页。卡片按内容定高，展示 IP、系统、硬件、CPU/内存/磁盘水位与容量、实例数、隧道和心跳；表格行高与动态分页计算同源，宽度足够时不强制横滚。选中节点通过 `?node=<id>&tab=<tab>` 进入对象详情，保留身份与操作、资源仪表、概览/实例/运行时/制品缓存/端口/监控等分段。**服务器页（`InstancesPage`）**：服务端分页搜索与聚合、默认卡片及显式 `?view=list` 列表；卡片从节点表注入真实 host，与游戏端口组合为连接地址，未分配端口不猜默认值。运行态已挂载卡片读取实时指标，CPU/内存缺测与人数/TPS 可用位分别处理，选择和生命周期确认沿用页面级流程。顶部 `InstanceRuntimeOverview` 复用范围内状态聚合绘制分布图；本页近一小时有效采样汇总 CPU、堆内存、后端人数和 TPS，并显示采样覆盖，不冒充全平台实时汇总，不额外逐服轮询。**设置分类** 使用 `/settings?tab=…` 记录选中的面板。切换时保留设置导航和滚动容器，未保存的平台配置由同一个切换确认流程处理。关于与助手配置仅在内容区按需加载，保留原独立地址及其权限。**关于页（`AboutPage`，`/about`）** 从平台管理和设置分类进入，展示 `/system/info` 返回的面板版本、构建注入的前端版本及仓库 LICENSE 全文。平台管理员可继续进入第三方依赖清单。**开源许可页（`LicensesPage`，`/licenses`，FR-135）** = 构建期 `scripts/gen-licenses.mjs` 扫描 control-plane-web(pnpm) + Go(go-licenses) + client-updater(Gradle runtimeClasspath) + ServerProbe(Gradle taboo 发行依赖) 四个发行来源，任一来源为空即失败，生成 `apps/control-plane-web/public/licenses.json`（静态资源、非 `/api`）；页面提供包名搜索 + 运行时/开发分区计数 + 表格 [包名·版本·许可证·作者] + 行内展开许可证全文。Bot Worker 已改为 Go mcbot，不再有 bot-worker npm 发行源。
  - **跨实例超级工作台（FR-167，`/super`，集群域独立入口，复用 ADR-034）**：把可组合画布的作用域从「限当前实例」扩展为**跨实例**——同一画布并存任意实例的卡（如 4 个不同实例终端拼监看墙）。两作用域在 `stores/workspace.ts` 清晰并存：单实例画布 `canvasByInstance[id]`（卡省略 instanceId，按实例 id 记忆）与超级工作台 `superCanvas`（**卡显式携带 `instanceId`**）。页面 `components/console/SuperWorkbenchPage` = 左侧可收起**实例库** `InstanceLibrary`（搜索实例 + 实例展开看 6+ 功能；**HTML5 原生 DnD 拖拽源**：拖实例=加该实例默认卡组、拖功能=加单卡、多选批量拖=一次拼监看墙；放置区 dragover 高亮 + 松手落位）+ 右侧跨实例画布（复用同一 `WorkspaceCard` 卡壳与网格、**惰性挂载**未上画布的卡不建 WS）。卡片所属实例名由 `WorkspaceCard` 按 `instanceId` 自解析（每卡可属不同实例）。**跨实例预设**与单实例共享同一份 `userPresets` localStorage（`lib/workspace-preset` 序列化扩为携 `instanceId`，**向后兼容**无 instanceId 的旧预设）。拖拽载荷的序列化/解析与「载荷→卡片」「跨实例卡去重（同实例同功能去重，多实例同功能并存）」抽为纯函数 `lib/instance-library.ts`（vitest 覆盖）。
  - **服务器运维卡** 与业务页共用实例能力清单，挂载时和每隔 30 秒刷新。按 `serverops` 完整清单独立挂载各区块并控制写入入口。旧版未完整声明动作时沿用原调用流程，获取清单失败时暂停派发。服务端独立核验每次调用的权限。
  - **工作区导播台（FR-168，`/director`，集群域独立入口 / 超级工作台工具栏「导播台」按钮进，ADR-035）**：在多个**场景**（= FR-167 跨实例预设）间像 OBS **瞬切零延迟** + 缩略图条 + 定时轮播。页面 `components/console/DirectorConsolePage`：① **场景缩略图条** `DirectorSceneStrip`（一排场景，点击 / 数字键 1-9 / ←→ 瞬切；三态指示——active 主色脉动 / 预热绿点 / cold 灰点；右侧并发上限滑杆）；② **舞台**把所有**预热场景的画布同时挂载**（`DirectorCanvas`，只读网格复用 `WorkspaceCard` 卡壳），仅 active 可见。**核心 = ADR-035 预热并发模型**：要瞬切零延迟，目标场景的卡 WS 必须**已保活**；但多场景同时全速渲染会过载浏览器（WS 同域 ~6 连接 + 多 xterm/图表重绘吃满 CPU），故——**场景三态状态机**（纯逻辑 `lib/director.ts`，vitest 覆盖 LRU 驱逐 / 状态转移 / 轮播序列）：激活唯一 + **预热是受并发上限约束的集合**（默认保守 3，可配 1~6），新预热超限按 **LRU 驱逐**最久未激活的预热场景（降 cold，下次切换重连）；**非激活降频 / 暂停渲染**——非激活场景的 `DirectorCanvas` 用 `content-visibility:hidden`（浏览器跳过整棵子树布局/绘制）+ 终端经 `lib/director-render.ts` 的 `DirectorRenderProvider active=false` 让 xterm **暂停 render 但 WS 继续收数据进缓冲**（`Terminal.tsx` 加 paused 模式累积输出），切回一次性 flush。**cold 场景不挂载**（不建 WS）。导播台运行态（场景定义 + 状态机 + 轮播）由 `stores/director.ts`（Zustand，场景/上限/轮播间隔 localStorage 持久）承载，**纯前端**——只管理既有终端/监控 WS 的保活与渲染节流，不新增协议、不逾越进程边界（守架构不变量）。**真机多连接压测为硬验收维度**（单元只覆盖状态机逻辑）。
- **设计系统（FR-061 + FR-163 视觉底座 + FR-267 A+C 收口 + FR-273 组件包）**：CSS 变量 token 驱动；默认亮色为 **A+C Jian 绿 `#158053`**，辅助钴蓝 `#2563EB`，结构色为背景 `#F5F6F8` / 面板 `#FFFFFF` / 边框 `#D7DCE3`，状态色系继续由 success/warning/danger/info 与阈值 helper（见 `@jianmanager/ui/lib/threshold`）驱动。**设计底座 token（`index.css`）**：`--primary: #158053`、`--brand-forest: #158053`、`--brand-cobalt: #2563EB`、`--radius: 0.375rem`、`--workspace-bg-image` 指向 A+C 背景素材；暗色模式按 B 高密度专业运维方向保留更深表面层级。**交互细节（FR-176/244/267）**：卡片/行/chip 原语 hover 只换阴影不位移；输入焦点环使用 `ring-2 + ring-ring/40`；全局 motion token（`--motion-duration-fast/normal/slow/route`、`--motion-easing-standard/emphasized`）在 app 与 `@jianmanager/ui` 两侧暴露，侧栏、顶栏、路由、移动导航面板、工具条与固定顶层进度条 `TopLoadingBar` 均引用同一时长/缓动；React Query 请求/变更忙碌时进度条进入循环加载态；`prefers-reduced-motion` 下保留切页/进度条状态反馈动画，仅关闭平滑滚动；全局主题化细滚动条随明暗 + 双主题自适配。**通用组件包**：`packages/ui`（FR-283 迁仓库根，见 ADR-064）以 `@jianmanager/ui` **pnpm workspace 真依赖**（源码 exports，消费方 Vite 直接转译；Tailwind 侧各 app 显式 `@source` 声明其源码为扫描源）暴露 Button / Panel / StatCard / StatusBadge / SummaryChips / Table / Form primitives、`RangePicker` / `TimeSeriesChart` / `MonitorChart` / `MetricsOverviewStrip` 等通用 chart，以及 `utils` / `threshold` / `brush` / `chart-hover` / `monitor-metrics` helper；旧 `web/src/components/ui`、第一版通用 chart 与 helper 入口保留兼容 re-export。**控件博物馆**：`apps/ui-museum`（原 `web/wiki`，FR-283 更名迁移）是独立 Vite workspace 应用，直接消费 `@jianmanager/ui` 展示 Foundation / Actions / Forms / Data / Overlay / Monitoring 控件矩阵。**弃 shadcn `Card` 松散用法**（`card.tsx` 标 `@deprecated`，eslint `no-restricted-imports` 阻断新引入，见 ADR-032）。**全局双主题（FR-164）**：组件层零硬编码品牌色，品牌色全经 CSS 变量（`--primary`/`--primary-foreground`/`--accent`/`--accent-foreground`/`--ring`/`--brand-shadow`/`--chart-1`）。第二主题青绿 `#14B8A6` 仅在 `index.css` 用 `[data-theme="teal"]` 与 `[data-theme="teal"].dark` 覆盖这组品牌变量（结构色/状态色不动）；Jian 绿为默认（无 `data-theme` 即承 `:root`/`.dark`，兼容旧 `colorTheme: indigo` 存储值）。**主题色（`colorTheme: indigo|teal`）与明暗（`light|dark|system`）正交、各自 `localStorage` 持久**；纯逻辑下沉 `lib/theme.ts`，`stores/theme.ts` 统管两轴。**主题/明暗初始化提到 app 入口**（`main.tsx` 在 React 挂载前 `initThemeFromStorage()` 套 `<html data-theme>` + `.dark`），登录/初始化页也套主题且首屏无闪。一处切（侧栏底部 `ThemeSwitcher`）全站 CSS 变量实时跟变（按钮/曲线/选中态/进度条随主色）。仍基于 shadcn/ui + Tailwind v4 + OKLCH，不引入新框架。
- 暗色/亮色主题与 i18n（zh/en）正常；选中实例/节点为客户端 UI 状态，不进 URL。
- **响应式基线（FR-163）**：栅格断点沿用 Tailwind `sm/md/lg/xl`（如总览 KPI `grid-cols-1 sm:grid-cols-2 md:grid-cols-3 xl:grid-cols-6`），页面壳 `jm-page-stack` 全宽流式铺满工作区，页眉与工具条允许换行；卡片原语 `Panel`/`StatCard` 流式宽度自适应、不破栅格。移动端工作区底部预留导航安全区，避免底部导航遮挡主要操作。

### 8.3 页面结构

#### 首次启动引导 `/setup`

独立于 Dashboard 布局的全屏页面，无需认证。首次启动时（数据库中无管理员账号）自动跳转。

```
┌──────────────────────────────────────────────────────┐
│                                                      │
│            ┌──────────────────────────┐              │
│            │  🎮 JianManager          │              │
│            │  欢迎使用，请设置管理员账号  │              │
│            │                          │              │
│            │  用户名: [______________] │              │
│            │  密  码: [______________] │              │
│            │  确  认: [______________] │              │
│            │                          │              │
│            │  [    开始使用    ]       │              │
│            └──────────────────────────┘              │
│                                                      │
└──────────────────────────────────────────────────────┘
```

**API**: `GET /setup/status` → `POST /setup` → 自动登录跳转 `/`

#### 总览仪表盘 `/`

```
┌──────────────────────────────────────────────────────┐
│  概览卡片行                                            │
│  ┌────────┐ ┌────────┐ ┌────────┐ ┌────────┐        │
│  │ 节点    │ │ 实例   │ │ 运行中  │ │ Bot    │        │
│  │ 3 在线  │ │ 12 总计 │ │ 9 运行  │ │ 45 连接│        │
│  └────────┘ └────────┘ └────────┘ └────────┘        │
│                                                      │
│  ┌──────────────────────┐ ┌──────────────────────┐  │
│  │ 最近告警              │ │ 最近操作日志          │  │
│  │ • CPU > 90% @node-01  │ │ • admin 启动 sv-01   │  │
│  │ • 内存 > 85% @node-02 │ │ • admin 备份 sv-03   │  │
│  └──────────────────────┘ └──────────────────────┘  │
│                                                      │
│  节点资源概览                                          │
│  ┌────────────────────────────────────────────────┐  │
│  │ node-01  CPU ████░░ 65%  MEM ██████░ 78%      │  │
│  │ node-02  CPU ██░░░░ 30%  MEM ████░░░ 50%      │  │
│  └────────────────────────────────────────────────┘  │
└──────────────────────────────────────────────────────┘
```

**数据来源**: `GET /nodes`, `GET /instances`, `GET /alerts/events`, `GET /audit`

#### 告警管理 `/alerts`

`AlertsPage` 保留规则 / 事件 / 通道三 Tab：规则按 `triggerType` 动态展示指标、关键字、玩家事件匹配与节点 / 实例目标选择；事件列表支持级别、触发类型、规则、通道类型、确认 / 恢复、关键字、时间范围与分页筛选；通道页管理 webhook、邮件、钉钉、企业微信、飞书、Discord、Telegram、QQ 机器人、站内等通道。告警事件仍按 ADR-048 作为认证用户全局可见的运维事件进入统一通知流，确认或全部已读后同时刷新 `/alerts` 与 `/notifications` 读侧缓存。

#### 节点列表 `/nodes`

```
┌──────────────────────────────────────────────────────┐
│  节点管理                    [筛选: 全部/在线/离线]     │
│                                                      │
│  ┌─────────────────────────────────────────────────┐ │
│  │ 名称       │ IP           │ 状态  │ CPU  │ 内存  │ │
│  │ node-01   │ 10.0.0.1     │ 🟢在线 │ 65%  │ 78%  │ │
│  │ node-02   │ 10.0.0.2     │ 🟢在线 │ 30%  │ 50%  │ │
│  │ node-03   │ 10.0.0.3     │ 🔴离线 │ --   │ --   │ │
│  └─────────────────────────────────────────────────┘ │
└──────────────────────────────────────────────────────┘
```

**点击节点** → 节点详情页（指标图表、实例列表、资源使用）

节点维护只影响新调度。创建实例与退役节点在事务中核对同一节点，避免写入已归档节点。下线或归档清理时检查隧道和关联实例，同一事务更新实例、组织分组、版本绑定及代理注册，不委托 Worker 删除目录。

排空与批量、滚动操作共用实例委托。面板按实例串行派发，在操作序号和超时保护下等待 Worker 停服回执。只有节点归属、操作序号与落库状态匹配才计入成功。滚动控制按编排编号串行，等待数据库时释放运行态注册表的锁。最后一批执行完成即结算。

节点心跳先采集实例状态，再采集指标。一次采集可能跨过整次启停。面板保留已完成操作的终态，忽略迟到的过渡态。已确认的运行或停止状态与心跳相反且反向隧道可用时，面板按节点读取一次 Worker 内存清单，整批共享一秒的核对预算。冲突未核实则等待下一拍，不按实例重复查询。正常心跳不增加往返。没有隧道时仍按原有心跳对账，不直连节点。

容器启动回执丢失时，Worker 按这次创建返回的容器 ID 查询引擎。若已运行则恢复输出、控制台和退出监听，未确认时保留启动中的登记并在后续查询中复核。下次启动只清理已停止且管理标签与目标实例一致的容器。

#### 控制台内容滚动

首页、服务器列表和节点页共用工作区的纵向滚动容器。表格只在列宽不足时横向滚动。服务器卡片按工作区可视高度和内容偏移计算虚拟窗口。实例终端和文件工具使用独立滚动区。

首页仪表、明细标题和状态判断使用同一份集群统计。打开仪表后才获取受管资源明细，桌面悬停和点击固定共用一套状态，窄屏使用底部抽屉。切换明细分区只滚动浮层内部。手动刷新时同步更新当前展示的首页查询。

AI 助手桌面页的对话区和摘要栏各自滚动，窄屏下的建议与摘要可沿页面向下浏览。独立页和浮窗都以消息区为虚拟列表的滚动容器，流式回复只跟随消息末尾，输入区保留在消息区下方。

服务器和节点按当前页选择，操作栏复用结果行，选中后停靠在工作区顶部。操作数量由当前选择和执行条件共同确定，窄屏使用可滚动对话框。节点自动条数依据工作区可视高度计算，避免内容高度和页容量互相影响。

#### 实例列表 `/instances`

服务器列表（FR-618、FR-619、FR-622）在同一个控制台外壳内提供卡片、列表和分组。卡片按内容区实测宽度排列。手机使用精简表格、筛选弹窗和批量操作弹窗。

卡片与列表共用当前页可见实例的选择集和操作能力。批量确认固定目标清单，重新确认前不会因实时推送扩大范围。桌面和手机均可展开状态详情、前往终端、查看文件或管理代理后端。删除需输入实例名称，批量与滚动强制关服需输入 `FORCE`。

浏览器从 `GET /instances/events` 订阅授权范围内的状态变化，合并短时间内的通知。Worker 的 `state_change` 可能先于数据库提交。面板在生命周期回写或长任务结束后另发 `instance_refresh`，引导重新读取实例与聚合信息。内部日志告警使用独立的完整事件订阅。

**点击实例名** → 导航到 `/instances/:id` 并打开该实例的**服务器统一控制台**（见 §8.2「右=工作区」，FR-269；控制台顶部含启动/停止/重启/强制终止 + 打开终端，固定分区含概览 / 控制台 / 文件配置 / 监控 / 玩家 / 插件 / 备份定时 / 业务 / Bot）；FR-166 可组合卡片画布保留在超级工作台 / 导播台作为高级拼屏能力。

**查询与布局（FR-247、FR-622）** 服务器页面和组织目录共用分页查询。浏览器将搜索、筛选、排序、分组方式、折叠集合、视图和页码存入 URL。控制面先求用户组及令牌可见范围，再应用组织分组子树、网络群组、节点、环境和标签，最后按白名单字段及实例 ID 稳定分页。组织成员条件用子查询去重，多组归属不会增加统计数。

`GET /instances/search` 返回 `{items,total,page,pageSize}`。`GET /instances/aggregate` 按状态、节点和角色计数，补齐零值。状态栏省略当前状态条件，其余条件与列表一致。卡片按工作区可视范围虚拟渲染，平铺和分组表格按页渲染。超过 50 台时按工作区可视范围分批读取指标与业务状态。表格按名称单元格的可用宽度分行显示运行配置。运行中的代理缺少 CPU 或堆内存时序时，仅在该行可见时复用实例详情的实时读数，进程内存不写入堆内存序列。页面滚动位置按 `pathname+search` 存入 sessionStorage。其他页面仍可使用返回完整数组的 `GET /instances`。

**组织分组（FR-165、FR-133）** `instanceGroupId` 表示资源目录，`networkId` 表示网络群组，`groupId` 表示用户组。桌面目录用侧栏，窄屏使用弹层。分组树支持名称搜索、展开匹配分支、键盘选择及子树内实例去重计数。通过 `/instance-groups` 读写分组，不改变用户权限与网络拓扑。跨层移动通过 `parentId` 完成，同层排序提交目标锚点 `beforeId`。多选拖拽仅增加成员关系，直接移出不修改子组。组内排序与批量加入分别使用事务。

**实例操作** 复选框和 Shift 连选依据当前可见行去重。确认前复核实例身份、状态和进程号，选择范围变更后清除已失效目标。批量编排在同一任务内串行处理暂停、继续、取消和终态，落库成功才通知执行中的批次。手工创建与自动分配按同一把端口锁校验登记。心跳在核对节点归属、生命周期代次与派发窗口后同步受管根进程号，托管模式使用 wrapper PID。

**现有目录导入** 就地接管保留原目录。搬迁先在控制面预留实例和端口，成功后才注册到 Worker 并同步拓扑。实例行的 `import_state` 独立于进程状态和错误提示，预检和心跳不能改变目录归属。未确认搬迁完成的目录不参与节点重连重推，搬迁期间拒绝删除。控制面重启后，中断的任务标记为失败，保留原始文件供人工核对。

**状态采集** Worker 查询本机游戏名单时，IPv4 和 IPv6 回环握手共用一次超时预算。单个手动 Bot 的运行状态以 Worker 成功返回的清单为准，控制面写回前核对期望状态代次。Linux 主机进程列表只读取内核短名，不使用命令行补全。文件采集器将原始字节位置随事件写入日志库，多行合并、轮转冲刷和归档读取沿用联邦游标的同秒排序规则。

**详情工作区** 点击名称打开 `/instances/:id`。顶部从实例属性提取启动方式、Java 版本、堆参数和入口文件名，省略任意命令参数、私有目录和环境变量。任务摘要按实例请求，优先读取在途任务。终端、文件、配置和监控等页签沿固定高度的布局链使用剩余空间，内部内容独立滚动。手机页签支持横向滑动和菜单选择，设置面板同时提供调序按钮。

实例页展开筛选时通过 `GET /instances/filter-options` 请求跨页候选，翻页或换排序时复用同一份候选。控制面在权限、节点和群组范围内只读取标签列，返回去重后的环境和标签值。每个下拉框受另一个下拉框的条件约束。统计仍使用全部传入条件。筛选按 JSON 数组元素匹配，分页与计数使用同一查询条件。

#### 实例控制台日志与沉浸模式

`/instances/:id?tab=terminal` 的 `TerminalPane → InstanceConsoleView` 已按 ADR-086 拆开输出和输入：
输出区消费 `terminalSessionManager` 的 5000 行环形缓冲，默认等高虚拟渲染。窄屏默认换行时按容器宽度估算并校正可见行高。进程启动或断开时只切换输出，命令栏保持挂载。列表保留 ANSI
着色、级别过滤、搜索、Java 堆栈折叠和按 `seq` 的跨行锚点选择；命令区是原生 `<input>`，整行
通过既有 `stdin` WS 消息下发，历史/补全/多行粘贴保护在前端完成。组件卸载只退订渲染，连接与
缓冲仍由 ADR-067 的管理器保活。

历史回溯使用同一个 `/logs` 读接口的 `(time,id)` 游标模式（`limit`/`cursor`，见 API.md）：实时新
日志插入表头不再让 OFFSET 翻页重复或漏行。数据库页完整取回后才按级别过滤，避免 stdout/INFO
形式落库的 Java 调用栈帧被精确 `level=error` 查询截断。

控制台可按 F11 进入 `ConsoleImmersiveMode`：portal 覆盖路由壳，以顶部工作台头部展示当前实例、
TPS/在线/CPU、退出和布局操作；多实例/最多 4 个 pane 的分屏、切换实例、聚焦、最大化和关闭全部
由可见按钮完成。沉浸 pane 直接复用鼠标锚点选择、堆栈复制和 HTTP 剪贴板兜底，**不注册 `Ctrl+B`、
tmux 前缀键或键盘复制模式**。它与 `/super` 的鼠标画布、`/director` 的场景播放并存：前者适合自由
拖拽，后者适合预设瞬切，沉浸模式适合单次排障时的专注工作面。

#### 可组合卡片画布（超级工作台 / 导播台高级拼屏引擎）

单服默认入口已是固定分区的**服务器统一控制台**（FR-269 / ADR-056，见上「点击实例名」），可组合卡片画布不再作为单实例默认工作区、也不再有单实例画布路由。该画布引擎（FR-166，取代 ADR-030 的固定分屏方向）保留为**跨实例超级工作台**（FR-167，`SuperWorkbenchPage` + `SuperWorkbenchToolbar`，`/super`）与**工作区导播台**（FR-168，`DirectorConsolePage` + `DirectorCanvas`，`/director`）的高级拼屏能力：任意实例的功能卡自由拖拽 / 缩放拼合、命名预设个人级持久化（`stores/workspace.ts`、`workspace-card` / `workspace-preset`）。示意：

```
┌──────────────────────────────────────────────────────┐
│ 超级工作台（跨实例）                  [预设▾][+加卡][💾]│  ← 画布工具栏（SuperWorkbenchToolbar）
│  实例库拖拽添加 · 卡片携各自 instanceId                 │
│  ┌──────────────────────────┐ ┌────────────────────┐  │
│  │ ⠿ 终端  Survival          │ │ ⠿ 服务器状态        │  │
│  │  (DOM 日志经 CP WS 中转)  │ │  (在线/世界/运行态) │  │
│  │                          │ ├────────────────────┤  │
│  │                          │ │ ⠿ 资源（文件+配置） │  │
│  └──────────────────────────┘ └────────────────────┘  │
└──────────────────────────────────────────────────────┘
```

**画布工具栏**（`SuperWorkbenchToolbar`，FR-167）：标题 + 跨实例快捷预设 ▾ / 添加卡片 / 另存预设；跨实例画布无「当前实例」，故不含单实例生命周期操作，卡片来自左侧实例库拖拽、各携自己的 `instanceId`。导播台（`DirectorCanvas`）为只读播放视图，不可编辑布局。单实例生命周期（启动 / 停止 / 重启 / 强制终止 + 打开终端）由服务器统一控制台状态条承载（FR-269，见上）。与全局顶栏（FR-162/179）同色系同圆角（`bg-card/40` + 语义令牌，明暗 + 双主题随 CSS 变量切换）。

- **卡片类型**（各复用既有面板，惰性挂载，未上画布不建 WS）：
- **终端** — 输出/输入分离的控制台（DOM 虚拟日志列表 + 原生命令栏，经 CP `/ws/terminal` 中转，`TerminalPane`；FR-281 后 CP→Worker 段优先走 TerminalSession gRPC 桥）
  - **资源** — 文件 + 配置**合一**（`ConfigExplorer` = `ResourceExplorer` + 配置能力，承 FR-130）：文件树 + CodeMirror 编辑器 + 配置 schema 双模式/校验/版本 + 收藏
  - **插件** — 插件安装与管理（`PluginManager`）
  - **监控** — FR-060 历史曲线 + 实时指标（`MetricsSegment`）
  - **服务器状态** — 在线玩家 / 世界 / 运行态（`ServerStateSegment`）
  - **业务 / 经济 / 背包（JBIS）** — `BusinessSegment` / `EconomySegment` / `InventorySegment`
  - **Bot** — 该实例关联的 Bot（`BotSegment`）
- **快捷预设**（原 Tab 降级而来，个人级 localStorage）：内置「运维台」（默认 = 大终端 + 状态 + 资源）/ 纯终端 / 资源；可「另存为」自定义预设。
- **备份** 仍可经实例列表/详情操作入口与既有 `useBackups` API 使用（不再占工作区固定 Tab）。

#### 创建实例 `/instances/new`

手动创建依次选择节点、类型、角色和启动方式，填写启动命令并确认。模板提供初始类型和命令。Docker 实例另有镜像、环境变量和限额步骤，节点检测失败时不提交。创建后按名称定位新记录。用户可在完全停服后通过编辑配置修改登记端口。

一键搭建、搭建代理和导入在服务器列表内使用可滚动对话框。SpongeForge 走安装器流程，代理启动前须有启用的后端注册。异步导入在数据库预留目标路径时同时写入 `import_state=pending`，成功搬迁后再注册到 Worker。单实例补注册和整节点重推均跳过未就绪目录。控制面重启时将未确认的搬迁置为失败，删除此类记录不会删除磁盘目录。

#### Bot 管理 `/bots`（全局总览，FR-040 / ADR-009：聚合优先、永不全量铺开）

舰队页通过 `GET /bots/summary` 获取状态分布，按实例、节点、状态或行为聚合展示，展开分组时才分页请求 `GET /bots`。单个 Bot 通过 SSE 查看遥测，批量操作经过 `POST /bots/batch`。从实例分组进入工作区时，桌面并排显示终端和 Bot，窄屏直接打开 Bot 页签。

游戏交互使用独立的 `botgame.v1.BotGameService`。控制面和 Worker 复用节点反向隧道，Worker 在对应分片复用与 mcbot 通信的 Unix socket。快照与动作不启动新进程。Worker 核对运行时归属，mcbot 根据独立连接标识、世界轮次、窗口版本与目标距离拒绝过期操作。旧版通道不支持时明确返回错误。协议从 `proto/bot_game.proto` 生成，运行 `scripts/gen-bot-game.sh`，设置 `MCBOT_DIR` 可同步独立构建所需的 Go 绑定。

测试调度在控制面运行。每个 Bot 在计划期间独占写操作，单步限时，失败和取消均停止后续步骤。转服依赖入口检查和目标服名册。动作回执和状态观测分开记录，消息断言从发送前的接收游标向后查找。测试报告按 Bot 限量保存在控制面进程内，不在重启后重放。用户可下载方案和报告。

独立 Bot 的操作台在实例和舰队入口共用。单体状态由控制面转发 Worker 事件流，订阅期间结合玩家名册核对实际位置。批量生命周期与行为走 `/bots/batch`，按项处理失败和跳过。多选消息、转服只对显式选中的独立 Bot 有界并发下发。控制面在下发和写入前按会话或批次归属拦截手动操作，Worker 复核运行时归属。压测成员保留会话自身的命令调度、失败重试、停止和回收。

实例和全局入口共用快速压测对话框。实例入口固定当前目标，地址和端口可核对修改。面板保存离线空闲行为与稳定负载快照，预检返回容量分配、阻断原因和短期启动凭据。凭据仅保留在当前弹窗中。修改参数会创建新快照，恢复已保存会话会重新预检。V2 会话必须提交有效凭据，兼容入口只服务旧会话。

Minecraft Java 代理和后端的能力画像均包含 Bot。通过 `GET /topology` 找到目标子服的注册入口，选择后调用 `GET /bots/route-check`。控制面核对两端的访问范围，沿 Worker 反向隧道读取代理和子服配置。实际连接使用代理监听地址，目标子服仍是会话的归属实例。预检及启动复核入口快照，转服命令走已有命令调度，仅在用户明确勾选后保存。

会话展开区、实例列表和会话 Bot 明细用游戏名匹配 `GET /players` 返回的可见后端名册。Worker 状态、探针实际观测和目标是三项独立信息。名册采样缺失、同名或转服的短时重叠都须保留不确定性。旧会话也可分页查看每个 Bot 的状态。用户按需打开单个 Bot 的进退服轨迹时，复用有权限的联邦实例日志查询，限定会话时间、游戏名和 100 条上限，区分代理转发和后端加入事件。

舰队和实例从 `GET /bots/stress-sessions?runState=active` 分页读取最近的运行，实例额外限定 `instanceId`。会话页按关键字、实例和状态在服务端筛选。授权范围在计数和分页之前生效，实例名按页批量补齐。列表区分已登记、已连接和失败数量，停止请求受理后等待服务端确认终态。

#### 用户管理 `/users`

```
┌──────────────────────────────────────────────────────┐
│  用户管理          [+ 创建用户] [+ 邀请成员]          │
│                                                      │
│  ┌─────────────────────────────────────────────────┐ │
│  │ 用户名    │ 角色       │ 所属组   │ 状态  │ 操作 │ │
│  │ admin    │ 平台管理员 │ --      │ 🟢启用│ ✏️🗑 │ │
│  │ alice    │ 组管理员   │ Team A  │ 🟢启用│ ✏️🗑 │ │
│  │ bob      │ 组成员     │ Team A  │ 🟢启用│ ✏️🗑 │ │
│  └─────────────────────────────────────────────────┘ │
└──────────────────────────────────────────────────────┘
```

> FR-405 关闭匿名 `/auth/register`：管理员可直接创建任意有效角色/状态，或签发仅成员、7 天有效、可撤销的一次性邀请。邀请令牌只在创建响应和邮件链接的 URL fragment 中短暂存在；公开 `/invite` 页面读取 fragment 后调用接受接口并自行设置凭据。受邀成员不自动加入用户组。

#### 用户组管理 `/groups`

```
┌──────────────────────────────────────────────────────┐
│  用户组管理                   [+ 创建组]              │
│                                                      │
│  组: Team A [编辑] [删除]                             │
│  成员: alice (管理员), bob (成员) [+ 添加成员]         │
│  配额: 实例 3/10 | Bot 15/50 | 存储 2.1G/10G         │
│  分配实例: Survival, Creative [分配实例]               │
│                                                      │
│  ─────────────────────────────────────               │
│                                                      │
│  组: Team B [编辑] [删除]                             │
│  ...                                                 │
└──────────────────────────────────────────────────────┘
```

#### 定时任务 `/schedules`

```
┌──────────────────────────────────────────────────────┐
│  定时任务                     [+ 创建任务]            │
│                                                      │
│  ┌─────────────────────────────────────────────────┐ │
│  │ 名称         │ 实例      │ Cron     │ 操作   │启用│ │
│  │ 每日重启     │ Survival  │ 0 4 * * *│ restart│ ☑ │ │
│  │ 每周备份     │ *         │ 0 3 * * 0│ backup │ ☑ │ │
│  └─────────────────────────────────────────────────┘ │
└──────────────────────────────────────────────────────┘
```

#### 日志工作台 `/logs`

Workspace 将 `/logs` 纳入固定视口路由，`PageShell fixed`、内容区的 `min-h-0` 与日志区内部滚动共同约束高度；分页/状态 footer 留在屏内。顶部洞察、筛选、覆盖状态和结果壳使用稳定槽位，加载、错误、刷新、跟随不因整块卸载挤动日志列表。来源名称优先展示实际实例/节点名，无法解析时保留可辨认的 ID。

实例分页时 `LogTimeline` 保留当前页 100 行 DOM（进程文件窗口最多 200 行），取消整行按钮、自定义多选、虚拟卸载与 Ctrl/Cmd+A/C 接管，正文使用浏览器原生拖选和复制；详情箭头独立展开结构化 fields。实例流式缓冲、节点/平台文件窗口在回看或存在原生选区时保护当前正文；用户显式恢复实例跟随时仅清除本窗口选区并回到顶部，不用不断重建 DOM 打断阅读。

历史 Search 在 VL 中保留固定 canonical 字段的 `fields → sort(_time desc) → limit` 路径，避免对全宽行排序物化。安全同戳组与页前缀确定后才按完整事件身份补查字段；来源分片可补其局部有界前缀，但所有阶段共享原时间/授权/过滤条件、总 bytes 与物理请求预算。字段身份或内容不匹配、缺失、超限均显式降为 partial/error。

实例 VL 工作台提供全窗口时间桶、级别/来源概览、Fields 与流标签发现；`LogFieldExplorer` 在按需浮层中复用同一已应用 scope/view 查询常见值和数值分组（count/sum/min/max/avg），明确加载、unsupported、失败、pending、partial 与 truncated。文档字段探索使用显式 `explore=true`，保留旧受控维度默认策略；候选字段需经同作用域存在性证实，元数据、验证和取值共用 1 MiB / 5 秒 / 16 次物理读取预算。Worker/CP 两层执行确认防止混版静默忽略参数。高级输入使用 `advanced/logsQL` 草稿与已应用表达式分离，未应用或失败的旧数据不得导出。节点/平台使用 `TextLogWorkbench`，只显示和筛选最多 200 行 / 64 KiB 文件窗口，手动刷新或 3 秒跟随刷新，不伪造历史分页、精确总量或 VL 分析。

页面说明统一由 `PageHeader` 的点击式 `PageHelp` 承载，显式 `help` 优先于 `description`；问号浮层可键盘操作且内部滚动。它供页面帮助使用，单行动作 Tooltip 仍可保留。上述页面能力的 DOM/单元测试、真实 VL 流测试与 Chromium 联合验收分别记证，不因文档同步宣称已部署或完成性能验收。

#### 其他页面

- **备份 `/backups`**: 按实例分组的备份列表，支持创建/恢复/删除
- **GitHub 配置源 `/gitops/source`**（FR-589）位于独立的 GitOps 工作区，仅平台管理员可见。页面展示检查状态、触发方式和最近成功版本。更换仓库或分支后清空旧版本，失败时保留同一绑定的历史结果并提示异常。
- **GitOps 工作区 `/gitops/workspaces`**（FR-590～593）由 Control Plane 持有操作员隔离的工作区元数据、文件草稿、提交链、冲突草稿、环境基线和实例覆盖。工作区根路径独立于实例运行目录；文件写入以 revision 乐观锁保护，主分支推送受保护。密钥只保存环境变量引用，预检仅返回可用性。
- **配置漂移采样** Worker 在验证配置准入后通过 `GitOpsConfigFile.semantic_sha256` 返回可选语义摘要，普通采样不回传正文。控制面在 `gitops_drift` 保存 `expected_semantic_hash`、`actual_semantic_hash`，仅在确认工作区的原始摘要匹配时为历史记录补齐期望值。交付读回和并发控制仍使用原始字节摘要。
- **审批边界**（FR-614）默认要求独立复核。受管测试环境首次上线时，可用命名空间、审批单 ID 和计划摘要对管理员本人显式授权。授权与已冻结的申请人、清单、来源提交、首版及 Beacon 端点绑定，失效的批准不得执行。审批请求体不接受授权范围，审计保留真实的申请人和决策人。
- **拓扑配置锁**（FR-614）冻结受管 Git 提交、目标实例和身份文件。采样写入的时间戳及磁盘用量不参与此类清单的实例版本判定。身份、启动参数、节点、进程状态、生命周期修订变化仍会阻止审批执行。历史制品锁保留原比较规则。
- **测试区租约**（FR-616）由控制面在 Agent 操作入口执行。Git 保持区划声明，JM 数据库记录短期会话、操作占用和随已确认发布回执更新的互斥范围，`test_zone_leases.recovery_hash` 可选保存任务恢复凭证的绑定摘要。恢复在命名空间锁内消费摘要并轮换编号和密钥，Beacon 与 Worker 无需分发凭证。见[范围、回收与上线约束](specs/agent-test-lease/spec.md)。
- **Beacon 拓扑发布**（FR-614）由 JM 控制面将 Git 期望拓扑冻结到发布清单。一个环境最多一个 `beacon_topology` 条目，`targetId=0` 标识环境级资源。实例配置与制品通过 Worker 交付，两类审批分开记录。环境级拓扑只通过管理 API 发布。JM 不能替代 Beacon Agent 上报在线状态。
- **拓扑对账** 网络拓扑页按需读取已同步的 Git 提交、JM 实例与代理注册、Beacon 当前版本和运行快照。用命名空间和服务标识核对两份声明，再按实例引用与权限范围关联本地实例。只读接口不触发拉取映射、资产迁移、文件下发或实例启停。
- **版本与恢复** 由 Beacon 按 namespace 事务更新实体映射和当前版本。JM 从 `topology/current` 读回规范清单，再以端点摘要、namespace ID 和 revision 为唯一键写入 `topology_publications`，记录来源提交、清单摘要、发布清单 ID、操作和时间。人工发布保留审批 ID。开发模式下，MCP 只对 test 与 dev 的已验证整套拓扑按摘要直接发布，记录实际令牌 ID。两条路径共用版本前置条件和回读核对。大厅池成员只引用现有归属，不加入选服池。两套数据库之间没有分布式事务。同一发布丢失回执后可重读并补记，不会自动改回旧映射。
- **合区与拆区** 修改虚拟大区 `routeGroups[].zoneRefs`，保留每个物理小区的 `stableId`。删除声明只影响受管映射。已有服务器的归属迁移、代理实际选服、运行端点、角色数据都在此路径之外。
- **模板 `/templates`**: 服务端模板列表，平台管理员可管理
- **审计日志 `/audit`**: 操作日志表格，按用户/操作/时间筛选
- **设置 `/settings`**: 系统设置（仅平台管理员）；页面按外观、日志、运行时、网络、备份、邀请邮件、安全 / 系统共 7 类展示。DB 覆盖优先级为 DB > env > YAML；各键是否即时改变运行态以 `effectiveImmediately` 与对应消费链路为准（FR-063/405）
- **系统更新 `/system-update`** (V2，FR-081/FR-175/FR-182/ADR-036 §7/ADR-042): 侧栏「设置」组，仅平台管理员可见。更新源默认读 **GitHub Releases**（`update.github_repo`=`wcpe/JianManager` + `channel`：`stable`=`/releases/latest`、`prerelease`=滚动 `latest` tag，feed 为可选回退）。检查更新（CP 自身 + 各节点版本对比，`source` 标更新源，notes 独立说明块）、CP 自更新、单节点升级、全网逐节点编排（rollout 运行中短轮询进度）；**升级前自动备份当前二进制**，CP 与各节点可一键**回滚 v{backupVersion}**到上一版（无备份禁用，FR-182）。升级/回滚均危险操作走统一 `DangerConfirm`（scope=platform）二次确认
- **群组服 `/networks` + `/networks/topology`** (V2): `/networks/topology` 为拓扑视图（代理 + 已注册后端，含各子服在线人数），`/networks` 为群组管理；管理 proxy↔backend 注册（别名/优先级/forced-host）；群组软标签筛选与批量启停；「搭建子服 / 搭建代理」向导入口
- **玩家管理 `/players`** (V2): 在线玩家（探针事件实时聚合，标注所在子服，BC 跨服感知，FR-066）/封禁记录/白名单三视图；踢出/封禁二次确认 + 原因输入，解封（经探针插件桥 `SendPluginCommand` 执行，FR-067）；探针未连入降级提示。**「实时事件」标签**经 SSE 驱动在线名册 + 事件流
- **运行时/JDK** (V2): 在节点详情页 `/nodes/:id` 增「JDK」标签——列出已装 JDK、安装指定版本、登记系统已有 JDK、查看被哪些实例占用
- **运行时与制品全局页 `/runtime-assets`（FR-082 / FR-301）** 默认显示制品文件，`?tab=reconcile` 打开存储对账，`?tab=runtimes` 打开 JDK 运行时。管理员可从核心或插件资产进入 GitOps 下的 `/runtime-assets/versions`，按资产核对版本登记、使用关系与回滚引用。文件查询词通过页面导航状态传递。Control Plane 聚合 `nodes`/`node_jdks`/`node_runtimes`/`instances`/`assets` 现有表，不新增 proto 或 Worker RPC。JDK 区按 `instances.jdk_id` 生成 `direct` 引用、按同节点 `java_major_version` 解析到同大版本最大 id JDK 生成 `major` 引用；制品区只展示 FR-045 既有 `ref_count`、类型分组、冷热/归档/外置状态与 `client-file` metadata 路径，不臆造实例级制品连接。FR-301 起 overview 加性携带**JDK 与历史扩展登记矩阵**（`node_jdks`(type=jdk，含引用实例) + `node_runtimes`(历史登记，引用恒空) 读侧拼装）与每节点/整体上次同步时间（`nodes.runtime_synced_at`，JDK syncFromWorker 成功即刷新）；`node_runtimes` 只用于历史资产只读展示，不参与当前 Worker/Bot 运行。`POST /api/v1/runtime-assets/refresh` 强制全节点库存同步——单节点失败容忍（逐节点回报 ok/error，DB 旧数据保留显旧），写审计 `runtime_assets.refresh`。端点均限平台管理员。
- **制品与运行查验** 目录版本通过 Control Plane 向指定节点分发，Worker 经既有反向隧道接收并校验缓存。前端逐项验证版本、节点、长度和摘要，不自动重试分发。插件详情按需查询实例的 `plugins/runtime`，核对同一进程的探针清单。缓存落位、实例安装、探针报告的名称与版本、进程实际加载的文件摘要需要分别取证。
- **配置编辑器** (V2): 位于工作区**资源卡**（文件+配置合一，FR-130/FR-166）——复用资源管理器（`ConfigExplorer`，FR-071）呈现工作目录全部配置（递归自动发现）+ schema 表单/原始双模式 + 一致性校验 + 配置版本 diff/回滚 + 收藏书签（非独立页面）

### 8.4 核心用户流程

#### 流程 1: 管理员首次使用

```
登录 → 看到空仪表盘 → 添加节点（输入节点地址）
→ 节点上线 → 创建实例（选择节点 + 配置）
→ 启动实例 → 进入终端 → 游戏服运行
```

#### 流程 2: 日常运维

```
登录 → 仪表盘看到实例状态 → 点击实例（进入 `/instances/:id` 服务器统一控制台）
→ 在「控制台」分区查看日志 → 发送命令
→ 如需修改文件 → 在「文件配置」分区编辑 → 保存
→ 如需重启 → 点击控制台顶部重启按钮
```

#### 流程 3: Bot 压测

```
Bot 页面 → 创建压测会话 → 选择目标实例 + bot 数量
→ 填写 YAML 编排（可留空回退旧 behavior）→ CP 校验并保存原始 YAML + 摘要
→ 开始压测 → CP 下发 orchestrated behavior_config，Worker 透传，Go mcbot 按阶段执行
→ 观察 Bot 经 Go mcbot 陆续上线
→ 查看 bot 状态（位置/血量/行为）
→ 结束压测 → bot 批量下线
```

#### 流程 4: 用户组管理

```
创建用户组 → 设置配额 → 添加成员
→ 分配实例给组 → 成员登录后只能看到分配的实例
```

#### 流程 5: 开一个 MC 群组服（V2）

```
搭建代理(Velocity，自动生成 secret) → 搭建 lobby 子服(系统配端口/转发/JDK)
→ 一键复制 lobby 为 survival1（系统改端口/名称）→ 勾选注册进代理
→ 资源卡调 server.properties/paper → 启动整个群组 → 玩家经代理进服
```

### 8.5 前端嵌入

前端通过 `go:embed all:dist` 嵌入 Control Plane 二进制。开发模式下 Gin 反代到 Vite dev server。

### 8.6 目录结构

```
web/
  packages/ui/  # @jianmanager/ui 通用 UI/token/charts/helper 源码包（FR-273）
  wiki/         # 控件博物馆 Vite 子项目，直接消费 @jianmanager/ui（FR-273）
  src/
    api/          # Axios client + per-module API (TanStack Query hooks)
    ws/           # WebSocket client, provider, hooks
    stores/       # Zustand (auth, theme, console[选中实例/节点])
    pages/        # 页面（懒加载）；DashboardPage = 运维控制台 Shell；V2 新增 NetworksPage(群组服拓扑) + 节点详情 JDK 标签
    components/   # 业务/页面组件；ui 与第一版通用 charts 为 @jianmanager/ui 兼容 re-export
                  # V2: config-editor(表单/原始/版本) · provision-wizard · jdk-manager · clone-dialog · registration-editor
                  # DangerConfirm: 统一危险操作二次确认（高危需输入名校验 + 角色门禁，FR-059）
    hooks/        # 自定义 hooks
    i18n/         # 中文 + 英文（danger 命名空间 = 危险操作文案）
    lib/          # 应用工具函数；通用 helper 由 @jianmanager/ui 供给
  router.tsx
  route-permissions.ts
```

### 8.7 危险操作保护（FR-059）

所有破坏性操作统一经 `components/DangerConfirm.tsx` 二次确认，替代 `window.confirm` 与零散内联确认弹窗：

- **二次确认**：基于 shadcn Dialog，主按钮恒为 `destructive` 样式。
- **高危输入名校验**：传 `confirmText`（通常为资源名）后，用户须逐字输入该名称方可确认（删实例/删用户等）。
- **角色门禁**：传 `scope`（`group` = 组管理员+，如删实例/删备份/删 Bot；`platform` = 仅平台管理员，如删用户/删群组）。越权用户确认按钮禁用并提示；前端仅做 UI 拦截，最终拒绝由 Control Plane RBAC 中间件强制（架构不变量）。审计经既有后端中间件留痕。
- 角色来自 `stores/auth` 解码自身 access token 的 `role` 声明（`lib/jwt.ts`），门禁判定纯函数为 `lib/danger.ts#canRunDanger`。

其它 FR 的新破坏性操作（如 FR-048 节点下线、FR-052 删插件、FR-058 批量 kill）应复用此组件，按上述 `scope`/`confirmText` 约定接入。

## 9. Bot Worker 架构

- Worker 按 `bot_worker.shards` 启动独立的 Go `mcbot` 子进程，默认单片、节点总容量 50。每片以 `JM_BOT_WORKER_MAX_BOTS` 传入独立容量。未设置 `bot_worker.binary` 时 Bot 请求失败，不影响其他节点能力。
- `internal/worker/bot` 负责进程生命周期、批次切分、路由和快照合并；`proto/botworker.proto` 定义本机命令和事件流。子进程只接受本机 Worker 委托，不访问控制面或数据库。
- 节点管理员经管理台或 MCP 检查 mcbot 更新。控制面通过反向隧道调 WorkerService.ManageMcbot，Worker 执行平台匹配、制品校验、准入互斥、分片切换与回滚。更新不重启 Worker 或游戏实例。
- Worker 识别已安装的干净主干构建时核对模块、平台和 Git 修订号。对于主干构建，通过固定项目的提交比较接口先检查正式标签，再检查候选文件内的构建修订。两次都必须能确认包含当前提交。正式更新在切换前再次校验候选制品摘要，源文件或候选变化时不停止现有分片。
- 自定义制品通过反向隧道的 `WorkerService.InstallMcbot` 客户端流传输。首帧含 `McbotArtifact` 版本、摘要和长度，续帧只有内容。节点根据独立的启动配置拒绝未批准的摘要，按实际收到的内容重新校验大小、摘要、模块、架构和版本。实例文件上传接口不参与此流程。
- 控制面预置制品只读，节点在已配置的引擎目录暂存并复用正式版切换、握手和回滚逻辑。控制面与节点共享各自已有的更新互斥和空闲条件。回执不暴露路径。
- 连接、行为、场景、脚本与命令计划由 mcbot 执行。控制面解析编排并保留 V1 行为兼容，不再分发脚本归档或管理节点的 npm 依赖。节点运行时页仍提供 JDK 安装、登记、扫描、日志平台和采集规则。
- Worker 依据世代丢弃旧事件和迟到回执。崩溃后按退避策略重启并重放期望运行的 Bot，连续崩溃触发熔断。详见 [本机契约](specs/botworker-grpc/api.md)。

## 10. 状态机

```
STOPPED → STARTING → RUNNING → STOPPING → STOPPED
                                  ↓
                               CRASHED → STARTING (指数退避)

搭建/重建任一阶段失败 → DAMAGED → (重建，复用参数重跑搭建) → STOPPED   (FR-342：损毁态)
```

**启停复核（FR-005、FR-455）**。控制面为每次操作递增 `lifecycle_revision`，单实例过渡态写入委托截止时间。操作回执按实例、节点、状态和操作序号条件回写。未命中时重读，若同一操作仍超时则再查询一次。每 15 秒扫描超时的 `STARTING` 和 `STOPPING`。查询与心跳共用 `InstanceLifecycle`，操作在途、节点失联或进程证据不完整时保留原状态，记录待确认原因和最近复核时间。操作员可从详情发起只读进程复核。

**daemon 进程证据（FR-459）**。每代 wrapper 写入独立代号、实例、工作目录、wrapper PID 与业务 PID。回收业务进程后才留下该代退出凭据。Worker 独立核对两个进程，控制连接或端口不能单独证明业务存活。停止路径遇到 `os.ErrProcessDone` 时，仅两者均已确认退出才允许继续重启。熔断后继续复核，业务确已退出时进入 `CRASHED` 并保留熔断原因。

**损毁态与重建（FR-342）**：一键搭建/代理搭建过程中任一阶段失败（下载/校验/配置写入/探针部署/Forge 安装器）的实例进入 `DAMAGED`（损毁），原始搭建参数存实例 `provision_spec`（JSON），失败原因写 `status_reason`。DAMAGED 由搭建/重建任务失败时直写（同 statusReason，不走 `transition()` 状态机）；`validTransitions[DAMAGED]` 留空 + `Start()` 显式守卫 → 损毁实例不可直接启动（返回 `PREFLIGHT_FAILED`「已损毁，请先重建」）。`POST /instances/:id/rebuild` 复用 `provision_spec` 重跑搭建到既有工作目录（覆盖残缺 jar/配置），成功直写 STOPPED、失败仍 DAMAGED，重建在途经长操作闸拦重复重建/启动。

**启动内存检查（FR-317、FR-617）** 控制面用 90 秒内的有效心跳预判。Worker 对 daemon 同步预检，执行时核算主机、实例目标路径的所有可见有限祖先以及同一管理器的并发预留。每层分别检查较小的 `memory.max` 和 `memory.high` 减去实际占用、其他实例未来增长和管理余量后的容量。替换运行中实例前先计入本实例可核实的已用量，拒绝时保留旧服。默认保护下的 Linux daemon 在无法确认主机读数、有限祖先余量或独立 cgroup 能力时拒绝启动。Worker 在释放共享锁后使用同一父目录的临时组核验硬限和受限进程创建，对原实例组核实目录访问、占用状态和 OOM 计数，并以无截断方式检查下一代限额所需的读写权限。手工重启、自愈和先停后启的接管都必须在停机前完成该检查。

Linux daemon 仅从实例的 `envVars` 读取专用的 `JM_DAEMON_MEMORY_MB` 和 `JM_DAEMON_CPU_LIMIT`，不继承 Worker 环境中的同名键。显式内存上限增加四分之一后向上取整。只有 `-Xmx` 时使用堆的 125% 和堆的 115% 加 256 MiB 中较大值，为新 Linux daemon 设置同额保护。没有显式限额且无法识别最大堆、已知堆超过显式配置，或无法核实旧服的增长预算时拒绝启动。主机或目标祖先的内存 PSI `full avg10` 达到 10% 时暂缓启动和重启。启用的健康巡检按节点记录共享内存压力告警。在创建 wrapper 前、每次拉起业务进程前，均核对独立内存硬限和本组 OOM 计数的可读性。显式声明 CPU 配额时，按 `cpu.max` 的配额与周期比值核对上限，保留等效或更严格的设置。wrapper 在异常退出后重试时还会复核主机和共享祖先余量及内存压力。Docker 仍用其容器配置。Worker 启动期读取 `memory_guard.reserve_mb` 和 `memory_guard.disabled`。保留量、环境要求和排查步骤见[部署指南](DEPLOY.md#用户内存上限与实例启动)。

**在途搭建闸（FR-319）**：一键搭建异步化后实例秒回 STOPPED 可点启动，但核心可能还在后台下载——`InstanceService.Start` 查有无关联本实例、未终态的 `provision` 任务（`tasks.instance_id`），有则拒启引导看任务中心；配合 worker `DownloadCore` 临时文件 `.part`+原子 rename（下载窗口不留半截 jar）与实例 `statusReason=搭建中` 标注，堵住「点启动读到 corrupt/缺失 jar」。

## 10.1 日志体系全景（当前形态）

> 日志相关的细节散在 §6.1（Worker 日志平台数据面）、§8.3（日志中心页面）与 25 份 specs 里。
> **本节是它们的入口与索引**：先看这张表确定“某类日志存在哪里、谁读得到、能做什么”，再按需下钻。
> 演进中出过多次“两个数据源混为一谈”的事故，下表刻意把三条通路并列写出来。

### 三条日志通路（互不混源）

| 通路 | 产生者 | 存哪 | 谁读 | 能做什么 | 不能做什么 |
|---|---|---|---|---|---|
| **实例日志** | 游戏服进程 stdout/stderr、实例日志文件 | Worker 本地**单个受管 VictoriaLogs**（ADR-094/102；180d/100GiB） | CP 经反向隧道查询；浏览器只连 CP | Search / Stats / Fields / Facets / Streams / Tail / Export / 原生 Live | CP 业务库不存日志行；实时流不证明历史完整或全局有序 |
| **平台（CP 自身）进程日志** | CP slog（含 API 失败响应） | CP 数据根轮转文件 `<data>/var/log/control-plane.log` | 仅平台管理员，`GET /diagnostics/log` | 最多 200 行 / 64 KiB 窗口、窗口内关键字/级别筛选、刷新和原生复制 | 不进 VL；无服务端全历史检索、精确总量、分页、聚合、联邦导出 |
| **节点（Worker 自身）进程日志** | Worker slog | Worker 数据根轮转文件 `<data>/var/log/worker.log` | 仅平台管理员，CP 经 `PullSelfLog` 拉取 `GET /nodes/:id/diagnostics/log` | 同平台文件窗口；选择具体节点后读取 | 同平台边界；节点离线、旧 RPC 和读取说明显式呈现，不空成功 |

### 关键语义（容易读错的地方）

- **目标范围与行来源不同**。`nodeId` / 授权目标 `node:<id>` 是查询资源约束；实际日志行来源由 `log_source_id` 表示。历史静态采集可能产生 `node:<id>/file`，不能据此把 Worker 文件窗口接回 VL；看 Worker 自身当前日志走文件端点。
- **实例停机 ≠ Worker 停机**。MC 进程停了，Worker 仍在跑、VL 数据仍在，所以停机态照样能回放历史（`StoppedLogsView`）。
- **平台日志跨重启追加**。rollog 用 `O_APPEND` 打开已有文件，轮转与保留按文件策略执行；并发删文件时由 1s 采样自愈重建 fd，不构成永久历史保证。
- **文件窗口内筛选 ≠ 全文件检索**。文件端点只接受 `lines`，前端按已加载快照筛选。显示“0 个匹配”不能推断历史无该内容，更早记录需在对应机器查看轮转文件。

### 前端四类视图

| 视图 | 数据源与边界 | 分页 | 导出 |
|---|---|---|---|
| 平台日志（管理员） | `/diagnostics/log`，CP 最近文件窗口 | 无历史分页 | 当前筛选后的文本窗口 |
| 节点日志（管理员） | `/nodes/:id/diagnostics/log`，显式选择 Worker 的最近文件窗口 | 无历史分页 | 当前筛选后的文本窗口 |
| 实例日志（默认） | 实例 VL 工作台；普通用户仅授权实例，协议仍为 `view=node_instance` | 固定 view + 复合游标，每页 100 行 | 服务端重新核验授权、覆盖和质量的历史导出 |
| 全部日志（管理员） | CP 尾部 + 最多 4 个在线节点尾部 + 实例 VL 当前页，按时间合并；未知时间保留，离线/超限/失败分别显示 | 汇总不提供历史分页 | 当前可见汇总窗口，附每源边界，不宣称完整历史 |

文件窗口支持 50/100/200 行、级别与关键字筛选；跟随是 3 秒重取尾部，与实例原生 Live 分开。汇总默认文本每源 100 行、实例当前页 100 行；关键词与级别仅筛选已加载汇总，VL 时间范围不被套用为文本全历史条件。窗口导出 NDJSON 首行明确 `complete_history=false`。回看或原生选区期间冻结正文更新，改变范围取消旧请求并隔离迟到结果。

`legacy` 视图（CP `logs` 表的切换前存量）已于 2026-10-29 随表删除而下线，并从 `LOG_VIEWS` 取值域中移除；旧的 `?view=legacy` 深链现按非法值回退默认视图。

### 高级过滤与实例原生流的独立边界

高级 LogsQL 遵循 [ADR-109](adr/109-instance-logs-advanced-query-boundary.md)：`advanced=true&logsQL=…` 与 `keyword` 互斥，两入口同受 8192 UTF-8 字节、引号/分组/半开区间和 filter-only 限制。授权 selector、时间窗、Principal/PermissionScope 与 Query View 独立于用户表达式，OR/源字段/时间表达式只能缩小交集；不把括号检查当成授权。普通用户可在其授权实例使用高级模式，节点/平台文本窗口不提供该入口。

高级整请求上限 32 MiB / 30 秒 / 64 Worker，页面结果最多 1000 行（工作台分页为 100）；`maxBytes/timeoutMs/maxFanout` 只能收紧。整窗导出保留配置闸门。门面/Search/兼容 Tail 可返回 `query_meta`（实际耗时、返回行数、采用的预算）；预算不是实际扫描量，旧 CP 无确认字段时高级前端拒绝假结果。草稿与已应用输入分离，未应用/失败/请求中/旧占位数据禁止导出，取消沿 AbortSignal→HTTP context→Worker→VL 传播。

实例原生 Live 遵循 [ADR-110](adr/110-native-instance-log-tail-stream.md)：

```text
浏览器 fetch（Bearer header + AbortSignal）
  ↔ CP GET /logs/federation/live（SSE ready / event / heartbeat / error）
  ↔ ADR-081 反向隧道：Worker LogTailLive RPC
  ↔ localhost VL /select/logsql/tail（用户 filter 与授权 extra_filters 独立）
```

- 会话最长 45 秒或 token 到期，每 2 秒复核权限；进程最多 32 连接、每用户 2、每连接最多 8 Worker。
- 单连接最多 10000 行 / 8 MiB，事件队列 64 条、单事件 64 KiB、HTTP 写入 deadline 3 秒；慢消费者或预算超限终止，显式错误不伪装成完整尾流。
- 连接内实例成员固定，新增流/UTC 日可跟随；历史 Worker view/cursor 不传给实时读取。`ready` 不证明全 Worker 支持或历史完整，实时数据不参与历史导出门禁。
- 10 秒 best-effort 回放可能重复，断线超过窗口可能缺行，不承诺持久 cursor、ExactlyOnce 或跨 Worker 严格全局顺序。`UNSUPPORTED` 可显式轮询回退；撤权停止；会话到期/暂时不可用可有界退避重连。
- `api/logLive.ts` 负责 Bearer 刷新、UTF-8 分块 SSE 解码与取消；页面控制回看、选区、有限缓冲和恢复，不接管浏览器复制。新页面的 Chromium 联合验收、部署与长稳仍单独记证。

### 代码入口索引

```
internal/platform/rollog/           # 自轮转 writer：rename 轮转(O(1)) + 异步 gzip + MaxBackups + 外部删除自愈
internal/platform/taillog/          # 尾部读取：只读有界区间，与文件大小无关
apps/control-plane/process_log.go   # installPlatformLogger / platformLogPath
apps/worker/process_log.go          # installProcessLogger / ProcessLogPath
internal/controlplane/router/diagnostics_log.go   # GET /diagnostics/log
internal/controlplane/router/node_diagnostics.go  # GET /nodes/:id/diagnostics/log（经 PullSelfLog）
internal/controlplane/logcoord/     # 历史联邦与有界原生流协调
internal/controlplane/router/log_query_{filter,budget}.go # 高级过滤边界、预算、访问记录
internal/controlplane/router/log_live_stream.go  # 认证 SSE、权限复核、连接与写入上限
internal/worker/logs/               # 采集 / 归一化 / Catalog / 查询 / 单 VL 运行时
internal/worker/logs/query/vlrange/live_stream.go # 原生 VL tail、独立 scope 与逐行源复核
apps/control-plane-web/src/api/logLive.ts        # Bearer fetch、SSE 解码与取消
apps/control-plane-web/src/pages/LogsPage.tsx    # 固定视口日志中心与来源分流
apps/control-plane-web/src/components/logs/TextLogWorkbench.tsx # CP/Worker 有界文件窗口
apps/control-plane-web/src/components/logs/LogFieldExplorer.tsx # 按需字段值与数值分析
apps/control-plane-web/src/components/console/StoppedLogsView.tsx # 停机实例历史回放
apps/control-plane-web/src/lib/console/console-history.ts # 控制台上漂（游标翻页）
apps/control-plane-web/src/components/logs/DiagnosticsLogDialog.tsx # 节点诊断日志浮层
```

### 实例日志的端到端数据流（`internal/worker/logs/` 跨包）

一条实例日志从磁盘到面板要穿过 **9 个包**。这张图回答“哪一步是谁做的、在哪里留下了持久化痕迹”：

> **2026-10-31 更新**：本图已按「不落盘 + 官方采集器范式」重写。被删掉的环节用 `~~删除线~~` 标注，
> 并说明它原本承担什么。**“持久痕迹”一行现在很短**——整条链路只剩两处能跨重启存活。

```
【采集】进程 stdout/stderr → 实例日志文件（logs/latest.log、proxy.log.N 等）
   │
   ▼ scanner（prospector）................................... 包 tailer
   │   glob 扇开 → exclude 过滤 → 为每个文件算 fingerprint（hash（≤1024B 前缀 + 大小））
   │   为何用 fingerprint 而不是 inode：inode 会被复用，导致“旧位点被新文件误用”。
   │   对应 Filebeat `file_identity: fingerprint`、Fluent Bit 的 `inode=offset` 改良版。
   ▼ harvester（每文件一个）............................... 包 tailer
   │   从 registry 的 offset 续读；只交**完整行**（末行半行留 pending 等下一轮）；
   │   单行上限 64KB（超长截断而非丢弃）；轮转靠 fingerprint 自然跟随（文件改名内容不变 ⇒ 同一条目）
   │   可选：gzip 直接读取（`log_tailer.include_gzip`，默认 false）
   │   可选：多行合并（`log_tailer.multiline.*`，对齐 Filebeat parsers.multiline）
   │   持久痕迹：**registry（fingerprint → offset）** ← 全链路唯一采集侧持久面
   ▼ Sink.Consume ............................................ 包 logtail
   │   ①字符集解码（`normalize.CharsetDecoder`，auto 粘滞按源，只在真转码时写 `source_charset`）
   │   ②行首解析（`parseline.go` 的 `parseLogLine`）→ `_time` / `level`
   │       时刻：[HH:MM:SS] / HH:MM:SS [LEVEL] / 带毫秒；日期从未名推 / 上一条推（跟 12h 跟午夜回拨）
   │       级别：归一为保留策略白名单（WARNING→WARN、SEVERE/FATAL→ERROR）
   │   ③构行：`_time` / `_msg` / `log_source_id` / `stream` / `level` / `event_id`（内容指纹）
   ▼ 写 VL（InsertJSONLines）................................ 包 vlsup
   │   流标签 `_stream_fields=log_source_id,stream`；HTTP 2xx 即结论
   │   失败：计入 stats.Failed 并告警，**不重投、不回退 offset**（用户裁定）
   ▼ Partition Catalog 补建「哪些日有可查分区」............. 包 catalog
   │   `logtail.PartitionEnsurer` 在**写成功后**才补（先建后写会让空分区可查）
   │   owner / generation / dirID 必须取自 `Catalog.WriteAdmission`（不自己编）；只补缺失、不改已有
   ▼ 查询
         │
         ├──【查询】query.Planner 按 Catalog 选分区、算 ranges、发租约 ........ 包 query
         │      逐源固定 view + budget + read pin；Search/Stats/Fields/Facets/Tail 共享
         │      受控分面白名单：level / stream / instance_id / **log_source_id**
         │      │
         │      ▼ 【跨节点】CP logcoord 联邦（反向 gRPC 隧道）................ 包 internal/controlplane/logcoord
         │           扇出到各 Worker → 合并流 → 游标分页 → 覆盖/质量聚合 → HTTP
         │
         └──【保留】retention 策略 .................................. 包 retention
                 每日固定时刻：年龄+磁盘水位取先到 → archive_copy 或 blocked（保留原物）
                 ~~搬 COLD~~ 2026-10-29 废除：`retention.NewDriver(…, nil, …)`，mover 恒为 nil
                 持久痕迹：Journal 状态机（ROUTING_FROZEN→…→CLEANED）

旁路：
  vlsup     — 受管 VictoriaLogs 进程 supervisor（启动、15s 看护、熔断）
              诊断日志按行自带级别分流（info⇒Info、warn⇒Warn、error/fatal/panic⇒Error）
  archive   — 只剩 `archive_copy` 导出用的 Provider 抽象（FR-501 用）
              ~~Deep Archive / Rehydrate / 归档回灌~~ 已退役（FR-478，2026-11-01）
  logassemble — 生产装配入口（把上面这些包按选项拼起来）
```

### 整个日志子系统的介质归属（**2026-11-06 采集链路重建后终态**）

> 用户裁定（2026-10-30）：「**不要做任何落盘的操作，因为是机械盘，性能不行**」。
> 2026-11-06 采集链路重建后，采集侧唯一的跨重启持久面就是 registry。

| 组件 | 介质 | 重启后 | 说明 |
|---|---|---|---|
| **VL 数据** | 磁盘 | ✅ 在 | 唯一可靠长期存储，180d / 100GiB 上限 |
| **采集位点 registry** | 磁盘 | ✅ 在 | 每文件一条 `fingerprint → offset`；不 fsync |
| catalog journal | 内存 | ❌ 没了 | 重启后靠重写重建 |
| 采集统计 | 内存 | ❌ 没了 | 每 60s 一行读数 |


**这张表最重要的一行是第二行**：整条采集链路上，只有**采集位点 registry**和 **VL 里的数据**能跨重启存活。
所有中间状态（采集统计、catalog journal）都是进程内的瞬时结构。

**如实记录的代价**：
- 重启后至多重读一段并重复投递（允许重复，不丢）
- **VL 数据根丢失 = 那段日志事实丢失**，没有可重建的权威集合
- **不回答“数据完不完整”**：没有四水位、没有缺口账本、没有投递证据、没有遮拦。
  投递失败只计入统计并告警，不重投（用户裁定）
- **多行合并默认开启**（2026-11-08）：超过 `max_lines`（默认 500）的续行会被丢弃，
  计数见采集读数的 `multilineDroppedTotal`；要关配 `log_tailer.multiline.disabled: true`
- **不采历史 gz**：`log_tailer.include_gzip` 默认 false，存量 `.gz` 不会自动进平台

**跨包不变量（改任何一个包前先看这条）**：

- **采集位点只看 registry**（2026-11-06 起）。`offset` 在行被交给 Sink 之前推进：
  写 VL 失败**不回退** offset，也不重投——这是用户明确裁定过的取舍：
  「日志不重要，投递失败就失败了，做好提示消息就行」。不要自作主张加回重试逻辑，那会把
  “丢弃”变成“卡住”。
- **`level` 必须落在保留策略白名单内**（`TRACE/DEBUG/INFO/WARN/ERROR`）。
  写入侧（`logtail.parseLogLine` → `normalize.CanonicalLevel`）与删除侧（`retention.LevelKeyOf`）
  是**两个不同的地方**，新日志格式接入时必须同时验证两侧：写进一个不在白名单里的 `level`
  意味着那批日志永远不会被按级别清理（静默堆积到磁盘告警）。
- **行首解析只有一处实现**（`logtail/parseline.go` 的 `parseLogLine`）。
  它同时负责“时刻”与“级别”，且要兼容并存的多种前缀形态（Paper/MC 的
  `[HH:MM:SS] [thread/LEVEL]:`、BungeeCord 的 `HH:MM:SS [LEVEL]`）。
  生产上两种都存在；只覆盖一种会让另一类源的 `level` 全空、时间全退采集时刻。
- **registry 只在位点真的变了时才写盘**（2026-11-08）。原来 collector 每轮对每个文件
  无条件 `Put`（且带一个每轮都变的时间戳），导致「只要还在轮询就每 2s 重写整份 registry」，
  与有没有新日志无关。现已：①删掉纯写不读的 `LastActiveUnix`；②`Put` 内容相同即不标脏。
  实测空闲 12 秒写盘 0 次（原来 6 次）。**改 `FileState` 字段时要小心**：新增的每轮必变字段
  会让这个优化静默失效。
- **同一物理文件在 registry 里只留一条**（2026-11-08）。`latest.log` 被截断重写（MC 每日轮转
  是清空后重写）时内容变、指纹变，旧条目会原地残留。攒多了之后，文件内容一旦与某个旧指纹
  重合，`GetGrowing` 会命中**旧条目**并返回其 offset；若该 offset 已等于当前大小，采集器
  判为"已读完" ⇒ **这段日志一条不采**。`Put` 现按 dev+inode 清理同文件的陈旧条目
  （不是按路径——路径会被轮转复用）。生产实测：27 条记录→20 条，同 inode 重复归零。
- **一个节点只允许一个 Worker 进程**。WS 端口被占时现在会**退出进程**而不是降级继续跑：
  两个实例同时活着会各自采集同一批文件（VL 里重复）、并互相覆盖 registry（无文件锁）。
  改回"只打日志不退出"之前请想清楚这个后果。
- **`catalog` 的 owner/generation 决定“该去哪读”**。迟到事件必须按 Catalog 路由，
  禁止按 `now-7d` 重新生成 HOT 权威。新采集器补建分区时必须取 `Catalog.WriteAdmission`，
  不自己编 owner。
- **`query` 的 view 是固定快照**。Search/Stats/Facets 必须同 view，否则统计与列表对不上；
  旧 cursor 遇到 view 失效要显式 `VIEW_STALE`，不能静默重查。
- **`Open` 的值在 Search 与 Tail 里含义不同**：Search = 枚举没跑完（边界不安全，不可翻页/导出）；
  Tail = 实时流仍在继续（常态）。CP 侧用 `mergeWorkerCoverage(..., tolerantOpen)` 区分，
  **误把 tail 的 OPEN 当不安全会给一份无分页的响应盖上 `PAGE_RETRY_REQUIRED`**（已踩过）。

### 日志规格索引（FR → spec → 现状）

日志相关规格有 **21 份**，分散在 `docs/specs/` 下。下表是它们的唯一入口——
**先查这里确定该读哪份、以及那份是否还代表现状**，不要按文件名猜。

状态口径：**已交付** = 代码与回归已落地（不代表性能/长稳已达标）；
**开发中** = 有实现但有明确未完成项；**已延后** = 主动不做，不得当已完成；**已废弃** = 前提已不存在。

| FR | 规格目录 | 主题 | 现状 |
|---|---|---|---|
| FR-473 | `worker-log-platform-contract/` | **Shared Contracts 基线**（字段/状态/覆盖语义的真源） | **已冻结** — 其它规格不得重定义它 |
| ~~FR-474~~ | ~~`worker-log-acquisition/`~~ + `log-ingest-register-lock/` | 采集通道、WAL、账本、注册锁 | **已退役（2026-11-01）**：WAL 纯内存后 `source_wal` 表已删，编号不得复用；采集实现现挂在 FR-475 下 |
| FR-475 | `worker-log-normalizer/` | Multiline 与归一化、event_id / hash | 已交付（Linux 范围） |
| FR-476 | `worker-victorialogs-runtime/` | 受管 VL 资产、supervisor、TTL | 已交付 |
| FR-477 | `worker-log-lifecycle/` | Partition Catalog 与分区生命周期 | 已交付·~~冷热搬运~~ 2026-10-29 废除（mover 恒 nil） |
| ~~FR-478~~ | ~~`worker-log-deep-archive/`~~ | Deep Archive + Rehydrate | **已退役（2026-11-01）**：单 VL 后冷层与 Rehydrate 已删，对象不存在 |
| FR-479 | `worker-log-query-federation/` | Worker 侧查询规划与租约 | 已交付 |
| FR-480 | `cp-log-query-coordinator/` | CP 联邦扇出、合并、游标、覆盖 | 已交付 |
| FR-482 | `logs-center-tiered-ui/` | 分层日志中心、统计、导出、失败态 | 已交付 |
| FR-484 | `worker-log-canonical-eventstore/` | canonical 事件体（**2026-10-30 起为 tmpfs 内存段**） | 已交付（落盘承诺已废） |
| **FR-505** | `log-index-sqlite/` + ADR-094/095 | **不落盘采集架构**（索引库 `:memory:`、事件段 tmpfs、WAL 纯内存） | 已交付 |
| **FR-506** | `ingest/cursor_registry*.go` | **采集游标跨重启持久化**（方案 D，仅 2KB 不 fsync） | 已交付 |
| **FR-507** | `worker-victorialogs-runtime/` + `insert_batch.go` | **VL 投递客户端**（流标签/gzip/连接池/攒批并发） | 已交付 |
| **FR-508** | `worker-log-platform-contract/` §4.2 + ADR-099 §9 | **投递主路径去 verify**（HTTP 2xx 即结论） | 已交付（取证路径保留） |
| **FR-509** | `vlsup/sink.go` | **VL 诊断日志按级别分流** | 已交付 |
| FR-498 | `log-acquire-concurrency/` + `log-verify-chunking/` | 采集并发/长稳、校验分簇 | 部分达成 / **已延后** ·~~索引持久化 p95~~ 已无对象 |
| FR-499 | `log-ingest-register-lock/` | 登记锁防双写 | 开发中 |
| FR-500 | —（无独立 spec） | cgroup 隔离 | 未消二 |
| FR-501 | `log-cost-governance/` | 成本治理、采样、删前归档 | 开发中（部分落地）·~~保留分层~~ 2026-10-29 删 |
| FR-502 | `log-acquisition-rules/` | 实例日志路径发现（coreKind 优先） | 已交付 |
| FR-503/504 | `log-collection-switches/` + `log-config-delivery/` | 配置下发与停续采（~~gz 导入~~ 2026-10-30 删） | 已交付 |
| — | `log-index-sqlite/` | Worker 本地日志元数据索引（**现为 `:memory:`**） | 已交付 |
| — | `log-startup-reconcile/` | 启动恢复与对账 | 开发中 |
| FR-415/418/419 | `console-log-view-redesign/` | 终端输出区、命令栏、游标上溯 | 已交付（上溯已改读联邦） |
| FR-345 | `instance-log-history/` | 停机实例历史回放 | 已交付（已改读联邦） |

**读规格前先确认两件事**：
1. 该规格是否已经不像现在这样跑了（尤其涉及 `/logs` 系接口的）；
2. 它描述的“已交付”是否仅指代码落地，而性能/长稳项已单独延期。
   延期专项统一汇总在 `worker-log-platform-contract/spec.md` 的「收口声明与延期专项」节。

### 已知遗留（不影响使用，但别当成已完成）

- ~~rollog 的轮转阈值与保留档数仍是**编译期默认**（1 GiB / 5 档），未配置化；要改需重新编译。~~（2026-11-07 已消）`log.max_size_mb` / `log.max_backups` / `log.max_age_days` / `log.compress` 已开放，零值回退默认；同时补齐**按天保留**（此前只有份数上限，份数在不同负载下代表的时长差很多）。
- 历史 JSON Tail 的 coverage 与实时订阅状态不相互替代。新 `/live` 不声称历史覆盖完整；`ready/heartbeat` 不证明无漏，10 秒回放与有限缓冲不构成持久恢复保证。联合浏览器与长稳验证须另记，不能据旧 Tail 的 `coverage.complete=true` 宣称新流完整。

## 11. 配置

**Control Plane**: `control-plane.yml` — server port, gRPC port, database, JWT secret（管理员账号通过首次启动 Web 引导创建，见 FR-017）；`log_export`（联邦导出物化预算，FR-480）；`proxy`（出站代理，FR-174，见 §11.2）
**Worker Node**: `worker.yml` — node name, Control Plane address, WS port, data_dir, Docker, Bot 配置；遗留 `grpc.port` 读取时静默忽略；`proxy`（出站代理，FR-174，见 §11.2）；`memory_guard`（启动内存闸，FR-317：`reserve_mb` 保留水位 MB，0=默认 max(512MB,总内存 10%)；`disabled` 应急关闭）

**日志落盘（2026-10-29 重构）**：CP 本地 `logs` 表与 `log_store` 配置面均已**删除**。日志分两路：

- **实例日志** → Worker 的受管 VictoriaLogs（ADR-094），CP 只做授权与联邦查询（`/logs/federation`）。
- **平台（CP 自身）日志** → 自轮转文件 `<data>/var/log/control-plane.log`（`internal/platform/rollog`），面板读尾部（`GET /api/v1/diagnostics/log`）；Worker 同理，经反向隧道 `PullSelfLog` RPC 提供（`GET /api/v1/nodes/:id/diagnostics/log`）。

删除该表的理由（不是“换个介质”）：它与业务数据（用户/权限/实例）同库——备份被日志撑大、VACUUM 被日志行拖住、库损坏会连累登录与实例管理；检索是 `message LIKE '%kw%'` 全表扫（生产 109 万行实测）；保留靠“先归档 NDJSON、再 DELETE 行”维持，而 DELETE 大表不回收空间。

**文件与实例检索的边界是刻意的**：平台/节点文件窗口无历史分页、精确总量、任意时间窗或数值聚合；筛选只作用于已加载的最多 200 行 / 64 KiB，更早记录到相应机器查轮转文件。实例联邦保有 Search/Stats/Fields/Facets/Streams/Tail/Export，并提供有独立预算的原生 Live；两类来源不混为一个“全部日志总量”。

轮转形态：进程内 `rename`（O(1)、零字节复制）→ 后台异步 gzip → 保留 `MaxBackups` 个档。这取代了旧形态下的 logrotate `copytruncate`（每次轮转要读写整个文件；2026-10-27 现场 35GB 就是该风险的实证）。**轮转只有这一处实现**：项目不再随包分发外部 logrotate 片段，也没有第二套阈值或外部兜底档需要与之对齐。

**四条保留规则**（`internal/platform/rollog`，CP 与 Worker 共用）：按大小轮转（`max_size_mb`，rename 零复制）、保留份数（`max_backups`）、保留天数（`max_age_days`，按**档名里的轮转时间**而非 mtime）、异步 gzip（`compress`）。份数与天数是**两个独立上限，任一命中即删**。保留清理**不依赖压缩开关**——它是磁盘保护，与「压不压」无关。维护顺序是先清理后压缩：压缩一份马上要删的 1 GiB 文件是纯浪费。

**外部重定向的那一份也已封顶**（2026-11-07）：`scripts/cp-lifecycle.sh`（非 systemd 部署）过去用 `nohup >> logs/control-plane.log` 再落一份，而该文件由 shell 创建、shell 持 fd，**rollog 轮转不到**。现改为 stdout 丢 `/dev/null`（进程内 rollog 已负责持久化，双写只会得到两份不同步的日志）、stderr 仍落盘（启动期崩溃栈是 rollog 接管之前的唯一通道），且每次 start 前把它 `mv` 成 `<name>.prev`（只留 1 份）——仍是无界增长的最后一个口子。

`log_export`（联邦日志导出物化预算，FR-480；均有默认值，零配置即用）：

```yaml
log_export:
  max_rows: 10000     # 单次导出行数上限（CP 侧跨页累积）；留空/0 = 默认 10000
  max_bytes: 67108864 # 单次导出累计字节上限（64MiB）；留空/0 = 默认 64MiB
```

导出（`POST /logs/federation/export`）是「单次请求逐页读全量并在 CP 内存里物化 NDJSON」的操作，上限即为此设。**请求参数只能在其内收紧**（`limit` 取服务端配置与请求值的较小者），放宽一律走本配置——否则任意调用方传大 `limit` 即可把有界导出变成无界资源入口。默认值与修复前的编译期常量一字不差，故零配置部署行为不变；超默认上限的部署须显式调大，否则导出会被判 `budget_exceeded` 而不产出附件（阻断报告的 `incomplete_reasons` 会给出 `row_limit_exceeded` / `byte_budget_exceeded` 精确归因，前端据此提示「缩小时间范围或调大配置」）。负数或小于 100 的行数上限在启动期 fail-fast（`config.ValidateLogExportConfig`）。

**控制面入口限流（可配置 + 分片）**：`/api/v1` 按「路由分类 × 客户端 IP」令牌桶限流，分类为只读（GET/HEAD/OPTIONS）、写操作（其余方法）、日志查询（`/api/v1/logs*` 前缀优先命中），另有跨分类的每 IP 全局上限；每 IP 实际放行量 = min(全局, 各分类)。判定顺序先全局再分类，被分类拒绝的请求同样已扣全局令牌。预算由 `internal/platform/trafficlimit` 定义（默认值、边界、配对约束单一事实源），可由平台设置 `traffic.rate_limit.*`（四组 × 速率/容量共 8 键）覆盖，保存即热更新、无需重启；速率与容量须同时为正或同时为 0（该组不限流），全局组不允许关闭，非法值被写路径拒绝、历史脏值由 Normalize 回落默认。并发模型为 64 分片独立加锁 + 短临界区（锁内只做取桶/补令牌/扣令牌，过期桶按片惰性清理），规格为不可变快照原子替换，热更新不重置已有桶；同 key 判定语义不变，不同客户端 IP 不再争用同一把锁。429 统一带 `Retry-After`。

**API 错误统一落平台日志（FR-320）**：全局 gin 中间件 `middleware.ErrorLog` 把 API 失败响应（4xx 业务拒绝=warn、5xx=error，401/404/429 噪音跳过）连同路径/状态码/响应体/用户/IP slog 化，经进程 slog 直接写入自轮转平台日志文件（`<data>/var/log/control-plane.log`）——`/logs` 页的「平台日志」视图读它的尾部即可追查「某操作为什么报错」。此前错误只回 HTTP 响应，平台日志恒空、失败随连接断开进黑洞（FR-319 真机事故的观测性根因）。

**日志视图分流**：旧 API `/logs`、`/logs/export`、`/logs/legacy`、`/logs/cutover` 随 CP `logs` 表下线，前端 `/logs` 工作台仍保留。默认 `node_instance` 为实例 VL 查询；平台视图读 CP 文件，管理员全部视图按来源在实例 VL、Worker 文件、CP 文件之间切换，详见 §10.1，不进行跨三类源的全量统计或导出。旧 `?view=legacy` 深链回退默认实例视图。
停机实例历史与客户端预览仍走 VL 联邦——**实例停机 ≠ Worker 停机**，保留期内 VL 数据仍可查询。

### 11.1 项目自包含数据根（FHS 布局，ADR-010）

平台运行态数据统一收口到单一数据根，默认进程工作目录下 `./data`，可经环境变量 `JIANMANAGER_DATA_DIR` 覆盖；进程启动时若不存在按布局自动初始化（CP 与 Worker 同源约定，由 `internal/platform/dataroot` 解析）。

```
data/
├── bin/              # 平台/辅助可执行
├── etc/              # 平台与节点配置；当前 OTA 不再生成 client-sign-key.pem 作为信任根，凭据主密钥优先从 JIANMANAGER_CLIENT_KEY_ENC_SECRET 读取，生产模式拒绝内置开发密钥，业务表迁移和任务恢复前先核对现有密文，面板与离线迁移共用 SQLite 路径及 URI 定位规则，按原工作目录解析链接、保留有效文件名，受管导入复核文件身份，写入前在事务内复验数据库身份、凭据快照和目标密钥，无密文的新库可自动生成 client-key-enc.key；CP 侧 WS 令牌密钥生产 autogen 持久化为 ws-token-secret.key（0600，FR-275/ADR-061，勿删——删除即轮换、已下发探针 token 失效）；Worker 侧 node-identity.json 含 wsTokenSecret
├── opt/jdks/         # 便携 JDK：<vendor>-<ver>/（取代旧的 <serversDir>/jdks）
├── var/
│   ├── servers/      # 服务器工作目录：<slug>-<shortid>/（系统分配）
│   ├── index/        # 全文搜索倒排索引：<instance-uuid>/（Worker 本地派生，ADR-017）
│   ├── artifact-cache/ # 节点制品缓存：<sha256[:2]>/<sha256>(+.meta)（Worker 本地派生，FR-178）
│   ├── log/          # 运行日志：control-plane.log / worker.log（进程自轮转，见 §11「日志落盘」）
│   │                 #   轮转产物：<name>-<ts>.log 与 <name>-<ts>.log.gz，保留 MaxBackups 个档
│   └── artifacts/    # 制品库（内容寻址，见 §14 / ADR-011；含 client-file 与 client-updater-core 归档；CP 全局，区别于上方节点本地缓存）
└── cache/            # 临时/派生缓存：下载中转/解压；worker-assets/<version>/<os>-<arch>/ 为 FR-190 Worker 二进制 CP 代理缓存；client-uploads/<uploadId>/ 为大文件分块上传临时分片区（FR-251，complete 拼装喂 CAS 后清理，CP 重启清残留）
```

- 登记路径**按数据根相对存储**（如 `var/servers/hub-a1b2c3d4`），整体拷到另一机器后仍自洽。
- Worker 收到 CP 下发的相对工作目录后，按本节点数据根解析为绝对路径并创建。
- **平台存储资源管理器（FR-083）**：Control Plane 提供只读数据根浏览与占用统计，固定展示 `bin`、`etc`、`opt/jdks`、`var/servers`、`var/log`、`var/artifacts`、`cache` 七类 FHS 子目录；缺失目录仍在概览中以 `exists=false` 列出。浏览端点只列直接子项、不读文件内容，路径经数据根边界校验，`cache/` 是唯一可受控清理的目录。全部端点限平台管理员，且只触达 CP 本机数据根；Worker 本机目录仍经节点/实例文件能力访问。

### 11.2 出站网络代理（每进程 HTTP/SOCKS5，FR-174 / ADR-037；可视化配置 + 下发 FR-185 / ADR-043）

CP 与各 Worker 的**所有出站下载**统一收口到共享出站 HTTP 客户端工厂 `internal/platform/httpclient`（`Config{URL, NoProxy}` + `New(cfg) (*http.Client, error)`），按本进程代理配置出站。收口的出站点：

| 进程 | 出站点 | 用途 |
|---|---|---|
| CP + Worker | `internal/platform/selfupdate.DownloadWith` | 自更新二进制下载（`Download` 保留为 DefaultClient 薄包装，生产走 `DownloadWith`） |
| CP | `service.SelfUpdateService`（`resolveRelease`：GitHub Releases API / feed 回退 + CP 自升下载 + 升级前备份/回滚，FR-175/FR-182/ADR-036 §7/ADR-042；`EnsureWorkerAsset`：FR-190/FR-278 Worker 二进制解析顺序 本地缓存 > CP 内嵌物化 > 远程 feed，见 ADR-062） | 更新源解析（默认 GitHub Releases，feed 回退）+ CP 自身升级/回滚 + Worker 二进制分发（内嵌优先，安装/升级同版本 Worker 不出网） |
| CP | `service.CoreService` | PaperMC API 与 Sponge 官方 Maven metadata 解析服务端核心版本/构建 |
| CP | `service.AssetService.IngestFromURL` | 远端制品（服务端核心等）下载入库 |
| Worker | `grpc.Server.UpgradeWorker` | Worker 升级二进制下载；FR-190 起下载 URL 由 CP-local `/worker-assets/:version/:os/:arch/worker?token=...` 提供，Worker 无需访问公网 release 源 |
| Worker | `jdk.Manager`（`downloadAndExtract` / Zulu 元数据 API / foojay disco API） | JDK 归档下载 + foojay 版本目录/下载源解析（FR-178） |
| Worker | `worker/grpc.DownloadCore`（`downloadFile`，经 `artifactcache` 命中复用） | 服务端 jar 下载到实例工作目录（FR-178 缓存命中即免下载） |
| Worker | `decompiler.Provider` | CFR 反编译器按需下载（Maven Central） |

配置（CP `control-plane.yml` 与各 Worker `worker.yml` 各加 `proxy:` 段，互相独立；分布式各机网络环境不同）：

```yaml
proxy:
  url: ""        # 代理地址；scheme 决定类型 http:// / https:// / socks5://。留空=直连
  no_proxy: ""   # 逗号分隔免代理：localhost,127.0.0.1,10.0.0.0/8,.internal.example
```

行为规则：

- `url` **留空 = 沿用改造前行为**：回退 `http.ProxyFromEnvironment`，仍尊重 `HTTP_PROXY`/`HTTPS_PROXY`/`NO_PROXY` 环境变量（零配置/旧部署不受影响）。
- `url` 非空时**优先于环境变量**；`http`/`https` 经 `Transport.Proxy`，`socks5` 经 `golang.org/x/net/proxy` 构造 dialer 挂 `DialContext`。两类均遵守 `no_proxy`（`no_proxy` 命中走直连）。
- 含凭据的代理 URL 经 `${ENV}` 注入、不硬编码（config-files 规范）；日志/错误透出代理地址时**脱敏 `user:pass`**。
- 启动时 `proxy.url` 非法 → CP/Worker **fail-fast** 退出（配置错误早暴露，不静默直连）。
- **不在范围**：备份远程存储（SFTP/WebDAV/S3，用户自有端点）、通知/Webhook 投递、Worker 抓本机 ServerProbe `/metrics`（loopback）——均非外部制品下载，不经本工厂。

#### 高权限制品下载的信任边界

实例创建者可以指定外部二进制，节点管理者可以更换 JDK 下载镜像，第三方元数据还能返回不同的归档地址。即使操作已经过权限检查，这些地址和后续重定向也不能获得节点所在网络的访问权限。下载进程负责最后一次准入判断。控制面的格式检查用于提前反馈，无法代替 Worker 所在网络的实际解析结果。

| 来源 | 执行位置与约束 |
|---|---|
| 外部二进制、核心、Forge、探针运行库、JDK 目录和归档 | Worker 在每次请求检查公网 HTTPS 443 和本地精确主机名单，实际拨号前检查全部解析结果。任一不合格则整组拒绝。只向合格的数字地址发起连接，TLS 仍验证原主机 |
| 制品入库、更新源清单、校验文件、升级包 | 控制面执行相同的公网策略，使用自己的名单。运维明确启用 `update.allow_insecure` 后，部署配置指定的更新源和二进制源可同源直取，不跟随跳转 |
| 控制面分发给节点的制品 | 受信的控制面通过已认证 RPC 签发短期地址。通用二进制额外携带 `FetchBinaryRequest.cp_asset_id`，普通 URL 的值始终为零。Worker 核对路径中的编号、令牌及摘要格式，探针与 Worker 更新走各自专用 RPC。控制面下载端验证签名作用域，Worker 校验内容摘要，禁止跳转 |
| 节点本地文件 | 继续执行受管根目录约束，不发起网络请求 |

外部链接最多重定向三次，跳转前检查新地址，跨源时清除认证与 Cookie，所有跳转删除 Referer。HTTP 代理的 CONNECT 和 SOCKS5 都只接收经过校验的数字目标地址。HTTP 代理下逐跳创建独立连接，TLS 证书校验、请求主机、相对跳转和免代理规则使用原始域名。HTTPS 代理暂不支持，明确报错且不回退到直连。实现依据 Go 的 [HTTP Transport 拨号接口](https://pkg.go.dev/net/http#Transport) 和 [地址分类语义](https://pkg.go.dev/net/netip#Addr.IsGlobalUnicast)，私网与运营商共享网段额外排除。

下载审计按请求记录类型、主机、响应状态、耗时及拒绝结果。任务标题和网络错误不带签名或查询串。普通 URL 会随创建参数用于重建，应选用可复用且不带凭据的地址，敏感制品使用签名分发。域名准入不能证明文件内容可信，部署方仍应核对可信来源给出的 SHA-256。配置及迁移步骤见[部署手册](DEPLOY.md#制品下载范围)。

#### 可视化配置 + 节点级下发（FR-185 / ADR-043）

在 yaml/env 之上叠加「面板集中配 + 运行时热生效 + 节点级覆盖」层（**不删 yaml 路径，作回退**）：

- **运行时持有者**：CP 与 Worker 的出站 client 由「启动 `New` 一次」升级为 `httpclient.Provider`（内含 `atomic.Pointer[http.Client]`）。上表各出站点改为「每次从持有者取当前 client」（`SetHTTPClientProvider(provider.Client)`），保存/下发新代理后 `Rebuild` 原子替换即对后续下载生效、无需重启。
- **CP 全局代理（设置面板「网络」分类）**：`platform_settings` 白名单加 `proxy.url`（敏感、脱敏展示）、`proxy.no_proxy`；保存复用 `httpclient.New` 校验、落库后经回调重建 CP 出站持有者。生效优先级 **settings DB > control-plane.yml > env**。此全局值同时作为**各节点默认代理**。
- **节点级覆盖（节点页「代理」分段）**：`nodes.proxy_mode`（inherit/custom）+ `proxy_url`/`proxy_no_proxy`。`PATCH /nodes/:id/proxy`（平台管理员 + 审计）设置；CP 据「custom ? 节点值 : 全局默认」算每节点期望代理 + `proxy_generation`（FNV 哈希），随**心跳响应**（§6.1）下发；Worker `heartbeat` 处理响应，generation 变化才重建出站持有者（避免每拍重建）。节点出站优先级 **节点 custom（DB 下发） > 全局默认（DB 下发） > worker.yml > env**。
- **真相源 = CP DB**，Worker **不落盘**；重连/重启由后续心跳天然重发（符合「DB 仅 CP 读写」「CP→gRPC→Worker」不变量）。含凭据 URL 在 UI 回显 / API 响应 / 日志一律 `httpclient.Sanitize` 脱敏；节点离线时面板标注「待下发」（下次心跳生效）。

## 12. 部署

**开发**: `go run ./apps/control-plane --dev` + `pnpm --filter control-plane-web dev`（FR-283 pnpm workspace）
**生产**: 多节点部署，Control Plane 一个 + Worker Node 多个
面板、离线迁移与旧部署导入共用 SQLite 位置解析。普通文件名沿用已有驱动参数语义，SQLite 原生打开模式只对显式 `file:` URI 生效。Docker 节点身份同时关联实例目录、本机端点和守护进程 ID。容器启动记录与长期绑定独立保存。启动、停机、目录删除、世界备份、心跳取证及残留清理共用原引擎和运行记录的核验逻辑，容器改名不能作为已退出的证明。目录占用按宿主机绑定挂载源与工作目录的双向包含关系核实。批量心跳取证在单次请求内复用有界引擎清单，遇到名称复用或归属冲突时保留未知状态，请求取消后停止取证。Worker 重启后通过实例快照区分首次启动前失败的实例和需要人工确认的旧部署。旧部署导入时先核验源身份并按正式目标目录计算绑定，备份保留原始记录。

**Docker**: `Dockerfile.control-plane` + `Dockerfile.worker` + `docker-compose.yml`

### 12.1 构建与发布管线（GitHub Actions，FR-173，见 ADR-036 / ADR-108）

`.github/workflows/release.yml` 固定使用 Go 1.26.2、Node.js 22 与 JDK21，当前 job 链路为 `metadata → verify-ci → prepare-embeds → go-test → build → smoke → release`：

- **metadata**：完整 checkout Git 历史后执行 `scripts/release-metadata.mjs`，用 `git describe --tags --long --match 'v[0-9]*'` 把 Git tag 反解为版本（源码不存版本号，`internal/version/version.go` 的默认值只是构建期注入的占位），并联合校验 Git ref 与 SHA；统一输出 `version`、`release_tag`、`is_release`、`publish_release`，后续 job 不再各自推导版本。正式 tag `vX.Y.Z` 要求 tag 指向当前提交，Git tag / Release 保留 `v`，二进制与内嵌资产注入裸 `X.Y.Z`；tag 之后的开发态派生为 `X.Y.Z-dev+g<7位sha>`。位于正式 tag 提交上的普通分支 ref 只验证、不重复发布 `latest`。
- **prepare-embeds**：构建前端、客户端更新器与 CFR，CP 内嵌前端和更新器，Worker 内嵌 CFR。mcbot 由执行节点单独部署。客户端 `wedge.jar` 和 `updater-core.jar` 必须非空。
- **test**：还原同一批 embed 资产后运行 `go build ./...`、`go vet ./...`、`go test ./...`，以及前端 lint、vitest、生产构建和 Playwright E2E；门禁失败则不进入制品构建。
- **build**：构建 Linux / Windows 的完整与精简版 Control Plane、Worker、jmctl 和五个平台的 jm。构建完整 CP 前注入同版本的两平台 Worker 与 manifest。CP 仅嵌入轻量版 `jmctl`，随后封装两平台 full 离线单文件和配套归档。
- **smoke**：在 Linux 和 Windows 原生执行发布二进制，核对 `--version`、退出码和标准错误。另用 full 离线安装 CP，比对安装后的 CP 和轻量版 `jmctl` 与对应发行文件的摘要。
- **release**：汇总各平台制品，生成 `jmctl` 在线安装使用的 `manifest.json` 和发行校验清单 `checksums.txt`（ADR-036 命名 / sha256 契约），说明由 `gh release create --generate-notes` 自动生成（只统计相邻两 tag 间合并的 PR，故必须「先合 PR 到主干、后打 tag」）。唯一发布动作是 push tag `vX.Y.Z`；`release.yml` 不监听主干 push 与 `pull_request`（非 tag ref 上源码版本解析不出合法版本），主干与 PR 的构建校验由 `ci.yml` 承担，`latest` 滚动预发布渠道已移除。

部署路径见 [ADR-120](adr/120-native-bot-worker.md)。[ADR-126](adr/126-cli-distribution.md) 定义独立命令与容器分发。安装脚本与 `internal/platform/cliupdate` 共享独立安装记录及正式版本摘要。两套 CLI 通过 npmjs.org 的 OIDC 和 GitHub Packages 的仓库授权分别分发，作用域统一为 `@wcpe`。GHCR 多架构镜像复用标签版本与测试门禁，服务和本机应急协议不变。

### 12.2 SSH 推送式远程部署（FR-277 / FR-410，见 ADR-063 / ADR-084）

在既有**拉取式**安装（目标机上 `curl <cp>/install-worker.sh | sh`，§5.1）之外的**推送式**通道：操作机执行 `scripts/deploy-cp.sh` / `scripts/deploy-worker.sh`（POSIX sh），经 SSH 密钥把本地 `make dist` 产物推送部署 / 更新到 Linux + systemd 主机。配置全经 `JM_*` 环境变量（与目标机二进制消费的 `JIANMANAGER_*` 命名空间隔离，按需显式映射）。

- **定位**：传输 + 编排层。Worker 首次上线仍复用仓内 `install-worker.sh` 的自配/注册语义，token 仅经环境变量交给首个进程；CP 首装创建最小 `control-plane.yml`、稳定的 0600 `service.env` 与 user unit。
- **普通用户版本化布局**（FR-410）：`<install>/current` 原子指向 `versions/<版本>--<UTC>--<sha12>/`；每个版本目录包含二进制与完整 SHA-256 manifest，永久保留。数据根、CP 配置/JWT 环境文件、Worker 配置与节点身份保持在版本目录外。部署会校验传输摘要；新版本健康失败时恢复旧 `current` 并重启。旧安装根的裸二进制和 `.bak` 会自动归档迁移；显式 `rollback-*.sh <版本目录名>` 复核 manifest 后切换。该回滚不回退数据库 schema。
- **服务档位双轨**（ADR-063 §2）：`system`（root 直连或非 root 免密 sudo，`/etc/systemd/system`）维持直装 `.bak` 更新；`user`（纯普通用户，`~/.config/systemd/user` + `systemctl --user`）使用上述版本化布局并强制 linger 保断连常驻。Worker unit 名根据安装目录派生，确保同机多个 Worker 互不误操作。

## 13. MC 群组服模型（V2）

> 对应 PRD FR-031~036、ADR-007/008。代理 + 多 Bukkit 子服的开服与运维。开发中。

### 13.1 角色与关系
- 实例 `role` 分两类语义（FR-433）：
  - **MC 群组服角色**：`proxy`（BungeeCord/Velocity）、`backend`（Bukkit/Paper 子服）——参与 proxy↔backend 拓扑、后端注册与玩家查询，是 `server_registrations` 的合法两端。
  - **非群组服角色**：`universal`（通用进程）、`beacon`（配套服务实例，如 Beacon 控制面）——受 JM 生命周期管理，但不参与群组拓扑；`beacon` 另不适用 MC 探针与后端注册。
  - 实例是独立原子单元。角色可在创建时指定，也可经 `PUT /instances/:id` 变更（FR-433，仅 `backend`/`proxy`/`universal`/`beacon` 四值，非法拒绝）；变更**不做级联**——原为 proxy 的注册关系保留。
- **proxy ↔ backend 为 M:N**（`server_registrations`）：一个 backend 可注册进多个 proxy（共享大厅/小游戏）；每条注册带「代理内本地属性」alias/priority/forced_host/restricted。
- **群组（Network）为非独占软标签**（`network_members` M:N）：仅供分组/筛选/批量操作，子服可属多群组；真实路由只由 `server_registrations` 驱动。
- **MCP 侧同能力**（FR-434/435）：群组、拓扑、代理注册与实例分组均可经 MCP 工具维护，权限与实例分组同面（读 `instance.read`、写 `instance.write`）。

### 13.2 资源所有权（系统分配）
- **工作目录**：系统在数据根 `var/servers` 下分配 `<name-slug>-<shortid>`（CP 分配并按相对路径登记，Worker 解析为绝对路径），用户不可输入，路径只读展示（取代 BUG-004 必填 UI，落位见 §11.1 / ADR-010）。
- **端口** 一键搭建、代理搭建与克隆按节点自动分配。手动创建和停服后的登记更新使用同一分配锁检查冲突。导入沿用原配置。
- **JDK/运行时**：按节点维护 `node_jdks` 注册表，支持安装多版本（默认 Adoptium）；JDK 装入数据根 `opt/jdks`（见 §11.1）；实例绑定 JDK，启动注入 JAVA_HOME/PATH。

### 13.3 配置引擎
- 多格式 **保留注释** 的 round-trip 读写：properties / yaml / toml / json / txt。
- 内置 MC 配置 schema（server.properties、spigot.yml、paper-global.yml、bukkit.yml、velocity.toml、bungeecord config.yml）。
- 跨文件/跨实例/跨网络一致性校验：端口唯一、`online-mode=false` 与代理转发配套、`forwarding-secret` 在共享 backend 的所有 proxy 间一致。
- 每次保存生成 `instance_config_versions`，可 diff / 回滚。
- **通用文件版本（FR-051）**：编辑器保存或上传覆盖**已存在**的任意文件前，CP 经 gRPC 读旧内容落库 `file_versions`（base64 二进制安全），提供版本列表 / diff / 一键回滚。与配置版本同机制但刻意分表：配置版本带 schema/校验语义，通用文件版本只关心字节内容。保留上限与触发快照大小阈值由 `file_version.max_per_file` / `file_version.max_size_bytes` 配置，超大文件（如世界存档）跳过快照。复用 `unifiedDiff`、`ErrNodeNotConnected` 等既有领域逻辑。
- **配置源明面化（FR-451，ADR-092）**：受管配置项登记表 `instance_config_sources` 显式声明每项**二态来源**（`inline` 内联值 / `file` 文件引用，互斥）——杜绝「平台改了却被文件覆盖」的静默冲突。启动项（`startup.command`/`startup.launchSpec`）与 `server.properties` 关键项（含 `enable-query`/`query.port`/`view-distance`）明面可编辑：`inline` 写回真源（启动项经实例 `Update`、props 经字段补丁并生成版本），`file` 项平台**不覆写**、只读展示解析生效值预览。`enable-query`/`query.port` 纳入受管由平台经内联值注入，跨实例端口唯一性校验并入内联值（文件值缺失/被覆盖也检出）。端点挂在既有 `/instances/:id/configs` 组下的 `/surface`（读/写）。

### 13.4 结构化启动（取代自由文本命令）
- MC 实例由 `jdk + jvm_args + core_jar + args` 派生启动命令，Worker 组装 `cd <workDir> && <jdk>/bin/java <args> -jar core.jar nogui`（根治 BUG-005 引号问题）；universal 实例仍可自由命令。

### 13.5 一键复制子服
- 复制产出独立新实例（系统分配新目录/端口）；拷贝 workDir 时排除 session.lock / logs / 缓存 / usercache。
- 本地邮件队列由实例独占。控制面将队列目录及队列文件名模式加入所有复制方式的排除列表，Worker 在遍历时跳过命中项。
- 配置引擎修正身份字段（端口 / 名称 / motd，可选 level-name），保留 forwarding secret；按勾选注册进 0/1/多个代理（写入各代理 servers + priorities）。

### 13.6 集群滚动编排与配置基线收敛（FR-457 / FR-458）
- **滚动/分批/灰度编排（FR-457）**：会话实体 `instance_rolling_ops` 持久化进度（游标/计数/状态/失败明细）。批大小（`batchSize=0` 时单批全量，向后兼容旧 `Batch()` 一次性并发语义）、批间隔、失败即停、按比例灰度（稳定序抽样，首批即灰度）；暂停/继续/取消在 CP 重启后按 DB 游标恢复。批内仍用有界并发，逐台复用既有 per-instance RPC（不新增 Worker 侧语义）。端点 `/instances/rolling`。
- **配置基线（FR-458）**：`config_baselines` 以 `(scopeKey, filePath)` 为键、内容 sha256 哈希（与配置版本同口径）。漂移检测只读零副作用（优先最新 `instance_config_versions`，缺失则现场读取计算）；一键收敛**复用** `ConfigService.Write`（版本落库 + Worker 校验）逐台推送，收敛后再跑一次检测复核残余漂移。scope 支持分组（含子树）/网络/标签/单实例/all。端点 `/config-baselines`。

## 14. 制品库（内容寻址，ADR-011）

> 平台所有二进制资产（核心 jar、插件、图片、视频、媒体 blob…）统一进内容寻址的制品库，带 sha256/md5 完整性校验，可去重、可追溯、可复用。核心 jar 是第一类资产，模型同样容纳后续插件/图片/媒体。物理根位于数据根 `var/artifacts`（见 §11.1）。

### 14.1 类型分区 + 内容寻址（CAS）
- 资产存 `var/artifacts/<type>/<sha256 前 2 位>/<sha256>.<ext>`；类型内按 sha256 去重，类型间物理分目录（便于浏览/整类备份/归档）。
- `type` ∈ `core | plugin | image | video | archive | blob`。sha256 既是寻址键也是去重键，登记 `rel_path` 相对数据根存储（便携）。
- **CAS 相对路径 = 跨后端存储键**（FR-347 修订 ADR-011：`var/artifacts` 从唯一物理落点升格为默认后端 + 键规范，见 ADR-073）——local 后端即数据根物理路径，S3 后端为 `<渠道 prefix>/<rel_path>` 对象键；类型分区/sha256 去重/索引模型不变。

### 14.2 入库与完整性
- 入库即算 sha256+md5；调用方提供期望校验和则比对，不符拒收。
- 同 `(type, sha256)` 命中 → 复用记录并刷新 `last_used_at`，不重复落盘。
- 入口：multipart 上传 / 从本地路径登记 / 下载入库（`IngestFromURL`，供 FR-034 建服取核心复用）。

#### 业务就绪与受控发布

面板的受控发布接口只处理显式选择的后端，保留现有推送交付和紧急运维行为。审批执行器通过原拓扑管理客户端读取当前拓扑及业务状态，并以独立操作号发起排空。由 Worker 注入的 `JM_GAME_RUN_ID` 必须与业务端上报的运行代次一致。管理端核对服务端断言、快照时效和独立人数证据后才使用节点的安全停服服务。重启或交付生效只在新代就绪并开放准入后完成，状态机及故障恢复见[受控发布接口](specs/safe-release/api.md)。

### 14.2a GitOps 制品锁与发布清单（FR-599）

Control Plane 依照 [ADR-118](adr/118-server-artifact-catalog.md) 从目录版本解析核心和插件的逻辑身份，为每个目标确定交付路径。新锁按规范化条目计算内容摘要，再结合操作员身份派生锁 ID。同一操作员可幂等复用，相同内容跨操作员可比对摘要，但不能互用锁。锁不保存制品字节，建锁不向 Worker 下发任务。

建锁、生成清单和复核时，控制面在事务外读取实际制品并核对长度与 SHA-256。进入短事务前，再次核验操作者的实时身份和全部目标授权；事务内锁定并复查目标实例、制品锁、目录版本及其资产绑定，不调用权限服务。对 S3 制品，事务内还须复核资产原渠道的端点、桶、区域、前缀和 SSL 设置是否与实读时一致。这些存储位置参数不参与制品锁或清单的内容摘要。

使用目录制品锁的新清单的规范化摘要使用 `schema: 2`，纳入来源修订 `sourceRevision`，旧清单保留原摘要。新锁须匹配操作员和完整目标集合；复核还须比对清单冻结的锁摘要，失败只记录状态和原因，不改写冻结内容。无主旧制品锁只用于核验历史清单，不认领或用于新建清单。旧锁中的每个制品项须按类型、内容摘要和精确版本唯一定位目录记录并实读验证，否则阻断复核。详见[发布清单规格](specs/release-manifest/spec.md)。

### 14.2b GitOps 历史配置与制品回退（FR-605）

回退单关联历史目标清单与重放清单。Control Plane 先检查申请人名下同环境的已验证历史清单、冻结锁和所选目标的交付读回摘要。当前来源必须是同一绑定修订下的另一份已同步提交，且受管路径和摘要与历史选择一致。复用发布清单服务生成并复核重放清单，保留两份清单各自的摘要。回退单不保存文件正文，不创建 Git 提交。

复核人与申请人必须不同。批准后，控制面将重放清单送入标准交付服务。按回退单生成稳定的交付幂等键，关联批次后按目标同步回执。需要交付审批时保留该步骤。控制面重启时只核对已有批次和读回证据，对未确认的执行暂停处理。普通配置交付保留磁盘核验与激活区别，不自动重启。

联合交付限定为 test 中的单台 Velocity、受管 `velocity.toml` 与一个现有插件 JAR。原生驱动经受管节点的反向隧道使用安全生命周期、文件、插件与探针接口。目标须由守护进程管理，停服前核对实例绑定、进程代次和在线人数。申请时固定目录锁、配置和插件当前摘要及进程代次。控制面按同一交付批次协调缓存分发、授权复核、停稳检查、配置与制品写入和启动后核验。每次变更都要复核目标，两个文件都读回后才允许启动。配置内容与 JAR 分步写盘，不具备跨文件事务。遇到写入结果不明时保留失败阶段，不强制重启或盲目覆盖。

回退单以 `history_delivery_id` 固定原批次，复用其插件锁，配置部分仍以新 Git 提交重建。回退复核和交付审批分别完成。只有新进程代次、运行插件元数据、制品摘要及配置摘要都匹配，才在事务内同时写入批次运行回执和目标激活状态。管理台通过受管配置清单的交付对话框选版，在审批中心展示必要的冻结信息，在回退单和批次详情核对历史与实际证据。

开发、测试环境仍可单独回退基础配置或插件配置。核心 JAR、跨目标联合恢复以及其他环境的插件安装不在联合交付范围。拓扑回滚与世界恢复各走专用流程。范围、失败处理和验收边界见[历史回退规格](specs/release-rollback/spec.md)。

### 14.3 生命周期与引用保护
- `storage_state`(hot/archived/external) + `storage_backend`(local/s3) + `storage_channel_id` 驱动归档/外置；**位置由记录自述，不由全局状态推断**（FR-347）。归档只改状态与位置，DB 记录与引用（sha256）不变。
- `ref_count`>0（被模板/实例引用）的资产删除前拒绝。删除物理清理按记录后端路由：local 删 CAS 文件、s3 删渠道对象（均尽力而为）。

### 14.3a 外置对象存储渠道（FR-347，见 ADR-073）
- **BlobStore 抽象**（`internal/controlplane/blobstore`）：`Kind/PutFile/Open/Stat/Delete/List/ListPage/Presign` 统一 local（数据根 CAS，行为与主线逐字节等价）与 s3（纯标准库 SigV4 header 签名 + query 预签名、path-style、`UNSIGNED-PAYLOAD` 流式 PUT）；`ListPage` 以不透明续传令牌分页全量遍历（s3=ListObjectsV2 continuation-token，local=排序后的末键游标），供大 bucket 对账。**CP 侧独立实现，不 import `internal/worker/storage`**（进程边界，ADR-073 决策 3）。
- **渠道表 `artifact_storage_channels`**：内置「本机存储」行（Builtin+local）幂等 seed、不可删不可编辑、无活跃行时兜底活跃；单活跃渠道（事务先清后设）为写路径唯一路由开关；凭证 AES-256-GCM 可逆加密（复用 FR-192 KeyEncryptor，加密器未配置时创建/编辑 s3 渠道 422 快失败不落明文）；删除守卫=内置/活跃/被制品引用均拒，且存在非终态 `artifact_migrate` 任务时粗粒度禁止删除任何渠道。
- **写路径与失效自愈**：仅 `client-file` 类型经活跃渠道路由；s3 上传成功后记录 `storage_backend=s3 + storage_channel_id + storage_state=external`，失败快失败不回落。普通去重命中不重传；若命中的是 `lost+s3` 资产，Ingest 把临时文件补传回**记录自述渠道**而非当前活跃渠道，成功后复位 `external`，补传失败则整个 Ingest 失败。
- **读路径消费方分野**（ADR-073 决策 6）：玩家端点完整鉴权/安全策略通过后，健康 s3 制品回 **302 预签名短时效 URL**；`storage_state=lost` 则在后端分流前回 **410 ARTIFACT_LOST**，不跳转到必 404 的对象 URL。管理面下载/预览同样对 lost 回 410；健康 s3 制品仍由 CP BlobStore 代理直流。部署约束：updater `HttpURLConnection` 不跨 http↔https 跟随 302，CP 与 S3 endpoint 须同协议；CP 与 S3 时钟偏移超 TTL 时预签名会 403，运维需保持 NTP。

### 14.3b 制品存量迁移（FR-348）
- **任务与单在途约束**：`ArtifactMigrationService` 在 CP 进程内执行，任务为 `kind=artifact_migrate/node_id=0`；发起临界区先检查不存在 `pending/running` 同类任务，再真连探测目标渠道，同步创建 Task 与 `artifact_migrations` 登记后启动最长 12h 的后台 goroutine。第二个并发发起返回 409；目标不存在返回 404，探测/凭证解析失败返回 422。
- **固定迁移顺序**：每条 `client-file` 必须按「**读源并复核 size/sha256 → 写目标 → 先更新 Asset 的 `storage_backend/storage_channel_id/storage_state`（带旧位置乐观守卫）→ 再删除源对象/文件**」执行。更新记录前任一步失败都记入 `artifact_migration_failures`、不删源并继续下一条；记录已指向目标后删源失败只记警告，读取已安全切换，残留交 FR-349。源/目标 s3 物理 endpoint+bucket+prefix 相同时跳过删源，避免删除刚写入的同键对象。
- **计数与终态**：`artifact_migrations` 持久维护 `total/migrated/failed/skipped`；任一制品失败则任务 `failed` 并可查逐条原因，否则 `succeeded`。仅迁移 `client-file`，发起时已在目标的记录计 `skipped`。
- **取消、孤儿与续跑**：任务中心取消 `node_id=0` 任务时直接置 `canceled`，迁移循环在每条开始前检查任务状态并退出。CP 启动时 `RecoverOrphans` 将遗留的非终态迁移任务置 `failed`。终态或中断后重新向同一目标发起的是新 task；已成功条因记录已自述目标位置自动跳过，因此天然幂等续跑。

### 14.3c S3 索引一致性对账（FR-349）
- **范围**：对账单位为一个 s3 渠道；只遍历 `var/artifacts/client-file/` 命名空间。索引集合为该渠道全部 s3 client-file 资产（含 lost），对象集合经 `ListPage` 全量分页取得；local 渠道与 probe/、其他类型目录不参与。
- **差异**：非 lost 索引键在对象侧不存在 → missing；对象键在该渠道全部索引（含 lost）不存在 → orphan；一致项只计数。lost 不重复报告 missing，但其键持续排除 orphan，防止误删人工恢复对象。
- **执行与调度**：`ArtifactReconcileService` 建 running 记录后异步执行，同渠道进程内在途去重；全局触发跳过在途渠道。`Start` 把 CP 重启遗留 running 置 failed，并以分钟 tick 检查单行设置；默认 enabled/24h，首个周期从启动或启用时刻起算，不在启动瞬间扫描。
- **显式处置**：成功报告的 missing 经按钮标 `Asset.StorageState=lost`；orphan 经 DangerConfirm 后逐键删除。两条路径均在处置时重查当前索引：资产已删/迁走或孤儿键已被新上传引用时翻 `stale`，不误改、不误删；删除失败保持 open 并记录错误供重试。对账本身只读，不自动修复。
- **可视化**：运行时资产页 client-file 表格通过 overview 的 `artifactChannels` 映射存储位置，展示正常/lost 状态；同页对账区提供设置、全局触发、运行历史和分页报告，不改存储渠道页。

### 14.4 API 与鉴权
- `GET /assets`（按 type 筛选、分页）、`GET /assets/:id`、`POST /assets`（上传/登记）、`DELETE /assets/:id`。
- 平台级共享资源，统一由平台管理员管理（同节点/模板的平台管理员收敛）。

### 14.5 插件批量部署（FR-053）
- 批量部署入口 `POST /plugins/batch-deploy` 从制品库选择 `type=plugin` 资产，并指定实例 ID 集或实例筛选条件。
- Control Plane 先校验资产类型与文件名，再按实例管理权限收敛目标集合；普通成员的越权实例不返回存在性细节。
- 部署只写入实例工作目录下的 `plugins/`，不处理 `mods/`。CP 读取制品内容后复用 Worker V2 `WriteFile` 写入 `plugins/<asset-file>.jar`，避免新增 Worker RPC。
- 并发编排沿用实例批量操作的 fan-out 模式，响应按实例聚合 `success/failed/skipped`；计数口径是“实例”，不是“实例 × 插件”。
- 写操作经审计中间件记录 `plugin.batchDeploy`，审计详情只记录资产 ID、实例数量与结果汇总，不记录制品字节。

### 14.6 竞态检测（`-race`）的门禁边界与运行方式

**已知限制**：`go test -race ./...` 在 `internal/controlplane/router` 包上**必然超时**，不能作为可执行的单条门禁命令。

- **实测**：非 race 全包 `ok 316s`；race 插桩约**放大 10 倍**（同一子集非 race 3.5s / race 35s）→ 约 53 分钟，远超 `go test` 默认 10m 上限；把时限提到 25m 仍失败。**Windows 真机（2026-09-28）**：该包单独跑 `ok 480.099s / 519.245s`（两轮），与其它重包并行时**包级超时**（`panic: test timed out after 10m0s`，非用例失败）——即非 race 侧的默认时限同样处在临界。
- **成本源头（既有规模，非某次改动引入）**：该包有 **837** 处 `setupTestRouter*`/`setupTestDB` 调用点，每次 `setupTestDB` 都跑一遍 `database.AutoMigrate`（**115** 个模型）。
- **影响**：race 检测在**权限与实例端点所在的这个最大包**上长期实际未被执行——正是最需要它发现竞态的地方。
- **当前做法**：门禁经 `scripts/go-test-race.sh` 分两组执行——`core`（除 router 外的全部包，默认 10m 时限）与 `router`（单独放宽时限，`RACE_TIMEOUT` 默认 60m）；`make test` / `make test-cover` / `task go:race` 均指向该脚本。**非 race 侧同口径**：`scripts/go-test.sh` 分同样的两组（`ROUTER_TIMEOUT` 默认 25m），`make test-plain` 指向它——release 门禁的 `go test ./...` 无显式时限，在慢机/满载机器上会被上述包级超时掩盖真实结论。
- **后续收敛方向**（按收益排序）：① 给该包做**共享迁移**——`TestMain` 建一个模板 DB 文件，`setupTestDB` 改为文件拷贝（比逐用例 `AutoMigrate` 快两个数量级），这是最大杠杆；② 把 router 包的 race 拆为 CI 独立 job 并放宽超时。二者都属独立的重构/CI 改动，不在单次修复范围内。
