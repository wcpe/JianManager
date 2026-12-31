# 受控发布接口

关联 FR-624。路径前缀 `/api/v1/gitops/safe-releases`。仅已配置 Beacon 拓扑发布时注册。只接受已登录平台管理员的人类 JWT，需 `instance.read`、`instance.operate`、`release.read`、`release.write`。执行还要求另一位有 `approval.decide` 的复核人，执行时重验双方权限。所有目标必须在拓扑发布白名单中。

| 方法与路径 | JSON 请求 | 成功响应 |
|---|---|---|
| POST `/preview` | `{namespace:string,instanceId:number,operation:"stop"或"restart"或"activate",batchId?:number}` | 200，`{plan:object,planDigest:string,status:object}` |
| POST 根路径 | 同上，增加 `planDigest:string,reason:string` | 202，`{approvalId:number,status:string,created:boolean}` |
| GET `/:id` | 初始审批单数字编号 | 200，`{id,operationId,instanceId,phase,state,version,lastError,approvalId,createdAt,updatedAt}`，仅原申请人 |
| POST `/:id/pause` | `{version:number}` | 202，`{pauseRequested:true}`，在步骤边界停止推进 |
| POST `/:id/retry` | `{version:number,reason:string}` | 202，同申请响应，复核后继续原暂停单 |
| POST `/:id/cancel` | 同 retry | 202，同申请响应，复核后仅解除未发出停止的本单排空 |
| POST `/:id/restore` | 同 retry | 202，同申请响应，复核后仅启动已受控停止的本单实例 |

初始 `plan` 包含输入、操作者、实例 UUID、节点标识、端口、配置指纹、已发布拓扑版本摘要、服务端标识、业务进程与 Agent 运行代次，激活还冻结已读回的交付批次与摘要。只有 `activate` 需要 `batchId`。`status` 仅显示本次业务状态、玩家、活跃房、预约、待写计数和采样时间。审批结果不是执行结果。以查询到的 `state` 为准，`running` 执行中，`paused` 暂停，`stopped` 安全停服并保持排空，`succeeded` 已恢复服务，`cancelled` 已撤销排空。

请求体解析失败返回 400 `INVALID_REQUEST`，认证失败 401，身份或权限不足 403 `TOPOLOGY_FORBIDDEN`，目标不存在 404，状态或版本冲突 409 `SAFE_RELEASE_BLOCKED` 或 `TOPOLOGY_DRIFT`，测试区占用 409 `TEST_LEASE_BUSY`。Beacon 拒绝和不可用分别是 502 `BEACON_REJECTED` 和 503 `BEACON_UNAVAILABLE`。访问错误不回显上下游响应、令牌和私有路径。

## 操作与恢复

1. 使用已确认的拓扑和运行中的 daemon 后端预览。请求示例为 `{"namespace":"test","instanceId":5,"operation":"activate","batchId":8}`。确认目标和版本，保留服务端返回的 `planDigest`。不能覆盖服务端决定的端口、实例归属、进程代次和审批人。
2. 加入摘要和理由提交。待审不占用测试区，批准执行时原子检查并占用实际业务小区，合区沿用路由组互斥。与活动 Agent 租约冲突时继续保留现有持有人，需要空闲后重新提交。审批结果可以通过原审批接口和任务中心查看。首次审批执行前尚未创建订单，按单号查询可返回 404。
3. 排空最长等待五分钟，超时暂停。停止前两度确认无人，控制面检查节点实时指标，节点检查实际端口。若先发的指令可能仍在途，必须等 `dispatchUntilMs` 过期，且节点能举证原进程没有收取指令，才允许在新审批下继续或取消。已经退出的进程凭本单退出凭据继续，不会再发一次停服。
4. `stop` 成功会保留排空。以 `restore` 申请启动，或在首次发布时选择 `restart`。新进程最多预热二十分钟，进程代次必须变化，且与 Agent 报告的运行代次一致。仅本单有权恢复自己的准入，开放后最多五分钟等待新鲜 SERVING。整体审批执行预算四十五分钟。
5. `activate` 只接收由原申请人交付的已验证实例配置清单。受管路径和摘要须与实际落盘目标一致，开始执行后主线提交自然前移不会改写已批准目标。新批次改变目标、受管映射或文件发生变化时暂停。重启后的采样必须与清单一致或具有可信语义等价证明。完成时交付目标进入 `activated`，原落盘步骤保留，追加 `delivery.serving_confirmed` 事件。
6. `paused` 状态下先看 `phase`、`lastError` 和两个系统的回执。只有原申请人能依据当前 `version` 申请继续。已写入停服指令时不得用 `cancel` 当成启动。控制面重启会暂停原来的执行，保留原审批和操作号。若配置、绑定或运行进程被其他操作替换，应保持排空并人工核对，恢复原批准基线后再提交同单重试。不能通过清空数据库字段、改进程号或直接打开其他维护单来解除保护。
