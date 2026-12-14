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
- `WorkerService` 在已有反向隧道追加专用 `CreateWorldBackup`。请求包含实例 UUID、运行 ID、目录列表、`StorageBackendSpec`、本次调用所需的仓库密码、预期仓库标识、允许清理的已知快照 ID 和保留数。响应包含成功标记、受控错误码、仓库标识、快照标识、文件数、逻辑与新增字节、保留结果和已移除快照 ID。口令仅在派发时经已认证的反向隧道传递；该隧道为明文承载，部署前提是控制面与节点间链路属可信内网或 Overlay（见 ADR-116 修订），禁止将整个请求序列化到任务或日志。未实现时标为 `WORKER_UNSUPPORTED`。