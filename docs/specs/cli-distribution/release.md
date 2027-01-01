# CLI 和镜像发布核对

[安装和使用](../../wiki/cli.md) · [容器部署](../../DEPLOY.md) · [发行工作流](../../../.github/workflows/release.yml)

## 触发与权限

普通分支与 PR 执行安装、升级、打包、镜像构建及启动测试，没有发布步骤。只有主仓库中已进入 master 历史的正式标签 `vX.Y.Z` 可进入发行流程，手动重跑也必须选择正式标签。版本号由 metadata 提供，CI、二进制 smoke、原生镜像测试和本地 npm 归档验证需先通过。

| 作业 | 渠道 | 额外授权 |
|---|---|---|
| release | GitHub Release 和校验清单 | `contents: write` |
| npmjs | npmjs.org | `id-token: write`，不依赖 npm 长期令牌 |
| github-npm | npm.pkg.github.com | `packages: write`，仅发布步骤使用仓库令牌 |
| ghcr | ghcr.io | `packages: write`，只上传已经测试的双架构镜像 |

各注册表独立发布和复核。GitHub Release 成功不代表其他通道成功。勿通过重新打标签或覆盖其他版本解决不一致。

## npm 首次接入

使用拥有 `@wcpe` 发布权限的维护者账号。核对主包和平台包归属，检查 [npm 可信发布文档](https://docs.npmjs.com/trusted-publishers/) 的当前要求。以下九项分别配置，主包授权不会传给依赖。

| 命令 | 主包 | 平台包 |
|---|---|---|
| jm | `@wcpe/jm` | `@wcpe/jm-linux-x64`、`@wcpe/jm-linux-arm64`、`@wcpe/jm-win32-x64`、`@wcpe/jm-darwin-x64`、`@wcpe/jm-darwin-arm64` |
| jmctl | `@wcpe/jmctl` | `@wcpe/jmctl-linux-x64`、`@wcpe/jmctl-win32-x64` |

1. 在 npm 的包设置找到 Trusted Publisher，选择 GitHub Actions。Owner 填 `wcpe`，仓库填 `JianManager`，工作流文件名填 `release.yml`，Environment 留空。允许直接发布。工作流使用 GitHub 托管的 Linux 运行器，发布端使用 Node.js 24，npm 至少 11.5.1。
2. 如果账号下尚无对应包且平台不提供预绑定，需先获得作用域与首发授权。由维护者在独立获批的首发流程中使用正式版本已经核验的归档初始化包，先平台包后主包。不得用占位内容抢占版本。没有配置好授权时，工作流会明确失败，不能把跳过当作发布成功。
3. 在有效期内完成首次可信发布。按 npm 当前规则，新建的信任关系须在两天内完成首次成功发布，否则需重新配置。核实来源证明、不可变的仓库身份及包内容后，再按维护策略收紧长期令牌权限。可用支持 [npm trust](https://docs.npmjs.com/cli/v11/commands/npm-trust/) 的维护终端逐包核对，例如 `npm trust list @wcpe/jm`。

发布首次版本前，在仓库设置中临时创建 Actions 变量 `NPM_TRUSTED_PUBLISHER_BOOTSTRAP=1`。该变量让首轮 npmjs 作业拒绝九个包全部复用已有摘要，确保本次至少有一个包实际完成 OIDC 发布。首轮全部包成功并核对来源证明后立即删除该变量。后续版本和失败后的重跑不应保留该变量，幂等校验会复用同摘要归档。
4. 新版本发布后用 `npm view @wcpe/jm@X.Y.Z dist.integrity dist.attestations` 和对应的 `jmctl`、各分包命令复查。用空的临时前缀验证两个主包可解析同版本平台依赖，运行 `--version`、`--distribution-id`。先前版本的 OIDC 来源证明不能通过重跑同版本补发。

## GitHub Packages 和容器

- 核对 [GitHub npm 权限](https://docs.github.com/en/packages/working-with-a-github-packages-registry/working-with-the-npm-registry) 和 [容器权限](https://docs.github.com/en/packages/working-with-a-github-packages-registry/working-with-the-container-registry)。已有同名包必须关联本仓库，并允许此仓库的 Actions 写入。分别确认 npm 包及容器包可见性，公开仓库不会自动使所有包公开。
- 使用隔离的 npm 配置核验 GitHub 注册表上的两个主包和七个平台包。按 [包说明](../../../packages/jm-npm/README.md) 在临时用户前缀安装。核对实际获取的仓库 URL、版本及摘要，避免意外回退到另一注册表。
- 对三个镜像逐一使用 `docker buildx imagetools inspect` 核对 `vX.Y.Z`、`X.Y.Z` 的 amd64、arm64 摘要。只在当前最新正式版上同步 `latest`。核对源码仓库、提交和版本标签，检查登录用户及预期匿名访问权限。禁止在业务数据卷上做升级演练。

## 无发布验证

在仓库根运行 `make dist-jm-npm` 只生成并检查本地归档。脚本测试使用隔离路径和测试制品。运行以下检查无需发布凭据。

```sh
node --test packages/jm-npm/scripts/build-npm-packages.test.js
python3 -B -m unittest discover -s scripts -p 'test_*.py'
python3 scripts/workflow_contract.py
sh scripts/install-cli.test.sh
python3 -B scripts/cli-distribution-smoke.py
```

Windows 原生脚本测试入口是 `scripts/install-cli.test.ps1`。自动测试中的版本仅用于本地校验，不能用来上传。正式渠道的首次授权、真实包安装、公开镜像拉取和来源证明核对是发布后的独立验收项。
