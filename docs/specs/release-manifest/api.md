# 发布清单接口契约

所有接口位于 `/api/v1`，要求登录并具备 `release.read`；生成和作废候选清单要求 `release.write`。时间为 RFC3339，清单内容中的敏感值仅为引用或掩码。

| 方法与路径 | 请求 | 成功响应 |
|---|---|---|
| POST `/gitops/manifests` | `{sourceCommit:string,environment:string,artifactLockId:string,targetIds:number[],expectedRevision:number}` | 201 `ReleaseManifest` |
| GET `/gitops/manifests` | 可选 `environment,state,page,pageSize` | 200 `{items:ReleaseManifestSummary[],total:number}` |
| GET `/gitops/manifests/:id` | 无 | 200 `ReleaseManifest` |
| GET `/gitops/manifests/:id/items` | 可选 `kind,path` | 200 `{items:ManifestItem[],total:number}` |
| POST `/gitops/manifests/:id/verify` | 无 | 200 `ManifestVerification` |
| POST `/gitops/manifests/:id/supersede` | `{reason:string}` | 200 `ReleaseManifest` |

`ReleaseManifest` 至少含 `id,revision,sourceCommit,environment,configDigest,artifactLockDigest,targetSnapshotDigest,state,createdBy,createdAt,supersedesId`；`ManifestItem` 含 `targetId,kind,path,version,digest,secretReference,source`。状态为 `candidate|verified|superseded|invalid`。错误体 `{error:string,message?:string,items?:object[]}`；400 `INVALID_REQUEST`，401 `UNAUTHORIZED`，403 `FORBIDDEN`，404 `NOT_FOUND`，409 `INPUT_CHANGED`/`MANIFEST_IMMUTABLE`，422 `MISSING_ARTIFACT_DIGEST`/`SECRET_UNAVAILABLE`/`TARGET_UNSUPPORTED`，502 `SOURCE_UNAVAILABLE`。所有 endpoint 关联 FR-599。
