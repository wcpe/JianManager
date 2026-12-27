# 世界与插件持久数据备份接口契约

所有管理接口位于 `/api/v1`，要求登录且实例在授权范围。读取需 `backup.read`，保存策略和手动执行需 `backup.write`；时间为 RFC3339。接口关联 FR-606。

| 方法与相对路径 | 请求 | 成功响应 |
|---|---|---|
| GET `/instances/:id/world-backups/policy` | 无 | 200 `Policy` 或 null |
| PUT `/instances/:id/world-backups/policy` | `PolicyInput` | 200 `Policy` |
| POST `/instances/:id/world-backups/runs` | 无 | 202 `{taskId:string,runId:string}` |
| GET `/instances/:id/world-backups/runs` | 可选 `page,pageSize,state` | 200 `{items:Run[],total:number,page:number,pageSize:number}` |
| GET `/instances/:id/world-backups/runs/:runId` | 无 | 200 `Run` |

`PolicyInput` 含 `revision:number`、`enabled:boolean`、`storageId:number`、`worldDirs:string[]`、`pluginDirs:string[]`、`passwordReference:string`、`intervalMinutes:number`、`keepLast:number`、`confirmRetention:boolean`。目录必须为允许的相对路径，密码引用仅为固定前缀的环境变量名；响应不返回明文。`Policy` 追加 `nextRunAt,lastSuccessAt`。`Run` 含 `runId,taskId,revision,trigger,state,snapshotId,fileCount,totalBytes,addedBytes,retention,errorCode,startedAt,finishedAt`；状态为 `pending|running|succeeded|failed|interrupted`，保留结果为 `skipped|succeeded|failed`。

错误体 `{error:string,message?:string}`；400 `INVALID_REQUEST`，401 `UNAUTHORIZED`，403 `FORBIDDEN`，404 `NOT_FOUND`，409 `POLICY_CHANGED`/`BACKUP_IN_PROGRESS`/`INSTANCE_NOT_STOPPED`，422 `INVALID_POLICY`/`RETENTION_CONFIRM_REQUIRED`/`PATH_NOT_ALLOWED`，500 `INTERNAL_ERROR`。异步失败必须通过 `Run` 暴露 `WORKER_UNSUPPORTED`、`NODE_OFFLINE`、`TOOL_MISSING`、`AUTH_FAILED`、`REPOSITORY_UNAVAILABLE`、`SOURCE_CHANGED`、`UPLOAD_FAILED`、`RETENTION_FAILED` 等受控码。

Worker 反向隧道追加 `CreateWorldBackup` RPC：请求含实例 UUID、运行 ID、相对目录、存储规格、短期密码引用解析结果、预期仓库标识、可清理快照 ID 和保留数；响应含受控错误码、仓库/快照标识、文件数、逻辑/新增字节、保留结果和移除快照 ID。口令不得写入任务、日志或持久化请求。
