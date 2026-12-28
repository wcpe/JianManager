# 参与 JianManager

感谢你帮助改进 JianManager。提交前请阅读 [协作约定](CODE_OF_CONDUCT.md)。完整的环境、测试和分支规则见 [开发与贡献指南](docs/CONTRIBUTING.md)。

## 选择入口

| 你想做什么 | 从哪里开始 |
|---|---|
| 解决安装或使用问题 | [快速开始](docs/QUICKSTART.md)、[排障](docs/OPERATIONS.md) 和 [日志说明](docs/LOGS.md) |
| 报告缺陷、请求功能或咨询 | 先查 [已有 Issue](https://github.com/wcpe/JianManager/issues)，再选 [对应表单](https://github.com/wcpe/JianManager/issues/new/choose) |
| 修正文档 | 在源 Markdown 中修改，按 [文档站说明](website/README.md) 本地检查 |
| 提交代码 | 先读 [编码规范](docs/CONVENTIONS.md)、[需求](docs/PRD.md) 和相关 [架构决策](docs/adr/README.md) |
| 报告疑似漏洞 | 使用 [安全报告流程](SECURITY.md#4-漏洞报告)，不要在公开讨论中提供详情 |

## 第一次提交

1. 没有仓库写权限时先 Fork。以最新 `wcpe/JianManager` 的 `master` 为基线创建短分支，选用 `docs/`、`fix/` 或 `feature/` 等对应前缀。
2. 保持变更聚焦。缺陷修复要附复现和回归测试，大功能先讨论范围和验收条件。更新受影响的文档，把用户可见变化记入 [未发布段](CHANGELOG.md#unreleased)。
3. 运行与改动对应的检查。在 PR 中写明命令、结果和未覆盖的场景。提交前检查 `git diff --check` 和 `git diff --cached`，去掉凭据、真实地址、用户路径和玩家信息。
4. 使用中文 Conventional Commits，例如 `docs: 补充节点注册步骤`。向 `master` 发起 [PR](https://github.com/wcpe/JianManager/compare)，按 [模板](.github/PULL_REQUEST_TEMPLATE.md) 填写关联问题、验证结果和迁移影响，等待维护者审阅。
