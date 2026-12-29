# GitOps 导入、采集与漂移接口契约

所有接口位于 `/api/v1`。要求登录及 `workspace.read`；确认和裁决叠加 `workspace.write`。采集、漂移、读取实例历史及涉及实例的导入须有 `instance.read` 和当前目标范围。批量采集先校验全部目标；列表按范围过滤后再分页。请求体上限 1 MiB，拒绝未知字段，实例编号为正整数。时间为 RFC3339，摘要为 SHA-256 小写十六进制。同步返回操作结果，不生成占位任务。

| 方法与路径 | 请求 | 成功响应 |
|---|---|---|
| POST `/gitops/imports/preview` | `{sourceType:'flat_git'\|'topology_git'\|'legacy',sourceId:number,revision:string,environment?:string,type?:string,legacyVersionIds?:number[],collectionId?:string,instanceId?:number}` | 200 `ImportPreview` |
| GET `/gitops/imports/:id` | 无 | 200 `ImportPreview` |
| POST `/gitops/imports/:id/confirm` | `{revision:number,entries:[{entryId:number,selected:boolean}]}` | 200 `ImportPreview`（含 `workspaceId`） |
| GET `/gitops/collection-allowlists/:instanceId` | 无 | 200 `Allowlist` |
| POST `/gitops/collections` | `{instanceIds:number[],allowlistRevision:number}` | 201 `{collectionId:string,state:string}` |
| GET `/gitops/collections/:id` | 无 | 200 `Collection` |
| GET `/gitops/conflicts` | 必填 `batchId`、可选 `state`（`open` 或 `resolved`） | 200 `{items:Conflict[],total:number}` |
| POST `/gitops/conflicts/:id/resolve` | `{revision:number,decision:'git'\|'legacy'\|'instance'\|'target'\|'manual',content?:string}` | 200 `Conflict` |
| GET `/gitops/drift` | 可选 `instanceId,state,environment,cursor` | 200 `{items:DriftItem[],nextCursor:string\|null}` |
| POST `/gitops/drift/:instanceId/sample` | 无 | 200 `{instanceId:number}` |

`topology_git` 要求显式指定环境，只读取该环境的拓扑文件。禁止指定实例、旧层、类型或采集批次，保留敏感检查和确认时的提交复核。确认只更新工作区，不发布。

平铺来源以仓库绑定 ID 和提交号定位，旧平台来源用文件 ID 和层版本编号字符串。预览项给出运行相对路径 `targetPath`、仓库路径 `repoPath`、各来源摘要和冲突编号。`target` 表示保留仓库分层目标，`git` 表示平铺来源。裁决后重新获取预览修订，再确认选中的条目。漂移状态 `unknown`、`checked`、`mismatch`；每页最多 100 条，仅有下一页时返回游标。

`ImportPreview`、`Collection`、`DriftItem` 必须包含来源修订、路径、摘要、状态、时间和安全标记；不得返回密钥明文、世界内容或二进制内容。错误体 `{error:string,message?:string}`；400 `INVALID_REQUEST`/`INVALID_PATH`，401 `UNAUTHORIZED`，403 `FORBIDDEN`，404 `NOT_FOUND`，409 `SOURCE_CHANGED`/`CONFLICT_UNRESOLVED`/`COLLECTION_IN_PROGRESS`，422 `ALLOWLIST_VIOLATION`/`SENSITIVE_PATH`，502 `WORKER_UNAVAILABLE`。所有 endpoint 关联 FR-594、FR-595 或 FR-609 前置。
