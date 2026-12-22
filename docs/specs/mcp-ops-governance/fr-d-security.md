# FR-D：MCP 配置、文件、插件与密钥安全面（草案）

> 状态：设计中　·　依赖：FR-600 / FR-601　·　本批只先固化安全边界，不直接开放 secret 明文揭示

## 范围

- MCP `instance_get_env`、实例投影、配置读取、文件读取/差异/历史、探针输出等统一经过服务端敏感输出投影。
- 配置、文件、插件、密钥的操作必须有独立 action/capability/resource 元数据；`file.read` 不等于 `config.read` 或 `secret.read`。
- 密钥普通列表只返回 metadata；明文揭示另立一次性短 TTL、审批/确认和审计路径。
- 配置和文件写操作继续使用 CAS、受控目录、大小上限、路径校验和 transfer ticket；本 FR 不新增任意节点路径读取。

## 安全规则

1. 环境变量键名匹配 password/secret/token/api-key/private-key/jwt/cookie/dsn/credential 等模式时固定返回 `[REDACTED]`；值内嵌 bearer/JWT/URL 凭据/PEM 私钥同样脱敏。
2. MCP 不回传 `EnvVars`、完整 `startCommand`、`LaunchSpec`、工作目录、RCON/转发密钥或原始敏感配置。
3. 配置/文件正文、diff、历史版本和校验详情只返回脱敏副本；超过大小预算整体拒绝或转为流式票据指引。
4. `file_issue_transfer_ticket` 产生的凭据只在 Agent Token 自己的审批/票据 scope 内可消费；不进入普通任务、告警、审计正文或助手工具目录。
5. 开发模式只跳过审批出票，仍必须通过 capability、scope、参数、精确确认和脱敏；生产模式的高危配置/文件/插件/密钥操作必须审批，审批服务缺失时失败关闭。

## 验收

- 敏感键、嵌入凭据、JWT、Bearer、私钥、超大环境值的 MCP 输出测试全部脱敏；普通值保持可诊断性。
- 实例列表/详情、环境读取、配置读取、文件读取、diff、历史版本、探针输出不出现明文 secret。
- config/file/plugin/secret capability 与 RBAC 反向映射有允许/拒绝测试；旧 V1 Token 不因新增 capability 获得权限。
- DevMode 与非 DevMode：同一危险操作分别验证无票据直执、审批中零副作用、缺审批服务失败关闭、精确确认仍生效。
- 真实隔离环境完成一次配置读写/回滚和一次文件票据流程；只保存版本、diff 摘要、固定结果码，不保存正文或票据。
