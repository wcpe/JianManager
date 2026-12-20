# 功能规格：Bot Worker gRPC 原生契约

> 状态：草拟　·　关联 PRD：FR-410（拟新增）　·　分支：feature/botworker-grpc

## 1. 背景与目标

当前 Bot Worker 契约（ADR-006）锁定「Node.js 子进程 + stdin/stdout JSON 行协议」，这是 Mineflayer 时代的历史决策。随着 Go 原生 bot 实现（外部高性能压测引擎）出现，该契约暴露出三个结构性问题：

1. **传输赘肉**：Go bot 接入必须套一层 Node.js shim 纯透传进程，部署依赖 node 运行时却一行 node 逻辑都没有
2. **序列化浪费**：500 bot 规模的位置心跳/状态快照全走文本 JSON parse，CPU 热点是纯浪费
3. **契约松散**：JSON 字段缺失/多余静默吞没——configHash 未回显导致 CP 归真全部拒收、bot 假死 connecting 的事故排查跨两天，这类 bug 在类型化契约下编译期即不可能

ADR-006 原文已预见此路径：「gRPC 调度独立 Bot 微服务——过度工程化」的否决理由在 Go 原生 bot 实现真实存在、且 WorkerService 本身已是 gRPC 生态的当下不再成立。本规格将 Bot Worker 通信面升级为 protobuf/gRPC 一等契约，Node stdin/stdout 路径保留双轨直至 Mineflayer 退役。

属于 P2 阶段（压测执行面效率与可演进性）。

## 2. 需求（要什么）

- Worker 可直接 spawn 二进制 bot-worker（无 node 依赖），经 unix domain socket 建立 gRPC 通道
- 契约覆盖现有 IPC 全命令面与全事件面（逐条映射，不漏语义）：create-bots/stop-bots/signal-actions/get-fleet-snapshot/set-behavior/send-command/run-script/stop-script/command-schedule 三件套；worker-ready/heartbeat/bot-state/batch-result/bot-event/action-event/bot-error/script-progress 等
- configHash、worker epoch/generation、eventSeq、sessionId 等收敛关键字段成为类型化必填语义，缺失即编译/解码显式失败而非静默丢事件
- 双轨并存：worker 配置选择 node-ipc（现状，默认）或 grpc 模式，两路径汇入同一 fleet 收敛机制（mergeBotState/normalize/dedup/ownership 语义零改动）
- 幂等、幂等键、capacityGeneration、connectNotBefore、scenario 信封等既有语义在 gRPC 面逐字保留
- mcbot（外部 Go bot 引擎）作为 gRPC 契约参考实现接入并真机压测验证

范围内：传输层与契约类型化、worker spawner 双轨、mcbot gRPC 服务模式、真机对照压测。
不做（范围外）：scenario 编排执行引擎本身（wait_spawn/roam_in_area/barrier 等动作语义在 bot 实现侧的补全是独立规格）；Mineflayer Node 路径的删除（退役是后续独立决策）；跨节点 bot-worker 部署（bot-worker 仍与 worker 同机）。

## 3. 设计（怎么做）

架构决策另写 ADR-115（取代 ADR-006 的传输层部分，ADR-006 标记已被取代；Mineflayer 生态价值判断不变，变的是传输与进程形态约束）。要点：

### 3.1 进程与通道形态

- Worker `exec.Command` 直接 spawn bot-worker 二进制，参数 `--grpc-socket=<path>`
- unix domain socket，路径由 worker 在其数据目录生成（每 child generation 唯一），bot-worker 为 gRPC 服务端，worker 为客户端——连接方向与 stdin/stdout 的控制流向一致（worker 主动）
- worker 带退避重试连接直至就绪超时（替代原 worker-ready 等待语义）；worker-ready 仍作为事件流首事件承载 features/maxBots/epoch 握手语义
- 子进程生命周期管理（generation 绑定、退出清理、不健康隔离）完全复用现有 manager 机制，仅传输层替换

### 3.2 服务形态（proto/botworker.proto）

```
service BotWorkerService {
  rpc StreamEvents(StreamEventsRequest) returns (stream BotWorkerEvent);
  rpc CreateBots(CreateBotsRequest) returns (CreateBotsResponse);
  rpc StopBots(StopBotsRequest) returns (StopBotsResponse);
  rpc SignalActions(SignalActionsRequest) returns (SignalActionsResponse);
  rpc GetFleetSnapshot(GetFleetSnapshotRequest) returns (GetFleetSnapshotResponse);
  rpc SetBehavior(SetBehaviorRequest) returns (SetBehaviorResponse);
  rpc SendCommand(SendCommandRequest) returns (SendCommandResponse);
  rpc ApplyCommandSchedules(...) / ReleaseCommandSchedules(...) / CancelCommandSchedules(...);
  rpc RunScript(...) / StopScript(...);
}
```

关键设计：

- **命令回执 unary 化**：现有 JSON 面「写 stdin 不代表 accepted、必须等 batch-result 异步回执 + pending map + 超时清理」的整套机制，在 gRPC 下由 unary 响应天然承担——类型化逐项 accepted/skipped/error 直接作为返回值，pending map/迟到回执清理逻辑整层删除
- **unary 响应只代表 admission**：CreateBots 响应仅表达准入裁决（accepted/skipped/error），不代表连接结果——连接异步进行，状态迁移仍只经事件流上报（与现语义逐字一致，禁止实现成同步等待 connected）
- **事件单流保序**：bot-state/bot-event/action-event/bot-error/worker-ready/heartbeat/script-progress/command-schedule-result（occurrence 终态）走 StreamEvents 单 server-stream，eventSeq 单调语义不变；batch-result/signal-result/fleet-snapshot-result 不再是事件（已被 unary 响应取代）
- **通道建立顺序（消竞态）**：worker 必须先建立 StreamEvents 并收到 worker-ready，才允许下发任何 unary 命令——unary 与 stream 是独立 gRPC 通道，颠倒顺序会丢失早期迁移事件；worker-ready 本身即就绪握手，语义与现轨道一致
- **流断连语义（新态显式化）**：JSON 管道世界流断=进程死，gRPC 世界流可独立断开。规定：**StreamEvents 断开即视为 child 不健康，worker 按现有退出清理路径隔离并重启 child**——不引入 replay/增量重连机制，与现语义对齐，杜绝双轨语义分叉
- **背压**：worker 消费慢时 gRPC 流控会在 bot-worker 侧积压。bot-worker 事件发送必须有界队列+溢出丢弃并累计 droppedEvents（heartbeat 上报），状态收敛不依赖逐事件到达（baseline 重建兜底），与参考实现语义一致
- **幂等重试显式化**：unary deadline 超时后 worker 的重试是显式调用决策，idempotencyKey 随请求消息携带（继承现语义），bot-worker 侧幂等键去重逻辑不变
- **未实现能力显式化**：bot 实现侧缺失的能力（如 mcbot 当前无场景编排）返回 UNIMPLEMENTED——能力缺口从「静默 bot-error」升级为类型化显式信号
- **类型化极致**：bot status、action 终态错误码（CONNECT_TIMEOUT 等冻结清单）、事件类别全部用 proto enum，摒弃 stringly-typed；eventSeq/时间戳用 fixed64/int64 unix millis
- BotStateSnapshot/BotAssignment/ActionEvent 等消息字段逐一对齐现有 JSON 契约全部字段（含 configHash/scenario/cohortKey/resumeStepId/connectNotBeforeUnixMs/correlationSeed 全套）
- scenario 信封等内嵌 JSON 负载保持 string/bytes 透传（CP 单点解析原则不变，worker/bot-worker 不解析）
- **stdout/stderr 解放**：二进制直连后子进程 stdout/stderr 不再是协议通道——bot-worker 可自由输出运行日志，worker 捕获进 child 日志（node-ipc 世界 stdout 被协议独占、日志残疾的顽疾随之消除）

### 3.3 Worker 双轨

- `bot_worker.mode: node-ipc（默认）| grpc` + `bot_worker.binary`（grpc 模式二进制路径）
- 两轨产出统一的内存事件模型汇入现有 fleet 收敛（merge/dedup/ownership/快照基线零改动），gRPC 事件在入 manager 前转换为同一 BotWorkerEvent 结构——收敛机制不感知传输差异
- gRPC 轨 worker-ready 握手校验（fleet-v1 feature 门槛等）与现存逻辑一致

### 3.4 proto 单一真源与跨仓消费

- proto/botworker.proto 唯一真源在 JianManager 仓，protoc 生成**独立 go package `botworkerpb`**（与 workerpb 并列，不混入 WorkerService 面）
- mcbot 仓以 Go module 方式直接依赖公开仓生成包 `github.com/wcpe/JianManager/proto/botworkerpb`（pin 版本/tag）——单一真源零漂移，废弃 vendored 拷贝方案；module graph pruning 下只传递 grpc+protobuf 依赖，不拖入 JianManager 业务依赖
- unix socket 安全：同机同用户通信，socket 文件落在 worker 所有的 0700 目录即足够，不引入 TLS/鉴权层

### 3.5 模块改动面

- `proto/botworker.proto` 新增；`internal/worker/bot/` 新增 grpc transport（spawner/dialer/event converter），manager 机制复用；`internal/worker/grpc/` fleet 面零改动；worker config 加性新增
- mcbot 仓：`--grpc-socket` 服务模式，复用现有 bot 生命周期实现，传输层替换

## 4. 任务拆分

- [ ] ADR-115 撰写 + ADR-006 标记取代 + PRD FR-410 登记
- [ ] proto/botworker.proto 契约全量定义（命令/事件/消息逐字段对齐现有契约）
- [ ] worker grpc transport：spawner/dialer/event 转换/双轨配置
- [ ] worker 侧单元测试：事件转换、unary 回执映射、epoch/generation 绑定、退出清理
- [ ] mcbot gRPC 服务模式：vendored proto + 服务实现（生命周期/快照/send-command；编排面 UNIMPLEMENTED）
- [ ] 真机对照压测：同规模 100 bot 同服务器，node-ipc shim 轨 vs grpc 轨的 RSS/CPU/收敛正确性
- [ ] 文档同步：PRD 状态、ARCHITECTURE（6.4 节重写为双轨真貌）、API、CHANGELOG

## 5. 验收标准

- proto 契约覆盖现有 IPC 全部命令与事件语义（逐条映射表核查无遗漏）
- worker 双轨单测全绿：gRPC 事件转换后与原 JSON 事件在同一收敛机制下行为一致（含 configHash/epoch/eventSeq 门槛）
- unary 回执路径删除 pending map 后，accepted/skipped/error 逐项语义与超时语义不弱化（gRPC deadline 天然承担）
- **真机验收（显式项）**：grpc 轨 100 bot 压测会话全链路（preflight→start→收敛 connected→stop）CP 侧表现与 node-ipc 轨一致；同规模对照给出 RSS/CPU 量化差
- 100 bot 真机压测需用户确认通过

## 6. 风险 / 待定

- StreamEvents 单流与 unary 命令并发下的事件顺序语义：bot-state 迁移事件与 CreateBots 响应的相对顺序不作跨通道保证（与现 JSON 面一致——batch-result 与 bot-state 本就无序），依赖 eventSeq+generation 收敛而非到达序，风险低
- unix socket 路径长度限制（~108 字节）：worker 数据目录深层嵌套时回落 os.TempDir 下短路径目录（0700），实现期定案
- ~~mcbot vendored proto 漂移~~（已改为 Go module 依赖单一真源，风险消除；残余项：JianManager 未发 tag 期间 mcbot 只能 pin 伪版本 commit hash，发版节奏需协调）
- 场景编排 UNIMPLEMENTED 期间，grpc 轨跑编排场景会得到显式失败而非 node 轨的完整执行——双轨并存期编排场景仍走 node 轨，属于已知分工而非缺陷
- 流断连即重启策略在 bot-worker 长时间无事件（全 idle）时依赖 gRPC keepalive 探活维持流，worker 侧需配置 client keepalive 参数防止中间设备静默断连后长时间无感知，实现期定参数
