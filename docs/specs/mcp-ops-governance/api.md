# MCP 运维总览与权限治理 API（FR-600 / FR-601）

## 工具与 V2 签发目录

| 工具 | V2 能力 | 目标/范围 | 输出 |
|---|---|---|---|
| `cluster_overview` | `system.read` | 用户 RBAC 与 Agent Token scope 交集 | 节点、实例聚合状态 |
| `list_tasks` | `task.read` | 创建者、RBAC 和资源 scope | 有界任务摘要，支持 state/limit |
| `list_alerts` | `alert.read` | RBAC、节点/实例目标 scope | 有界未解决告警摘要，支持 level/limit |
| `system_overview` | `system.read` | 还须用户拥有任务与告警读取权限 | 节点和实例状态分布、任务与告警聚合、scoped 标记 |

管理端能力目录与表单将这三项作为独立只读选项，不加入默认勾选；旧 V2 Token 不自动获得能力。`POST /api/v1/mcp` 的 `tools/list` 和 `tools/call` 按相同能力判定，缺少能力的调用返回工具错误。持久化 Token 以签发人及其授权资源为上限，节点范围仅向下覆盖实例。助手和 OAuth 只从既有 RBAC 派生，`instance.read` 对应系统概览的用户读取权限，不替代任务或告警的独立用户权限。

四个工具不返回完整命令、环境变量、token、密码、玩家个人信息、原始日志或原始探针 JSON。工具失败使用固定错误摘要，不把数据库或底层异常正文直接交给模型。

简报按时间和数字主键倒序排列，每次最多 50 条。任务的 `id` 是内部数字编号，`taskId` 仅在存在标准 UUID 时提供，可供另行授权的 `task_get` 使用。`title` 使用固定类型说明，`progress` 限定为 0 至 100。告警的 `rule` 为 `rule:<编号>`，`message` 为固定摘要，`targetType` 和 `targetId` 标识目标，不包含原始消息。未能识别的类型或状态使用 `unknown`，无记录返回空数组。

V1 仅使用显式实例集合。V2 以显式实例与授权节点上的当前实例取并集，再与用户可见范围取交集。只授予实例不意味着能读取所属节点的任务和告警；同时带有节点和实例标识的任务以实例为准。

## 身份和范围

- Agent Token：`ActAsUserID=token.created_by`，用户 RBAC 决定可见资源，Token 声明的 instance/node scope 再收窄；空 scope 不回退为全量。
- OAuth/助手：使用当前用户 `ActAsUserID` 和实时 RBAC；不额外套用持久 Token scope。
- 传统 `assistant:<userId>` principal 名称保留兼容解析。
- 目标越权与不存在使用同一拒绝语义，不提供资源存在性侧信道。

## 既有危险动作与审批回执（FR-490 至 FR-493、FR-601）

`POST /api/v1/mcp` 的 `tools/call` 保持原有请求信封。授权与目标范围不因开发模式放宽。下列确认由调用者显式提供：

| 工具 | 确认条件 | 生产策略 |
|---|---|---|
| `instance_kill`、`instance_delete` | `confirmInstanceName` 精确匹配目标实例名 | `instance.destructive`、实例范围、审批 |
| `node_purge_archived` | `confirmNodeName` 匹配归档节点名 | `node.destructive`、节点范围、审批 |
| `file_delete` | `confirmPath` 匹配本次文件路径 | 内容写入能力、实例范围、审批 |
| `instance_snapshot_rollback` | `confirmSnapshotId` 或 `confirmName` 精确匹配已授权目标快照 | 快照回滚能力、所属实例范围、审批 |

授权、确认或必要依赖不满足时以工具错误拒绝，不产生申请或执行副作用。生产受理返回 `{status:"awaiting_approval",requestId:string,ticketId:number,message:string}`，不是执行成功。Agent HTTP 既有需审动作沿用 HTTP 202，服务缺失 503。助手本人确认不代替平台审批。

历史待审申请缺少精确确认或目标证据时，执行器拒绝执行，需重新申请。归档节点清理保留原 `force` 布尔值，省略按 `false`；同时给出两个快照确认值时，两者均需匹配。内置助手的本人确认可已消费，此时 `pending_approval` 回执仍表示等待平台审批。

`approval_list`、`approval_get`、`approval_withdraw` 按当前 Agent Token 限域；详情和撤回的 `id` 是正整数票号。只回票号、申请标识、动作、目标、状态、时间及固定摘要，不回原始参数或自由文本。只有原 Token 获取成功的文件传输票据时可使用专用 `result`；其余结果不作任意 JSON 透传。

## Catalog 投影

工具风险和确认字段均由 `AgentActionDescriptor` 派生。`productionApprovalRequired` 始终为布尔值，表示生产模式是否需审。`operation` 区分 `read`、`write` 和 `destructive`。原有 `approvalMode` 保留兼容语义：有确认要求时优先为 `confirm`，不能据此推断免审批。无确认要求时省略 `confirmField`；支持等价输入时，`confirmFields` 列出任选其一的字段。例如快照回滚的部分标注：

```json
{
  "operation": "write",
  "productionApprovalRequired": true,
  "confirmField": "confirmSnapshotId",
  "confirmFields": ["confirmSnapshotId", "confirmName"]
}
```

`riskLevel`、`outputClass`、`resourceType` 和 `capability` 仍按动作投影，不根据调用者是否确认而变化。助手本人的操作确认独立于平台需审标志。

这些字段是客户端计划和审计提示，不替代服务端最终授权、审批、确认和敏感输出投影。V1 继续使用既有 `V1Allowed`/`V1WriteAllow`；新增 capability 不扩大旧 Token 权限。

## FR-611 排查只读诊断

FR-611（排查批，开发中）新增 `node_health_list`、`instance_health_list`、`instance_problem_summary` 三个只读 action。三者统一要求 `observability.read`，按用户 RBAC 与 Agent Token 的节点/实例 scope 取交集；空 scope 不回退全量，显式越权与不存在目标统一返回 `FORBIDDEN`。`instance_problem_summary` 只有在请求 `includeTasks` / `includeAlerts` 时，才分别追加 `task.read` / `alert.read` 检查，缺权拒绝整个联合摘要。

输入、固定错误、响应字段白名单、脱敏规则与 100 个目标 / 20 条摘要 / 256 KiB 响应预算见 [FR-611 排查规格](fr-611-diagnostics.md)。工具只返回状态、健康级别、可用性、固定问题码、计数和短摘要；不返回原始日志、完整堆栈、命令行、环境变量、凭据、玩家标识、路径或原始探针 JSON。策略拒绝仍按 MCP 约定返回 HTTP 200 + `isError=true`，错误正文使用固定中文摘要。

## 既有只读工具的输出兼容性

`POST /api/v1/mcp` 的 `tools/call` 继续使用原有请求参数、权限、目标解析和错误信封。调用方不得依赖实例模型的所有字段自动序列化，也不得把遮盖副本当作备份。

| 工具 | 响应约束 |
|---|---|
| `agent_get_instance`、`agent_list_instances`、`instance_search` | 保留标识、类型、状态、端口、进程、标签和可用能力等字段。省略启动命令、环境原文、工作目录、搭建参数、镜像和连接口令。列表顺序及分页不变。 |
| `instance_get_env` | `configured` 与 `runtime` 为副本，敏感键、超过 64 KiB 的值整体遮盖；普通值与说明按已知模式处理。 |
| `config_read`、`config_versions`、`config_diff` | 处理正文、结构化字段值、校验详情、版本说明、统一差异和两侧内容。 |
| `file_read_text`、`file_diff` | 文本及统一差异按常见凭据模式遮盖。文本读取仍拒绝二进制和超过 512 KiB 的内容，`size` 指遮盖前字节数。 |

遮盖标记是 `[REDACTED]`。不承诺可逆、语法保持或识别任意秘密。此变更不增加读取原文的选项，也不改变生产审批登记。
