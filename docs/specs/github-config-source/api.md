# GitHub 配置源接口契约 · FR-582

所有管理接口位于 `/api/v1`，均要求登录且 `IsPlatformAdmin`。通知单独使用签名认证。管理接口的时间为 RFC3339 字符串，空时间为 null。以下字段名与类型适用于请求、响应和前端类型。

| 方法与路径 | 请求 | 成功 | 用途 |
|---|---|---|---|
| GET `/gitops/source` | 无 | 200 `Source` 或 null | 查看当前配置与状态 |
| PUT `/gitops/source` | `Binding` | 200 `Source` | 按修订保存，启用后异步检查 |
| GET `/gitops/source/branches` | 查询 owner、repo、tokenEnv、page，页码从 1 开始 | 200 `{branches: string[], hasMore: boolean}` | 分页获取分支，每页 50 个 |
| POST `/gitops/source/sync` | 无 | 202 `{accepted: true}` | 触发或合并一次同步 |
| POST `/gitops/github/webhook` | GitHub push 原始 JSON，头为 X-GitHub-Event、X-Hub-Signature-256、X-GitHub-Delivery | 202 `{accepted: boolean}` | 签名有效但不匹配时返回 false，匹配时重新检查远端 |

- `Binding` 包含 `revision: number`（首次为 0）、`owner: string`、`repo: string`、`branch: string`、`enabled: boolean`、`pollSeconds: number`（整数 30～3600）、`tokenEnv: string`、`webhookEnv: string`。两个引用可空，非空限 `JM_GITOPS_TOKEN_` 和 `JM_GITOPS_WEBHOOK_` 前缀的环境变量名，后缀限大写字母、数字、下划线。公开仓免令牌。禁止明文值、路径、附加 URL 和未知字段。
- `Source` 为 Binding 加 `state: 'pending'|'syncing'|'ready'|'error'|'disabled'`、`trigger: 'manual'|'poll'|'webhook'|'binding'|''`、`lastAttemptAt: string|null`、`lastSuccessAt: string|null`、`commit: string`、`tree: string`、`lastErrorCode: string`。未有成功记录时标识为空。同步错误码至少区分 `GITHUB_UNAVAILABLE`、`GITHUB_AUTH`、`GITHUB_RATE_LIMITED`、`BRANCH_NOT_FOUND`、`REFERENCE_UNAVAILABLE` 和 `GITHUB_INVALID_RESPONSE`。
- 通知使用原始请求体 HMAC-SHA256 签名，限制为 2 MiB。仅 push 使用 `repository.full_name` 与 `ref`，握手或其他事件不触发同步。通知未启用或未绑定时返回 404。
- 错误体 `{error: string, message?: string}`。401 未登录或通知签名无效，403 `FORBIDDEN`，400 `INVALID_REQUEST`，404 `NOT_FOUND`，409 `SOURCE_CHANGED` 或 `SOURCE_DISABLED`，413 `PAYLOAD_TOO_LARGE`，422 `REFERENCE_UNAVAILABLE`，同步查询上游分支失败用 502 及对应 GitHub 错误码，500 `INTERNAL_ERROR`。只允许固定错误原因，鉴权沿用平台响应。