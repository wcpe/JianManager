# 功能规格：JBIS 业务链可视化与 Agent 侧业务桥

> 状态：**实现已落地（未发版）**　·　关联 PRD：FR-580 / FR-581　·　关联 ADR：026 / 027 / 029 / 106 / [046](../../adr/046-business-action-authorization.md)
> 依赖：FR-521（退役 JM 业务能力）、FR-522（事件透传）、FR-523（业务批量）、FR-526（桥能力接入）

## 1. 背景与边界

JBIS（业务桥，JianManager Business Integration Service）此前已经是「一堆能用的端点」：
`/business` 下发、`/business/manifest` 能力清单、`/business/batch` 批量、`/business/stream` 事件流、
`/instances/:id/bridge/status` 桥线路状态。但从**运维视角**看，这条链有三处盲区：

1. 桥线路本身通不通看不见——`bridge/status` 与 `bridge/subscription` 两个端点**前端零消费**，
   探针断连、队列堆积、丢弃帧、在途重载只能去翻 Worker 日志。
2. 审计里业务下发只记了 `business.write` + 一个 JSON detail，想按业务域回溯只能
   `LIKE '%"domain":"economy"%'` 全表扫描——而审计表恰恰是最容易变大的那张表。
3. 机器身份（Agent Token / MCP / CI）在 scope 与能力范围内**没有任何业务通道**，
   只能要么拿管理员账密，要么完全退出自动化。

本规格只做「看得见、查得到、按能力放开」三件事，**不放宽任何业务语义边界**。

### 铁律（ADR-106）

> JM 不理解任何业务语义——不定义动作名、不规定 payload/output 字段、不解析 manifest 内容。

由此推出四条硬约束：

- 不新增业务语义表，**不存 payload/output**（审计只记通道事实）；
- UI 只出现 domain 字符串原文，不出现「经济」「背包」这类业务名词作分类；
- manifest 只显示原文，不做字段级解析归类；
- 不新增权限节点（业务通道复用既有 `instance.*` 能力）。

授权边界见 [ADR-046](../../adr/046-business-action-authorization.md)：CP 按目标实例及精确动作标识核对可信策略，不以 manifest、客户端风险或业务载荷作授权依据。对账仅派发给策略明确为 `READ` 的目标；保留域只走专用入口。

## 2. FR-580：业务链可视化与审计通道维度

### 2.1 审计通道维度（结构化列，不是 JSON）

`model.AuditLog` 新增三个**可空 + 带索引**的列：

| 列 | 类型 | 说明 |
|---|---|---|
| `Domain` | `varchar(64)` index | 业务域，如 `serverops` |
| `Verb` | `varchar(64)` index | 业务动作名，如 `player.action` |
| `Channel` | `varchar(16)` index | 下发入口：`human`（浏览器 JWT）/ `agent`（Agent Token） |

**为什么必须独立成列**：这三个维度是「要被筛」的。塞进 `Detail` JSON 之后，
任何按业务域的回溯都退化成全表扫描。审计表恰恰是最容易变大的那张表——
一条「能查到」的验收标准不该建立在全表扫描上。

**为什么 Channel 不靠 UserID 推断**：Agent Token 调用时 `UserID` 是签发者的，
与人手动操作的历史记录混在一起就再也分不开「这条是谁下的」。

**为什么用指针而不是空串**：绝大多数审计行与业务通道无关（登录、改配置、启停实例）。
指针让「没有这个概念」（NULL）与「有这个字段但值为空」区分开——历史行全是前者，
迁移不需要回填。

写入侧：

- 人类入口：`router/business.go` 的写审计改走 `AuditService.RecordChannelSafe` +
  `service.BusinessFact(domain, action)`（channel 缺省 `human`）。
- Agent 入口：`AgentOpsHandler.auditAgentBusiness` 用 `BusinessFact(...).WithChannel(AuditChannelAgent)`。
- 不改造 `RecordResultSafe` 加参数：既有调用点几十处，给它们全加一个「用不到的结构体」
  只会让每次调用多一行噪音。

查询侧：`GET /api/v1/audit/logs` 增 `?domain=&verb=&channel=`，空串等价于不传（行为与既有完全一致）。

### 2.2 桥线路可视面

| 端点 | 行为 |
|---|---|
| `GET /instances/:id/bridge/status` | 线路健康度：`connected` / `connectedSince` / `reconnectCount` / `lastDisconnectReason` / `queueDepth` / `droppedFrames` / `pendingReloads` / `probeVersion` / `fetchedAt` / `error` |
| `PUT /instances/:id/bridge/subscription` | 事件主题订阅（整批覆盖，幂等） |

前端契约要点（这些是「不撒谎」要求，不是风格选择）：

- **`error` 是降级原因而非请求失败**：后端在探针未连/查询失败时仍回 200，
  把原因放进 `error`。所以面板不得因它非空就渲染错误页——排障接口不该在你想查的东西
  恰好不在时返回错误。降级时继续显示最后已知数值 + 顶部一条提示。
- **`droppedFrames` 非零必须标红**：契约写明「可靠事件不应丢弃」。丢弃在下游表现为
  「对账对不上」这种极难定位的问题，必须在发生那一刻可见。
- **空数组 = 订阅全部**（不是「什么都不订阅」）：未设置过时探针全量上报；设置后只上报
  匹配 topics/domains 的事件**外加所有非业务事件**（connected / heartbeat / bridge_status
  不受过滤影响）。第三点最容易搞反，故空列表时在输入框下方显式说明。
- 轮询 15 秒（后端缓存 TTL 为 30 秒）：半 TTL 能在缓存翻转后尽快反映，又不把请求量翻倍。

### 2.3 业务批量流式进度

`POST /business/batch` 在 `Accept: text/event-stream` 时推送 `event: progress` 与 `event: done`。

前端预览请求提交 `target`、`domain`、`action`，不提交 `actionRisk`，按服务端返回的风险及确认要求渲染。批量执行保留 `instance:business:write` 与实例范围校验；票据绑定签发者、目标集合、动作和风险，旧票据和不再匹配的票据须重新预览。策略与确认校验失败时，JSON/SSE 均返回前置 JSON 错误，不写进度帧。

前端用 `fetch` + `ReadableStream` 手写 SSE 解析（**不用 EventSource**：它无法携带
`Authorization` 头，只能把 JWT 塞进 URL，那会把凭据留在浏览器历史与服务端访问日志里；
与 `api/logLive.ts` 同做法）。

阈值 20 台：低于它同步更快（不用建流），高于它进度的价值大于连接开销。两条路径返回同一个
`BusinessBatchExecuteResponse`，视图无需感知差异。

**断开 ≠ 取消**：客户端断开只停止接收，已下发的实例会继续完成。未收到终态时，面板冻结原请求，不自动重发；手动重试须复用 `requestId`、票据及完整参数。票据或确认依据失效时停止重试，显示请求标识供核验，不自动重新预览或发起新操作。

SSE 解析三个必守点（各有对应用例）：跨 chunk 边界分帧；不以空行收尾的末帧；
未知/畸形帧不得中断整条流（否则面板永远停在「执行中」）。

## 3. FR-581：Agent 侧业务桥（V2-only 细粒度动作授权）

### 3.1 两个端点

| 方法 | 路径 | 权限 |
|---|---|---|
| `GET` | `/api/v1/agent/instances/:id/business/manifest` | 实例在 scope 内 + `instance.read` |
| `POST` | `/api/v1/agent/instances/:id/business` | V2 + 实例在 scope 内 + 既有动作能力档 + 服务端动作策略许可 |

请求体：`{domain, action, payload, operationId?, reason?}`；弃用的 `write` 兼容接收并忽略。

### 3.2 动作 → 能力档（`service.BusinessCapabilityFor`）

`serverops` 域是唯一由 JM 维护动作表的域：

| 档位 | 典型动作 |
|---|---|
| `instance.read` | `status` `players` `whitelist` `settings.runtime` `config.list` `config.catalog` `config.read` `gamerule.list` `plugin.list` `world.list` `tick.samples` `chunk.heat` + API 拆透系列只读诊断 |
| `instance.configure` | `setting.set` `config.set` `config.unset` `gamerule.set` `whitelist.update` `world.update` `world.save` `world.spawn` `world.border` `world.viewdistance` `server.save` |
| `instance.command` | `command.execute` `server.broadcast` `server.title` `server.actionbar` |
| `instance.write` | `world.create` `plugin.toggle` `chunk.forceload` |
| `instance.destructive` | `world.unload` `player.action` `player.admin` `player.clear` |

**未登记动作一律拒绝，即使令牌持 `instance.destructive`。** 策略已登记的第三方动作也仍须满足原有 `instance.destructive` 能力门槛。能力档与服务端风险是不同的校验，清单声明既不能登记策略，也不能赋予 Agent 能力。

### 3.3 两层授权

```
① AuthorizeInstanceAction(p, AgentActionInstanceBusinessCall, id)   // 基础门
       ↳ 实例在 scope 内 + 持 instance.read（V2 描述符的 V2Capability）
② AuthorizeBusinessCall(p, inst.ID, inst.NodeID, domain, action)    // 按动作收窄
       ↳ V2 才放行 → scope 复核 → 动作档位能力
```

既有身份与能力门槛之外还要逐目标实例精确匹配 CP 动作策略。普通权限拒绝维持 `403 FORBIDDEN`（能力不足可带 `requiredCapability`）；策略未登记或通用入口拒绝动作时返回 `403 BUSINESS_ACTION_FORBIDDEN`。拒绝均不派发。

### 3.4 V1 一律拒绝

V1 的两个白名单项（`instance.life` / `node.maintenance`）表达不了业务动作粒度。
若强行投影，契约表会出现「`Kind=write` 但 `WriteAllow` 为空」这种自相矛盾的行；
更严重的是「换个 Token 版本」会成为绕过能力模型的路径。故 `AuthorizeBusinessCall` 对 V1
恒返回 `ErrAgentForbidden`，且两个 action **不进** `AgentOpsContract`（`HTTPInContract=false`：
契约表表达的是 V1 运维面，登记进去等于对外承诺一个 V1 永远调不通的端点）。

### 3.5 写通道由服务端判定

服务端策略明确 `READ` 或 `WRITE` 才进入对应通道；通用单发不代办 `DESTRUCTIVE` 确认。旧 `write` 无授权、注入或审计效力；写上下文由可信调用侧固定，同名字段冲突即拒绝。写通道仍记实际结果与调用流水，`channel=agent`。

## 4. 数据与迁移

- `audit_logs` 增 3 列，全部可空、均有索引、无唯一约束（大表 ALTER 不做约束变更）。
- 历史行三列为 NULL：不参与业务筛选，也不影响既有查询。
- SQLite 与 MySQL 均通过 GORM `AutoMigrate`；由
  `internal/controlplane/database/audit_channel_migration_test.go` 钉住
  「正确落库读回」与「非业务行保持 NULL」两件事。

## 5. 验收

| 项 | 判据 | 落点 |
|---|---|---|
| 动作表完整性 | 前端下发的每个 serverops 动作都已登记，只读动作档位为 `instance.read` | `TestBusinessCapabilityFor_ConsolePanelActionsAreNotOvertightened`（含变异验证：删掉 `config.catalog` / `whitelist` 两条即转红） |
| 动作档位映射 | 40+ 动作逐个核对档位 | `TestBusinessCapabilityFor_KnownActions` |
| 失败关闭 | 未登记动作不派发；已登记的第三方动作仍受原 Agent 能力门槛限制 | 服务端策略及 Agent 路由回归 |
| 细粒度区分 | 保留既有动作能力档；通用单发不执行未确认的破坏性动作 | Agent 能力及单发策略回归 |
| V1 隔离 | V1 Token 走业务通道恒 403 | `TestAuthorizeBusinessCall_V1AlwaysRejected` + `TestAgentBusinessCall_V1TokenRejected` |
| 客户端写标志无效 | `write` 不改变可信 READ/WRITE 分类或审计；写信封字段冲突不派发 | Agent 路由及写信封回归 |
| 批量预览与重做 | 预览提交目标和动作，不送客户端风险；服务端拒绝失效票据时禁用执行并提示重新预览 | 批量面板和 API 回归 |
| 人类 JWT 不得入内 | 浏览器 JWT 调 agent 业务端点 401 | `TestAgentBusinessCall_RequiresAgentToken` |
| 审计可筛 | 成功下发留 1 条 `agent.instance_business_call`，`domain`/`verb`/`channel` 三列均非空 | `TestAgentBusinessCall_ReadActionAllowed` |
| 能力目录一致 | 15 项能力在目录中出现且仅一次；三档键为 `read`/`operate`/`danger`；`Operation` 与键名后缀一致 | `TestAgentCapabilityCatalog_*`（三条） |

## 6. 已知边界（不做的部分）

- **不建业务调用流水表**：`agent_call_logs` 已经记了 action/capability/target，
  再建一张业务流水属新数据面，且会引来「按 payload 聚合」的需求——那正是 ADR-106 退役掉的。
- **manifest 原文抽屉**（业务域状态的 manifest 高亮/折叠展示）未做：当前只展示域是否可用与动作数量。
- **业务链总览卡**（三源合一：桥状态 + 域清单 + 动作数）未做。
- **实例详情 `?tab=bridge` 深链**未做：桥状态目前挂在实例工作台的 `business` 卡片顶部。
- 无业务语义归类、无语义校验、无 payload 解析（永久边界，不是待办）。
