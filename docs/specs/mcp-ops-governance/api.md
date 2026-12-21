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

## Catalog 投影

每个 MCP action 由 `AgentActionDescriptor` 派生：

```json
{
  "operation": "read|write|destructive",
  "riskLevel": "low|medium|critical",
  "approvalMode": "none|direct|confirm|approval",
  "outputClass": "none|summary|sensitive|credential",
  "resourceType": "none|node|instance|bot|botrun",
  "capability": "instance.read"
}
```

这些字段是客户端计划和审计提示，不替代服务端最终授权、审批、确认和敏感输出投影。V1 继续使用既有 `V1Allowed`/`V1WriteAllow`；新增 capability 不扩大旧 Token 权限。
