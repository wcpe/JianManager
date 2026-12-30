# 安装方式与验收

先确定运行位置。Control Plane（面板）保存账号、调度和业务数据。每台运行游戏的机器部署一个 Worker（节点进程）。面板与 Worker 可以同机，工作目录和数据根要分开。

| 目标 | 操作入口 | 完成标志 |
|---|---|---|
| Linux 或 Windows 单机试用 | [快速开始](../QUICKSTART.md) | 能登录并看到第一台在线节点 |
| 在本机独立托管面板或节点 | [部署指南](../DEPLOY.md) 第 3.1 节的 `jmctl` 在线或离线安装 | 核对所选服务状态，安装节点后再从面板确认在线 |
| 离线或已有制品镜像 | [部署指南](../DEPLOY.md) 第 12 节 | 面板和 Worker 资产校验通过，安装不依赖在线下载 |
| 长期运行的 Linux 主机 | 部署指南第 9 节的 SSH 和 systemd 流程 | 重登后服务可用，保留上个版本目录 |
| 容器试用 | 部署指南第 11 节的 Compose 流程 | 节点重建后仍使用原身份和数据卷 |
| 面板与节点分属不同主机 | [反向代理与节点连接](networking.md) | 浏览器、下载、隧道、游戏入口分别通过验证 |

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
