# FR-E：MCP 排查只读诊断（FR-611）

> 状态：🔨 开发中　·　关联 PRD：FR-611　·　依赖：FR-600 / FR-601
>
> 编号说明：FR-602～FR-610 已被并行 GitOps PR 占用且尚未合并，本批使用下一个不冲突编号 FR-611。本文是计划/开发中登记，不改写也不重复登记 FR-600 / FR-601。

## 1. 目标与边界

本批为 MCP 增加三类只读排查工具，帮助运维先回答「哪些节点或实例异常」以及「某实例当前有哪些问题」，不开放控制台命令、原始日志、JVM 任意执行、配置写入或生命周期动作。工具复用既有 Agent/OAuth/助手委托调用者 subject、RBAC 与 Agent Token scope 收敛链路，不建立第二套授权。

工具名：

- `node_health_list`：返回有权范围内的节点健康摘要。
- `instance_health_list`：返回有权范围内的实例健康摘要。
- `instance_problem_summary`：返回一个实例的固定分类问题摘要，可按需联合任务和告警摘要。

## 2. 输入契约

### 2.1 `node_health_list`

```json
{
  "nodeIds": [1, 2],
  "status": "all|online|offline|maintenance|unknown",
  "limit": 50
}
```

- `nodeIds` 可省略；显式指定时最多 100 个，所有目标必须在调用者可见范围内。
- `status` 可省略，默认 `all`；未知枚举、重复 ID 或非法 ID 返回 `INVALID_REQUEST`。
- `limit` 可省略，默认 50，范围 1～100；服务端只返回当前 scope 内的结果，不用空 scope 回退全量。

### 2.2 `instance_health_list`

```json
{
  "instanceIds": [101, 102],
  "nodeIds": [1],
  "status": "all|running|stopped|starting|stopping|crashed|damaged|unknown",
  "limit": 50
}
```

- `instanceIds`、`nodeIds` 均可省略；每个数组最多 100 个，不能同时提交重复目标。
- 指定节点时只枚举该节点下、且同时满足 RBAC 与 Token scope 的实例；指定实例时每个目标必须通过同一 scope 判定。
- `status` 默认 `all`；`limit` 默认 50，范围 1～100。

### 2.3 `instance_problem_summary`

```json
{
  "instanceId": 101,
  "window": "24h",
  "includeTasks": false,
  "includeAlerts": false,
  "taskLimit": 10,
  "alertLimit": 10
}
```

- `instanceId` 必填，必须是调用者可见的实例；不可见和不存在使用相同拒绝语义。
- `window` 可选，默认 `24h`，仅允许 `1h`、`6h`、`24h`、`7d`。
- `includeTasks` / `includeAlerts` 默认 `false`。只有调用方明确请求对应联合摘要时，才额外要求 `task.read` / `alert.read`。
- `taskLimit`、`alertLimit` 可选，默认 10，范围 1～20；它们只限制返回条数，不扩大实例 scope。

## 3. 权限、主体与 scope

- 三个工具均要求 `observability.read`，沿用现有观测类 MCP 工具的能力映射；V1 Token 不因本批新增 capability 获得权限。
- Agent Token 使用 Token owner 的 `SubjectUserID`，并将用户 RBAC 可见资源与 Token 的实例/节点 scope 取交集；OAuth 与助手委托沿用当前用户主体，不额外套用持久 Token scope。
- 空 scope 仍表示无可见资源，不表示全量。节点 scope 的实例继承语义沿用 V2 策略；实例 scope 不反向授权节点。
- `includeTasks=true` 额外要求 `task.read`，`includeAlerts=true` 额外要求 `alert.read`。缺少任一所需权限时拒绝整个请求，不静默返回另一半联合摘要。
- 显式目标越权与目标不存在统一为固定 `FORBIDDEN`，不回显目标名称、节点归属或资源存在性；列表查询只返回授权交集。

## 4. 输出、脱敏与上限

所有结果均为固定字段的摘要信封，不透传底层模型、Worker 回执或探针 JSON。每个工具响应最多 100 个节点/实例；`instance_problem_summary` 最多返回 20 条问题、20 条任务摘要和 20 条告警摘要。响应总大小目标不超过 256 KiB，超过预算时按稳定顺序截断并返回 `truncated=true`。

允许返回的字段仅包括稳定 ID、名称、角色/状态枚举、健康级别、可用性布尔值、数值指标摘要、最近观测时间、固定问题码、计数和短摘要。数值缺测使用 `available=false` 或 `null`，不把缺测伪装成零。

以下内容永不返回：完整命令行、环境变量、访问令牌、密码、密钥、Cookie、Authorization、工作目录和宿主绝对路径、玩家姓名/UUID/IP、原始日志、完整堆栈、原始探针响应、任务载荷、告警详情正文以及内部数据库或 RPC 错误。

问题摘要只允许固定分类和短文本：`runtime`、`resource`、`probe`、`task`、`alert`；短摘要按字段白名单脱敏后最多 512 字节，控制字符和换行归一化。任务/告警只返回状态、级别、类型、目标摘要、时间和固定处置提示，不返回命令、请求体、凭据或正文。

## 5. 固定错误

| HTTP | MCP 错误码 | 语义 |
|---|---|---|
| 400 | `INVALID_REQUEST` | 参数缺失、类型/枚举/范围非法、目标数组超上限或请求体不完整 |
| 403 | `FORBIDDEN` | 未具备 `observability.read`、按需的 `task.read`/`alert.read`，或显式目标不在授权 scope；不区分不存在与越权 |
| 429 | `RATE_LIMITED` | 触发 MCP 只读诊断调用预算；响应不含内部限流键或计数器细节 |
| 503 | `OBSERVABILITY_UNAVAILABLE` | 无法形成任何有效观测快照；单项缺测应返回 `available=false`，不把局部缺测升级为整请求错误 |
| 500 | `INTERNAL_ERROR` | 未分类内部失败；只返回固定中文摘要和 request id，不回底层错误正文 |

策略拒绝继续遵循 MCP 约定：HTTP 200、`result.isError=true`，错误码和中文摘要固定；HTTP 层鉴权失败仍按既有 401/403 语义处理。

## 6. 验收要点

- 普通 Agent Token、OAuth 和助手委托都按统一 subject 生效；不同 Token 只看到各自 RBAC 与 scope 交集。
- `observability.read` 可独立读取三类诊断；联合任务/告警按需分别校验 `task.read` / `alert.read`，缺权不泄露摘要。
- 空 scope、越权目标、伪造或不存在目标不回退全量，也不形成存在性侧信道。
- 100 个目标、20 条问题/任务/告警和 256 KiB 响应预算均有断言；截断标志可判定且顺序稳定。
- 变异测试覆盖：移除 scope 过滤、把缺测写成零、透传原始日志/探针 JSON、绕过联合权限、越权目标改为部分成功，均应转红。

## 7. 与 FR-600 / FR-601 的关系

FR-600 提供统一调用者 subject、RBAC 与 Token scope 交集；FR-601 提供 action/capability/resource catalog 投影。本批只新增三个只读观测 action，并沿用 `observability.read` 与既有脱敏规则，不改变 FR-600 / FR-601 的状态或原有条目。
