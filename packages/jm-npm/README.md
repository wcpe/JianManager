# @wcpe/jm 与 @wcpe/jmctl

| 命令 | 用途 | 运行条件 |
|---|---|---|
| `jm` | 登录远端面板，查询节点、实例，执行授权的运维操作 | 可访问面板 HTTPS |
| `jmctl` | 安装和维护本机面板与节点，连接本机实例守护进程 | 在目标主机运行，系统服务操作另需相应权限 |

## 安装、升级与卸载

需要 Node.js 18 或更新版本。先用 `npm view @wcpe/jm version` 或 `npm view @wcpe/jmctl version` 确认所选仓库已有目标包。首次发布前请使用 [GitHub Releases](https://github.com/wcpe/JianManager/releases) 对应版本的独立程序。

```sh
npm install -g --include=optional @wcpe/jm @wcpe/jmctl
jm --version
jmctl --version
```

可只安装一个主包。主包按操作系统和架构选用对应的 Go 程序，安装过程无 `postinstall` 下载。不要关闭可选依赖。平台包只提供二进制，不能代替主包。系统不在下表中时不要强制安装其他架构。

| 系统与架构 | jm 平台包 | jmctl 平台包 |
|---|---|---|
| Windows x64 | `@wcpe/jm-win32-x64` | `@wcpe/jmctl-win32-x64` |
| Linux x64 | `@wcpe/jm-linux-x64` | `@wcpe/jmctl-linux-x64` |
| Linux arm64 | `@wcpe/jm-linux-arm64` | 暂无 |
| macOS x64 | `@wcpe/jm-darwin-x64` | 暂无 |
| macOS arm64 | `@wcpe/jm-darwin-arm64` | 暂无 |

同一命令请固定使用一种安装来源。使用 npm 安装后，工具本身的升级和删除也通过 npm 完成。升级受管服务时请另用 `jmctl upgrade`，先预览并核对部署目录。卸载 npm 包不会删除本机部署或业务数据。

```sh
npm install -g --include=optional @wcpe/jm@latest @wcpe/jmctl@latest
npm uninstall -g @wcpe/jm @wcpe/jmctl
```

若终端找不到程序，运行 `npm config get prefix`，检查 Windows 的前缀目录或 Linux/macOS 的前缀下 `bin` 是否已加入 PATH。有多份安装时，先用 PowerShell 的 `Get-Command jm -All` 或 Bash 的 `type -a jm` 确认实际命令，`jmctl` 同理。

## 登录或安装服务

```sh
jm config set-url https://panel.example.com
jm auth login
jm whoami
jm list nodes
jm list instances
```

将示例地址替换为面板基址，不含 `/api/v1`。按提示在浏览器确认授权。登录凭据由系统钥匙串保管，没有钥匙串的环境可使用安全注入的个人令牌 `JM_TOKEN`。临时目标可使用 `JM_URL`。运行 `jm doctor` 排查环境，`jm auth logout` 退出登录。

```sh
jmctl path
jmctl install all --apply
jmctl status
```

npm 分发的是轻量版 `jmctl`。新部署注册服务后在面板创建管理员，为节点签发一次性凭据，再运行 `jmctl worker enroll --name default`。还可仅安装面板或仅安装节点。详细步骤、离线安装和多部署选择见 [安装手册](https://github.com/wcpe/JianManager/blob/master/docs/wiki/installation.md) 与 [CLI 手册](https://github.com/wcpe/JianManager/blob/master/docs/wiki/cli.md)。

## 改用 GitHub Packages

两个仓库发布同名同版的主包和平台包。GitHub Packages 的包可见性与下载权限由仓库管理员配置。安装者按 [GitHub 指引](https://docs.github.com/packages/working-with-a-github-packages-registry/working-with-the-npm-registry) 使用具有 `read:packages` 和目标包读取权限的 classic PAT。用密钥管理器为当前进程注入 `NODE_AUTH_TOKEN`。在私有临时目录创建专用的 `github.npmrc`，保留下面的变量占位符，切勿填入令牌明文。

```ini
@wcpe:registry=https://npm.pkg.github.com
//npm.pkg.github.com/:_authToken=${NODE_AUTH_TOKEN}
```

```sh
npm --userconfig ./github.npmrc install -g --include=optional @wcpe/jm @wcpe/jmctl
```

升级时保留相同的 `--userconfig`。该文件影响本次命令使用的整个 `@wcpe` 作用域，避免写到全局配置。

## 维护者验证

从仓库根执行。构建脚本消费 `dist/` 中的 5 个 `jm` 与 2 个轻量版 `jmctl` 发布制品，生成 `.tmp/jm-npm-build/{jm-main,jmctl-main}` 及各平台子目录。版本由发布元数据 `JM_VERSION` 或本地 Git 标签派生。

```sh
node --test packages/jm-npm/scripts/build-npm-packages.test.js
make dist-jm-npm
node packages/jm-npm/scripts/build-npm-packages.js --dry-run --registry npmjs
node packages/jm-npm/scripts/build-npm-packages.js --dry-run --registry github
```

测试使用 Go 构建临时程序，实际执行 `npm pack` 和临时前缀内的离线安装。两种干跑只验证本地归档，输出到 `.tmp/jm-npm-build/packs/`，不连接注册表。生产发布使用相同的归档流程，限定在正式版本标签工作流内。先核对所有包的已发布摘要，冲突即中止。同内容重跑只补缺项，每个平台包发布并核验后才轮到主包。已存在更高正式版的包不会自动补发低版本，以免回退 `latest`。

- 打包兼容 npm 11 的数组回执及 npm 12 按包名返回的对象。每次只接受一个与目标名称、版本和文件名一致的包。补发主包前会再次核实其平台包，发现缺失或内容变化时停止。
- npm 官方仓库使用 [Trusted Publishing](https://docs.npmjs.com/trusted-publishers/) 和来源证明。需为 9 个包逐一配置 `wcpe/JianManager` 的 `release.yml` 可信发布者，并完成 npm 账户侧的包名、作用域和首发授权。发布作业需要 `id-token: write`、Node.js 22.14 及以上和 npm 11.5.1 及以上。
- GitHub Packages 在单独作业中通过 `packages: write` 与该仓库的 `GITHUB_TOKEN` 发布。实际发布命令仅供工作流在校验发布标签后调用，分别为 `node packages/jm-npm/scripts/build-npm-packages.js --publish --registry npmjs --packs-dir npm-packs` 与 `node packages/jm-npm/scripts/build-npm-packages.js --publish --registry github --packs-dir npm-packs`。不要在同一作业混用两套授权。
