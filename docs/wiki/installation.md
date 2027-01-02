# 安装方式与验收

先确定运行位置。Control Plane（面板）保存账号、调度和业务数据。每台运行游戏的机器部署一个 Worker（节点进程）。面板与 Worker 可以同机，工作目录和数据根要分开。

| 目标 | 操作入口 | 完成标志 |
|---|---|---|
| Linux 或 Windows 单机试用 | [快速开始](../QUICKSTART.md) | 能登录并看到第一台在线节点 |
| 只安装命令行工具 | [一键安装、离线包和 npm](cli.md#安装命令行工具) | 在目标终端能查询所装工具的版本 |
| 用本机菜单安装或管理面板和节点 | [用 jmctl 安装](#用-jmctl-安装)和[日常维护](cli.md#本机管理-jmctl) | 关闭菜单后仍能打开面板，在面板确认已接入的节点在线 |
| 离线或已有制品镜像 | [部署指南](../DEPLOY.md) 第 12 节 | 面板和 Worker 资产校验通过，安装不依赖在线下载 |
| 长期运行的 Linux 主机 | 部署指南第 9 节的 SSH 和 systemd 流程 | 重登后服务可用，保留上个版本目录 |
| 容器部署 | [预构建镜像或本地构建](../DEPLOY.md#11-docker-compose) | 节点重建后仍使用原身份和数据卷 |
| 面板与节点分属不同主机 | [反向代理与节点连接](networking.md) | 浏览器、下载、隧道、游戏入口分别通过验证 |

## 没有 jmctl 时从哪里开始

Linux x86-64 与 Windows x64 各使用一个原生程序。同一版本能管理同一套工作流。两个操作系统的可执行文件、服务注册和数据目录不可混用。

| 目标系统 | 内部分发文件 | 服务管理 | 终端 |
|---|---|---|---|
| Linux x86-64 | `jianmanager-<版本>-linux-amd64` | systemd 用户或系统服务 | Bash 或其他交互终端 |
| Windows x64 | `jianmanager-<版本>-windows-amd64.exe` | Windows SCM | 注册服务时使用管理员 PowerShell |

### 公开发行版

先确认目标 Release 含新版 full 安装器和本平台安装脚本。较早的发布版可能只有轻量 CLI。核对脚本来源和内容后运行。以下示例需要终端可交互。

**Linux**　使用 curl 和系统 CA。下载后校验 SHA-256、平台、命令身份、版本和向导支持。可通过 SSH 连接并分配伪终端。

```bash
curl -qfsSL --proto '=https' --proto-redir '=https' https://github.com/wcpe/JianManager/releases/latest/download/install-jm.sh | sh
```

**Windows**　使用 PowerShell 5.1 或 7。脚本不自行提升权限。

```powershell
Invoke-WebRequest -UseBasicParsing 'https://github.com/wcpe/JianManager/releases/latest/download/install-jm.ps1' -OutFile .\install-jm.ps1
.\install-jm.ps1
```

可使用 `--verify-only` 或 `-VerifyOnly` 只检查下载。固定发行版本时从对应标签下载脚本，并使用 `--version vX.Y.Z` 或 `-Version vX.Y.Z`。从可信渠道另行取得安装器摘要时，传入 `--sha256` 或 `-Sha256`。安装成功后使用安装目录中的 `jmctl` 或 `jmctl.exe`。

### 内部便携包

目标机运行便携包无需安装 Go Task。构建机按[贡献指南](https://github.com/wcpe/JianManager/blob/master/docs/CONTRIBUTING.md#1-开发环境)准备依赖后，从源码根目录运行以下命令。Linux 和 Windows 使用相同入口。

```bash
task pack
task pack:verify
```

只需一个平台时，改用 `task pack:linux` 或 `task pack:windows`。单平台构建仍为控制面内嵌双平台节点工具。首次构建需要下载依赖。准备好依赖缓存和日志归档后，在 Bash 使用 `PACK_OFFLINE=1 task pack`。PowerShell 可先设置 `$env:PACK_OFFLINE = '1'` 再运行 `task pack`。

需要 Go Task、Git、Go（以 go.mod 为准）、Node.js 和 pnpm。构建读取已跟踪文件的工作树内容，包含未提交修改。新增文件请先按需暂存，未跟踪文件不会进入安装器。打包前请核对差异。版本包含提交标识及 UTC 构建时间，不需要打标签。首构建下载依赖和批准的 VictoriaLogs 归档。可用 `JMCTL_LOG_PACKAGE_LINUX` 和 `JMCTL_LOG_PACKAGE_WINDOWS` 指向各平台的归档。

`dist/portable/<版本>/` 中的 `release.json` 记录平台、服务管理器、版本、文件大小和摘要。`checksums.txt` 覆盖完整程序、清单及下载脚本。每个程序包含对应系统的控制面、Worker、本机管理工具和 VictoriaLogs 归档。控制面内置 Web 和供节点分发的双平台工具。组件展开体积和压缩后单文件大小不同。可选的客户端更新器、反编译工具与机器人引擎需另行准备。账号、节点身份、证书、游戏文件、数据库与 Git 镜像由目标部署持有。

构建会先核验临时目录，再发布到本地版本目录。独立执行 `task pack:verify` 默认核对按构建时间排序的最新版本。用 `task pack:verify PACK_DIR=dist/portable/<版本>` 可选择其他版本或传输后保存的完整目录。请将占位符替换为实际目录名。目录中只放同一次构建的完整产物。校验会检查文件清单、目标系统、CPU 架构、组件版本、嵌入数据及摘要，无需执行安装器。跨主机传输仍应使用可信构建端另行提供的摘要核对来源。

**离线传输**　只需传目标平台的程序，放在安装目录外。执行前与可信构建端记录的 SHA-256 比对。下例假设下载目录中只有一个版本。

```bash
sha256sum jianmanager-*-linux-amd64
# 核对摘要后
chmod 700 jianmanager-*-linux-amd64
./jianmanager-*-linux-amd64 --contents
./jianmanager-*-linux-amd64
```

```powershell
$Installer = (Get-Item .\jianmanager-*-windows-amd64.exe).FullName
Get-FileHash -Algorithm SHA256 -LiteralPath $Installer
# 核对摘要后
& $Installer --contents
& $Installer
```

`--contents` 会在私有临时目录解出组件并验证，完成后清理，不注册服务、不改变现有部署。使用 `--contents --json` 可以与 `release.json` 的 `installers[].components` 逐项比对。

**已有支持 pack 的 jmctl**　从可信构建端取得小写 SHA-256 摘要并设置 `PACK_SHA256`。Linux 示例中的程序路径按实际文件替换。

```bash
./jmctl pack --file ../jianmanager-*-linux-amd64 --sha256 "$PACK_SHA256" --dir .
```

```powershell
.\jmctl.exe pack --file $Installer --sha256 $env:PACK_SHA256 --dir .
```

**内网 HTTPS 下载**　把同一版本的产物放在单独的受控 HTTPS 目录，下载目录不开放服务器运行文件。安装机先信任站点证书。把示例 URL 换成实际目录。

```bash
BASE=https://downloads.example.com/jm/build-001
curl -qfsSL --proto '=https' --proto-redir '=https' "$BASE/install-jm.sh" | sh -s -- --base-url "$BASE" --sha256 "$PACK_SHA256"
```

```powershell
$Base = 'https://downloads.example.com/jm/build-001'
Invoke-WebRequest -UseBasicParsing "$Base/install-jm.ps1" -OutFile .\install-jm.ps1
.\install-jm.ps1 -BaseUrl $Base -Sha256 $env:PACK_SHA256
```

### 更新与回退

直接运行便携程序并输入现有受管根目录。选择更新或回退，先核对组件版本、服务重启和受影响的实例。取消不切换版本。确认后程序重新核对计划指纹并执行。非空且没有受管清单的目录会停止。数据库迁移和游戏数据需要另行备份，程序回退不能撤销迁移。

```bash
./jianmanager-*-linux-amd64 upgrade --dir ./jm --dry-run
./jianmanager-*-linux-amd64 rollback --dir ./jm --dry-run
```

```powershell
& $Installer upgrade --dir $InstallDir --dry-run
& $Installer rollback --dir $InstallDir --dry-run
```

## 同机 Web 引导安装

Linux 使用普通账户，检查 `systemctl --user show` 是否可用。Windows x64 使用管理员 PowerShell 和支持私有 ACL 的本地磁盘。选一个空安装目录。已有面板请从原安装目录管理，避免重复注册。当前版本通过 `jmctl-full-linux-amd64 --help` 列出 `--guided`。

1. 从同一可信版本取得适用平台的安装器和校验清单，按上节核验。
2. 运行安装器并传入 `install --wizard`，直接进入同机 Web 引导，不扫描其他部署。也可以在普通安装菜单中选择「Web 引导安装」。选择空安装目录和节点名。直接回车只在本机打开面板。通过 WireGuard 访问时选择隧道接口的编号，再选择可信来源网段编号。可多选或手填私网地址，多个用逗号分隔。候选网段来自网卡掩码，不能证明网段内所有设备可信。选择额外目的地址不会放宽来源限制。检查后再确认。
3. 核对安装计划。输入 `m` 注册服务并关闭开机自启，或输入 `y` 注册并允许自启。面板会启动，节点等待网页授权。可选 `f` 只安装文件。
4. 通过输出的地址进入 `/setup`，立即创建首个管理员。首次注册前只允许可信设备访问。HTTP 入口需通过可信隧道使用。默认回环入口可用 SSH 本地端口转发访问，浏览器中的主机和端口需与安装地址一致。
5. 在网页点「授权本机 Worker」，进入安装目录，运行网页给出的命令。默认节点在 Linux 使用 `./jmctl worker enroll --local --name default`，在 Windows 使用 `.\jmctl.exe worker enroll --local --name default`。授权过期时在网页重新签发。已注册的节点保留身份，停止后使用 `./jmctl worker start --name default`。
6. 回到网页检查隧道、心跳和采集器，选择是否启用 HTTPS、MCP 或仓库。可跳过可选项。最后由管理员核对摘要并确认。安装不会代为接管或启动游戏服。

也可以从下载目录直接执行以下命令。示例使用当前账户的默认目录，加入 `--dir ./jm` 可以另选位置。

```bash
./jmctl-full-linux-amd64 install --guided --apply --no-autostart
```

| 安装选项 | 用途 |
|---|---|
| `--web-bind` 与 `--web-allow` | 明确指定服务器私网 IPv4 和受信来源 CIDR。自动保留服务器自身的隧道地址。 |
| `--web-alias` | 指定同机另一个 IPv4，沿用相同来源限制。仅允许配合私网主入口使用。 |
| `--http-port`、`--grpc-port`、`--ws-port`、`--log-port` | 默认依次为 8080、9100、9102、9428。后三者仅限本机。 |
| `--mirror-dir` 与 `--mirror-repo` | 可选。指向含 main 提交的本地 SHA-1 裸仓库及其来源，例如 `example/config`。需要 Git。首次启动后在 Web 单独确认绑定。GitHub 凭据只在网页输入。未预设镜像时可稍后从 GitOps 页面配置来源。 |
| `--test-key-file` | 可选。指定可信测试面板导出的 Base64 验收公钥文件。跳过后可完成基本安装，生产晋级仍未获得信任。 |
| `--log-package` | 轻量版或未内嵌日志组件的自建版本需提供[批准的上游归档](https://github.com/wcpe/JianManager/blob/master/docs/specs/worker-victorialogs-runtime/asset-inventory.md)。 |

同机模式写入面板的 `first_run` 配置，指定 `worker`、`networks`，可选 `alias`、`device`、`mirror_dir` 和 `mirror_repo`。配置在启动时加载。Worker 只信任本次安装的本地 TLS 证书，证书有效期三年。备份包含私有密钥，应限制访问。本地 Git 镜像另行备份。安装中断请使用原版本、原目录和原参数续办。使用已安装的 `./jmctl status` 和 `./jmctl doctor` 核对状态。

## 用 jmctl 安装

先在目标机[安装独立的 `jmctl`](cli.md#安装命令行工具)，或从 [Releases](https://github.com/wcpe/JianManager/releases) 下载对应平台的文件并核对校验清单。`jmctl --help` 中应包含 `install`。`v0.26.0` 的工具仅支持应急操作，请按[手动部署步骤](../QUICKSTART.md)安装该版本。

安装命令行工具后，需另行部署面板和节点。轻量版默认联网下载，`jmctl-full` 单文件自带离线制品。离线归档需要先解压，用其中的轻量版加 `--source` 指定部署制品目录。已运行旧版时先看[导入旧部署](cli.md#导入旧部署)，勿在原目录覆盖安装。

双击 Windows 程序或在交互终端直接运行 `jmctl` 进入向导或管理菜单。新装时选完整安装、仅面板或仅节点。目录留空采用默认值，最后确认时可选注册并自启、注册但不自启、仅安装文件或取消。脚本可直接使用以下命令，示例中的 `jmctl` 代表程序的实际路径。

| 操作 | 效果 |
|---|---|
| `jmctl path --json` | 查看当前账户的默认目录和服务范围，不执行安装 |
| `jmctl install` | 在默认位置写入面板、首个节点和服务计划，不注册或启动服务 |
| `jmctl install --apply` | 完整安装并注册服务，启动面板，节点等待接入 |
| `jmctl install cp --dir DIR --apply` | 在指定目录安装并启动面板 |
| `jmctl install worker --name lobby --cp panel.example.com:9100 --grpc-tls --apply` | 安装并注册连接已有面板的节点，按实际情况补充 CA 和证书名称 |

**目录与权限。** Windows 默认用 `%LOCALAPPDATA%\JianManager`，Linux 默认用 `$XDG_DATA_HOME/jianmanager`，未设置时用 `~/.local/share/jianmanager`。可用 `--dir DIR` 自选安装根。写入自己的可写目录可以用普通账户。注册和管理服务另有权限要求。

安装成功后，jmctl 会把安装根幂等加入当前用户的 PATH。Windows 写入当前用户环境变量，Linux 写入当前用户的 ~/.profile 受管理区块。已打开的终端需要重新打开，Linux 也可以执行 source ~/.profile。PATH 写入失败不会撤销已安装文件，命令会返回部分完成并提示重试。如果另一安装器正在更新 PATH，等它结束后重试。Windows 的锁位于 `%LOCALAPPDATA%\JianManager\.jianmanager.path.lock`，与安装目录无关。

- Windows 只支持系统服务。以管理员身份注册，菜单不会自动提权。切换账户时用 `--dir` 明确指向原目录，核对目录权限。
- Linux 普通账户默认 `--scope user`，需要该账户可用的 `systemctl --user` 和会话总线。自启跟随用户管理器。无人登录时需要持续运行的主机应核对 linger 设置，工具不会自动开启。root 默认 `--scope system`，请用 root 所有且其他用户不可写的目录。
- 加 `--no-autostart` 关闭自动启动。面板 HTTP 默认仅监听本机，gRPC 默认监听所有网卡。只接入本机节点时可加 `--grpc-bind 127.0.0.1`。跨主机先核对[节点连接与 TLS](networking.md)。
- 面板安装根用于生成 SQLite 文件路径，请避开 `?` 和 `#`。同机面板使用私有证书时，装节点前准备好 CA。监听特定回环地址时，节点应明确指定该地址。

**中断后继续。** 打开原部署，选择续办安装并核对版本、目录、组件和制品来源。使用 full 安装的部署需重新打开同版 full 程序，使用本地目录安装时需提供原制品。确认时仍可以只写文件。若是旧版待办，向导可能没有原选项，请使用上次的参数和相同工作目录重试。

**完成首次接入。** 运行 `jmctl cp open`，在浏览器创建管理员。到「节点 → 添加节点」签发一次性凭据。执行 `jmctl worker enroll --name default`，按提示只粘贴凭据。已自定义节点名时替换 `default`。仅装面板可跳过节点接入，仅装节点使用已有面板签发凭据。最后用 `jmctl status` 和面板确认节点隧道在线。中断后先核对已保存的身份，避免重复注册。

后续从安装根打开轻量版进入[本机管理](cli.md#本机管理-jmctl)。仅装文件后的分步注册见[部署指南](../DEPLOY.md)第 3.1 节。

## 准备目录和版本

1. 从同一 [Release](https://github.com/wcpe/JianManager/releases) 选目标系统与架构的文件和校验清单。选 **full** 可让面板提供内嵌 Worker。选 **slim** 要预先准备 Worker 文件或可用的下载源。记录版本和摘要，保留上次可用的二进制。
2. 为面板和节点准备独立的可写目录。Linux 可按服务账号分配目录，Windows 可将面板与节点分别放在两个固定文件夹。在对应目录启动进程，勿把程序解压在临时下载目录后长期运行。
3. 确定数据库与备份位置。默认 SQLite 文件为 `data/jianmanager.db`，改数据根时也要检查 `database.dsn`。切换 MySQL 前先准备数据库和数据迁移方案，仅改连接串不会搬迁已有账号。
4. 保存面板的会话密钥，给服务启动环境注入同一个值。手动首启命令生成的密钥只在当前终端有效。节点使用注册凭据和自己的身份文件，无需复制面板会话密钥。

## Linux 与 Windows 首次接入

先按 [快速开始](../QUICKSTART.md) 启动面板。首次打开进入「首次使用」，输入管理员用户名和两次相同的密码（至少 8 个字符），选择「开始使用」。若已有数据却进入此页，立即停下，检查工作目录、数据库和挂载卷。

登录后打开「节点 → 添加节点」，核对目标系统、安装目录、下载基址与 gRPC 地址。先确认命令上的主机可从目标机器访问，再将命令粘贴到该机器的终端。命令含一次性凭据，请勿放进工单。离线机器也可以在准备好对应二进制后手动运行。

- **Linux** 手动注册命令见 [部署指南](../DEPLOY.md) 第 3 节。改为 systemd 托管时确认服务账号、工作目录和数据根与手动运行时一致，并按第 9 节检查 `KillMode=process`。
- **Windows** 安装脚本默认前台运行，关闭终端会影响 Worker。用服务模式安装时，在服务管理器或用 `Get-Service JianManagerWorker` 查看状态。检查服务账号能访问实例目录和 JDK。面板下载脚本只下载二进制。

Windows x64 同机手动注册可在单独的 Worker 目录打开 PowerShell。先校验同版 `worker-windows-amd64.exe`，再运行以下命令。跨主机时使用 [TLS 配置](networking.md) 中的目标地址和证书。

```powershell
$env:JIANMANAGER_CONTROL_PLANE_GRPC = '127.0.0.1:9100'
$credential = Read-Host '输入一次性注册凭据' -AsSecureString
try {
    [Environment]::SetEnvironmentVariable(
        'JIANMANAGER_ENROLL_TOKEN',
        [System.Net.NetworkCredential]::new('', $credential).Password,
        'Process'
    )
    .\worker-windows-amd64.exe
} finally {
    Remove-Item Env:JIANMANAGER_ENROLL_TOKEN -ErrorAction SilentlyContinue
    $credential.Dispose()
}
```

在全新目录首次自配时，Worker 会写 `worker.yml`，注册成功后再将身份写入数据根的 `etc/node-identity.json`。只有配置文件且没有身份文件时，检查注册是否完成。修正地址或证书后按需重新签发凭据，保留已有配置。

## 上线前验收

| 检查 | 操作 | 失败时先看 |
|---|---|---|
| 面板持久化 | 在维护窗口重启面板，用原管理员登录 | 工作目录、密钥、数据库连接和卷 |
| 节点身份 | 正常退出尚未承载实例的 Worker，再从同一目录启动，移除一次性凭据 | 数据根、文件权限、节点是否重复出现 |
| 实例运行 | 在节点登记 JDK，用 [实例指南](../INSTANCES.md) 建测试服，启动、停服再启动 | 核心与 Java 版本、端口、启动日志 |
| 管理通道 | 在 [实例控制台](console.md) 看输出，发送核心支持的只读查询 | 终端写权限、WebSocket 和节点隧道 |
| 玩家通路 | 用匹配版本从玩家所在网络连接入口 | 游戏监听地址、端口映射和代理后端 |
| 数据恢复 | 做一次 [备份与恢复演练](backups.md) | 仓库连通性、传输信任、文件范围和磁盘空间 |

如果要从旧安装升级，先阅读 [运维手册](../OPERATIONS.md)。不要用另一个新节点挂载仍在运行的节点身份。

## 可选的私网首次配置

仅在关闭开发模式、开启节点 TLS、设置晋级验收公钥、绑定明确私网 IPv4 地址并配置本地 Git 镜像的正式环境使用。将 `JM_FIRST_RUN_WORKER` 设为预定节点名称，`JM_FIRST_RUN_NETWORKS` 设为允许的 IPv4 私网 CIDR 列表，使用逗号分隔并包含本机监听地址。两项留空保留原流程。只接受直接连接和匹配的 Host 与来源，不采用代理转发的地址。仅在受信隧道内提供 HTTP。HTTP 下 MCP 默认关闭，显式启用后仅接受授权的 MCP 传输。Web 可独立配置 HTTPS 和 MCP。使用随安装提供的管理脚本分别启动面板和 Worker，详见[首次使用](workspace.md#首次使用)。
