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
