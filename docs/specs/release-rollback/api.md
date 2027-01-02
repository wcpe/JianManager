# 历史发布清单回退接口契约（FR-605）

以下接口均以 `/api/v1/gitops` 为前缀。所有请求均需登录。回退单接口还要求 `release.rollback`。申请人和复核人都需要 `release.read`、`release.write`、`instance.read` 和全部目标的管理权限，申请人还需要 `workspace.write`。审批和派发时重新核对双方权限。候选清单属于当前操作者，按完整目标集合检查实例可见性，再统计和分页。查询他人的回退单还需 `release.write`、`instance.read` 和全部目标的管理权限。回退单可见性不授予读取他人私有清单的权限。

开发模式允许平台管理员在网页登录后自审，普通用户仍须其他有权人员审批。自审的回退单和交付票仍分别决定。

## 联合交付

首次发布在已核验的单目标 test 基础配置清单中选择现有插件。Velocity 使用 `velocity.toml`。Paper 和 Folia 使用 `server.properties`，可随附没有语义差异的 `config/paper-global.yml` 和 `config/paper-world-defaults.yml`。发布使用发布清单与交付接口的原有授权。回退权限用于下文的回退单。

| 方法与路径 | 用途 |
|---|---|
| GET `/manifests/:id/jar-options` | 需要发布读写与目标管理权限。返回 `{items:[{jarLockId,jarLockDigest,plugin,version,sha256,targetId}]}`，仅列申请人名下同目标的单插件目录锁 |
| POST `/deliveries` | 提交 `{manifestId:string,targetIds:number[],mode:"approval",idempotencyKey:string,jarLockId:string,jarLockDigest:string}`。绑定一个目标和一把锁，强制独立交付审批。未填写锁字段走原配置交付 |
| GET `/deliveries/:id` | 联合批次含 `jarLockId,jarLockDigest,jarPlugin,jarVersion,jarSha256`。生效后 `jarReceipt` 为 JSON 字符串，含 `targetId,plugin,version,sha256,configDigest,generation,state,jarLockId,jarLockDigest`，新批次另含 `runtime`，记录平台、实测启用版本与核验时间。后端还包括进程启动时间、实测人数上限及公告核验结果 |
| GET `/deliveries/:id/targets` | 检查目标属于同一批次，状态为 `activated` 且 `currentStep` 为空。目标 `expectedDigest` 和 `appliedDigest` 均应等于运行回执中的 `configDigest` |

关联票据的 `delivery` 摘要含字符串 `manifestId`、数字数组 `targetIds`，联合批次另含 `jarLockId,jarLockDigest,plugin,version,sha256`。审批页不读取原始冻结正文。交付票只有在全部目标均可见时才出现在审批列表和详情中。批准或驳回前再次核对冻结票据和全部目标权限。权限不符时保留待审状态，不认领或关闭批次。批次成功后还需核对运行回执的锁编号、锁摘要、制品身份及新进程代次。仅磁盘读回或节点缓存就绪不构成激活证据。

## 回退请求

分页默认 `page=1&pageSize=50`，每页最多 100 条。写请求不接受查询参数。有请求体时仅接受单个 JSON 对象，限 1 MiB，拒绝未知字段。时间采用 RFC3339。编号均为正整数。

| 方法与路径 | 请求与附加要求 | 成功响应 |
|---|---|---|
| GET `/rollback-candidates` | 必填 `environment`，可选 `instanceId` 和分页。按实例筛选仍返回清单的完整目标集合 | 200 `{items:RollbackCandidate[],total:number}` |
| POST `/rollbacks` | `{environment:string,targetManifestId:number,targetIds:number[],historyDeliveryId?:number,idempotencyKey:string}` | 202 `RollbackOrder`。同一申请人、相同键及相同输入返回 200 原单 |
| GET `/rollbacks` | 可选 `state`、`environment` 和分页 | 200 `{items:RollbackOrder[],total:number}` |
| GET `/rollbacks/:id` | 无 | 200 `RollbackOrder` |
| POST `/rollbacks/:id/approve` | `{revision:number,comment:string}`。复核人提交回退单的 `targetRevision` 和非空说明 | 200 `RollbackOrder`。有重放清单时自动进入交付流程 |
| POST `/rollbacks/:id/execute` | 空请求体。仅已批准单的申请人或复核人 | 200 `RollbackOrder`。核验后继续原单，已有批次按原绑定对账 |
| POST `/rollbacks/:id/cancel` | `{reason:string}`。仅申请人，理由非空，仅可取消尚未绑定交付的待审、已批准或暂停单 | 200 `RollbackOrder` |
| GET `/rollbacks/:id/targets` | 可选 `state` 和分页 | 200 `{items:RollbackTarget[],total:number}` |

`targetIds` 显式指定同环境历史清单中的 1～256 个不同实例，顺序不影响幂等。幂等键长度为 8～128 字节，避免包含隐私信息。选定历史与当前 Git 受管内容的匹配规则见[回退规格](spec.md)。

联合回退限定 test 环境中的一台 Velocity、Paper 或 Folia，须传候选返回的 `historyDeliveryId`。普通配置回退不附此字段。服务端按历史批次核对并绑定原锁，拒绝客户端传入另一把锁。回退单批准后，关联的联合交付批次仍会等待单独的交付审批票。审批通过才可进入停启和写入流程。

## 返回字段与重试

- 联合交付的 `RollbackCandidate` 和 `RollbackOrder` 增加 `historyDeliveryId,jarLockId,jarLockDigest`。原批次与回退生成的交付批次使用不同编号。

- `RollbackCandidate` 含 `manifestId,revision,environment,sourceCommit,sourceTree,artifactLockId,digest,state,targetIds,createdAt,available`，不可用时可带 `unavailableReason`。可用性反映历史证据，申请时还要复核当前来源和目标。
- `RollbackOrder` 含 `id,sourceManifestId,targetManifestId,targetRevision,gitCommit,environment,targetIds,state,approvalState,createdBy,createdAt,updatedAt`。前序清单无法确定时 `sourceManifestId` 为 0。按进度返回 `replayManifestId,deliveryId,approvalRevision,approvalComment,approvedBy,approvedAt,cancelReason,failureCode`。历史目标清单、当前提交与新目标快照生成的重放清单和交付批次各有独立编号。
- `RollbackTarget` 含 `id,orderId,instanceId,state,reason,failureCode,updatedAt`。单据状态取 `draft|awaiting_approval|approved|running|paused|succeeded|failed|cancelled`。检查每个目标的 `reason`，`disk_written_pending_restart` 表示磁盘核对通过、仍待生效，`activated` 表示交付已有激活回执。
- `DELIVERY_NOT_STARTED` 表示批次已绑定但尚未启动。只有核实仍为待执行、全部目标均未开始并重新通过权限和清单检查，才可显式继续。遇到 `DELIVERY_INTERRUPTED` 或 `RECEIPT_UNCONFIRMED`，先人工核对原批次、目标和读回证据，`execute` 拒绝再次派发。
- `DELIVERY_APPROVAL_REQUIRED` 时继续处理原交付批次的审批。审批请求可能已批准但后续调度失败。超时、连接中断或 `DISPATCH_UNCONFIRMED` 时先查原单和关联批次，确认进度后再用原单核验，避免用新键重复发起。

错误体为 `{error:string,message?:string}`。400 `INVALID_REQUEST`，401 未登录，403 `FORBIDDEN`，404 `NOT_FOUND`，409 `ROLLBACK_CONFLICT`、`APPROVAL_STALE`、`TARGET_DRIFTED`、`IDEMPOTENCY_CONFLICT`、`INPUT_CHANGED` 或 `SOURCE_CHANGED`，422 `TARGET_VERSION_UNAVAILABLE`、`ARTIFACT_UNAVAILABLE` 或 `ROLLBACK_PATH_FORBIDDEN`。其余服务或依赖错误映射至 502，如 `SOURCE_UNAVAILABLE`、`INTERNAL_ERROR`。
