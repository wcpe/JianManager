# 版本号规范

> 适用于本仓库所有版本号出现的地方：tag、CHANGELOG、PRD 状态、构建产物、自更新/内嵌资产。见 ADR-114（取代 ADR-065）。

## 唯一真源是 Git tag，不是源码里的版本号

版本号**由 Git tag 派生**，源码不保存人工维护的版本号。`internal/version/version.go` 的 `var Version` 只是**构建期注入的占位**（默认 `0.0.0-dev`），构建/发布管线在 `go build` 时经 `-ldflags -X …version.Version=` 覆盖它。

派生实现只有一个：`scripts/release-metadata.mjs`（`--print-version` 供本地构建复用）。它把 `git describe --tags --long --match 'v[0-9]*'` 的一条输出直接翻译成版本：

| `git describe` 输出 | 当前提交处于 | 版本 |
|---|---|---|
| `v0.27.0-0-gabc1234` | 正是该 tag 的提交 | 裸 `0.27.0`（正式发布版） |
| `v0.26.0-42-gabc1234` | tag 之后的开发态 | `0.26.0-dev+gabc1234` |
| 无任何 tag | 仓库还没有版本 tag | 失败（不编造版本号） |

**为什么不再手写版本号**：源码里的版本号要靠人在每次发版后手改，漏改就是漂移。本仓已发生过两次（两次都是靠补一个「重开开发窗口」提交才修回）。tag 是版本唯一真源，让 tag 直接决定报告版本，就不存在「人手维护的另一份镜像」。

## 谁在什么时候做什么

不再有「开窗口」这个动作。发版只剩：

1. **合 PR 到 master**（常规开发，无需碰任何版本号）。
2. **打 tag**：`git tag -a vX.Y.Z -m "发布 vX.Y.Z"`，然后推送。
3. **等 `release.yml` 跑完**（构建 / 测试 / 四产物 smoke / Release）。

版本号由 `sdd-release-version` 在打 tag 前按 SemVer 定（有破坏性→MAJOR、有 `feat`→MINOR、其余→PATCH）；**决定版本级别的动作仍然存在，但它是「选一个 tag 号」这一次动作**，不再伴随任何源码改动或补提交。

## 数值形态与比较

- **正式发布版** 裸 `X.Y.Z`：仅存在于打了 tag `vX.Y.Z` 的那个提交上。
- **开发版** `X.Y.Z-dev+g<sha>`：两个 tag 之间的所有开发态提交（主干 master 常态）。
- `-dev` 与 `+g<sha>` 都是 SemVer 合法预发布/构建元数据，优先级自然正确：`0.26.0 < 0.27.0-dev < 0.27.0`。
- **自更新版本比较**：`normalizeVersionCore()` 剥离首个 `-` 后的后缀再比数字段，因此 `X.Y.Z-dev+g<sha>` 与已发布的 `vX.Y.Z` 判为同核；`versionDiffers()` 只判等不做序比较。**不得**对 `version.Version` 引入严格 `^\d+\.\d+\.\d+$` 校验（会误拒预发布号）。
- **占位值不参与升降级**：`version.Version == version.Placeholder`（`0.0.0-dev`，即构建期未注入版本）时 `versionIsUpgrade()` 一律返回 false。占位值在版本序上低于任何已发布版本，照常比较会让本地随手 `go build` 出来的二进制被告知「可升级到任意旧发布版」。

## 与既有规则的对齐

- **PRD**（`doc-evolution.md` / `prd-authoring.md`）：开发期间 FR 交付只标 `✅ 已交付`，**不带版本号**；`@vX.Y.Z` 由发版流程在打 tag 时统一补上（见下节）。
- **CHANGELOG**（`doc-evolution.md`）：`[Unreleased]` 段累积当前开发期的变更，段首不再预告版本号（段首写「本段为下一个正式版的归档区」）；发版时由 `sdd-release-version` 定稿为 `## X.Y.Z（YYYY-MM-DD）`。
- **快照发布**（`sdd-publish-snapshot`）：不加 tag 的构建直接消费派生版本（即 `X.Y.Z-dev+g<sha>`）；需要区分两次快照时由构建管线追加构建元数据，**不手工递增计数**。
- **内嵌 Worker 清单**（FR-278）：`make embed-worker --version $(VERSION)` 与 `version.Version` **同源同值**（都来自 `release-metadata.mjs`），资产解析的「精确字符串相等」匹配不受影响。
- **npm 包**（`packages/jm-npm`）：源 `package.json` 的版本号是占位值；发布时由 `build-npm-packages.js` 按派生版本写进暂存副本，并**拒绝发布非正式版本**（`-dev` 不得上 npm）。

## PRD 的 `✅ 已交付@vX.Y.Z` 怎么来

版本号在**打 tag 那一刻**才存在，所以开发期间无法预知它属于哪个版本。规则改为：

1. **开发期间**（PR 合入 master）：FR 状态标 `✅ 已交付`，**不带版本号**。
2. **发版时**（`sdd-release-version`）：把该次发布包含的 FR 统一补成 `✅ 已交付@vX.Y.Z`，`X.Y.Z` 即本次 tag 的版本号。

历史记录（既有 542 条 `@vX.Y.Z` 标记）不动——它们写下的版本号都对应已发布的 tag，是对的。

## 检查

- `node scripts/release-metadata.mjs --print-version` 必须能报出版本；报不出即为环境问题（浅克隆 / 无 tag），不是源码问题。
- `version.go` 里不应出现形如 `0.27.0-dev` 的人工目标版本号——那说明有人用手工方式改版本了。
- 发版门禁（`gate-merge.md`）核对：tag 名、CHANGELOG 版本段、PRD 的 `@vX.Y.Z` 三者对同一个 `X.Y.Z`。
- 发版前确认基线提交的远程 CI 结论为 `success`；本地测试结果不作为发版依据（见 `gate-merge.md` §发版红线）。
