# GitHub 配置源接口契约 · FR-582

所有管理接口位于 `/api/v1`，均要求登录且 `IsPlatformAdmin`。通知单独使用签名认证。管理接口的时间为 RFC3339 字符串，空时间为 null。以下字段名与类型适用于请求、响应和前端类型。

| 方法与路径 | 请求 | 成功 | 用途 |
|---|---|---|---|
| GET `/gitops/source` | 无 | 200 `Source` 或 null | 查看当前配置与状态 |
| PUT `/gitops/source` | `Binding` | 200 `Source` | 按修订保存，启用后异步检查 |
| GET `/gitops/source/branches` | 查询 owner、repo、tokenEnv、page，页码从 1 开始 | 200 `{branches: string[], hasMore: boolean}` | 分页获取分支，每页 50 个 |
| POST `/gitops/source/sync` | 无 | 202 `{accepted: true}` | 触发或合并一次同步 |
| POST `/gitops/github/webhook` | GitHub push 原始 JSON，头为 X-GitHub-Event、X-Hub-Signature-256、X-GitHub-Delivery | 202 `{accepted: boolean}` | 签名有效但不匹配时返回 false，匹配时返回 true，窗口内仅首次唤醒检查 |

- `Binding` 包含 `revision: number`（首次为 0）、`owner: string`、`repo: string`、`branch: string`、`enabled: boolean`、`pollSeconds: number`（整数 30～3600）、`tokenEnv: string`、`webhookEnv: string`。两个引用可空，非空限 `JM_GITOPS_TOKEN_` 和 `JM_GITOPS_WEBHOOK_` 前缀的环境变量名，后缀限大写字母、数字、下划线。公开仓免令牌。禁止明文值、路径、附加 URL 和未知字段。
- PUT 正文上限 16 KiB，按实际字节计入尾随空白与其他内容。超限统一返回 413，限内格式错误或存在尾随 JSON 返回 400。分支名限 1～255 个 UTF-8 字节，遵循 Git 分支名规则，拒绝 ASCII 控制字符、空格和 DEL。两个环境变量名分别最多 255 个 ASCII 字符。
- `Source` 为 Binding 加 `state: 'pending'|'syncing'|'ready'|'error'|'disabled'`、`trigger: 'manual'|'poll'|'webhook'|'binding'|''`、`lastAttemptAt: string|null`、`lastSuccessAt: string|null`、`retryAt: string|null`、`commit: string`、`tree: string`、`lastErrorCode: string`。未有成功记录时标识为空。`trigger` 是最近实际开始的检查来源，重启发起新检查记为 `poll`。`retryAt` 是 GitHub 限流允许再次检查的最早时刻，退避可能更久。冷却期间保存同一令牌引用或重启不清除此值，新检查开始时清空。同步错误码包括 `GITHUB_UNAVAILABLE`、`GITHUB_TIMEOUT`、`GITHUB_AUTH`、`GITHUB_RATE_LIMITED`、`BRANCH_NOT_FOUND`、`REFERENCE_UNAVAILABLE` 和 `GITHUB_INVALID_RESPONSE`。分支列表遇到上游 404 同样返回 502 `BRANCH_NOT_FOUND`，此时应提示核查仓库及其读取权限。
- 通知使用原始请求体 HMAC-SHA256 签名，限制为 2 MiB。仅验签有效的 push 匹配 `repository.full_name` 和完整的 `refs/heads/<branch>` 后才记录投递。非推送或目标不符返回 `202 {accepted:false}`。同一绑定修订和 `X-GitHub-Delivery` 首次及重复均返回 `202 {accepted:true}`，仅首次唤醒。单进程保留最近 24 小时内至多 4096 个键，过期、容量淘汰或重启后可重新唤醒。停用、未配置通知或未绑定时返回 404。
- 错误体 `{error: string, message?: string}`。401 未登录或通知签名无效，403 `FORBIDDEN`，400 `INVALID_REQUEST`，404 `NOT_FOUND`，409 `SOURCE_CHANGED` 或 `SOURCE_DISABLED`，413 `PAYLOAD_TOO_LARGE`，422 `REFERENCE_UNAVAILABLE`，同步查询上游分支失败用 502 及对应 GitHub 错误码，500 `INTERNAL_ERROR`。只允许固定错误原因，鉴权沿用平台响应。