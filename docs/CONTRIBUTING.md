# 贡献指南

> 本项目采用 SDD（规格驱动开发）治理：代码与文档在**同一次变更**里一起改，规则固化在 [`.claude/rules/`](../.claude/rules/)（AI 会话自动加载，人类贡献者同样适用）。本文是入口与导航，**各主题的权威定义在被引用的文档里，此处不重复**。

## 1. 开发环境

- Go **1.26.2** · Node.js **22**（前端构建和 jm 分发工具）· pnpm 10.11.0（根目录 `package.json` 锁定，经 `corepack enable` 激活）· [go-task](https://taskfile.dev)
- 发布 workflow 固定使用 Go 1.26.2 / Node.js 22 / JDK21；本地发版构建除上述工具外还需满足探针与客户端更新器的 Java 构建条件。

```bash
corepack enable
pnpm install --frozen-lockfile
go install github.com/go-task/task/v3/cmd/task@v3.55.0
task --version
task            # 列出全部任务
task dev:cp     # 起 Control Plane（--dev 反代前端 dev server）
task dev:web    # 前端 Vite dev server
task dev:mock   # 前端 mock 模式（MSW 假后端，无需真后端）
task build      # 编译 Go 包和前端应用
task test       # Go + 前端全部测试
task lint       # go vet + tsc + eslint
task web:e2e    # Playwright 真浏览器整站 E2E
task dist          # 两个平台的独立控制面与 Worker
task pack          # 两个平台的便携安装器
task pack:linux    # Linux x86-64
task pack:windows  # Windows x64
task pack:verify   # 离线核验最近的便携构建
task clean         # 仅回收构建产物
```

安装 Go Task 后，将 Go 的 `GOBIN` 目录加入 PATH。若未设置该变量，则使用 `go env GOPATH` 对应的 bin 目录。Linux 和 Windows 均从仓库根目录执行上面的 Task 命令。平台选择、打包、摘要和校验的实现集中在 `scripts/jmctl-package`，不再维护平台构建包装脚本。

`task dist` 检查许可清单并将四个独立程序写到 `dist/`。已有同名构建产物会被移到 `.tmp/clean-*`。`task pack` 使用独立临时目录，保留历史版本。可执行 `task pack:verify PACK_DIR=dist/portable/<版本>` 核对指定版本。具体分发、依赖缓存和更新办法见[安装与验收](wiki/installation.md#内部便携包)。

`task clean` 将本地程序、两套 Web 构建目录及独立发行程序移到 `.tmp/clean-*`，保留 `dist/portable/`、运行数据、依赖缓存和其他文件。回收不会释放同一磁盘上的空间。

制作新版本时，更新 `CHANGELOG.md` 的版本记录和 `releaseGuides.ts` 中的引导清单。开发构建使用 Unreleased 条目。正式发版时为对应版本保留引导事项，无需提示管理员时显式使用空列表。历史版本可在面板中再次查看。

### 只更新使用手册

文档站独立使用 pnpm 10.32.1。只改手册时无需构建控制面或管理台。到 `website/` 运行 `pnpm install --frozen-lockfile` 和 `pnpm check`。新增主题文件在 [导航清单](../website/guides.json) 登记，详见 [文档站说明](../website/README.md)。

- 先查 [文档地图](README.md)。用户操作写在 `docs/wiki/`，同一操作流程的列表、详情和结果放在同一篇。文件名用小写英文单词和短横线。保留现有固定入口及发布地址。
- 新增管理台页面时，在对应手册中使用与界面一致的二级标题，写明入口、可见条件、操作步骤和验证结果。涉及覆盖、删除或停服时说明影响和恢复方式。
- 更新 [页面索引](wiki/pages.md) 的路径与章节链接，参数路径保留 `:id`。重定向单列到旧地址表。新页签同步到所属页面说明。修改接口或设计仍更新对应契约和规格。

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

若本地运行超时且 CI 通过，请先检查本地显示环境。

## 2. 分支与流程

本仓采用**单主干 GitHub Flow**：主干唯一为 `master`，始终可发布。

- **默认禁止直推主干**：会改变行为、接口、数据结构、配置语义或部署形态的变更，一律经 PR 合入；仅普通文档、发版提交、无行为变更的杂项可直接推送（判定见 [`.claude/rules/git-commit.md`](../.claude/rules/git-commit.md) §7）。
- **短分支命名**：`feature/*`（新功能）、`fix/*`（修 bug）、`refactor/*`（重构）、`hotfix/*`（线上紧急修复，从发布 tag 切出）、`docs/*`、`chore/*`；分支从最新 `master` 切出，生命周期尽量短，合入后立即删除。
- **合并方式**：一律 **squash merge**（仓库设置已锁定：`allow_squash_merge=true`、`allow_merge_commit=false`、`allow_rebase_merge=false`，详见 [`.claude/rules/git-privacy-and-merge.md`](../.claude/rules/git-privacy-and-merge.md) §2）；PR 提交前清理 WIP / `fixup!` 提交；一个 commit 只做一件事，不混合 `feat` / `fix` / `refactor`；禁止 squash 多意图 PR；禁止「整版本一个大提交」；合并后删除源分支。
- **回滚**：用 `git revert` 反向提交，不做历史改写；**严禁 force push 主干**；严禁 `--no-verify`；严禁 amend 已 push 的提交。
- PR 必须通过 CI 质量门禁：`web-quality` 跑 lint + vitest + 构建 + E2E；`go-quality` 跑 Go 编译、静态检查与日志联邦回归测试。
- 发布 workflow 另有完整门禁：metadata 版本/ref/tag 校验 → 前端、更新器及 CFR 内嵌资产→ Go 与前端测试 → 四产物构建 → Linux/Windows 原生 `--version` smoke → Release。任一步失败都不得发布。
- 发布版本由 Git 标签派生，见 §6。不要手改源码版本号。紧急修复从发布标签切 `hotfix/*` 后回流。
- 使用 [PR 模板](../.github/PULL_REQUEST_TEMPLATE.md) 写明验证范围和迁移风险。仅勾选完成的项目，未运行的检查说明原因。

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

### 测试环境和验收范围

- `make e2e` 先将面板、节点编译到独立临时目录，再按就绪接口、注册结果和桥端口判断服务是否可用。两者共用本次编译结果，各用独立数据目录。不要清空日常 Go 缓存来模拟冷启动，可给测试进程指定空的临时 `GOCACHE`。
- 反编译真机验收需要完整 JDK。先用 `make embed-cfr` 准备固定版本的 JAR，或用 `JM_TEST_CFR_JAR` 指向已有制品的绝对路径，再运行 `make test-real-cfr`。专用入口会核验制品摘要，缺少依赖、摘要不匹配或执行失败都会阻断。普通 Go 测试没有准备 JAR 时显式跳过真机用例，不会临时联网下载。
- `MCV_E2E_PROBE_JAR` 指向已构建的 ServerProbe JAR 时可以跑真机联调。专用入口 `make e2e-real-probe` 要求提供 JAR。普通入口缺 JAR 会显式跳过该用例，模拟探针通过只能证明编排与回执链路。完整真机验收要求两项都通过。子测试 `ReleaseBootstrap` 依赖 GitHub Releases 的 API 配额和制品下载，验证首次准备及缓存复用。该请求的传输预算为 6 分钟，普通接口仍限 10 秒。子测试 `ManagedPaper` 使用指定的本地 JAR，建服还需访问 Paper 下载源。上游限流时准备项仍会失败，托管项会继续运行。排查时可在仓库根目录用 `go test -tags=e2e -count=1 -timeout=20m -run '^TestE2E_ProbeManagedRealProbe$/^ManagedPaper$' ./internal/e2e` 单独复测托管项。
- `JM_E2E_VL_BINARY` 指向本地已批准的 VictoriaLogs 可执行文件时，`make e2e-real-vl` 会校验文件摘要，启动隔离的 CP、Worker 和日志库，核对同秒日志分页与实时跟随。测试只用回环地址和临时目录。专用入口缺少二进制时失败，普通 `make e2e` 会显式跳过。
- 首次执行浏览器测试先运行 `pnpm --filter control-plane-web exec playwright install chromium`。验收会先启动一次 Chromium，启动失败直接报告环境问题。非交互终端用 `pnpm --filter control-plane-web exec vitest run --project dom --shard=1/4 --reporter=tree` 可以看到逐文件进度。如果已输出汇总但进程仍不退出，在同一命令后追加 `--reporter=hanging-process`，保留 `tree` 的进度输出，并在退出超时时打印未关闭句柄的创建位置。仅在排查时启用，避免日常运行跟踪异步资源的额外开销。
- 前端性能验收使用生产构建和真实控制面。优先使用已嵌入管理台构建产物的真实控制面，将 `REAL_CP_BASE_URL` 指向它的 HTTP 基址，设置 `REAL_CP_USER`、`REAL_CP_PASS` 与 `REAL_CP_REQUIRED=1`，用有访问权限的专用测试账号运行 `FIRSTPAINT_ENFORCE=1 pnpm --filter control-plane-web exec playwright test -c playwright.real.config.ts firstpaint.spec.ts --workers=1 --retries=0`。如需单独测量 Vite 预览站，改用预览站基址并通过 `VITE_API_TARGET` 连接隔离控制面。预览与部署时的静态资源缓存策略不同，请分别报告。
  记录首页与服务器列表间的首次点击及后续 5 次切换，并对首页、服务器列表、网络拓扑各预热 1 次再整页加载 5 次。各组取后 5 次的中位数，预算为 250ms。测量截止于页面就绪标记可见，保留首次点击读数并核查页面没有整页跳转和 API 错误。日志联邦查询 p95 在目标规模下单独验收。
- `go run ./scripts/check-openapi` 解析对外契约并核对 Gin 路由。单独的工作流配置检查使用 Python 3 和 PyYAML，执行 `python3 -m pip install -r scripts/requirements-ci.txt` 后可运行 `python3 scripts/workflow_contract.py`。

## 6. 版本号

版本号由 **Git tag 派生**（ADR-114，取代 ADR-065；另见 [ADR-108](adr/108-release-version-provenance-and-smoke.md)），源码里**没有**手工维护的版本号——`internal/version/version.go` 的 `var Version` 默认值只是占位 `0.0.0-dev`，构建期经 `-ldflags` 注入。普通贡献者不需要、也不应该改版本号。

派生由 `scripts/release-metadata.mjs` 实现（本地构建走它的 `--print-version`，与发布流水线同一份实现），规则如下：

- **正式发布**：tag `vX.Y.Z` 指向的提交 ⇒ 二进制 / 内嵌 Worker manifest 注入裸 `X.Y.Z`；Git tag 与 GitHub Release 用 `vX.Y.Z`。
- **开发构建**（tag 之后的提交）：`X.Y.Z-dev+g<sha>`，版本号部分来自最近的正式标签。`-dev` 与 `+g<sha>` 都是 SemVer 合法标识，优先级正确且信息量比固定 `-dev` 更多（可以定位对应提交）。
- **没有任何 tag 时**：派生失败并报错——不编造版本号（能编出来就等于把「不可溯源」伪装成「可溯源」）。
- **发版前置红线**：创建 tag **必须在基线提交（当前主干 tip）的远程 CI 全绿之后**。CI 未绿（含 flake 导致的红）时禁止归档 CHANGELOG、禁止打 tag；本地测试全绿不能替代 CI 结论。详见 [`.claude/rules/gate-merge.md`](../.claude/rules/gate-merge.md) §发版红线。
- **强校验**：`release-metadata.mjs` 要求 tag 名与 `git describe` 认到的 tag 一致、且该 tag 指向当前提交，否则拒绝发布；正式 tag 对应提交必须已在 `origin/master` 历史上。位于正式 tag 提交上的普通分支 ref 只验证、不重复发布 `latest`。
- **单点消费**：发布 workflow 的 CP 内嵌 Worker、各平台二进制、smoke 与 Release 全部使用 metadata job 的同一份输出，禁止各 job 自行拼版本。

针对性本地检查：

```bash
node --test scripts/release-metadata.test.mjs scripts/typescript7-compat.test.mjs scripts/gen-licenses.test.mjs
node scripts/gen-licenses.mjs --check
# 规则单测使用内存对象。独立的配置检查依赖 PyYAML。
python3 -B -m unittest discover -s scripts -p 'test_*.py'
python3 scripts/workflow_contract.py
```

依赖或发行入口变化后，先安装锁定的 pnpm 依赖，再用完整 JDK 21 和 Go 运行 `node scripts/gen-licenses.mjs`，将更新的清单一并提交。检查模式只验证清单，不改写文件。Go 范围以各平台交付入口的依赖并集为准，任一平台解析失败都会中止检查。发布任务在执行带 CFR 的 Go 测试前单独准备 JDK。

完整版本生命周期仍以 [`.claude/rules/versioning.md`](../.claude/rules/versioning.md) 为准。

## 7. 文档地图

| 想了解 | 看 |
|---|---|
| 用户手册与页面入口 | [目录](README.md)、[页面索引](wiki/pages.md) |
| 需求全景与状态 | [PRD.md](PRD.md) |
| 系统当前真貌 | [ARCHITECTURE.md](ARCHITECTURE.md) |
| 接口契约 | [API.md](API.md) |
| 决策为什么这么定 | [docs/adr/](adr/README.md) |
| 编码 / 命名 / 配置规范 | [CONVENTIONS.md](CONVENTIONS.md) |
| 部署与运维 | [DEPLOY.md](DEPLOY.md) |
| 安装与首次接入 | [快速开始](QUICKSTART.md) |
| 实例搭建和导入 | [创建与接管实例](INSTANCES.md) |
| 日常运维与日志 | [运维](OPERATIONS.md)、[日志](LOGS.md) |
| 开发和发布流程 | [生命周期](LIFECYCLE.md)、[更新日志](../CHANGELOG.md) |
| 社区与安全 | [协作约定](../CODE_OF_CONDUCT.md)、[安全报告](../SECURITY.md) |
| 开发助手 | [AGENTS.md](../AGENTS.md)、[CLAUDE.md](../CLAUDE.md) |

## 8. 分支保护与文档发布

主干 `master` 受保护，禁止强推或删除。通过 PR 交付时应检查当前分支保护要求和相关 CI 结果，由维护者确认后使用 squash merge。发布另受发版工作流约束。

[Docs Sync](../.github/workflows/docs-sync.yml) 在面向主干的 PR 上构建并检查文档，不发布。主干上的手册、站点、品牌资源或发布工作流更新才触发 [Deploy Docs](../.github/workflows/deploy-docs.yml)，手动发布也只允许从 `master` 运行。

## 9. 问题分流

[Issue 表单](https://github.com/wcpe/JianManager/issues/new/choose) 按缺陷、功能建议、文档纠错和使用咨询分别设置 `bug`、`enhancement`、`documentation` 和 `question`。提交前请查重并阅读 [安全说明](../SECURITY.md)。

## 10. 敏感信息与脱敏（提交前自查）

仓库要能被他人 clone，所以**任何真实环境标识都不许入库**——不只是代码，也包括文档、验收记录、CHANGELOG、测试夹具与注释。

- **主机名**：验收 / 事故 / 真机记录一律用占位 `host-1`、`host-2`…（历史记录中的 `host-1`/`host-2` 即此类占位，不是集群真实命名）；测试与 mock 数据用 `node-a`/`node-b` 一类中性名。**禁止**写入真实主机名。
- **地址**：内网 IP / 端口 / 拓扑不进仓库；示例统一用文档保留地址（`192.0.2.0/24`、`example.com`）。
- **凭据**：token / 密码 / 私钥一律不进仓库，配置里只留 `${ENV_VAR}` 引用（见 `configs/*.yml` 的既有写法）；`.env`、证书、密钥库由 `.gitignore` 拦截，需要给他人看结构时补 `*.example` 占位。
- **过程产物**：临时脚本、探针、验收日志、扫描报告一律放 `.tmp/`（已被忽略、不入库），不要散落在仓库根或 `docs/`。
- **提交前自查**：`git status` 看清将入库的文件；需要时手动跑一次隐私扫描（工作区 + 历史），确认无凭据 / PII / 内网信息后再提交。

### 发行区间的历史夹具复核

在完整的 Git 历史中，将 `PRIVACY_GUARD_SCAN` 指向本机 privacy-guard 的 `scan.py`，将 `PREVIOUS_TAG` 设为上个正式标签。

```bash
python3 scripts/release_privacy.py --scanner "$PRIVACY_GUARD_SCAN" --since "$PREVIOUS_TAG"
```

命令同时报告原始计数、已复核的历史测试夹具和剩余计数。只有原始提交、文件、行号、规则、指纹全部一致时，才单列已复核记录。新提交即使在同一位置重新引入相同内容也必须重新审查。工作树、暂存区和 PR 增量仍直接用 privacy-guard 检查。

默认达到 major 即返回非零。单独验收 critical 时追加 `--fail-on critical`，其余级别仍计数。退出码 2 表示还有待处理的 critical，1 表示命中其他设定阈值，3 表示检查未能完成。勿将仅通过 critical 检查写成全部级别通过。
