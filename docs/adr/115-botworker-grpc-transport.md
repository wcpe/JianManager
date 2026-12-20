# ADR-115: Bot Worker gRPC 传输契约（双轨迁移）

- 状态：accepted
- 日期：2026-12-20
- 取代：ADR-006 的传输层部分（Node.js 子进程 + stdin/stdout JSON IPC 不再是唯一形态；进程隔离模型保留）
- 规格：docs/specs/botworker-grpc/spec.md

## 背景

ADR-006 冻结的 stdin/stdout JSON 行协议是 mineflayer 时代遗产：无类型安全（configHash 类静默丢事件事故）、文本序列化 CPU 浪费、写管道不代表 accepted 需 pending map 超时清理兜底、能力缺口只能借 bot-error 隐晦表达。Node shim 纯透传死重携带整个 node 运行时进依赖链。

## 决策

新增 gRPC 轨与 node-ipc 轨双轨并存，`bot_worker.mode` 配置选择（默认 node-ipc）：

1. Worker 直接 spawn bot 二进制（无 node 依赖），经 unix domain socket 建立 gRPC 通道——bot-worker 为服务端、worker 为客户端，连接方向与控制流向一致。
2. 契约为 proto/botworker.proto 的 BotWorkerService：11 个命令 unary RPC + 单 server-stream 事件。unary 响应即 admission 回执（不代表连接结果）；requestId 关联机制废弃——unary 调用本身即关联。
3. configHash、worker epoch/generation、eventSeq 等收敛关键字段为类型化必填语义；状态/错误码用 proto enum。
4. StreamEvents 必须先建立并收到 worker-ready 再发命令；流断开即 child 不健康，按既有退出路径重启——双轨语义不分叉。
5. 背压有界队列+droppedEvents 计数；幂等 idempotencyKey 随请求；未实现能力显式 UNIMPLEMENTED。
6. 两轨汇入同一 fleet 收敛机制（mergeBotState/normalize/dedup/ownership 零改动）。
7. stdout/stderr 解放为纯日志通道（grpc 轨不再是协议通道）。
8. proto 消费经 Go module 依赖单一真源，mcbot 为参考实现。

## 后果

- 正：类型化契约使静默丢事件在编译期不可能；pending map 回执层可随迁移退役；node 依赖可选化；序列化开销降一个量级。
- 负：双轨并存期维护面增加；node 轨在 mineflayer 退役前保留。
- 绑定实施顺序：先建流收 worker-ready 再发命令，禁止把 CreateBots 实现成同步等待连接结果。
