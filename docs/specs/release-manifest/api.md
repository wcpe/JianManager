# 发布清单接口契约

> FR-599 · 已实现并通过隔离测试。

所有接口位于 `/api/v1`，要求登录并具备 `release.read`。清单按创建者及目标实例访问权限隔离，访问目标须具备 `instance.read`；生成和作废候选清单另须 `release.write`。时间为 RFC3339，清单内容中的敏感值仅为引用或掩码。

| 方法与路径 | 请求 | 成功响应 |
|---|---|---|
| POST `/gitops/artifact-locks` | `{entries:{targetId:number,versionId:number}[]}` | 201 创建或 200 复用 `{id:string,digest:string,entryCount:number}` |
| POST `/gitops/manifests` | `{sourceCommit:string,environment:string,artifactLockId:string,targetIds:number[],expectedRevision:number,supersedesId?:number}` | 201 创建或 200 复用 `ReleaseManifest` |
| GET `/gitops/manifests` | 可选 `environment,state,page,pageSize` | 200 `{items:ReleaseManifest[],total:number}` |
| GET `/gitops/manifests/:id` | 无 | 200 `ReleaseManifest` |
| GET `/gitops/manifests/:id/items` | 可选 `kind,path` | 200 `{items:ManifestItem[],total:number}` |
| POST `/gitops/manifests/:id/verify` | 无 | 200 `ManifestVerification` |
| POST `/gitops/manifests/:id/supersede` | `{reason:string}` | 200 `ReleaseManifest` |

## 清单响应与错误

- `ReleaseManifest`：`{id:number,revision:number,sourceCommit:string,sourceTree:string,environment:string,artifactLockId:string,configDigest:string,artifactLockDigest:string,targetSnapshotDigest:string,digest:string,state:"candidate"|"verified"|"superseded"|"invalid",createdBy:number,createdAt:string,supersedesId?:number}`。
- `ManifestItem`：`{targetId:number,kind:string,path:string,version?:string,digest:string,secretReference?:string,source:string}`。
- `ManifestVerification`：`{manifestId:number,state:"verified"|"invalid",reasons:{targetId?:number,kind?:string,code:string,message?:string}[],verifiedAt:string}`。已作废清单拒绝复核，返回 409 `MANIFEST_IMMUTABLE`。
- 错误体 `{error:string,message?:string,items?:object[]}`；400 `INVALID_REQUEST`，401 `UNAUTHORIZED`，403 `FORBIDDEN`，404 `NOT_FOUND`，409 `INPUT_CHANGED`/`MANIFEST_IMMUTABLE`，422 `MISSING_ARTIFACT_DIGEST`/`SECRET_UNAVAILABLE`/`TARGET_UNSUPPORTED`，502 `SOURCE_UNAVAILABLE`。

## 创建制品锁（FR-599）

`POST /api/v1/gitops/artifact-locks` 须登录且为平台管理员，同时具备 `release.read`、`release.write`、`instance.read` 和全部目标实例的访问权限。不增设列表、修改、上传、部署接口或界面。

- **请求**：仅接受 `application/json`，不带查询串，字段名须精确匹配，拒绝未知字段、重复键和尾随数据。`entries` 为 1～256 项，`targetId` 和 `versionId` 均为正整数，分别指实例和制品目录版本登记；禁止零值广播或重复的目标与版本组合。请求体与单锁持久化 JSON（含封套）分别不得超过 60 KiB。
- **落点**：服务端按目录确定核心 `server.jar`、插件 `plugins/<packageKey>.jar`。插件文件名须为可移植的单个文件名，拒绝保留名、同一目标多个核心或落点冲突。
- **成功**：首次创建返回 201，同一操作员以相同规范化内容重试并校验通过返回 200；均为 `{id:string,digest:string,entryCount:number}`。锁 ID 按操作员隔离；摘要不含操作员、时间、目录自增 ID 或存储位置。
- **失败**：沿用上文错误体。400 `INVALID_REQUEST`（参数、落点或大小不合法），401 `UNAUTHORIZED`，403 `FORBIDDEN`，409 `INPUT_CHANGED`（校验期间输入变化），422 `MISSING_ARTIFACT_DIGEST`（制品缺失或无法核实）或 `TARGET_UNSUPPORTED`（目标不支持），500 `INTERNAL_ERROR`。任一项失败均不建锁。
- **审计**：动作 `gitops.artifact_lock.create`，目标类型 `release_artifact_lock`。成功时目标为锁 ID，详情仅记录 HTTP 状态，失败原因只记错误码，不记录请求正文或制品内容。

**兼容性**：原清单接口路径及请求、响应结构不变。生成时将建锁返回的 `id` 作为 `artifactLockId`。生成和复核均须核对锁的所有者与完整目标集合，`targetIds` 须与锁内目标集合完全一致。创建清单时，引用他人锁与缺锁均返回 422 `MISSING_ARTIFACT_DIGEST`；已有清单复核不通过时沿用 200 `ManifestVerification`，返回 `state: "invalid"` 和失败原因，不得标为已验证。建锁、生成和复核均按目录身份实读制品，核对长度与 SHA-256；复核还须比对清单冻结的锁摘要。

使用目录制品锁的新清单的 `digest` 按 `schema: 2` 计算，规范化内容中的 `sourceRevision` 对应响应的 `revision`，不新增请求或响应字段。旧清单保留原摘要，无主旧制品锁不认领、不得用于新清单。复核历史清单时，旧锁中的每个制品项都须按类型、内容摘要和精确版本唯一匹配目录记录，并实读校验通过；缺失、歧义或校验失败均不能标为已验证。

此节描述目录制品锁。已有纯配置清单、拓扑锁和实例文件锁继续使用各自的校验规则及摘要格式。
