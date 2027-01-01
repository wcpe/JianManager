# 架构决策记录（ADR）

记录本项目的重大架构决策：背景、决策、理由、后果与被否的备选。每条决策一个文件，便于后来者理解「为什么是这样」。文件名 `NNN-标题.md`，编号 = 目录内现有最大编号 + 1，**永不复用、不补洞**。

> **唯一例外（2026-11-19）**：[ADR-046](046-business-action-authorization.md) 回填了 2026-06-28 因同批规划中途撤销而空出的历史空号。该号经全分支与全部历史提交核实从未存在、从未被引用，使用系用户逐条裁定。**因此 046 的编号小于其实际决策时间（晚于 ADR-110），排序请以日期为准。**除本例外，其他空号仍不得回填。

## 生命周期（不可变 + 取代）

- ADR 一旦「accepted」即**不可变**：不编辑旧 ADR 的决策正文——它是决策史，只增不删。
- 决策变了 → 写一条**新 ADR 取代旧的**：新 ADR 背景里写「取代 ADR-NNN」；旧 ADR 只把状态行改为「superseded-by ADR-MMM」并加链接，正文一字不动；同步修改受影响的 `ARCHITECTURE.md` 与 `.claude/rules/`（尤其 `architecture-invariants.md`、`decision-alignment.md` 的关键决策表）。
- **何时写**：引入新技术、采用或推翻一个架构模式、有长期影响且有争议的取舍。日常变更归 PRD 状态列 + CHANGELOG，**不写 ADR**——增长过快是滥写信号。

## 导航（别慌通读）

理解系统现状看 [`../ARCHITECTURE.md`](../ARCHITECTURE.md)（永远是当前真貌的综合），ADR 只在追问「当初为什么」时按需翻；**当前架构 = 未被取代的活跃集**，被取代的归档不打扰。当前生效的关键决策速查表见 [`.claude/rules/decision-alignment.md`](../../.claude/rules/decision-alignment.md)。

当前 Bot Worker 由节点按需启动 Go mcbot，见 [ADR-120](120-native-bot-worker.md)。

## 索引（最近新增）

- [ADR-126](126-cli-distribution.md) 独立 CLI、npm 可信发布与容器发行（FR-627，提议）

- [ADR-124](124-plugin-configuration.md) 插件配置的继承和节点写入范围（FR-592，提议）
- [ADR-123](123-jmctl-local-management.md) jmctl 本机安装、系统服务与节点停机检查（提议，部分修订 ADR-041）
- [ADR-125](125-guarded-daemon-stop.md) 受控停服使用独立的节点动作（提议）
- [ADR-122](122-daemon-memory-admission.md) Linux 实例启动预算、限额生效确认与 OOM 取证（提议）
- [ADR-121](121-documentation-site.md) 用户文档、中文搜索与 Pages 发布（提议）
- [ADR-120](120-native-bot-worker.md) 原生 Bot Worker、本机 gRPC 与编排回执
- [ADR-119](119-world-backup.md) 世界与插件持久数据独立加密备份（停写、restic、专用仓库、保留与可信传输）
- [ADR-118](118-server-artifact-catalog.md) 服务端核心与插件制品版本目录（内容寻址、逻辑版本身份、摘要冲突与引用保护）
- [ADR-117](117-github-config-source.md) 控制面只读观测 GitHub 配置源（仓库/分支提交观测、轮询与签名通知、失败保留与修订 CAS）
- [ADR-116](116-trusted-grpc-transport.md) Worker 反向隧道的可信 gRPC 传输（TLS、可信私网、敏感 RPC fail-closed）
- [ADR-115](115-motion-system-and-magicui.md) 动效体系与 Magic UI 源码集成（源码集成 effects、统一 motion token、reduced-motion 降级）
- [ADR-114](114-version-derived-from-git-tag.md) 版本号由 Git tag 派生，源码不保存人工维护的版本号（**取代 ADR-065**：改为 `git describe` 派生，去掉「重开开发窗口」的人工 bump；沿用 ADR-108 的 metadata 单点消费）
- [ADR-046](046-business-action-authorization.md) 业务动作权限由控制面策略判定（**历史空号回填，编号破例**：决策时间 2026-11-18，晚于 110；部分取代 ADR-029 中由客户端声明 `write` 决定权限与审计的约定；内置动作按能力目录推导风险，第三方动作须在启动 YAML 逐条登记，默认空；未登记一律不派发，与 ADR-106 的业务语义边界一致）
- [ADR-113](113-file-read-capability-separation.md) 文件内容读取能力独立于实例元数据读取（新增 `file.read` 能力，收紧 MCP/OAuth/助手与面板一致的文件权限边界）
- [ADR-112](112-user-token-separation.md) 用户令牌与 Agent Token 的凭证分离（`jmut_` 人类凭证 vs `jmat_` 机器凭证；权限取交集；device flow + keyring；FR-560～566）
- [ADR-111](111-agent-knowledge-and-risk-annotation.md) Agent 运维知识双通道分发与工具风险标注（skill 走 GitHub + CP 静态路由；MCP 工具按 catalog 派生 destructiveHint；FR-566）
- [ADR-110](110-native-instance-log-tail-stream.md) 实例 VL 原生尾流经反向隧道与认证 HTTP SSE 桥接（兼容新增 `LogTailLive`；有界队列、权限复核、取消与有限回放；节点/平台仍读文件）
- [ADR-109](109-instance-logs-advanced-query-boundary.md) 实例高级查询使用 filter-only 表达式与独立授权 selector（两输入入口共用语法边界、整请求预算与 Query View，草稿和已应用 scope 分离）
- [ADR-108](108-release-version-provenance-and-smoke.md) 发布版本溯源、Bot 内嵌与原生烟测（**原 ADR-074，2026-11-09 改号**——与 Bot 分布式压测调度的 ADR-074 重号，按「改引用面小的一方」处置；修订 ADR-036，部分被 ADR-083 取代）
- [ADR-107](107-business-event-cursor-ledger.md) 业务事件位点账本——不落 payload 的可恢复投递（**精化 ADR-106 边界而非突破**：位点是传输元数据、payload 才是业务数据；新增 `business_event_cursors` 表与 `GET /business/cursor`，只存/只返位点，差集由业务台计算）
- [ADR-106](106-business-capability-retirement.md) 业务能力退役（JM 不持有任何业务语义与业务数据表，只保留纯透传通道）
- [ADR-105](105-ai-assistant-in-go-cp.md) AI 助手内置在 Go Control Plane（FR-514～520 的根决策：纯 Go 进程内实现、人类 JWT 与 jmat Token 两条授权链、写入逐调用确认、外部 MCP 仅远程 Streamable HTTP；**不改动 `/api/v1/mcp` 契约**）
- [ADR-104](104-danger-gate-self-judged.md) 危险操作的角色门禁由 DangerConfirm 自行判定（**修订 ADR-103** 保留的 a+b 范式中的门禁归属一环：删除 `allowed` prop，漏配即静默空转的失效模式随之消失）
- [ADR-103](103-business-views-return-to-app.md) 业务视图与业务契约退回应用，组件库回归设计系统（收起「业务组件并入包」的归属决策；a+b 双范式作为组件写法保留，包内只留设计系统）
- [ADR-102](102-log-partition-catalog-from-victorialogs.md) 日志分区目录以 VictoriaLogs 为事实来源（FR-477 配套；删除自维护分区映射，改为以 VL 为唯一事实源）
- [ADR-101](101-manual-gap-abandonment-with-audit-trail.md) 永久空洞只许人工裁定放弃且必须留痕（结构化凭据 + 操作人闸 + 回收链带上界放行；FR-474 配套）
- [ADR-100](100-archive-generation-ownership-enforcement.md) 归档代次归属必须有执行体（禁止"假设当前代次"；FR-474/475 配套）
- [ADR-099](099-log-cost-governance-and-invariant-r.md) 日志成本治理与不变量 R（采样折叠/默认不丢/单位成本结论；FR-501 配套）
- [ADR-098](098-log-retention-tiering-and-archive.md) 日志保留、分层与归档（热 90 天分级/冷 730 天统一/删前归档；FR-501 + FR-477/478 配套）
- [ADR-097](097-daemon-cgroup-isolation.md) daemon 子树脱离 Worker 单元 cgroup（`KillMode=process` 硬约束：重启 Worker 不得杀死运行中的服务器；FR-500，补强 ADR-003/ADR-093）
- [ADR-096](096-mcp-stateless-endpoint.md) MCP 端点在 Streamable HTTP 路径上无状态化（FR-489，部分取代 ADR-077 的会话运维模型、修订 ADR-080 决策 6 的论证）
- [ADR-093](093-process-lifecycle-resilience.md) 进程生命周期韧性与孤儿治理（FR-455/456/459：防误杀、孤儿周期兜底、状态真源收敛、重推多源化）
- [ADR-092](092-config-surface-and-direct-probe.md) 实例配置源明面化与 MC 直探能力（FR-446/447/451：SLP+Query 直探、配置项内联/文件引用二态）
- [ADR-091](091-instance-capability-profile.md) 实例能力画像与多形态详情界面（FR-445/448/449/450/452/453：(type,role) 声明式画像驱动 Tab 显隐）
- [ADR-090](090-binary-provision-and-beacon-sync.md) 通用二进制搭建与 Beacon 可选协同（FR-441~444）
- [ADR-089](089-configurable-permission-tree-and-six-domain-nav.md) 可配置权限树与六域导航 IA（FR-431/432）
- [ADR-088](088-client-dist-ia-merge-ops-page.md) 客户端分发信息架构合并（FR-430）
- [ADR-095](095-canonical-event-store-on-disk.md) canonical 事件体的落盘 compact 存储（FR-484，细化 ADR-094/FR-473 §4.3/§5.3 的存储介质）
- [ADR-094](094-worker-log-local-data-plane.md) Worker 日志本地数据面与 Control Plane 联邦查询（FR-473～484，**accepted**）

- [ADR-087](087-console-immersive-visible-controls.md) 沉浸控制台采用可见控制优先的工作台（取代未入库的 tmux 前缀键提案）
- [ADR-085](085-local-serverprobe-upload-source.md) ServerProbe 本地上传来源（FR-411，修订 ADR-083 来源范围）
- [ADR-078](078-explorer-cross-window-clipboard-dnd.md) 资源管理器跨窗剪贴板与拖放总线（FR-377）
- [ADR-079](079-instance-reverse-reconcile.md) CP↔Worker 实例反向对账（FR-326：无主运行时宽限+默认不自动杀）
- [ADR-075](075-bot-command-orchestration.md) Bot 命令编排与动作成功边界（仅取代 ADR-074 的业务成功真源部分）
- [ADR-074](074-bot-distributed-load.md) Bot 目标实例与执行节点解耦，采用 Control Plane 分布式调度（FR-351～357，部分修订 ADR-006）
- [ADR-073](073-artifact-external-object-storage.md) 制品库外置对象存储与 302 预签名分发（FR-347，修订 ADR-011 存储节）

[ADR-127 运维待办与个人阅读状态](127-operations-inbox.md)（待评审）
