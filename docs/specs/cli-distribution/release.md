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

正式工作流按版本排队。GitHub Release、两个 npm 渠道及 GHCR 各自在写入前重新校验远端标签和提交，支持轻量标签及注释标签。创建 Release 禁止隐式创建标签。创建前后、每个包和镜像标签的写入前后复查远端提交。引用不存在或已改指时停止后续分发，保留日志中的已提交清单，逐项核实线上状态。校验不能撤销已经接受的远端写入，仍应限制正式标签的修改和删除。

交叉编译的轻量 CLI 使用有明确边界的版本标记。制包核对平台、入口和完整版本，跨平台归档保留可执行权限，按最终归档计算摘要，拒绝 full 形态及混入正式版的候选程序。复用归档时只读取规定的普通文件，逐包比对完整模板，拒绝影响解析或选择平台的额外字段，例如 `exports` 和 `libc`。跨平台生成的共享入口统一使用 LF，复核兼容同一源码的旧 CRLF 入口。程序摘要和归档摘要始终校验原始字节。正式上传前还要比对七个程序与对应 Release 资产的 SHA-256。每个 npm 包上传后先核对摘要和 latest，npmjs 还核对可信发布身份及来源声明。回执延迟时重试读取，失败会停止后续包，两个主包排在所有平台包之后。

各注册表独立发布和复核。GitHub Release 成功不代表其他通道成功。勿通过重新打标签或覆盖其他版本解决不一致。

## npm 首次接入

使用拥有 `@wcpe` 发布权限的维护者账号。核对主包和平台包归属，检查 [npm 可信发布文档](https://docs.npmjs.com/trusted-publishers/) 的当前要求。以下九项分别配置，主包授权不会传给依赖。

| 命令 | 主包 | 平台包 |
|---|---|---|
| jm | `@wcpe/jm` | `@wcpe/jm-linux-x64`、`@wcpe/jm-linux-arm64`、`@wcpe/jm-win32-x64`、`@wcpe/jm-darwin-x64`、`@wcpe/jm-darwin-arm64` |
| jmctl | `@wcpe/jmctl` | `@wcpe/jmctl-linux-x64`、`@wcpe/jmctl-win32-x64` |

1. 使用具备 `@wcpe` 管理权限的账户检查 `npm whoami`、各包归属与已有暂存。已创建的包不重复占用候选版本。新包可按 [npm 暂存流程](https://docs.npmjs.com/cli/v11/commands/npm-stage/) 初始化。暂存也占用版本号，禁止使用即将直接发布的正式版本或占位空包。
2. 在审核过的构建环境运行 `node packages/jm-npm/scripts/prepare-first-release.js X.Y.Z-rc.0`，将 X、Y、Z 换成实际数字。只生成本地候选制品、摘要和 `review.json`。独立目录中的候选包具有自己的内置版本，不能用作正式制品。只有另行获得首发授权后，维护者才可按清单对尚未创建的包执行 `npm stage publish ./FILE.tgz --access public --tag next`。核对清单及归属后分别管理暂存，不能将候选版批准为 latest。
3. 逐包运行 `npm trust list PACKAGE`。为缺少授权的包在设置中绑定 GitHub Actions，Owner 为 `wcpe`，仓库为 `JianManager`，工作流为 `release.yml`，Environment 留空，允许直接发布。也可核对并单独执行清单中的 `npm trust github` 命令。使用支持 trust 子命令的 npm，按账号要求完成二次验证。新授权必须在两天内完成首次成功发布，过期需重新配置。
4. 首次可信发行前设置仓库 Actions 变量 `NPM_TRUSTED_PUBLISHER_BOOTSTRAP=1`。该开关要求每个包都有可信发布配置标识。工作流逐包读取官方注册表的 GitHub 身份、SLSA 声明、提交、工作流、引用、版本、latest 和归档摘要。重试时已上传的包也要通过核对。核对来源声明字段不能替代独立的签名验证。首发全部完成并用干净前缀安装两个入口，检查 `--version` 和 `--distribution-id`，通过后再移除变量。缺少来源证明时不要覆盖同版。

## 中断后的补发

GitHub Release 成功后，各注册表仍可能独立失败。二进制、内嵌资产、npm 归档与已验收的镜像在 Actions 中保留 14 天。优先在原运行页选择重新运行失败的作业，只读取该次审核过的制品。不要重建并覆盖已有版本，也不要重新打标签。发布前端使用统一版本，更新器与容器使用提交时间。依赖仓库或基础镜像变化仍可能改变摘要，因此过期后须从可信备份恢复并核对，不能假定从源码重建就一定相同。

## GitHub Packages 和容器

- 在具备包读取权限并已登录 GitHub CLI 的维护终端运行 `node packages/jm-npm/scripts/check-github-packages.js X.Y.Z`，检查最新正式版对应的九个 npm 包、三个镜像及仓库关联和公开状态。此命令只读，检查最新 100 个版本。首次默认私有时需维护者另行确认可见性，不能把上传成功当作公开可用。
- 核对 [GitHub npm 权限](https://docs.github.com/en/packages/working-with-a-github-packages-registry/working-with-the-npm-registry) 和 [容器权限](https://docs.github.com/en/packages/working-with-a-github-packages-registry/working-with-the-container-registry)。已有同名包必须关联本仓库，并允许此仓库的 Actions 写入。分别确认 npm 包及容器包可见性，公开仓库不会自动使所有包公开。
- 使用隔离的 npm 配置核验 GitHub 注册表上的两个主包和七个平台包。按 [包说明](../../../packages/jm-npm/README.md) 在临时用户前缀安装。核对实际获取的仓库 URL、版本及摘要，避免意外回退到另一注册表。
- 对三个镜像逐一使用 `docker buildx imagetools inspect` 核对 `vX.Y.Z`、`X.Y.Z` 的 amd64、arm64 摘要。同一角色的三个标签应指向同一个顶层索引摘要。已存在的两个版本标签若不一致，必须停止并人工核对，禁止覆盖。架构标签和版本别名在实际写入前再次查询，发现晚到的同版则核验复用，冲突或无法确认时停止。最终查询与写入之间仍需避免其他发布者同时写入，维护者应限制仓库写权限。只在当前最新正式版上同步 `latest`，子架构一致而顶层索引不同也需修正。若同步中途检测到最新版本变化，本轮失败并报告已处理的角色。用最新正式版复核并补齐全部三个角色，不能将旧版强制设为 latest。核对源码仓库、提交和版本标签，检查登录用户及预期匿名访问权限。禁止在业务数据卷上做升级演练。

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
