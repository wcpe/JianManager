# JianManager 仓库工作指南

本文件适用于整个仓库。先核对当前分支、工作区改动以及任务范围。保留其他人未提交的文件，避免将本地配置、日志和构建产物带入提交。

## 开始工作

1. 先读 [贡献指南](docs/CONTRIBUTING.md)、[编码规范](docs/CONVENTIONS.md) 和 [项目规则](.claude/rules/README.md)。按任务选择 [需求登记](docs/PRD.md)、[架构](docs/ARCHITECTURE.md)、[API](docs/API.md)、[决策索引](docs/adr/README.md) 或 [详细规格](docs/specs/README.md)。
2. 核对 [架构不变量](.claude/rules/architecture-invariants.md) 和 [文档同步规则](.claude/rules/doc-sync.md)。新增功能先明确需求和验收条件，修复缺陷先复现。只改与任务直接相关的内容。
3. 以实际配置为准。Go 版本见 [go.mod](go.mod)，管理台使用根 [pnpm 工作区](pnpm-workspace.yaml)，文档站使用 [独立工作区](website/README.md)。发布版本由 Git 标签派生。

## 代码边界

| 位置 | 职责 |
|---|---|
| `apps/control-plane`、`internal/controlplane` | HTTP、WebSocket、授权、业务数据和调度。浏览器只连接面板，终端由面板中转 |
| `apps/worker`、`internal/worker` | 主动建立 gRPC 反向隧道，管理游戏进程、终端和节点文件。无隧道时不直拨节点，不直读面板业务库 |
| `proto/` | 节点及本机 Bot 协议。Worker 按需启动独立 Go mcbot，经本机 Unix socket 上的 gRPC 通信 |
| `apps/jm`、`apps/jmctl` | 远程运维 CLI 与本机应急控制台 |
| `apps/control-plane-web`、`apps/ui-museum`、`packages/` | React 管理台、组件展示和共享库。`packages/jm-npm` 为独立分发包 |
| `client-updater/` | 客户端更新器，使用该目录下的 Gradle Wrapper |
| `docs/`、`website/` | Markdown 手册与工程资料、静态站配置。用户操作按 [文档地图](docs/README.md) 写在 `docs/wiki/`，新增管理台路由同步 [页面索引](docs/wiki/pages.md)。不要复制手册或提交构建目录 |

## 验证与交付

- 按变更范围运行 Go 包测试、前端测试、`task lint`、`task test` 或 `task web:e2e`。站点改动在 `website/` 执行 `pnpm install --frozen-lockfile` 与 `pnpm check`。发布工作流契约可用 `node --test scripts/release-metadata.test.mjs` 校验。
- API 和架构说明原地更新。需求登记追加条目并推进状态，已接受的 ADR 保留正文，用新决策记录取代关系。用户可见变化只写入 `CHANGELOG.md` 的 Unreleased 段。
- 提交前复查差异与 [隐私要求](.claude/rules/git-privacy-and-merge.md)。示例使用保留地址和虚构数据，临时证据放 `.tmp/`。中文 Conventional Commits，禁止工具署名。
- 说明验证范围、结果与遗留风险。未经明确授权，不推送、合并、打标签或发布。面向 `master` 的文档 PR 只做检查，发布由主干工作流负责。
