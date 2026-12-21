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

## 既有只读工具的输出兼容性

`POST /api/v1/mcp` 的 `tools/call` 继续使用原有请求参数、权限、目标解析和错误信封。调用方不得依赖实例模型的所有字段自动序列化，也不得把遮盖副本当作备份。

| 工具 | 响应约束 |
|---|---|
| `agent_get_instance`、`agent_list_instances`、`instance_search` | 保留标识、类型、状态、端口、进程、标签和可用能力等字段。省略启动命令、环境原文、工作目录、搭建参数、镜像和连接口令。列表顺序及分页不变。 |
| `instance_get_env` | `configured` 与 `runtime` 为副本，敏感键、超过 64 KiB 的值整体遮盖；普通值与说明按已知模式处理。 |
| `config_read`、`config_versions`、`config_diff` | 处理正文、结构化字段值、校验详情、版本说明、统一差异和两侧内容。 |
| `file_read_text`、`file_diff` | 文本及统一差异按常见凭据模式遮盖。文本读取仍拒绝二进制和超过 512 KiB 的内容，`size` 指遮盖前字节数。 |

遮盖标记是 `[REDACTED]`。不承诺可逆、语法保持或识别任意秘密。此变更不增加读取原文的选项，也不改变生产审批登记。
