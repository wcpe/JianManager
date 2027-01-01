# GitOps 导入、采集与漂移接口契约

所有接口位于 `/api/v1`。要求登录及 `workspace.read`；确认和裁决叠加 `workspace.write`。采集、漂移、读取实例历史及涉及实例的导入须有 `instance.read` 和当前目标范围。批量采集先校验全部目标；列表按范围过滤后再分页。请求体上限 1 MiB，拒绝未知字段，实例编号为正整数。时间为 RFC3339，摘要为 SHA-256 小写十六进制。同步返回操作结果，不生成占位任务。

| 方法与路径 | 请求 | 成功响应 |
|---|---|---|
| POST `/gitops/imports/preview` | `{sourceType:'flat_git'\|'topology_git'\|'instance_git'\|'legacy',sourceId:number,revision:string,environment?:string,type?:string,legacyVersionIds?:number[],collectionId?:string,instanceId?:number}` | 200 `ImportPreview` |
| GET `/gitops/imports/:id` | 无 | 200 `ImportPreview` |
| POST `/gitops/imports/:id/confirm` | `{revision:number,entries:[{entryId:number,selected:boolean}]}` | 200 `ImportPreview`（含 `workspaceId`） |
| GET `/gitops/collection-allowlists/:instanceId` | 无 | 200 `Allowlist` |
| POST `/gitops/collections` | `{instanceIds:number[],allowlistRevision:number}` | 201 `{collectionId:string,state:string}` |
| GET `/gitops/collections/:id` | 无 | 200 `Collection` |
| GET `/gitops/conflicts` | 必填 `batchId`、可选 `state`（`open` 或 `resolved`） | 200 `{items:Conflict[],total:number}` |
| POST `/gitops/conflicts/:id/resolve` | `{revision:number,decision:'git'\|'legacy'\|'instance'\|'target'\|'manual',content?:string}` | 200 `Conflict` |
| GET `/gitops/drift` | 可选 `instanceId,state,environment,cursor` | 200 `{items:DriftItem[],nextCursor:string\|null}` |
| POST `/gitops/managed-files/:instanceId/adopt` | `batchId`、`entryId`、`sourceCommit`，变更基准时另附四项原值 | 200 `ManagedFile` |
| POST `/gitops/drift/:instanceId/sample` | 无 | 200 `{instanceId:number}` |

`instance_git` 必须指定当前提交、环境和有权限的实例。根据 JM 实例名和仓库中的实例声明校验配置目录。预览、确认和接管分别重新核对身份。原始仓库路径保留在 `repoPath`，运行目录下的相对路径保留在 `targetPath`。后端和代理分开核对可采样路径。代理仅在显式请求时读取 `velocity.toml`。

同一仓库绑定下，`instance_git` 的环境、实例、目标路径与仓库路径须与原记录一致。相同摘要可用已确认的新批次续接。摘要改变时仅允许 test、dev 逐项显式更新。单文件接管接口须额外提交原记录编号 `previousId`、条目 `previousEntryId`、提交 `previousCommit` 和摘要 `previousHash`，且现场原始摘要仍与旧期望一致。缺项或过期时拒绝更新。接管记录保留原编号。旧采样随版本切换失效。手动采样、漂移列表与发布校验均优先使用同一条共享受管记录。

`topology_git` 要求显式指定环境，只读取该环境的拓扑文件。禁止指定实例、旧层、类型或采集批次，保留敏感检查和确认时的提交复核。确认只更新工作区，不发布。

平铺来源以仓库绑定 ID 和提交号定位，旧平台来源用文件 ID 和层版本编号字符串。预览项给出运行相对路径 `targetPath`、仓库路径 `repoPath`、各来源摘要和冲突编号。`target` 表示保留仓库分层目标，`git` 表示平铺来源。裁决后重新获取预览修订，再确认选中的条目。漂移状态 `unknown`、`checked`、`mismatch`；每页最多 100 条，仅有下一页时返回游标。

`ImportPreview`、`Collection`、`DriftItem` 必须包含来源修订、路径、摘要、状态、时间和安全标记；不得返回密钥明文、世界内容或二进制内容。错误体 `{error:string,message?:string}`；400 `INVALID_REQUEST`/`INVALID_PATH`，401 `UNAUTHORIZED`，403 `FORBIDDEN`，404 `NOT_FOUND`，409 `SOURCE_CHANGED`/`CONFLICT_UNRESOLVED`/`COLLECTION_IN_PROGRESS`，422 `ALLOWLIST_VIOLATION`/`SENSITIVE_PATH`，502 `WORKER_UNAVAILABLE`。所有 endpoint 关联 FR-594、FR-595 或 FR-609 前置。

## 配置语义核对

`GET /gitops/drift` 新增 `equivalent`，原因码为 `semantic_match`。手动与定时采样、列表筛选和清单校验共用该判据。前端仍展示两个不同的文件摘要。清单校验会对冻结来源重新计算语义摘要。实际写入、版本比较和读回证明继续校验原始字节。

- 服务器属性仅解释单行赋值，保留值尾空白。重复键、续行和歧义转义退回字节比较。
- YAML 与代理 TOML 允许映射排序、空白和注释变化，保留标量类型及列表顺序。无法可靠解析时不生成语义摘要。
- 仅当 Paper 的现代转发显式关闭时，缺省和空字符串转发密钥等价。仍执行原有敏感内容校验。
- 升级控制面后旧 Worker 可继续工作，升级节点后才提供语义摘要。旧记录在首次需要比对时从原确认内容补齐，否则保守判为不同。
