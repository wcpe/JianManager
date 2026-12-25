# ADR-120 仅使用 Go mcbot 作为本机 Bot Worker

- 状态为 accepted，日期为 2026-12-25。
- 关联 FR-613。取代 [ADR-006](006-bot-nodejs-subprocess.md) 和 [ADR-072](072-managed-node-package-root.md)，保留 Worker 对子进程的所有权。

## 决策

Worker 直接启动 `bot_worker.binary` 指定的 Go mcbot。子进程以本地 Unix 域套接字服务 Worker，先建立事件流并收取就绪消息，再接受命令。流断开时本代停止接单，沿用子进程退出恢复。套接字按进程、分片和代次隔离，仅限同机使用。

保留原有的 Fleet 归属、准入、容量和事件收敛规则。控制面只与 Worker 通信。Bot Worker 无权访问平台数据库、控制面 RPC 或节点间通道。协议定义在 `proto/botworker.proto`，由生成的 Go 类型供两个项目共享。命令回执、登录结果、客户端动作和服务端业务效果分别记录。

## 取舍

原生引擎消除了 Node 转发进程，同时增加本机套接字生命周期和接口兼容成本。启用 Bot 前需要在执行节点部署兼容的 mcbot。未配置二进制时，Bot 请求返回不可用，不回退到旧引擎，也不影响其他节点功能。

不再内嵌或下发 JavaScript 归档，节点不再安装 Node.js 或管理全局包。前端构建与 `jm` 客户端的 npm 分发不属于 Worker 运行时。
