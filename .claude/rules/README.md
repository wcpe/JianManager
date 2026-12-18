# Rules 索引

> `.claude/rules/` 目录下的所有规则文件，在 Claude Code 会话中自动加载为行为约束。

## 阶段门禁

| 文件 | 用途 |
|---|---|
| [gate-prd.md](gate-prd.md) | PRD → SDD 阶段门禁 |
| [prd-authoring.md](prd-authoring.md) | PRD 书写规范：一行 FR 只写「要做什么」，其余归 spec（含表格硬约束、编号管理、退化自查脚本） |
| [gate-sdd.md](gate-sdd.md) | SDD → Feature 开发门禁 |
| [gate-api.md](gate-api.md) | API Spec → 编码门禁 |
| [gate-merge.md](gate-merge.md) | 合并/发版门禁（含红线：基线 CI 未全绿禁止创建发版 commit 与 tag；长临界区审计清单；部署后复验） |

## 持续规则

| 文件 | 用途 |
|---|---|
| [architecture-invariants.md](architecture-invariants.md) | 架构不变量，任何代码变更都不得违反 |
| [branch-only-records.md](branch-only-records.md) | 主线外（未合入 master）的 FR/ADR 可直接删除，不回填空号；已合入的走 doc-evolution.md 的保留规则 |
| [comments.md](comments.md) | 注释规范 |
| [code-format.md](code-format.md) | Go 源码格式（gofmt 零不合规；注释重排属正常排版） |
| [config-files.md](config-files.md) | 配置文件格式和命名规范 |
| [decision-alignment.md](decision-alignment.md) | 代码必须和 ADR 决策一致 |
| [doc-sync.md](doc-sync.md) | 代码变更时文档必须同步更新 |
| [doc-evolution.md](doc-evolution.md) | 文档演进方式（增量/原地/追加） |
| [docs-registry.md](docs-registry.md) | **docs/ 只放已登记的文档**：禁止自建子目录（如 `_evidence`）；验收记录归并入对应 spec，不另设证据库 |
| [git-commit.md](git-commit.md) | Git 提交 / 分支 / 合并规范（单主干 master，默认禁直推，合并方式一律 squash merge，见 [git-privacy-and-merge.md](git-privacy-and-merge.md)） |
| [no-ref-in-code.md](no-ref-in-code.md) | 代码 / 文件名 / 注释 / 标识符禁止出现 FR 与 ADR 编号；代码写理由本身（存量豁免，门禁只扫 diff 新增行） |
| [no-hash-in-docs.md](no-hash-in-docs.md) | 文档禁止写 git commit hash——squash merge 后必然悬空；改用「提交标题 + 日期」定位 |
| [scope-discipline.md](scope-discipline.md) | 范围纪律，不做 spec 之外的事 |
| [static-analysis.md](static-analysis.md) | 静态分析和 lint 规范 |
| [testing-and-quality.md](testing-and-quality.md) | 测试和质量要求（含状态 / 迁移类变更必须验「迁移 → 首启 → 停 → 二启 → 三启」+ 脏环境） |
| [ui-modals.md](ui-modals.md) | 模态框纪律：禁内联展开表单，强制内容自适应模态 |
| [versioning.md](versioning.md) | 版本号规范：版本由 Git tag 派生（`X.Y.Z-dev+g<sha>`），源码不存版本号（见 ADR-114） |
