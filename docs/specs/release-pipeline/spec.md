# 功能规格：CI/CD 发布管线（GitHub Actions）

> 状态：工作区已实现，远端 Actions 待验　·　关联 PRD：FR-173　·　关联 ADR：[ADR-036](../../adr/036-release-pipeline-github.md)、[ADR-108](../../adr/108-release-version-provenance-and-smoke.md)、[ADR-114](../../adr/114-version-derived-from-git-tag.md)

## 1. 目标与当前边界

发布管线为 Control Plane 与 Worker 产出可被 GitHub Releases 和自更新链路消费的固定命名制品，并在发布前统一完成版本溯源、内嵌资产构建、质量门禁、交叉编译与目标系统原生烟测。

当前工作区已经实现：

- 独立 `metadata` job 和 [`scripts/release-metadata.mjs`](../../../scripts/release-metadata.mjs)；
- Bot Worker 质量门禁、生产构建与 CP 内嵌归档；
- Go 1.26.2、Node.js 22、JDK21 发布工具链；
- Control Plane / Worker × Linux / Windows 共四个二进制；
- Linux 与 Windows 原生 runner 上逐产物执行 `--version` 的 smoke；
- `checksums.txt`、CHANGELOG 发布说明与正式/滚动 Release 发布。

本次用户选择暂不 push，因此 GitHub-hosted runner、artifact 传递、权限和实际 Release 创建仍为**远端 Actions 待验**，不得标记为已远端通过。

## 2. 发布契约

### 2.1 触发与渠道

- push tag `vX.Y.Z`：**唯一发布动作**。先触发同一提交 SHA 的 CI；CI 通过后创建正式 Release，`prerelease=false`，发布说明由 `gh release create --generate-notes` 生成（只统计相邻两 tag 间合并的 PR，故必须「先合 PR 到主干、后打 tag」）。
- `workflow_dispatch`：在正式 tag ref 上手工重跑发布构建。
- **不监听主干 push，也不监听 `pull_request`**：`metadata` job 用 `scripts/release-metadata.mjs` 从 Git tag 派生版本；主干上的提交不是正式 tag 提交（发布只由 tag push 触发），PR 的 `refs/pull/N/merge` 同样不是正式 tag ref。主干与 PR 的构建校验统一由 `ci.yml` 承担。
- `latest` 滚动预发布渠道已移除。

### 2.2 产物

发布资产固定为：

- `control-plane-linux-amd64`
- `worker-linux-amd64`
- `control-plane-windows-amd64.exe`
- `worker-windows-amd64.exe`
- `checksums.txt`

`checksums.txt` 覆盖四个二进制，行格式为 `<sha256>  <filename>`。命名与完整性契约继续遵循 ADR-036。

### 2.3 内嵌资产

- Control Plane：React 前端、Bot Worker 归档、客户端更新器两件套、Linux/Windows Worker 二进制及 manifest。ServerProbe jar 由运行时制品版本库缓存与 CP-local 分发，不属于发布内嵌资产。
- Worker：CFR 反编译器。

任一必需内嵌目录缺失或构建失败时 fail-fast，不允许生成“可发布但资产不完整”的二进制。

## 3. 版本来源与发布元数据

### 3.1 单一真源

**版本号由 Git tag 派生**（ADR-114 取代 ADR-065），源码不保存人工维护的版本号：`internal/version/version.go` 的 `Version` 只是构建期注入的占位（`0.0.0-dev`）。派生规则用 `git describe --tags --long --match 'v[0-9]*'` 的一条输出决定：

| 输出 | 语义 | 版本 |
|---|---|---|
| `v0.27.0-0-gabc1234` | 当前提交正是该 tag 的提交 | 裸 `0.27.0` |
| `v0.26.0-42-gabc1234` | tag 之后的开发态 | `0.26.0-dev+gabc1234` |
| 无任何 tag | 派生失败 | **报错**，不编造版本号 |

唯一实现是 `scripts/release-metadata.mjs`（`--print-version` 供本地 `make`、前端与 npm 包复用）；该脚本也用于校验 tag 名与 `git describe` 认到的 tag 一致且指向当前提交。`metadata` job 使用 `actions/checkout` 的 `fetch-depth: 0`，执行它并联合校验 Git ref 与提交 SHA。后续 job 只消费它输出的 `version`、`release_tag`、`is_release`、`publish_release`。

### 3.2 正式发布

正式 ref 必须为 `refs/tags/vX.Y.Z`，且该 tag 指向当前提交：

| 用途 | 值 |
|---|---|
| Git tag / GitHub Release | `vX.Y.Z` |
| 二进制 `--version` | `X.Y.Z` |
| Bot Worker 归档版本 | `X.Y.Z` |
| CP 内嵌 Worker manifest | `X.Y.Z` |

正式 tag 的 `v` 与二进制裸版本明确分离。tag 格式非法、tag 名与 `git describe` 认到的 tag 不一致，或该 tag 未指向当前提交时，metadata job 直接失败。

### 3.3 开发构建

开发构建由 Git tag 派生：`X.Y.Z` 取自上一个正式 tag，再追加 `-dev` 与提交溯源：

```text
X.Y.Z-dev+g<提交SHA>
```

例如最后一个 tag 为 `v0.26.0`、当前在其后 42 个提交 `abcdef0…` 上，构建为 `0.26.0-dev+gabcdef0`。位于正式 tag 提交上的普通分支 ref 只验证、不重复发布 `latest`。

## 4. Workflow 结构

当前发布链路为：

```text
metadata → prepare-embeds → test → build → smoke → release
                         ↘ build 同时消费 metadata
```

| Job | 职责 | 关键门禁 |
|---|---|---|
| `metadata` | 由 Git tag 派生版本，校验 ref/tag/SHA，输出全链路唯一发布元数据 | 正式 tag 名与 `git describe` 认到的 tag 不一致即失败；该 tag 未指向当前提交即失败 |
| `prepare-embeds` | 构建全部平台无关内嵌资产 | Bot Worker、前端、客户端更新器、CFR 任一步失败即停止；ServerProbe 在运行时按版本库拉取 |
| `test` | 在发布前运行 Go 与前端质量门禁 | `go build`、`go vet`、`go test`；前端 lint、vitest、build、Playwright E2E |
| `build` | 两目标 matrix 交叉编译，并为 CP 注入两平台 Worker | `linux/amd64`、`windows/amd64`；全部版本取 metadata output |
| `smoke` | 在目标系统原生执行四个最终发布产物 | Linux/Windows 各执行 CP、Worker 的 `--version` |
| `release` | 汇总资产、生成校验和、提取说明并创建 Release | 依赖全部 smoke 成功；`publish_release=false` 时跳过 |

## 5. Bot Worker 构建与内嵌

`prepare-embeds` 使用 Node.js 22，对 `apps/bot-worker` 顺序执行：

1. `npm ci`；
2. `npm run audit:prod`；
3. `npm run typecheck`；
4. `npm run lint`；
5. `npm run build`；
6. `go run ./scripts/embed-botworker.go ... --version <metadata.version>`。

归档包含构建后的 dist 与维持 ESM 语义所需的包元数据，输出到 `internal/controlplane/embed/botworker/`，随后作为 CP embed artifact 传给构建矩阵。发布包不要求运维者手工拷贝 bot-worker dist。

Node.js 22 是发布构建工具链；受管节点执行 Bot Worker 的运行时要求为 Node.js `>=22.13.0`，依赖分发与受控项目根遵循 ADR-072。

## 6. 四产物原生 smoke

`smoke` job 有四个矩阵项：

| Runner | 产物 |
|---|---|
| `ubuntu-24.04` | `control-plane-linux-amd64` |
| `ubuntu-24.04` | `worker-linux-amd64` |
| `windows-latest` | `control-plane-windows-amd64.exe` |
| `windows-latest` | `worker-windows-amd64.exe` |

每项执行 `<binary> --version`，必须同时满足：

- 进程退出码为 0；
- stdout 去除首尾空白后严格等于 `metadata.version`；
- stderr 文件大小为 0。

`release` 直接依赖 `smoke`。这项门禁验证的是最终上传产物，而不是源码入口或中间构建文件。

## 7. 工具链与本地验证

发布 workflow 固定：

- Go `1.26.2`；
- Node.js `22`；
- JDK `21`。

本地可执行的针对性验证包括：

```bash
node --test scripts/release-metadata.test.mjs
```

仓库还包含 release workflow 契约测试，用于检查 metadata 输出消费、四项原生 smoke、release 对 smoke 的依赖及关键工具链值。完整发布构建可使用：

```bash
task dist
```

本地验证不能替代远端 GitHub Actions；尤其是 `ubuntu-24.04` / `windows-latest` runner、artifact 上传下载、`GITHUB_TOKEN` 权限与 Release 创建必须推送后实跑。

## 8. 验收状态

| 验收项 | 当前状态 |
|---|---|
| `release-metadata.mjs` 由 Git tag 派生版本并校验正式 tag | 工作区已实现 |
| 正式 `vX.Y.Z` 与二进制 `X.Y.Z` 分离 | 工作区已实现 |
| 开发构建为 `X.Y.Z-dev+g<sha>` | 工作区已实现 |
| Bot Worker build / audit / typecheck / lint 后内嵌 CP | 工作区已实现 |
| Go 1.26.2 / Node.js 22 工具链 | 工作区已实现 |
| 四个最终二进制在 Linux/Windows 原生 runner smoke | 工作区已实现 |
| release 仅在 smoke 全绿后执行 | 工作区已实现 |
| 主干 push 不触发发布流水线（只触发 `ci.yml`） | 工作区已实现 |
| push `vX.Y.Z` 实际创建正式 Release | **远端 Actions 待验（本次不 push）** |

## 9. 不在本规格范围

- 新增目标平台或架构（如 linux/arm64、darwin）；
- 二进制签名；
- Docker 镜像发布；
- 修改自更新的 GitHub Releases 消费契约；
- 在本次文档同步中 push、创建 tag 或实际触发远端 Actions。
