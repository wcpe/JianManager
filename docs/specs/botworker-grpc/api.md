# Bot Worker 接口契约

[功能规格](spec.md) · [平台 HTTP 接口](../../API.md) · [本机协议](../../../proto/botworker.proto)

## 接入

Worker 使用 `bot_worker.binary` 指定的 Go mcbot。每个分片以自己的 `--worker-epoch-generation` 和 `--grpc-socket` 启动。传输只在本机有效。控制面的权限检查、Worker 的所有权和额定容量检查不变。

## 操作与结果

| 操作 | 语义 |
| --- | --- |
| StreamEvents | 首包包含 workerEpoch、代次、features 和容量。拨号超时仅限制建流。已建立的流随该分片进程存活，停机时取消。 |
| CreateBots / StopBots | 按请求顺序校验数量和 Bot ID。只有明确准入的配置才参与崩溃重放。按各 Bot 的代次分组停止，已准入但尚未上报状态的 Bot 也要收到停止回执。传输结果未知时保留原片供重试。连接中和已上线的 Bot 都占用容量，重复下发时只计一次。 |
| GetFleetSnapshot | 每个 bot 的会话、代次、摘要、序号、连接状态、血量、饥饿、坐标、维度、行为、当前步骤与最近错误。查询失败保留上次有效快照，成功返回空列表才清空缓存。 |
| SetBehavior / SendCommand | 单体操作返回 accepted 和 error，斜杠前缀选择命令。Fleet 行为由场景驱动。 |
| RunScript / StopScript | scriptId 关联进度，动作包括 chat、command、move、wait、log。停止后不再启动下一步。 |
| SignalActions | 按 signalId 逐条回应。校验 bot、会话、代次、尝试、步骤和关联令牌。分片归属未知时向各片投递，按 signalId 归并回执，优先保留已接受、其次保留无错误的跳过。按请求顺序逐项返回。 |
| ApplyCommandSchedules / ReleaseCommandSchedules / CancelCommandSchedules | 单个计划只下发到目标 Bot 所在分片，且须收到唯一匹配的 scheduleRunId。缺失、重复或错配的回执按结果未知处理。重复放行和取消保留幂等标记，终态经事件流逐条回传。 |

单体行为接口保留 `behavior` 并支持 `target` 和 `behaviorConfig`。follow 使用玩家名，patrol 和 guard 使用坐标点，custom 使用 steps，orchestrated 使用 phases。请求拒绝时保留原行为。计划或命令已发送仅表示客户端已提交，服务端效果需另行断言。

HTTP 单体、批量和 MCP 行为更新均在省略 `target` 时沿用每个 Bot 的原目标，传空字符串时清空。旧代理配置会被明确拒绝。

Worker 按事件来源分片检查进程代次。分片重启使旧订阅失效，重新订阅后其它片的有效事件仍可投递。节点容量仍报告各片最大代次，单个 Bot 的事件保留所属片的实际代次。

## Worker 脚本入口

`WorkerService.RunBotScript` 接收非空的 `script_id`、显式的 `bot_uuids` 和包含 1 至 1024 个步骤的 `steps_json` 数组。目标不得重复、缺失或由 Fleet 管理。步骤的 `duration` 单位为毫秒，动作与本机 `RunScript` 一致。

Worker 派发前检查整批目标，分片按序受理。某片拒绝后停止后续派发，并尝试撤回此前已受理分片上的同一脚本。已执行动作无法撤销。`success` 表示派发受理，运行进度由事件上报。

## 运行时维护

WorkerService.ManageMcbot 支持检查和更新。空请求只读，更新须携带服务端发布的版本和摘要。进程不接受客户端提供的地址、路径或参数。控制面接口与 MCP 见 [API 说明](../../API.md)。
