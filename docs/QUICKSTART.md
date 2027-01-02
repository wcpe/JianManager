# 快速开始

在一台 Linux 或 Windows 主机上启动面板，再接入第一个 Worker。面板负责账号、配置和调度，Worker 在游戏服务器所在的机器上管理进程。两者可以同机运行，请分别使用独立的工作目录。

> 本手册跟随 `master`。已安装发布版时，请从 [Releases](https://github.com/wcpe/JianManager/releases) 打开相应标签下的说明。升级前先看 [更新日志](https://github.com/wcpe/JianManager/blob/master/CHANGELOG.md)。

已有面板时，直接[安装并登录 `jm`](wiki/cli.md#安装命令行工具) 做远程运维。需要托管服务时，先安装命令行工具，再按[本机向导](wiki/installation.md#用-jmctl-安装)执行 `jmctl install --apply`。也可使用 [Docker Compose](DEPLOY.md#11-docker-compose)。以下步骤适用于手动启动面板，已有部署请勿重复初始化。

没有 jmctl 的新服务器可查看[下载引导和离线安装](wiki/installation.md#没有-jmctl-时从哪里开始)。在源码根目录执行 `task pack` 可生成 Linux 与 Windows 便携包，随后执行 `task pack:verify` 核对清单。

**首次安装同机正式面板**　Linux x86-64 和 Windows x64 均可使用对应系统的同机引导安装器，从空目录开始安装。程序自带面板、Worker、命令行与受管日志组件。选择 [Web 引导安装](wiki/installation.md#同机-web-引导安装) 后，无需手写配置或粘贴注册令牌。

## 1. 下载并校验

打开 [最新发布](https://github.com/wcpe/JianManager/releases/latest)，下载对应平台的完整版面板与同一版本的 `checksums.txt`。完整版内嵌 Worker，首次接入时可以由面板分发。运行面板无需安装 Go、Node.js 或单独的数据库。

| 平台 | 完整版文件 | 在下载目录中查看 SHA-256 |
|---|---|---|
| Linux x86-64 | `control-plane-linux-amd64` | `sha256sum control-plane-linux-amd64` |
| Windows x64 | `control-plane-windows-amd64.exe` | `Get-FileHash .\control-plane-windows-amd64.exe -Algorithm SHA256` |

把输出和校验文件里对应文件名的摘要比对。若不一致，停止并从同一发布页重新下载。其他架构、精简版和命令行工具以发布页实际资产为准。

## 2. 启动面板

首次初始化请限制为仅管理员可访问。示例让 HTTP 服务监听本机，另请限制主机的 gRPC 端口 `9100` 只供受管节点访问。以下会话密钥仅在当前终端生效，正式部署请用密钥管理工具持久配置同一个值。更换密钥会使已有会话失效。

**Linux（Bash，需 OpenSSL）**

```bash
chmod +x control-plane-linux-amd64
export JIANMANAGER_SERVER_HOST=127.0.0.1
export JIANMANAGER_JWT_SECRET="$(openssl rand -hex 32)"
./control-plane-linux-amd64
```

**Windows（PowerShell）**

```powershell
$bytes = New-Object byte[] 32
$rng = [System.Security.Cryptography.RandomNumberGenerator]::Create()
try { $rng.GetBytes($bytes) } finally { $rng.Dispose() }
$env:JIANMANAGER_SERVER_HOST = '127.0.0.1'
[Environment]::SetEnvironmentVariable('JIANMANAGER_JWT_SECRET', [Convert]::ToBase64String($bytes), 'Process')
.\control-plane-windows-amd64.exe
```

在本机打开 [管理面板](http://127.0.0.1:8080)，创建首个管理员并登录。默认使用 SQLite。保留工作目录和数据目录，重启前确认仍从原目录加载配置。异机访问、TLS、容器和系统服务见 [部署指南](DEPLOY.md)。

## 3. 接入 Worker

1. 在面板的「节点」页选择「添加节点」，按目标机平台生成安装命令。命令包含一次性注册凭据，请在目标机私下执行。
2. 同机部署可使用回环地址。异机部署时，确认下载地址和 gRPC 地址都能从 Worker 访问，先按部署指南配置传输和访问范围。
3. 返回节点列表，确认状态为在线，CPU 和内存指标持续刷新。重启后应复用原有节点身份。不要把带身份文件的数据目录复制到第二台机器。

管理连接由 Worker 主动发起。玩家连接游戏服所需的端口需要另外规划。部署机器人时还要确认执行节点已配置兼容的 Go `mcbot`。

## 4. 接下来做什么

- 按 [安装方式与验收](wiki/installation.md) 检查重启和数据持久化。需要查某个菜单时打开 [管理台页面索引](wiki/pages.md)。
- 已有游戏目录或想新建 Paper、Velocity 实例，继续看 [创建与接管实例](INSTANCES.md)。
- 节点未上线、终端断开或升级前要做备份，查看 [日常运维与排障](OPERATIONS.md)。
- 要区分平台日志和游戏服输出，查看 [日志系统说明书](LOGS.md)。
