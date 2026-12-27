# 功能规格：MCP 运维总览与权限治理（FR-600 / FR-601）

> 状态：开发中　·　关联 PRD：FR-600 / FR-601　·　分支：feature/mcp-ops-governance

## 1. 背景与目标

MCP 需要成为 JianManager 的机器运维入口：既能在权限范围内查询节点、实例、通知/告警和任务，也能在后续批次安全执行配置、上传、更新和生命周期操作。当前三个概览工具只识别 `assistant:<userId>`，普通 Agent Token 无法查询；同时 action、capability、审批、确认和输出敏感度的定义尚未完全收敛为一套可审计 catalog。

## 2. 本批范围

- FR-600：统一 Agent Token、OAuth 和助手委托的调用者 subject；按人类 RBAC 与持久化 Agent Token scope 的交集查询 `cluster_overview`、`list_tasks`、`list_alerts`，新增有界 `system_overview` 聚合。
- FR-601：冻结 MCP action/capability/resource/operation 的风险元数据投影，向 MCP 和助手工具目录提供风险级别、审批模式、输出分类、资源类型和所需 capability；补充 task/alert/system 能力映射与目录契约测试。
- 签发目录与表单完整展示可选的只读能力，保留现有默认选项与旧 Token 原有授权。OAuth 只读集合仅保留从用户权限合法派生的读取能力。验证从管理端签发到 MCP 发现与调用的全链路，每种能力独立验证允许、拒绝及两节点的数据范围。
- 开发模式本批只验证既有审批旁路接线：只跳过审批出票，不绕过认证、scope、capability、参数校验和危险操作精确确认。配置/文件/插件/密钥写面另立后续 FR。

## 3. 设计

- `AgentPrincipal.SubjectUserID()` 统一用户主体；Agent Token 从 token owner 注入 `ActAsUserID`，OAuth/助手沿用既有字段，保留历史 `assistant:<id>` 兼容解析。
- 概览服务使用 `OverviewAccess`：用户 RBAC 决定可见资源，持久化 Agent Token 的实例/节点 scope 进一步取交集；OAuth/助手不把 RBAC 派生 scope 再次误收窄。返回只包含聚合、固定摘要、状态和有界计数。
- action catalog 继续以 `AgentActionDescriptor` 为真源，保持 V1/V2 字段兼容；补充风险级别、审批模式、输出分类等派生元数据。MCP `ToolDef.Annotations` 和助手工具描述从同一 descriptor 投影，避免第三份手写权限信息。
- V2 目录中 `cluster_overview` 与 `system_overview` 要求 `system.read`，`list_tasks` 要求 `task.read`，`list_alerts` 要求 `alert.read`。仅有 `instance.read` 的 V2 Token 不能替代这些能力。任务和告警还需用户对应 RBAC，系统总览同时校验两项。V1 仍依据各 action 的 `V1Allowed` 判断。

## 4. 验收标准

- 普通 Agent Token 可以成功调用四个概览工具；不存在“必须把 token 名称改成 assistant:<id>”的隐式前提。
- 两个不同 scope 的 Token 在同一用户下只看到各自 scope 与 RBAC 交集；平台管理员 Token 也不因 scope 为空而回退到全量；节点 scope 的既有实例继承语义保持。
- 缺少 `task.read` / `alert.read` 的用户无法通过任务/告警概览；越权目标不泄露存在性；任务、告警、系统聚合有数量和输出上限。
- MCP 工具 annotations 与 action catalog 的 operation、风险级别、审批模式、输出分类、resource/capability 一致；工具名唯一、每个工具 action 有登记；已有 HTTP-only 和共享 action 例外有明确测试。
- V1 Token 不因新增 V2 capability 获得新权限；OAuth、助手委托和 Agent Token 的 subject 语义有单测；开发模式审批旁路保持原确认和 scope 约束。
- `go test` 覆盖 service、MCP、路由及现有审批契约；`go vet`、gofmt、隐私扫描和文档门禁通过。

## 5. 后续边界

- [FR-612 配置、文件、插件与密钥保护范围](fr-612-security.md)中的只读部分已接入实例字段白名单和常见凭据遮盖，具体范围以 [API](api.md) 为准。文本识别不是任意格式的秘密分类器，写入版本校验、插件、传输、密钥分权与生产审批须分别验收。
- 不开放任意 MCP tool、任意 JSON-RPC、任意节点文件路径或原始探针命令。
- 不改变生产环境审批策略；开发模式全量写/删放开必须在后续 FR 中按本批 catalog 和确认规则逐项接入。

## 6. 只读输出与审批、授权的联合复验（2026-12-21）

将只读输出、危险确认和总览授权三组改动在临时目录联合构建，使用两个独立进程运行控制面与工作节点。仅将测试构建的控制面 gRPC 监听限制为回环地址。两种模式各自使用新建的本地数据库、正常签发的实例限域凭据及一个未启动的测试实例。

- 两组均可调用四个总览工具，聚合值与实例状态和简报条数一致。实例详情未出现原始环境、工作目录或启动参数；配置与文本读取均遮盖合成敏感字段，保留普通字段。
- 配置和文本文件各写入、回滚一次。开发模式四次直执，零审批票。生产模式八次待审时文件与版本不变，重复申请复用原票；四次驳回均未写入，四次批准后执行成功。两组最终内容均与初值一致，测试进程正常退出。
- 本记录不代表线上部署、真实破坏性操作、插件部署、完整密钥治理或并发版本冲突已验收。
