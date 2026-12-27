# 世界与插件持久数据恢复接口契约

所有接口位于 `/api/v1`，要求登录、实例授权和 `backup.restore`；查询需 `backup.read`。时间为 RFC3339，内容摘要为固定哈希算法的十六进制字符串。接口关联 FR-607。

| 方法与路径 | 请求 | 成功响应 |
|---|---|---|
| GET `/instances/:id/world-backups/snapshots` | 可选 `from,to,page,pageSize` | 200 `{items:Snapshot[],total:number}` |
| POST `/instances/:id/world-backups/restore-preflight` | `{snapshotId:string,worldDirs:string[],pluginDirs:string[],targetKind:'isolated_dir'\|'isolated_instance'}` | 200 `RestorePreflight` |
| POST `/instances/:id/world-backups/restores` | `{preflightId:string,confirm:string,idempotencyKey:string}` | 202 `RestoreRun` |
| GET `/instances/:id/world-backups/restores` | 可选 `state,page,pageSize` | 200 `{items:RestoreRun[],total:number}` |
| GET `/instances/:id/world-backups/restores/:runId` | 无 | 200 `RestoreRun` |
| POST `/instances/:id/world-backups/restores/:runId/cancel` | `{reason:string}` | 200 `RestoreRun` |
| POST `/instances/:id/world-backups/restores/:runId/retry` | `{idempotencyKey:string}` | 202 `RestoreRun` |

`Snapshot` 含 `snapshotId,createdAt,state,fileCount,totalBytes,integrityState`；`RestorePreflight` 含 `preflightId,snapshotId,targetKind,targetPathMasked,items,estimatedBytes,expiresAt`；`RestoreRun` 状态为 `pending|validating|restoring|trial_starting|succeeded|failed|cancelled`，含 `runId,taskId,targetId,integrityState,trialState,errorCode,startedAt,finishedAt`。响应不得返回密码、绝对宿主路径或世界内容。错误体 `{error:string,message?:string}`；400 `INVALID_REQUEST`，401/403 `UNAUTHORIZED`/`FORBIDDEN`，404 `SNAPSHOT_NOT_FOUND`/`NOT_FOUND`，409 `IDEMPOTENCY_CONFLICT`/`TARGET_EXISTS`/`RESTORE_IN_PROGRESS`，422 `INTEGRITY_FAILED`/`PATH_NOT_ALLOWED`/`INCOMPATIBLE_TARGET`，502 `REPOSITORY_UNAVAILABLE`/`WORKER_UNAVAILABLE`。