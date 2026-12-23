# Bot Worker 接口契约

[功能规格](spec.md) · [平台 HTTP 接口](../../API.md) · [本机协议](../../../proto/botworker.proto)

## 接入

Worker 的 `bot_worker.mode` 默认为 `node-ipc`。设置为 `grpc` 时需提供可执行文件 `bot_worker.binary`，重启后生效。每个分片以自己的 `--worker-epoch-generation` 和 `--grpc-socket` 启动。传输只在本机有效。控制面的权限检查、Worker 的所有权和额定容量检查不变。

## 操作与结果

| 操作 | 语义 |
| --- | --- |
| StreamEvents | 首包包含 workerEpoch、代次、features 和容量。后续心跳、状态与动作使用同一有序流。 |
| CreateBots / StopBots | 逐项 accepted、skipped、status 和错误。创建成功表示准入，connected 来自进服事件。 |
| GetFleetSnapshot | 每个 bot 的会话、代次、摘要、序号、连接状态、血量、饥饿、坐标、维度、行为、当前步骤与最近错误。 |
| SetBehavior / SendCommand | 单体操作返回 accepted 和 error，斜杠前缀选择命令。Fleet 行为由场景驱动。 |
| RunScript / StopScript | scriptId 关联进度，动作包括 chat、command、move、wait、log。停止后不再启动下一步。 |
| SignalActions | 按 signalId 逐条回应。校验 bot、会话、代次、尝试、步骤和关联令牌。 |
| ApplyCommandSchedules / ReleaseCommandSchedules / CancelCommandSchedules | 按 scheduleRunId 逐条回应，重复放行和取消返回已有结果。命令终态经事件流按 occurrence 回传。 |

单体行为接口保留 `behavior` 并支持 `target` 和 `behaviorConfig`。follow 使用玩家名，patrol 和 guard 使用坐标点，custom 使用 steps，orchestrated 使用 phases。请求拒绝时保留原行为。计划或命令已发送仅表示客户端已提交，服务端效果需另行断言。
