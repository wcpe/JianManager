# 整版发布回退接口契约

所有接口位于 `/api/v1`，要求登录、目标实例授权和 `release.rollback`；生成意图还要求 `workspace.write`，执行沿用发布写权限。时间为 RFC3339。

| 方法与路径 | 请求 | 成功响应 |
|---|---|---|
| GET `/gitops/rollback-candidates` | `environment`，可选 `instanceId`、`page`、`pageSize` | 200 `{items:RollbackCandidate[],total:number}` |
| POST `/gitops/rollbacks` | `{environment:string,targetManifestId:string,targetIds:number[],idempotencyKey:string}` | 202 `RollbackOrder` |
| GET `/gitops/rollbacks` | 可选 `state,environment,page,pageSize` | 200 `{items:RollbackOrderSummary[],total:number}` |
| GET `/gitops/rollbacks/:id` | 无 | 200 `RollbackOrder` |
| POST `/gitops/rollbacks/:id/approve` | `{revision:number,comment:string}` | 200 `Approval` |
| POST `/gitops/rollbacks/:id/cancel` | `{reason:string}` | 200 `RollbackOrder` |
| GET `/gitops/rollbacks/:id/targets` | 可选 `page,pageSize,state` | 200 `{items:RollbackTarget[],total:number}` |

`RollbackOrder` 至少含 `id,sourceManifestId,targetManifestId,gitCommit,environment,state,approvalState,createdAt`；状态为 `draft|awaiting_approval|approved|running|paused|succeeded|failed|cancelled`。响应不得包含世界、玩家或密钥内容。错误体 `{error:string,message?:string}`；400 `INVALID_REQUEST`，401/403 `UNAUTHORIZED`/`FORBIDDEN`，404 `NOT_FOUND`，409 `ROLLBACK_CONFLICT`/`APPROVAL_STALE`/`TARGET_DRIFTED`/`IDEMPOTENCY_CONFLICT`，422 `TARGET_VERSION_UNAVAILABLE`/`ARTIFACT_UNAVAILABLE`，502 `SOURCE_UNAVAILABLE`。所有 endpoint 关联 FR-605。
