# GitOps 工作区与基线接口契约

所有接口位于 `/api/v1`，要求登录、`workspace.read` 和工作区归属检查；时间为 RFC3339。修改操作另需 `workspace.write`，新建远端分支和推送叠加 `workspace.push`。实例覆盖修改还需 `instance.write` 和管理权限；预览和预检指定实例时须有 `instance.read` 且目标全部在当前授权范围。

| 方法与路径 | 请求 | 成功响应 |
|---|---|---|
| POST `/gitops/workspaces` | `{sourceId:number, branch:string}` | 201 `Workspace` |
| GET `/gitops/workspaces` | 可选 `page,pageSize,state` | 200 `{items:Workspace[],total:number}` |
| GET `/gitops/workspaces/:id` | 无 | 200 `WorkspaceDetail` |
| GET `/gitops/workspaces/:id/branches` | `page` | 200 `{branches:string[],hasMore:boolean}` |
| POST `/gitops/workspaces/:id/branches` | `{branch:string}` | 201 `Workspace` |
| POST `/gitops/workspaces/:id/checkout` | `commit` 或 `branch` 二选一 | 200 `Workspace` |
| GET `/gitops/workspaces/:id/history` | 可选 `commit,limit` | 200 `{items:Commit[]}` |
| GET `/gitops/workspaces/:id/diff` | 可选 `base,target,path` | 200 `DiffSummary` |
| GET `/gitops/workspaces/:id/files` | 可选 `path,cursor` | 200 `{items:FileEntry[],nextCursor:string\|null}` |
| PUT `/gitops/workspaces/:id/files/:path` | `{content:string,revision:number}` | 200 `FileChange` |
| POST `/gitops/workspaces/:id/stage` | `{paths:string[]}` | 200 `DiffSummary` |
| POST `/gitops/workspaces/:id/unstage` | `{paths:string[]}` | 200 `DiffSummary` |
| POST `/gitops/workspaces/:id/discard` | `{paths:string[],confirm:boolean}` | 200 `DiffSummary` |
| POST `/gitops/workspaces/:id/commits` | `{message:string,expectedHead:string}` | 201 `Commit` |
| POST `/gitops/workspaces/:id/rebase` | `{onto?:string}` | 200 `Workspace`，冲突时状态为 `conflict` |
| POST `/gitops/workspaces/:id/rebase/cancel` | `{}` | 200 `Workspace` |
| POST `/gitops/workspaces/:id/push` | `{expectedHead:string}` | 200 `Workspace` |
| GET `/gitops/workspaces/:id/conflicts` | 无 | 200 `{items:Conflict[]}` |
| POST `/gitops/workspaces/:id/conflicts/resolve` | `{path:string,content:string,revision:number}` | 200 `Conflict` |
| GET `/gitops/baselines` | `environment,type` 可选 | 200 `{items:Baseline[]}` |
| PUT `/gitops/baselines/:id` | `{revision:number,sourceId:number,environment:string,type:string,path?:string,content:string}` | 200 `Baseline` |
| PUT `/gitops/baselines/:id/overrides/:instanceId` | `{path:string,revision:number,content:string}` | 200 `InstanceOverride` |
| DELETE `/gitops/baselines/:id/overrides/:instanceId` | `{path:string,revision:number}` | 204 取消覆盖，恢复继承 |
| GET `/gitops/effective-config` | `environment,type?,instanceId?,path?` | 200 `EffectiveConfigPreview` |
| POST `/gitops/secrets/preflight` | `{references:string[],targetIds:number[]}` | 200 `SecretPreflight` |

错误体为 `{error:string,message?:string}`。非法路径及请求为 400；401 `UNAUTHORIZED`、403 `FORBIDDEN`、404 `NOT_FOUND`/`BRANCH_NOT_FOUND`、409 `REVISION_CONFLICT`/`BRANCH_PROTECTED`/`MERGE_CONFLICT`/`WORKSPACE_BUSY`/`SOURCE_CHANGED`/`SOURCE_DISABLED`、413 `PAYLOAD_TOO_LARGE`、422 `INVALID_REFERENCE`/`REFERENCE_UNAVAILABLE`，502 表示上游异常。所有接口关联 FR-590～593。

工作区的 `sourceRevision` 绑定配置源修订；`headCommit,headTree` 表示当前提交与树，`baseCommit,baseTree` 保留远端基线。`branchPending` 表示首次推送只能创建分支。变基冲突时先检查 `baseContent,ours,theirs`，逐条提交裁决后再次执行变基，或取消以保留原草稿。配置值仅允许 `JM_GITOPS_VALUE_` 引用，远端写入使用与绑定修订关联的独立 `JM_GITOPS_WRITE_TOKEN_<修订号>` 授权，不得复用观测凭据。
