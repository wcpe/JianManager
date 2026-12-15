# 世界备份接口契约 · FR-599

管理接口位于 `/api/v1/instances/:id/world-backups`，要求登录且实例在授权范围内。读取需 `backup.read`，保存策略需平台管理员和 `backup.write`，手动执行需 `backup.write`。所有时间为 RFC3339 字符串。现有通用备份接口不变。

| 方法与相对路径 | 请求 | 成功响应 |
|---|---|---|
| GET `/policy` | 无 | 200 `Policy` 或 null |
| PUT `/policy` | `PolicyInput` | 200 `Policy` |
| POST `/runs` | 无 | 202 `{taskId: string, runId: string}` |
| GET `/runs` | 可选 page、pageSize，默认 1、20，每页最多 100 | 200 `{items: Run[], total: number, page: number, pageSize: number}` |

- `PolicyInput` 含 `revision: number`（首次 0）、`enabled: boolean`（定时开关）、`storageId: number`、`worldDirs: string[]`、`pluginDirs: string[]`、`passwordEnv: string`、`intervalMinutes: number`（15～43200）、`keepLast: number`（0 表示不开启清理，启用时 1～1000）、`confirmRetention: boolean`（启用或收紧时须为真）。至少一个世界，目录合计至多 128 个。密码引用为 `JM_WORLD_BACKUP_` 前缀的大写环境变量名。要求选用专门的备份渠道，不能与制品共用同一落点。
- `Policy` 为去除 confirmRetention 后的输入加 `nextRunAt: string|null` 和 `lastSuccessAt: string|null`，只向平台管理员返回密码引用名，其他用户该字段为空。
- `Run` 含 `runId: string`、`taskId: string`、`revision: number`、`trigger: 'manual'|'scheduled'`、`state: 'pending'|'running'|'succeeded'|'failed'|'interrupted'`、`snapshotId: string`、`fileCount: number`、`totalBytes: number`、`addedBytes: number`、`retention: 'skipped'|'succeeded'|'failed'`、`errorCode: string`、`startedAt: string|null`、`finishedAt: string|null`。最新在前。快照已成功且保留失败时两项需同时可见。
- 错误体 `{error: string, message?: string}`。401 平台未登录，403 `FORBIDDEN`，404 `NOT_FOUND`，400 `INVALID_REQUEST`，409 `POLICY_CHANGED`、`BACKUP_IN_PROGRESS` 或 `INSTANCE_NOT_STOPPED`，422 `INVALID_POLICY` 或 `RETENTION_CONFIRM_REQUIRED`，500 `INTERNAL_ERROR`。异步失败记录入 Run，含节点离线、Worker 不支持、现场非停写、路径不符合要求、缺少工具或授权、仓库异常、源变化、上传失败、策略清理失败及中断。
- `WorkerService.CreateWorldBackup` 复用已认证的反向隧道。请求含实例 UUID、运行 ID、目录列表、`StorageBackendSpec`、本次所需的仓库密码、预期仓库标识、允许清理的已知快照 ID 和保留数。密码引用优先从控制面环境变量解析，其次读取数据根下的 `etc/<变量名>.key`，不把整个请求写入任务、审计或日志。旧节点不支持时返回 `WORKER_UNSUPPORTED`。
- 默认只在已加密隧道或实际 TCP 回环连接上传输备份参数。经管理员明确配置的可信私有网段可兼容明文节点。其它明文连接在发送前拒绝，运行记录的错误码为 `TRANSPORT_UNTRUSTED`。启用 TLS 后不允许退回明文。详见[传输决策](../../adr/116-world-backup.md)。
- 响应包含成功标记、受控错误码、仓库和快照标识、文件数、逻辑与新增字节、保留结果及已移除快照 ID。启用保留时，已移除 ID 包括经完整仓库清单核实已不存在的已知历史记录。身份不符、清单不完整和未归属快照均不能作为删除证据。部分失败只登记经核实的合法子集，并报告保留失败。重复取消在途任务保持幂等，终态任务仍返回冲突。