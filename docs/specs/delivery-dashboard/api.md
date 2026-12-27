# 审批、交付、撤管与看板接口契约

所有接口位于 `/api/v1`，要求登录且目标实例在授权范围。读取看板要求 `release.read`；创建/审批/执行要求 `release.write` 与对应实例写权限；撤管需 `release.reclaim`。时间为 RFC3339。

| 方法与路径 | 请求 | 成功响应 |
|---|---|---|
| POST `/gitops/deliveries` | `{manifestId:string,targetIds:number[],mode:'auto'\|'approval',idempotencyKey:string}` | 202 `DeliveryOrder` |
| GET `/gitops/deliveries` | 可选 `state,manifestId,page,pageSize` | 200 `{items:DeliveryOrderSummary[],total:number}` |
| GET `/gitops/deliveries/:id` | 无 | 200 `DeliveryOrder` |
| POST `/gitops/deliveries/:id/approve` | `{revision:number,comment:string}` | 200 `Approval` |
| POST `/gitops/deliveries/:id/pause` | `{reason:string}` | 200 `DeliveryOrder` |
| POST `/gitops/deliveries/:id/resume` | `{mode:'retry_failed'\|'skip_failed',idempotencyKey:string}` | 202 `DeliveryOrder` |
| GET `/gitops/deliveries/:id/targets` | 可选 `state,page,pageSize` | 200 `{items:DeliveryTarget[],total:number}` |
| GET `/gitops/deliveries/:id/events` | 可选 `cursor` | 200 `{items:DeliveryEvent[],nextCursor:string\|null}` |
| POST `/gitops/reclaims/preview` | `{manifestId:string,targetId:number}` | 200 `ReclaimPreview` |
| POST `/gitops/reclaims` | `{previewId:string,confirm:string,idempotencyKey:string}` | 202 `ReclaimRun` |
| GET `/gitops/reclaims/:id` | 无 | 200 `ReclaimRun` |

`DeliveryOrder` 状态为 `pending|awaiting_approval|approved|preparing|applying|paused|succeeded|failed|cancelled`；目标状态为 `pending|prepared|applied|readback_ok|activated|failed|skipped`。错误体 `{error:string,message?:string}`；400 `INVALID_REQUEST`，401/403 `UNAUTHORIZED`/`FORBIDDEN`，404 `NOT_FOUND`，409 `IDEMPOTENCY_CONFLICT`/`APPROVAL_REQUIRED`/`APPROVAL_STALE`/`MANIFEST_CHANGED`/`TARGET_DRIFTED`，422 `RECLAIM_NOT_ELIGIBLE`，502 `WORKER_UNAVAILABLE`。所有 endpoint 关联 FR-602～604、FR-610。
