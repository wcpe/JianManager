# MCP 运维总览与权限治理 API（FR-600 / FR-601）

## 工具

| 工具 | 操作 | 目标/范围 | 输出 |
|---|---|---|---|
| `cluster_overview` | read | 用户 RBAC 与 Agent Token scope 交集 | 节点/实例聚合状态 |
| `list_tasks` | read | 创建者、RBAC 和资源 scope | 有界任务摘要，支持 state/limit |
| `list_alerts` | read | RBAC、节点/实例目标 scope | 有界未解决告警摘要，支持 level/limit |
| `system_overview` | read | 同上；返回 scoped 标记 | 版本、节点/实例状态、任务/告警聚合 |

四个工具不返回完整命令、环境变量、token、密码、玩家个人信息、原始日志或原始探针 JSON。工具失败使用固定错误摘要，不把数据库或底层异常正文直接交给模型。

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
