# JianManager 开发指引

@AGENTS.md

[AGENTS.md](AGENTS.md) 是共用的仓库入口，包含进程边界、目录、验证命令和交付要求。若客户端不支持导入，请先打开该文件。

## 按任务选择流程

阅读 [项目规则](.claude/rules/README.md) 和 [开发生命周期](docs/LIFECYCLE.md)。本仓按规格驱动开发，工作流可用时按下表选择。没有对应命令时，按同一份规则执行并记录验证结果。

| 任务 | 工作流 | 交付依据 |
|---|---|---|
| 新功能 | `/sdd-develop-feature` | 需求、规格中的验收条件和测试 |
| 缺陷或紧急修复 | `/sdd-fix-bug`、`/sdd-hotfix` | 复现、最小修复和回归结果 |
| 重构 | `/sdd-refactor-code` | 行为不变，必要时补充决策 |
| 文档 | `/sdd-update-docs` | [文档演进方式](.claude/rules/doc-evolution.md) 与 [站点构建](website/README.md) |
| 发版 | `/sdd-release-version` | 明确授权、主干验证和 [版本规则](.claude/rules/versioning.md) |

多次会话继续同一任务时，先核对 Git 状态和未完成的验收条件。不要将历史计划、旧分支状态或模拟环境结果当作已发布能力。
