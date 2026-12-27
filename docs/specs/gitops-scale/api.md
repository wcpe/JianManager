# GitOps 规模与容量接口契约

所有接口位于 `/api/v1`，要求登录且具备 `observability.read`；压测/容量计划要求 `observability.write`。时间为 RFC3339。接口关联 FR-608。

| 方法与路径 | 请求 | 成功响应 |
|---|---|---|
| POST `/gitops/capacity/runs` | `{logicalInstances:number,scenario:string,parameters:object}` | 202 `{runId:string,taskId:string}` |
| GET `/gitops/capacity/runs` | 可选 `state,page,pageSize` | 200 `{items:CapacityRunSummary[],total:number}` |
| GET `/gitops/capacity/runs/:id` | 无 | 200 `CapacityRun` |
| POST `/gitops/capacity/runs/:id/cancel` | `{reason:string}` | 200 `CapacityRun` |
| GET `/gitops/capacity/runs/:id/metrics` | 可选 `from,to,resolution` | 200 `CapacityMetrics` |
| GET `/gitops/capacity/runs/:id/report` | `format=json\|csv` | 200 `CapacityReport` |

请求不得包含真实凭据、生产实例 ID 或未授权外部地址。`CapacityRun` 至少含 `id,scenario,logicalInstances,state,startedAt,finishedAt,baselineId`；`CapacityMetrics` 含预览/吞吐/批处理/恢复的 p50、p95、p99、峰值内存、查询数、传输量和错误计数，并标注 `dimension:'logical'|'real'`。错误体 `{error:string,message?:string}`；400 `INVALID_REQUEST`，401/403 `UNAUTHORIZED`/`FORBIDDEN`，404 `NOT_FOUND`，409 `RUN_ALREADY_ACTIVE`/`SCENARIO_CONFLICT`，422 `BUDGET_EXCEEDED`，500 `INTERNAL_ERROR`。