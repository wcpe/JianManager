# 贡献指南

> 本项目采用 SDD（规格驱动开发）治理：代码与文档在**同一次变更**里一起改，规则固化在 [`.claude/rules/`](../.claude/rules/)（AI 会话自动加载，人类贡献者同样适用）。本文是入口与导航，**各主题的权威定义在被引用的文档里，此处不重复**。

## 1. 开发环境

- Go **1.26.2** · Node.js **22**（Bot Worker 与受管节点运行时最低 `22.13.0`）· pnpm（经 `corepack enable` 激活）· [go-task](https://taskfile.dev)
- 发布 workflow 固定使用 Go 1.26.2 / Node.js 22 / JDK21；本地发版构建除上述工具外还需满足探针与客户端更新器的 Java 构建条件。

```bash
go install github.com/go-task/task/v3/cmd/task@latest
task            # 列出全部任务
task dev:cp     # 起 Control Plane（--dev 反代前端 dev server）
task dev:web    # 前端 Vite dev server
task dev:mock   # 前端 mock 模式（MSW 假后端，无需真后端）
task test       # Go + 前端全部测试
task lint       # go vet + tsc + eslint
task web:e2e    # Playwright 真浏览器整站 E2E
task dist       # 前端 + Bot Worker + 全部内嵌资产 + 四个发布二进制
```

### E2E 前置：清掉 `DISPLAY`（SSH / X11 转发环境）

**经 SSH 进入、且 shell 带有 `DISPLAY`（如 `DISPLAY=localhost:11.0`，即 X11 转发）时，必须先取消它再跑 Playwright，否则每个 `click()` 都会超时。**

```bash
env -u DISPLAY pnpm --filter control-plane-web e2e   # 等价 task web:e2e
```

原因：此类 `DISPLAY` 会让 Chromium 的 `requestAnimationFrame` **完全不触发**（实测空白页 1.5s 内 0 次回调；`setTimeout` 正常）。Playwright 的点击前要做「稳定性」检查——要求元素连续两帧几何不变——rAF 停摆使该检查永不满足，于是所有点击都会以 `waiting for element to be visible, enabled and stable` 超时。症状具有强误导性：

- 失败点几乎全部落在 `login()` 的第一步（登录按钮点击），看起来像认证或页面缺陷；
- 元素实际**位置静止、可见、未被禁用、无遮挡、无动画**，`fill()` 也能正常工作——唯独 `click()` 失败；
- 与产品代码无关，`git bisect` / 回滚版本都无效。

判定与自查：

```bash
echo "${DISPLAY:-<未设置>}"     # 有值且形如 localhost:N → 需 unset
```

```js
// 在任意页面执行：返回 0 即命中该陷阱
await page.evaluate(() => new Promise((res) => {
  let n = 0
  requestAnimationFrame(() => { n++ })
  setTimeout(() => res(n), 1000)
}))
```

CI 的 runner 不带 `DISPLAY`，因此**该问题只在本地出现，CI 恒为绿**——本地红而 CI 绿时优先按此自查。

## 2. 分支与流程

本仓采用**单主干 GitHub Flow**：主干唯一为 `master`，始终可发布。

- **默认禁止直推主干**：会改变行为、接口、数据结构、配置语义或部署形态的变更，一律经 PR 合入；仅普通文档、发版提交、无行为变更的杂项可直接推送（判定见 [`.claude/rules/git-commit.md`](../.claude/rules/git-commit.md) §7）。
- **短分支命名**：`feature/*`（新功能）、`fix/*`（修 bug）、`refactor/*`（重构）、`hotfix/*`（线上紧急修复，从发布 tag 切出）、`docs/*`、`chore/*`；分支从最新 `master` 切出，生命周期尽量短，合入后立即删除。
- **合并方式**：一律 **squash merge**（仓库设置已锁定：`allow_squash_merge=true`、`allow_merge_commit=false`、`allow_rebase_merge=false`，详见 [`.claude/rules/git-privacy-and-merge.md`](../.claude/rules/git-privacy-and-merge.md) §2）；PR 提交前清理 WIP / `fixup!` 提交；一个 commit 只做一件事，不混合 `feat` / `fix` / `refactor`；禁止 squash 多意图 PR；禁止「整版本一个大提交」；合并后删除源分支。
- **回滚**：用 `git revert` 反向提交，不做历史改写；**严禁 force push 主干**；严禁 `--no-verify`；严禁 amend 已 push 的提交。
- PR 必须通过 CI 质量门禁：`web-quality` 跑 lint + vitest + 构建 + E2E；`bot-quality` 跑 Bot Worker 生产依赖审计 + 类型检查 + lint + 构建；`go-quality` 跑 Go 编译、静态检查与日志联邦回归测试。
- 发布 workflow 另有完整门禁：metadata 版本/ref/tag 校验 → 全部内嵌资产（含 Bot Worker）→ Go 与前端测试 → 四产物构建 → Linux/Windows 原生 `--version` smoke → Release。任一步失败都不得发布。
- 发版：先按 §6 把源码切为裸 `X.Y.Z`，在同一提交打 `vX.Y.Z` tag；Git tag / Release 保留 `v`，二进制版本不带 `v`。紧急修复从发布 tag 切 `hotfix/*` 后回流。
- GitHub-hosted runner 与实际 Release 创建只有 push 后才能验证；当前工作区按用户选择暂不 push，因此远端 Actions 仍待验。

## 3. 提交规范

中文 Conventional Commits：`<type>(<scope>): <中文描述>`，type/scope 枚举、正文格式、最小提交粒度（独立可编译、单一职责）见 [`.claude/rules/git-commit.md`](../.claude/rules/git-commit.md)。**禁止任何 AI 签名 / 尾注**。

## 4. 变更工作流（SDD）

| 变更类型 | 要做的事 |
|---|---|
| 新功能 | ① [PRD](PRD.md) §4 登记一行 FR（状态 `📋 计划`）→ ② 命中 spec-checklist 则先写 [`docs/specs/<feature>/spec.md`](specs/README.md) → ③ 实现 + 测试 → ④ 文档同步 → ⑤ CHANGELOG 未发布段 +1 |
| 修 bug | 先写复现测试（红）→ 最小修复（绿）→ CHANGELOG +1 |
| 架构决策 | **先写 ADR 再写代码**（[docs/adr/](adr/README.md)；推翻旧决策 = 新 ADR 取代，不删旧的） |
| 重构 | 行为不变，前后测试同样全绿 |

**红线**：任何变更不得违反 [`architecture-invariants.md`](../.claude/rules/architecture-invariants.md)（三进程模型 / 通信协议 / 数据所有权 / 依赖方向）；文档同步要求见 [`doc-sync.md`](../.claude/rules/doc-sync.md)；各文档的演进方式（增量 / 原地 / 追加）见 [`doc-evolution.md`](../.claude/rules/doc-evolution.md)。

## 5. 测试与质量

- 新增代码测试覆盖率 ≥60%，核心模块（进程管理 / 状态机 / 协议）≥80%，详见 [`testing-and-quality.md`](../.claude/rules/testing-and-quality.md)。
- 静态检查零容忍：`go vet` / `tsc --noEmit` / `eslint` 全绿（[`static-analysis.md`](../.claude/rules/static-analysis.md)）。
- 只做当前变更范围内的事，顺手发现的问题登记新 FR 而非夹带（[`scope-discipline.md`](../.claude/rules/scope-discipline.md)）。

## 6. 版本号

版本号由 **Git tag 派生**（ADR-114，取代 ADR-065；另见 [ADR-108](adr/108-release-version-provenance-and-smoke.md)），源码里**没有**手工维护的版本号——`internal/version/version.go` 的 `var Version` 默认值只是占位 `0.0.0-dev`，构建期经 `-ldflags` 注入。普通贡献者不需要、也不应该改版本号。

派生由 `scripts/release-metadata.mjs` 实现（本地构建走它的 `--print-version`，与发布流水线同一份实现），规则如下：

- **正式发布**：tag `vX.Y.Z` 指向的提交 ⇒ 二进制 / Bot 归档 / 内嵌 Worker manifest 注入裸 `X.Y.Z`；Git tag 与 GitHub Release 用 `vX.Y.Z`。
- **开发构建**（tag 之后的提交）：`<上个 tag>-dev+g<7位sha>`，如 `0.26.0-dev+gb0f3196fc`。`-dev` 与 `+g<sha>` 都是 SemVer 合法标识，优先级正确且信息量比固定 `-dev` 更多（能看出离上个 tag 多远、对应哪个提交）。
- **没有任何 tag 时**：派生失败并报错——不编造版本号（能编出来就等于把「不可溯源」伪装成「可溯源」）。
- **发版前置红线**：创建 tag **必须在基线提交（当前主干 tip）的远程 CI 全绿之后**。CI 未绿（含 flake 导致的红）时禁止归档 CHANGELOG、禁止打 tag；本地测试全绿不能替代 CI 结论。详见 [`.claude/rules/gate-merge.md`](../.claude/rules/gate-merge.md) §发版红线。
- **强校验**：`release-metadata.mjs` 要求 tag 名与 `git describe` 认到的 tag 一致、且该 tag 指向当前提交，否则拒绝发布；正式 tag 对应提交必须已在 `origin/master` 历史上。位于正式 tag 提交上的普通分支 ref 只验证、不重复发布 `latest`。
- **单点消费**：发布 workflow 的 Bot Worker 内嵌、CP 内嵌 Worker、四个最终二进制、smoke 与 Release 全部使用 metadata job 的同一份输出，禁止各 job 自行拼版本。

针对性本地检查：

```bash
node --test scripts/release-metadata.test.mjs
```

完整版本生命周期仍以 [`.claude/rules/versioning.md`](../.claude/rules/versioning.md) 为准。

## 7. 文档地图

| 想了解 | 看 |
|---|---|
| 需求全景与状态 | [PRD.md](PRD.md) |
| 系统当前真貌 | [ARCHITECTURE.md](ARCHITECTURE.md) |
| 接口契约 | [API.md](API.md) |
| 决策为什么这么定 | [docs/adr/](adr/README.md) |
| 编码 / 命名 / 配置规范 | [CONVENTIONS.md](CONVENTIONS.md) |
| 部署与运维 | [DEPLOY.md](DEPLOY.md) |

## 8. 分支保护（新建仓即开启）

- 主干 `master` 受保护，**新建仓库时即开启**，不依赖事后补配。
- **默认必须经 PR 合并**，不允许直推主干（普通文档 / 发版提交 / 无行为变更的杂项例外见 [`git-commit.md`](../.claude/rules/git-commit.md) §7）。
- **必须 CI 检查通过才可合并**：至少通过 `web-quality`、`bot-quality`、`go-quality`、`agent-gate`；发布另受 release 门禁约束。
- **管理员同样受约束**，任何角色都不得绕过上述要求直接推主干。
- **禁止 force push、禁止删除主干**。
- **合并一律 squash merge**（仓库设置已锁定 merge/rebase 方式，见 [`.claude/rules/git-privacy-and-merge.md`](../.claude/rules/git-privacy-and-merge.md) §2）；源分支仅在特性分支上允许 rebase 后 force-with-lease 推送。

## 9. 标签（精简 10 个）

GitHub 没有「标签即代码」的原生文件，标签在仓库设置里维护（Settings → Labels），按下面这张表建一次即可：

| 标签 | 用途 |
|---|---|
| `bug` / `enhancement` / `docs` / `refactor` | Issue / PR 模板自动打，标识类型 |
| `hotfix` | 线上紧急，优先处理 |
| `P0` / `P1` / `P2` | 紧急 / 重要 / 一般，新 Issue 由负责人 triage 时打 |
| `待验证` | 已合入主干，等待提单人回测验证 |
| `破坏性变更` | 含迁移成本，发版前必须确认迁移说明 |

- `hotfix` + `P0` + `破坏性变更` 同时出现时，发版前必须确认迁移说明已写入 CHANGELOG 与 PR。

## 10. 敏感信息与脱敏（提交前自查）

仓库要能被他人 clone，所以**任何真实环境标识都不许入库**——不只是代码，也包括文档、验收记录、CHANGELOG、测试夹具与注释。

- **主机名**：验收 / 事故 / 真机记录一律用占位 `host-1`、`host-2`…（历史记录中的 `host-1`/`host-2` 即此类占位，不是集群真实命名）；测试与 mock 数据用 `node-a`/`node-b` 一类中性名。**禁止**写入真实主机名。
- **地址**：内网 IP / 端口 / 拓扑不进仓库；示例统一用文档保留地址（`192.0.2.0/24`、`example.com`）。
- **凭据**：token / 密码 / 私钥一律不进仓库，配置里只留 `${ENV_VAR}` 引用（见 `configs/*.yml` 的既有写法）；`.env`、证书、密钥库由 `.gitignore` 拦截，需要给他人看结构时补 `*.example` 占位。
- **过程产物**：临时脚本、探针、验收日志、扫描报告一律放 `.tmp/`（已被忽略、不入库），不要散落在仓库根或 `docs/`。
- **提交前自查**：`git status` 看清将入库的文件；需要时手动跑一次隐私扫描（工作区 + 历史），确认无凭据 / PII / 内网信息后再提交。
