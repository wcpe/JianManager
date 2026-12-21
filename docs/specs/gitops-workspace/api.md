# GitOps 工作区与基线接口契约

所有接口位于 `/api/v1`，要求登录并通过工作区资源授权。时间为 RFC3339；写操作使用资源 owner 隔离。密钥接口只接受环境变量引用。

| 方法与路径 | 请求 | 成功响应 |
|---|---|---|
| POST `/gitops/workspaces` | `{sourceId:number,branch:string}` | 201 `Workspace` |
| GET `/gitops/workspaces` | 可选 `page,pageSize,state` | 200 `{items,total}` |
| GET `/gitops/workspaces/:id` | 无 | 200 `Workspace` |
| POST `/gitops/workspaces/:id/checkout` | `{commit?,branch?}` | 202 `{taskId,revision}` |
| GET `/gitops/workspaces/:id/files` | 可选 `path,cursor` | 200 `{items,nextCursor}` |
| PUT `/gitops/workspaces/:id/files/:path` | `{content:string,revision:number}` | 200 `FileChange` |
| POST `/gitops/workspaces/:id/stage` | `{paths:string[]}` | 200 `{accepted:true}` |
| POST `/gitops/workspaces/:id/unstage` | `{paths:string[]}` | 200 `{accepted:true}` |
| POST `/gitops/workspaces/:id/discard` | `{paths:string[],confirm:boolean}` | 200 `{accepted:true}` |
| POST `/gitops/workspaces/:id/commits` | `{message,expectedHead}` | 201 `Commit` |
| POST `/gitops/workspaces/:id/rebase` | `{onto?}` | 202 `RebaseResult` |
| POST `/gitops/workspaces/:id/push` | `{expectedHead}` | 202 `{taskId,commit}` |
| GET `/gitops/workspaces/:id/conflicts` | 无 | 200 `{items}` |
| POST `/gitops/workspaces/:id/conflicts/resolve` | `{path,content,revision}` | 200 `Conflict` |
| GET `/gitops/baselines` | `environment` 可选 | 200 `{items}` |
| PUT `/gitops/baselines/:id` | `{revision,sourceId,environment,type,content}` | 200 `Baseline` |
| GET `/gitops/effective-config` | `environment,instanceId?,path?` | 200 `EffectiveConfigPreview` |
| POST `/gitops/secrets/preflight` | `{references:string[],targetIds:number[]}` | 200 `SecretPreflight` |

通用错误体为 `{error:string}`。错误码包括 `REVISION_CONFLICT`、`BRANCH_PROTECTED`、`MERGE_CONFLICT`、`WORKSPACE_BUSY`、`INVALID_PATH`、`INVALID_REFERENCE`、`NOT_FOUND`、`SOURCE_DISABLED`。`Workspace` 至少含 `id,sourceId,ownerId,branch,headCommit,state,revision,rootPath,createdAt,updatedAt`；`EffectiveConfigPreview` 含 `valueMasked,source,affectedInstances`。响应不得包含密钥明文。
