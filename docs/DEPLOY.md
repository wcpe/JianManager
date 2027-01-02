# JianManager 部署指南

第一次安装请先看 [快速开始](QUICKSTART.md) 和 [安装方式与验收](wiki/installation.md)。跨主机配置见 [反向代理与节点连接](wiki/networking.md)。备份和故障定位见 [日常运维](OPERATIONS.md)。开发构建见仓库根 [README.md](../README.md)。

## 1. 产物与组件

[发布页](https://github.com/wcpe/JianManager/releases/latest) 按组件和平台提供独立文件。请下载与目标平台匹配的二进制并对照同一发布的 `checksums.txt` 校验。下表省略平台后缀。

| 文件 | 说明 |
|---|---|
| `control-plane`(`.exe`) | Control Plane：唯一面向浏览器的 HTTP 入口，已内嵌前端 UI（单二进制） |
| `worker`(`.exe`) | Worker Node：受 Control Plane 通过 gRPC 调度，管理本机游戏服进程、终端、指标、Bot |
| `jm` (`.exe`) | 在操作机上通过面板 HTTPS 和个人令牌执行日常运维 |
| `jmctl`(`.exe`) | 本机部署与服务管理（第 3.1 节），以及面板和节点不可用时的实例救援（第 13 节） |
| `checksums.txt` | 各平台二进制的 SHA-256 摘要 |

`jm` 与 `jmctl` 是两个独立的 Go CLI。参阅[一键安装、离线安装与包管理](wiki/cli.md#安装命令行工具)。直接使用 Release 程序不需要 Node.js。npm 或 GitHub Packages 安装时选 `@wcpe/jm` 或 `@wcpe/jmctl`，由 Node.js 启动器调用对应平台程序。

CP 内嵌轻量版 `jmctl`。原有 Worker 安装脚本及升级流程可通过 CP 的 `/downloads/jmctl-*` 路由取得同版救援工具。

三进程模型：`浏览器 →(HTTP/WS)→ Control Plane →(gRPC)→ Worker Node →(spawn)→ Go mcbot`。
Bot Worker 是 Worker 直接启动的 Go mcbot 子进程，经本机 gRPC Unix socket 通信；Worker 运行时不需要 Node.js。

## 2. 环境要求

- Control Plane / Worker：对应平台的可执行文件即可运行，无需额外运行时（纯 Go 静态二进制，内置 SQLite）。
- 运行 Minecraft 等游戏服：目标 Worker 机需要对应 JDK。请按游戏版本和核心的要求选择 Java 版本。可在节点托管便携 JDK（见 §7），无需系统预装。
- Bot 功能：Worker 机需要部署 `bot_worker.binary` 指定的 Go mcbot，不需要 Node.js。
- 数据库：默认 SQLite（零依赖）；生产可切 MySQL（见 §4）。

## 3. 快速部署（单机）

按 [快速开始](QUICKSTART.md) 完成面板启动和首个管理员创建。通常直接使用「节点 → 添加节点」生成的安装命令。要手动运行 Linux x86-64 Worker，在另一工作目录放置已校验的对应文件，首次在 Bash 中执行以下命令。

```bash
chmod +x worker-linux-amd64
export JIANMANAGER_CONTROL_PLANE_GRPC=127.0.0.1:9100
(
  read -rs -p '输入一次性注册凭据 ' JIANMANAGER_ENROLL_TOKEN || exit 1
  printf '\n'
  export JIANMANAGER_ENROLL_TOKEN
  ./worker-linux-amd64
)
```

一次性凭据只在子 shell 和它启动的进程中生效。在面板确认节点在线。正常退出后再次启动时保留数据目录和连接地址，直接运行 `./worker-linux-amd64`，无需重复传入注册凭据。

### 3.1 用 jmctl 托管本机服务

适用于包含下列制品的版本。请先核对发布页的版本、平台及 `checksums.txt`。默认安装位置和服务权限见[安装手册](wiki/installation.md#用-jmctl-安装)。Windows 注册 SCM 服务需管理员权限，Linux 普通用户默认用自己的 systemd，root 默认用系统级 systemd。请用新的安装目录，旧部署可先运行 `jmctl doctor --dir DIR` 只读检查。下文用 `DIR` 表示安装根，`SOURCE` 表示离线制品目录，`jmctl` 代表所选程序的实际路径。

| 安装来源 | Windows x64 | Linux amd64 |
|---|---|---|
| 轻量版 | `jmctl-windows-amd64.exe` | `jmctl-linux-amd64` |
| full 离线单文件 | `jmctl-full-windows-amd64.exe` | `jmctl-full-linux-amd64` |
| 离线归档 | `jmctl-full-windows-amd64.zip` | `jmctl-full-linux-amd64.tar.gz` |

- 轻量版默认按正式版本从官方 HTTPS 发行源获取 `manifest.json` 和所选制品，也可显式传 `--online`。开发构建可用本地制品。
- full 单文件直接使用内嵌制品，省略来源参数。使用归档时先解压，运行其中的轻量版并传 `--source SOURCE`，指向包含 `manifest.json` 的目录。离线安装无需访问发行站点，接入节点仍需连通面板。

**安装并接入。** 在交互终端直接运行程序可打开向导。`jmctl install` 直接在当前用户的数据目录安装完整文件并生成服务计划。要在自选目录安装并注册服务，用 `jmctl install all --dir DIR --apply`。Linux 可在新装时指定 `--scope user` 或 `--scope system`。仅装面板将 `all` 换成 `cp`，仅装节点换成 `worker`。首次安装默认节点名为 `default`。面板 HTTP 默认仅监听本机，gRPC 默认监听所有网卡，只接入本机节点时可用 `--grpc-bind 127.0.0.1`。跨主机安装时用 `--cp` 指定面板 gRPC 地址，并按[节点连接指南](wiki/networking.md)配置 TLS。

1. `--apply` 注册所选系统服务，并启动本次安装的面板。Worker 等待接入。仅安装节点时直接到第 3 步。
2. 运行 `jmctl cp status --dir DIR` 核对服务，再用 `jmctl cp open --dir DIR` 打开面板，在浏览器中创建管理员或登录。仅安装面板时到此结束。
3. 在面板「节点 → 添加节点」签发一次性凭据，运行 `jmctl worker enroll --dir DIR --name default`，按提示只粘贴凭据。脚本可通过 `--token-stdin` 从标准输入提供凭据。不要把凭据写到命令行、日志或清单中。
4. 运行 `jmctl worker status --dir DIR --name default` 核对身份和连接，在面板确认该节点在线。若接入中断，先核对已保存的节点身份与面板记录，保留原数据目录。

**分步部署。** 如需先检查服务计划，改用 `jmctl install all --dir DIR`。省略 `--apply` 仍会写入程序、配置、安装清单和计划。下列命令依次预览服务注册、注册两项服务、启动面板。仅装一个组件时跳过另一个组件的命令。有面板时从第 2 步继续，仅装节点时从第 3 步继续。

```text
jmctl cp apply --dir DIR --dry-run
jmctl worker apply --dir DIR --name default --dry-run
jmctl cp apply --dir DIR
jmctl worker apply --dir DIR --name default
jmctl cp start --dir DIR
```

**安装和续办。** 显式指定 `--online=false` 时，轻量版要求提供 `--source DIR`，full 使用内置制品。若在安装期间断电，请用相同的目录、选项和同版制品重试。程序会核对安装记录和已写入的文件，发现陌生内容时停止。自选目录会登记到当前账户的本机部署索引，索引只帮助定位，实际操作仍会核验目标。

安装成功后，jmctl 会将安装根加入当前用户 PATH。Windows 通过当前用户环境变量生效，Linux 通过 ~/.profile 的受管理区块生效。已打开的 shell 需要重新打开或重新加载配置。

**服务权限。** Windows 的系统服务以 LocalSystem 身份运行。注册前请确认安装根、程序、配置及其父目录受保护。共享可写目录或其他普通账户可替换的目录会被拒绝。只安装文件仍可选个人目录。Linux 系统级服务要求受信任的 root 路径，用户级服务使用自己的管理器。

受管面板只打开本部署 `cp/data/jianmanager.db`。数据库驱动、路径和数据根在服务启动与账号命令中统一核对。受管节点使用自己的 `data/var/servers`，启用机器人时使用本节点 `bin` 下的 Go mcbot。请清除与这些约束冲突的环境覆盖。安装或导入机器人时会核对 Go 模块、命令入口、操作系统和架构，运行是否就绪还要核对分片回执。

如果只装了文件，或注销服务后曾中断，可使用对应组件的 `uninstall --yes` 解除托管。工具要先确认服务未登记、进程已退出且目标明确，保留配置、数据和版本文件。服务状态未知、存在残留进程或无法核验权限时会拒绝。

**日常操作。** 使用安装根中的轻量版。无法唯一定位部署时指定 `--dir DIR`，多个节点再用 `--name NAME` 选择。面板配置在 `cp/control-plane.yml`，节点配置在 `workers/NAME/worker.yml`，各自的 `data` 目录应随配置一并保留。首次注册前应移除与已确认地址或 TLS 设置冲突的服务环境变量。

| 目的 | 操作 |
|---|---|
| 查看状态和日志 | `jmctl status --dir DIR` 查看概况，`jmctl worker logs --dir DIR --name default -f` 跟踪节点日志 |
| 服务和开机策略 | 在 `jmctl cp` 或 `jmctl worker` 后使用 `start`、`stop`、`restart` 管理当前进程，`enable`、`disable` 控制开机启动 |
| 同版修复 | 确认目标已停，使用 `jmctl worker repair --dir DIR --name default --source SOURCE` 恢复与清单摘要匹配的制品 |
| 解除托管 | 核实备份和停机影响后，执行 `jmctl worker uninstall --dir DIR --name default --yes` 或 `jmctl cp uninstall --dir DIR --yes`。保留原配置和数据，恢复时选择原目标及同版制品 |

**停机前先核对负载。** 节点停止或重启可能中断游戏和容器。运行的 Bot 分片按实际会话核对影响。空闲分片也须受控退出，状态不完整或超时会阻止后续操作。用 `jmctl worker restart --dir DIR --name default --preview --json` 预览本次重启影响。影响未知时保留服务并检查日志，恢复后核对实例及终端回执。管理器直接停机可能绕过检查。`jmctl worker stop` 面向一个节点，`jmctl stop --all` 预览整套停机，`jmctl stop UUID` 直接请求停止单个实例（第 13 节）。整套操作、账号与配置维护、备份恢复和旧部署导入见[本机管理手册](wiki/cli.md#本机管理-jmctl)。

## 4. Control Plane 配置

读取顺序：当前目录 `control-plane.yml` / `configs/control-plane.yml`（`.yml` 优先、找不到回退 `.yaml`，FR-224），再被 `JIANMANAGER_` 前缀环境变量覆盖（`.` → `_`）。

```yaml
server:
  host: 0.0.0.0
  port: 8080          # 浏览器访问端口（API + UI）
  dev_mode: false
grpc:
  port: 9100          # Worker 连接的 gRPC 端口
  tls:
    enabled: false    # 开启后 Worker 使用 CA/server_name 建立 TLS，禁止明文降级
    cert_file: ""    # 面板的 PEM 证书链，启用 TLS 时必填
    key_file: ""     # 对应私钥文件，启用 TLS 时必填
  trusted_cidrs: []  # 仅用于明确授权私有网段上的可信传输；只接受 RFC1918/ULA 网段
database:
  driver: sqlite      # sqlite | mysql
  dsn: data/jianmanager.db   # MySQL 示例: user:pass@tcp(host:3306)/jianmanager?charset=utf8mb4&parseTime=True
jwt:
  # 通过环境变量 JIANMANAGER_JWT_SECRET 注入会话密钥，生产模式拒绝空值和开发默认值。
  # ws_secret: 留空即可——CP↔Worker WS 令牌密钥（终端/探针桥，FR-275/ADR-061）：生产未配时
  # 自动生成并持久化到数据根 etc/ws-token-secret.key，经注册/心跳自动下发给 Worker，零配置可用。
  # 请与用户会话密钥分开保存。
  access_ttl: 15m
  refresh_ttl: 168h
log:
  level: info         # debug|info|warn|error
  format: json        # json|text
file_version:         # 通用文件改前快照（FR-051）
  max_per_file: 20    # 单文件保留版本上限，超出删最旧；<=0 不限制
  max_size_bytes: 5242880  # 触发快照的单文件大小上限（默认 5MiB），超过则跳过；<=0 不限制
business_action_policy: []  # 第三方业务动作授权；默认不开放，仅从该 YAML 加载
```

第三方业务动作在 `business_action_policy` 中逐项登记：每条包含正整数 `instance_id`、`domain`、`action` 和 `risk`（`READ`、`WRITE` 或 `DESTRUCTIVE`）。不支持通配、重复或覆盖内置动作，也不接受同名环境变量覆盖。部署前先用目标实例的只读清单核对制品与动作级别，然后只登记确有使用必要的实例和动作；未登记将拒绝派发。登记不是授权：已有用户权限、Agent 能力、实例范围和确认仍须满足。配置随控制面发布生效；发布或回滚前须核对当前版本与策略是否配套。

常用环境变量覆盖：

| 环境变量 | 对应配置 | 默认 |
|---|---|---|
| `JIANMANAGER_SERVER_PORT` | server.port | 8080 |
| `JIANMANAGER_GRPC_PORT` | grpc.port | 9100 |
| `JIANMANAGER_GRPC_TLS_ENABLED` | grpc.tls.enabled | false |
| `JIANMANAGER_GRPC_TLS_CERT_FILE` | grpc.tls.cert_file | 空 |
| `JIANMANAGER_GRPC_TLS_KEY_FILE` | grpc.tls.key_file | 空 |
| `JIANMANAGER_OAUTH_ISSUER_URL` | oauth.issuer_url | 空，外部访问时指定面板基址 |
| `JIANMANAGER_ENROLL_ADVERTISE_GRPC` | enroll.advertise_grpc | 由请求主机名和 gRPC 端口推导 |
| `JIANMANAGER_ENROLL_SCRIPT_BASE_URL` | enroll.script_base_url | 由请求协议与主机推导 |
| `JIANMANAGER_GRPC_TRUSTED_CIDRS` | grpc.trusted_cidrs | 空 |
| `JIANMANAGER_DATABASE_DRIVER` | database.driver | sqlite |
| `JIANMANAGER_DATABASE_DSN` | database.dsn | data/jianmanager.db |
| `JIANMANAGER_JWT_SECRET` | jwt.secret | dev-secret-change-me（**必改**；只签用户会话，不再下发 Worker） |
| `JIANMANAGER_JWT_WS_SECRET` | jwt.ws_secret | 空（生产自动生成持久化 + 注册自动下发 Worker；仅过渡兼容时显式配，FR-275/ADR-061） |
| `JIANMANAGER_DATA_DIR` | 数据根（资产/缓存） | 进程目录下 `data/` |
| `JIANMANAGER_CLIENT_KEY_ENC_SECRET` | client_dist.key_enc_secret | 使用原有 32 字节密钥的 Base64。生产环境只有无密文的新库才会自动生成密钥 |

> **凭据主密钥**　面板在修改业务表和恢复任务前检查存量凭据。生产模式禁止通过环境变量或文件使用内置开发密钥。面板优先读取 `JIANMANAGER_CLIENT_KEY_ENC_SECRET`，环境变量部署每次都要注入同一密钥。生产环境未配置时读取数据根的 `etc/client-key-enc.key`。新库没有密文时可生成并持久化该文件。存在对象存储、客户端拉取、助手或 MCP 密文时，密钥缺失、错误或存在不可读的密文都会阻止启动。请恢复对应的配置、密钥及数据库备份。拉取鉴权仍使用哈希，详见 [ADR-044](adr/README.md)。

## 5. 首次启动引导

首次访问 `http://<cp>:8080` 会进入引导页，创建首个管理员账号（FR-017）。完成后用该账号登录。无需预置 bootstrap 配置。

## 6. Worker Node 配置

节点 UUID 由面板签发。重装前备份原节点数据根和身份文件，不能靠指定一个同名节点恢复身份。常规设置可通过 `worker.yml` 或下列环境变量提供。首次注册所用的一次性凭据只通过安装命令或环境变量传入。

| 环境变量 | 说明 | 默认 |
|---|---|---|
| `JIANMANAGER_CONTROL_PLANE_GRPC` | Control Plane gRPC 地址，异机部署须指定可达地址 | `localhost:9100`（样例） |
| `JIANMANAGER_ENROLL_TOKEN` | 新节点首次注册必需，后续复用 `etc/node-identity.json` | 空 |
| `JIANMANAGER_JWT_SECRET` | 历史兼容项，Worker 不再使用；新 CP 会在注册时自动下发 WS 令牌密钥并持久化到 `etc/node-identity.json` | — |
| `JIANMANAGER_NODE_NAME` | 节点显示名 | node-01 |
| `JIANMANAGER_GRPC_TLS_ENABLED` | 使用 TLS 连接面板 gRPC 服务 | false |
| `JIANMANAGER_GRPC_TLS_CA_FILE` | 校验面板证书用的 PEM 根证书包 | 空，使用系统根 |
| `JIANMANAGER_GRPC_TLS_SERVER_NAME` | 证书上的主机名或 IP，不含协议和端口 | 从目标地址推导 |
| `JIANMANAGER_HOST` | 节点信息展示地址；不用于 CP 拨号 | 自动 |
| `JIANMANAGER_WS_PORT` | Worker WS 端口（本机探针 plugin-bridge + 本机终端回环桥，浏览器不直连） | 9102 |
| `JIANMANAGER_DATA_DIR` | 数据根（游戏服在 `var/servers/`、JDK 在 `opt/jdks/`） | 进程目录下 `data/` |
| `JIANMANAGER_MANAGEMENT_MANAGER` | 托管诊断的预期方式，对应 `management.manager`，可填 `manual`、`systemd` 或 `systemd-user` | 空，不推测 |
| `JIANMANAGER_MANAGEMENT_UNIT` | `management.unit`，系统级或用户级服务的完整单元名 | 空 |
| `JIANMANAGER_BOT_WORKER_BINARY` | Go mcbot 二进制路径（通常直接在 `worker.yml` 配置 `bot_worker.binary`） | `./mcbot`（样例配置） |
| `JIANMANAGER_DISABLE_JDK` | 设为 `1` 关闭托管 JDK 能力 | 启用 |
| `JIANMANAGER_JDK_TEMURIN_BASE` | 一键安装 Temurin 的下载基址（国内可换镜像） | `https://api.adoptium.net` |
| `JIANMANAGER_JDK_CORRETTO_BASE` | 一键安装 Corretto 的下载基址 | `https://corretto.aws` |
| `JIANMANAGER_JDK_ZULU_BASE` | 一键安装 Zulu 的元数据 API 基址 | `https://api.azul.com` |

### 制品下载范围

控制面和每个 Worker 可分别在配置文件顶层填写 `artifact_download_hosts`，重启对应进程后生效。控制面的名单用于远程制品入库和在线更新，Worker 的名单用于二进制实例、服务器核心、探针依赖、JDK 目录、镜像和归档。两端按各自用途配置。下例只演示 GitHub 发行包链路。

```yaml
artifact_download_hosts:
  - api.github.com
  - github.com
  - release-assets.githubusercontent.com
```

- 默认空名单接受公网 HTTPS 443 的首跳。下载时会检查域名解析出的每个地址，拒绝私网、回环、链路本地、共享地址和元数据端点。只写精确主机名，不能写协议、路径、端口或通配符。
- 下载最多跟随三次重定向。空名单只跟随同源跳转和内置发行站点。设置名单后，首跳、每次跳转和元数据返回的归档主机都要列出。按所选厂商补齐下载主机，例如 `api.adoptium.net`、`api.foojay.io` 或 `cdn.azul.com`。名单不能用于放行私网。
- HTTP 代理需支持向数字地址发送 CONNECT，SOCKS5 代理也要能接收已校验的 IP。TLS 证书仍按目标域名校验。若代理 URL 的协议为 `https://`，受保护下载会停止，系统不会自行改走直连。需要直连时，请按原始域名配置 `proxy.no_proxy`。检查运行日志里的 `kind`、`host`、`result` 和 `status` 可定位拒绝发生在哪一步。
- `result` 记录建立连接和接收响应头的结果。`denied` 和 `redirect_denied` 表示策略拒绝，`dial_timeout` 和 `read_timeout` 分别表示连接、读取超时。`read_failed` 表示响应头到达前读取失败。无请求体的 GET 仅在收到响应头前遇到 EOF 或 TCP 读取中断时使用剩余时间重试一次，取消和超时不会触发重试。`response` 表示已收到响应头，仍需核对状态码、传输是否完整和制品摘要。
- 内网部署优先上传到制品库，选择 `asset` 来源。更新源确需内网时，在受控环境显式启用 `update.allow_insecure` 并配置 `update.feed_url`。若制品位于独立源，还要配置 `update.binary_base_url`。该例外按协议、主机与端口匹配，禁止跳转。普通实例和 JDK 下载不继承此设置。

JDK 安装查询厂商元数据最多等待 90 秒，任务提前取消或超时时也会停止查询。同步安装和异步任务都按指定版本解析来源。旧控制面的同步安装跟随本次 RPC 取消，异步安装由任务中心控制。归档传输仍按连续无进度的时间判断停滞。远程下载和节点本地复制二进制时，填写的摘要会在替换目标文件前校验。

升级时先更新控制面，再更新 Worker。旧控制面缺少制品库编号时，新 Worker 会按外部地址检查取件请求。混跑期间暂停内网制品部署，确认节点升级后再恢复。原有 HTTP 镜像和未列出的跨站跳转需要提前迁移。

### Bot Worker（Go mcbot）

Bot 功能由 Worker 直接启动 Go `mcbot` 子进程承载，经本机 gRPC Unix socket 通信。Worker 运行时不依赖 Node.js、Mineflayer、npm 或 pnpm。

在 `worker.yml` 中配置：

```yaml
bot_worker:
  binary: ./mcbot
  max_bots: 50
  shards: 1
```

`binary` 指向与 Worker 同机部署的可执行文件（Windows 为 `mcbot.exe`），建议使用绝对路径。可以在节点「运行时」的「mcbot 机器人引擎」检查并更新已安装的官方稳定版。更新前停止 Bot 任务并释放压测预留。Worker 需有程序目录的写权限，文件系统需支持同目录硬链接。手动安装或替换路径后需重启 Worker。旧的 `bot_worker.mode` 和 `JIANMANAGER_BOT_WORKER_PATH` 不再选择执行引擎。缺少二进制时 Bot 请求失败，不会回退到脚本。

### 终端 / 探针监控 401 排查（FR-275/276，见 ADR-061）

终端页显示「**终端令牌被节点拒绝**……WS 令牌密钥与平台不一致」（而非普通「连接已断开」）时，按序核对：

1. **节点是否已升级并重启**：新版 Worker 在注册时自动获取 WS 令牌密钥（心跳持续自愈），重启节点即可；CP 与 Worker 建议同批升级。
2. **手动或旧版部署**时优先升级到与面板兼容的 Worker，确认注册时收到了专用 WS 密钥。不要将面板会话密钥复制到节点。
3. **CP 密钥被轮换过**（改了 `jwt.ws_secret` 或删了数据根 `etc/ws-token-secret.key`）：在网 Worker 会经心跳 ≤1 拍自愈；**已下发的探针桥长期 token 会失效**，需对受影响实例走「探针在线更新」（FR-068）或重建服重发探针配置，插件桥监控才能恢复。
4. 普通「连接已断开/连接 Worker 失败」是网络类问题（端口不可达、实例未运行），与密钥无关，按网络与端口章节排查。

## 7. JDK 托管（运行现代 Minecraft 服）

请按目标游戏核心要求选择 Java 版本。可让 Worker 托管便携 JDK（无需系统装 Java）：把解压好的 JDK 放到 Worker 数据根 `opt/jdks/<名>/`，节点会扫描并登记；在「一键搭建」向导里为实例绑定该 JDK（向导默认绑定节点最高版本已装 JDK）。也可用系统 Java（向导 JDK 选「不指定」），但需自行保证版本匹配。

## 8. 网络与端口

| 端口 | 进程 | 谁访问 |
|---|---|---|
| 8080 | Control Plane HTTP/WS | 浏览器、运维（含终端 `/ws/terminal` 中转） |
| 9100 | Control Plane gRPC | 各 Worker → CP（含反向隧道建立） |
| 9102 | Worker WebSocket | 本机探针 plugin-bridge 与本机终端回环桥（**浏览器和 CP 均不直连**） |

要点：浏览器只访问 Control Plane（8080）——终端一律经 CP `/ws/terminal` 中转，携带 CP 签发的一次性 token，**不再直连** Worker 的 9102。指令下发只经 Worker 主动建立的 **gRPC 反向隧道**（Worker 只出站连 9100、零入站端口要求，NAT/内网可接入）；无隧道时节点不可调用，CP 不拨号 Worker 地址。终端/探针桥 token 用专用 **WS 令牌密钥**签发校验（FR-275/ADR-061，经注册/心跳自动下发 Worker）；`JIANMANAGER_JWT_SECRET` 只签用户会话、无需 CP 与 Worker 一致，令牌 401 排查见 §6。反向代理（HTTPS）时请透传 `X-Forwarded-Proto`，终端会据此选 `wss://`。

跨主机连接请配置 gRPC TLS，并限制 `9100` 的允许来源。世界备份、恢复与存储验证等操作需要可信连接。TLS、回环或显式授权的私网范围可满足对应传输条件，普通心跳成功并不能证明这些操作可用。管理端口和玩家访问端口请分开规划。

## 9. 升级与备份

升级前先按 [运维手册](OPERATIONS.md) 验证备份。

通过第 3.1 节安装的受管组件使用[本机升级与回退](wiki/cli.md#升级与回退)。同版修复只恢复匹配的制品。下述旧部署升级步骤不适用于受管服务。

- 计划内二进制升级前先核对版本说明和服务托管方式。面板启动可能自动迁移数据库。Worker 能重连仍在运行的 daemon 进程，前提是服务管理器保留子进程，且身份、PID 记录与数据目录仍可用。容器重建或主机重启前要安排停服。
- 除了数据库，还要备份面板密钥与制品、各节点身份、实例目录和外部依赖。按 [备份与恢复](wiki/backups.md) 执行一次还原验证。

### 9.1 Linux 普通用户 systemd 的版本化 SSH 部署（FR-410）

在操作机执行 `scripts/deploy-cp.sh` / `scripts/deploy-worker.sh`，并显式使用 `JM_SERVICE_SCOPE=user`。部署成功后安装根结构如下：

```text
<安装根>/
├── current -> versions/<版本>--<UTC>--<sha12>/
├── versions/<版本目录>/{jianmanager-cp|jianmanager-worker,manifest.env}
├── data/
├── control-plane.yml       # 仅 CP
└── service.env             # 仅 CP，0600
```

每次部署先校验二进制 SHA-256，再创建不可变版本目录并原子切换 `current`；历史版本不会自动删除。首次运行会将旧安装根的裸二进制及 `.bak` 归档到 `versions/`，保留 CP 配置、数据、Worker `worker.yml` 与节点身份。已有 CP 的 JWT 不旋转；新 CP 在 `service.env` 生成随机 JWT，unit 以 `EnvironmentFile` 读取。

在操作机准备 Bash、SSH 登录和 `dist/` 下对应目标架构的 `control-plane-linux-<架构>` 与 `worker-linux-<架构>`。确认远端的用户级 systemd 可用，退出登录后也能运行。先将下面的示例主机名和账号替换为部署目标。`--dry-run` 只打印计划。以下示例适用于已隔离的受信网络，跨网部署请先按 [节点连接](wiki/networking.md) 配置两端 TLS，SSH 登录仅保护部署过程。

```bash
export JM_SERVICE_SCOPE=user JM_SSH_USER=deploy
JM_SSH_HOST=panel.example.com bash scripts/deploy-cp.sh --dry-run
JM_SSH_HOST=panel.example.com bash scripts/deploy-cp.sh
```

**先核对脚本版本**。当前 `scripts/deploy-worker.sh` 上传时读取 `scripts/install-worker.sh`，本仓库的实际文件在 `scripts/embed/install-worker.sh`。旧路径缺失时首次部署和更新都会在上传阶段中断，`--dry-run` 无法发现它。可直接用第 9.2 节在目标机安装。必须使用版本化 SSH 部署时，在操作机的临时检出目录执行下面的兼容步骤，保留原仓库不变。

```bash
# Linux 操作机，仅在临时检出目录缺少旧路径时创建相对链接
if [ ! -e scripts/install-worker.sh ] && [ ! -L scripts/install-worker.sh ]; then
  ln -s embed/install-worker.sh scripts/install-worker.sh
fi
cmp scripts/embed/install-worker.sh scripts/install-worker.sh
```

确认文件一致后再继续。先完成面板初始化，从「节点」签发凭据。在新节点首次安装时执行以下命令。

```bash
(
  read -rs -p '输入一次性注册凭据 ' JM_ENROLL_TOKEN || exit 1
  printf '\n'
  export JM_ENROLL_TOKEN
  JM_SSH_HOST=node.example.com JM_CONTROL_PLANE=panel.example.com:9100 \
    bash scripts/deploy-worker.sh
)
```

更新已安装的 Worker 时，在相同账号和安装路径下执行 `JM_SSH_HOST=node.example.com bash scripts/deploy-worker.sh`。需要回滚时，分别查看目标机安装根的 `versions/`，将已验证的目录名传给对应脚本。若使用了非默认路径，继续传入原先的 `JM_INSTALL_DIR`。

```bash
# 两条命令按实际需要择一，预先设置相应变量为该组件的版本目录名
JM_SSH_HOST=panel.example.com bash scripts/rollback-cp.sh "$CP_RELEASE"
JM_SSH_HOST=node.example.com bash scripts/rollback-worker.sh "$WORKER_RELEASE"
```

新版本健康检查失败时脚本会恢复先前 `current`；但数据库 schema、CP 制品数据和 Worker 身份不会随回滚倒退。版本化模型仅覆盖 `user` scope；`system` scope 仍是旧的直接二进制加 `.bak` 更新方式。

### 9.2 新 Worker 机器的 systemd 部署（必须带 `KillMode=process`）

> **这一节请务必读完再上新机器。** 漏掉 `KillMode=process` 的后果是：`systemctl restart` / `stop` 该 unit 时，systemd 向整个 cgroup 发信号，**连坐杀掉该机上全部游戏服**（wrapper + java）。

#### 为什么必须带

四层模型 `CP → Worker → wrapper(setsid 游离) → sh -c → java` 承诺「重启 Worker 不牵连服务器」。`setsid` 让 wrapper 逃出 Worker 的**进程组**，但逃不出 systemd 的 **cgroup**：`KillMode=control-group`（systemd 默认值）会在停止 unit 时向该 unit cgroup 内的**全部**进程发 SIGTERM。

运行期还有一层防护（实例使用单元同级的 `jianmanager-daemons/`，见 [ADR-097](adr/097-daemon-cgroup-isolation.md) 和 [ADR-122](adr/122-daemon-memory-admission.md)），但它**有失效场景**：当 Worker 所在单元归 root（如手工把 Worker 跑在 `/system.slice/ssh.service` 里）时，非特权用户对源与目标的**共同祖先**（cgroup 根）没有写权限，内核拒绝迁移——此时 **`KillMode=process` 是唯一防线**。2026-10-09 真机事故正是这两层同时失效：实际 unit 是手工 `systemd-run` 创建的 transient 单元（未带该项，落到默认 `control-group`），13 个实例又因源单元归 root 无法运行期隔离。

#### 正确做法

**方式 A 使用安装脚本**

将已校验的 Worker 二进制放在目标机。示例适用于全新、受信网络内的 Linux x86-64 节点，在仓库根目录用普通用户执行。按实际情况调整面板地址。SSH 版本化部署见第 9.1 节，两种方式选一种即可。

```bash
(
  read -rs -p '输入一次性注册凭据 ' JIANMANAGER_ENROLL_TOKEN || exit 1
  printf '\n'
  export JIANMANAGER_ENROLL_TOKEN
  sh scripts/embed/install-worker.sh --service --service-scope user \
    --install-dir "$HOME/jianmanager" --binary ./worker-linux-amd64 \
    --control-plane panel.example.com:9100
)
```

注册成功后检查数据根中的 `etc/node-identity.json`。服务安装可能在 systemd 单元或 Windows 服务环境中留下首次注册变量。确认已有身份后移除该变量，保留其余环境和路径，再在维护窗口验证服务重启。共享诊断信息时不要复制完整的服务环境。

**方式 B 手工创建单元**

先完成注册。以实际安装根替换下面的示例目录。服务名与工作目录都要与实际部署一致。

```ini
[Service]
Type=simple
WorkingDirectory=/opt/jianmanager
ExecStart=/opt/jianmanager/jianmanager-worker
Restart=always
RestartSec=5
KillMode=process
```

> ⚠️ **不要**用 `systemd-run --unit=... <worker>` 直接拉起 Worker：这样创建的是 transient 单元，**不带** `KillMode=process`，落到默认 `control-group`。若确需 `systemd-run`，必须显式加 `-p KillMode=process`。

#### 部署后验证（务必执行）

下文以 `jianmanager-worker.service` 为例。安装脚本可能按安装目录生成带后缀的单元名，请替换为实际名称。用户级与系统级命令按部署方式择一执行。

```bash
# user 档
systemctl --user show jianmanager-worker.service -p KillMode
# 期望输出：KillMode=process
# system 档
systemctl show jianmanager-worker.service -p KillMode
```

若输出 `KillMode=control-group`，对**已在运行**的单元可用 drop-in 补上（无需重启、不中断服务）：

```bash
systemctl --user edit jianmanager-worker.service          # system 档去掉 --user
# 写入：
#   [Service]
#   KillMode=process
systemctl --user daemon-reload
systemctl --user show jianmanager-worker.service -p KillMode   # 复核：应变为 process
```

该 drop-in 对**同名 transient 单元被重新创建**后依然生效（已实测），故是一次性补救而非临时措施。

#### Worker 在线，但预期单元失败

在「节点详情 → 操作 → 查看诊断日志」点「检查 Worker 托管」。先看上次心跳和本次 gRPC 探活，再看进程归属、目标单元状态、自启动和重启策略。心跳来自正在工作的进程。即使同机预期单元显示 `failed`，该进程也可能一直在线。此时直接启动单元有双开风险。

在实际加载的 `worker.yml` 中记录预期方式。下例适用于系统服务，用户级服务改用 `systemd-user`，单元名按部署目录和安装参数核实。多套部署不共用一个默认名称。

```yml
management:
  manager: systemd
  unit: jianmanager-worker.service
```

- **手工运行**可显式选 `manual` 并留空单元名。核对启动账户、工作目录、数据根与进程号，用 `cat /proc/<PID>/cgroup` 查看归属。登录会话中的进程可能由人工启动，不能据此断言重启后会自动恢复。
- **服务托管**用 `systemctl show jianmanager-worker.service -p LoadState -p ActiveState -p SubState -p MainPID -p ControlGroup -p UnitFileState -p Restart -p KillMode` 对照同一进程和数据根。用户服务以运行账户执行 `systemctl --user show` 并检查 `loginctl show-user "$USER" -p Linger`。单元启用状态、开机时用户管理器能否启动、进程失败后的重启策略是三件事。
- 只读检查仅在配置了管理器和有效单元名后查询本机。无 systemd、权限不足、超时、旧 Worker 或无法核实 cgroup v2 归属时按未知处理，不能据此判定节点离线。页面不会启停服务、接管进程或修改自启动。
- 「查看本节点实例」用于单独检查工作目录里的未纳管进程。实例的「进程漂移」和 Worker 自身的服务归属可独立发生。不要用重启实例来修复 Worker 的启动方式。

**计划接管时按顺序核对**

1. 记录当前 Worker 的节点身份、版本、配置与数据目录、在管实例和进程号。检查原启动脚本、计划任务、服务单元和回退路径，约定维护窗口，暂停新任务。
2. 在窗口内先核对运行账户、数据目录权限、实例托管方式、`KillMode=process` 和重启策略。确认如何保留或安全停服并恢复实例后，才退出原 Worker 并排除原启动源再次拉起的可能。
3. 确认旧 Worker 已退出，再由唯一目标单元启动同一节点。失败时先确认新进程退出，再按原方式回退，避免两个进程同时写同一个数据根。
4. 核对本机只有一个对应 Worker，核实主进程与控制组、心跳持续更新、实例仍受管，且自启动与重启策略符合预期。需要验证整机重启时另选维护窗口。


#### 启动自检（新版 Worker 自动告警）

新版 Worker 启动时会读取自身单元的生效 `KillMode`，若发现**无保护**则打印告警，提示补 `KillMode=process`；有保护时打印一行 INFO。该自检：

- **只告警、不阻断启动**——单元属性属运维决策，且风险只在重启 unit 时才兑现，不应因此拒绝服务；
- 覆盖**任何**部署方式（含手工 `systemd-run`、手写 unit 等不走脚本的场景）；
- 非 systemd 环境（前台运行、容器、cgroup v1）与任何查询失败（`systemctl` 缺失、D-Bus 不可达、超时）一律静默跳过，不引入新的失败面；
- 可用 `JM_DAEMON_CGROUP_ISOLATION=0` 关闭（该开关同时关闭运行期隔离，此时不再告警以免误导）。

#### 用户内存上限与实例启动

Linux 上先用实际 Java PID 和 Worker PID 查看 `/proc/<PID>/cgroup`。systemd 用户服务下，两者通常都属于 `user-UID.slice`，并分别位于 Worker 单元和它旁边的 `jianmanager-daemons/<实例 UUID>`。只给 Worker 服务设上限不能覆盖迁出的实例。自定义 slice 以进程的实际路径为准。应急 SSH 和控制面宜使用独立管理账户或独立的上层预算，避免跟游戏进程一起耗尽额度。

Worker 在启动前同时检查主机可用内存和目标路径上每层有限的 `memory.max`、`memory.high`。同一层以较小值为准，扣除该层 `memory.current` 和其他实例尚未用到的预留额度后，还要留管理余量。默认主机保留总量的 10%，至少 512 MiB。每个受限祖先按本层容量保留 10%，向上取整且至少 16 MiB。可在 `worker.yml` 设置 `memory_guard.reserve_mb` 指定绝对保留量，重启 Worker 后生效。调整前应核实最小的共享额度，配置过高会拒绝新启动。

**配置来源** 在面板为 Java 实例填写堆大小时，启动命令会包含 `-Xmx`，通常无需再设置限额。自定义脚本或非 Java 进程可以在实例的环境变量中单独声明预算。Worker 只读取控制面下发的实例配置，修改后在下次启动时生效。不要把值写在 Worker 服务的环境或业务脚本内部，准入检查发生在执行脚本之前。Docker 的 `cpuLimit`、`memLimitMb` 以及巡检产生的收紧值不会用于 daemon 的硬限。

| 实例环境变量 | 示例 | 含义 |
| --- | --- | --- |
| `JM_DAEMON_MEMORY_MB` | `4096` | 非负整数，单位 MiB。填 0 或删除后从 `-Xmx` 推导，无法推导则默认拒绝启动 |
| `JM_DAEMON_CPU_LIMIT` | `1.5` | 可选的 CPU 核数上限，填 0 或删除后仅受上级 CPU 配额约束。显式配置需委托 CPU 控制器。JM 使用 100 毫秒周期，最小可设配额为 1 毫秒，即 0.01 核 |

- Linux daemon 显式设置 `JM_DAEMON_MEMORY_MB` 时，Worker 给堆外内存额外留四分之一，向上取整到 MiB。例如两个实例各填 4096 MiB，实际硬上限合计 10 GiB。8 GiB 的用户组装不下这两个预算。若命令中的 `-Xmx` 大于实例显式配置值，需先核对两者。额外的四分之一要留给堆外和管理开销。
- 没有显式限额时，Worker 从启动命令的 `-Xmx` 计算上限，取堆大小的 125% 和堆大小的 115% 加 256 MiB 中较大值。即使上层没有配置内存限制，新启动的 Linux daemon 默认也要有自己的硬限。脚本隐藏堆参数、无法确定预算时，先在启动命令中明确 `-Xmx` 或配置 `JM_DAEMON_MEMORY_MB`。
- Worker 重连时优先恢复本代预算或按已同步的启动规格估算。Linux 旧守护进程缺少两者时，仅对仍运行且归属可核实的实例读取专属 cgroup v2 的有限 `memory.max`。该值已含堆外余量，按 MiB 向上取整后扣除已计费部分。硬限缺失、无限或归属不明时仍暂缓同节点的新启动和替换。此核验不修改在服进程或 PID 文件。新启动的脚本仍需明确预算。
- Linux 提供内存压力指标时，主机或目标组任一可见祖先的 `memory.pressure` 中 `full avg10` 达到 10% 就暂缓启动和重启。这是 JM 的保护阈值。压力下降后可重新发起请求。没有 PSI 接口时仍会核对容量和独立硬限。CPU 限流次数和 swap 已用量均不会单独触发这项拒绝。
- 默认保护需要 Linux cgroup v2、memory 控制器、可用的 `clone3` 及 `CLONE_INTO_CGROUP` 支持（Linux 5.7 起）。Worker 必须有权在其 systemd 服务同级建立实例组。仅给 Worker 单元设置 `Delegate=` 不能证明同级目录可写。
- 用户组的 `CPUQuota` 和 `CPUWeight` 无需在 JM 重复设置。共享 CPU 限流可能使业务和终端变慢。需要单独限制实例 CPU 时，检查 Worker 服务父级的 `cgroup.subtree_control` 是否包含 `cpu`，实例根的 `cgroup.controllers` 能否看到 `cpu`。在 Debian 12 用户服务对照中，为 Worker 配置 `Delegate=cpu memory` 后该层级具备 CPU 委托。应核实实际路径和权限，不能只看用户管理器的 `DelegateControllers`。
- 预检会在实例组旁建立临时组，写入并读回限制，执行一次固定空命令测试受限创建能力，然后清理。若原实例组已存在，Worker 还会核实目录可打开、`cgroup.events` 状态可读、限额可按需读写且能取得本组 `oom_kill` 基线。该检查不会试写原实例的限额。创建新进程时再次核实目标组，wrapper 每次拉起业务进程前也会复核自身归属、CPU 和内存限制。进程异常退出后，wrapper 自动重试前还会重新检查整机与共享祖先的余量和内存压力。
- **无法确认硬限时拒绝启动或重启。** 旧内核、混合挂载、权限不足、隔离被关闭或内存读数不可用时，先解决错误中指出的问题。运行中的实例会保留原 PID 和原限额，手动重启、自愈重启及需要停服的接管都会在停止前检查。仍可正常关服或接管存活的 wrapper。
- `memory_guard.disabled` 是管理员显式关闭 Worker 内存守卫的应急开关，同时关闭自动推导上限，显式硬限仍须执行。保护失败时不要靠关闭守卫绕过检查。旧实例不会被在线迁移到新的硬限，建议先验证权限和预算，再安排维护窗口。
- 看到内存不足时，先核对报错中的限制层级、剩余、预留与本次需求。降低本次启动的内存需求或安排在容量足够的节点，避免直接调低仍在运行的父组上限。按需调整配置后再单独启动被拒的实例。

若显式声明的实例 CPU 配额变成无限、比声明更宽、缺失或无法读回，wrapper 拒绝自动重试并记录 `cgroup.isolate_failed`。核对实例 PID 目录下的 `cgroup-isolation-failures/<实例 UUID>.json`。采用其他周期但比值相同、或管理员收紧了限制时保留原值。JM 不会在业务运行期间主动修改 CPU 配额，也不会因限额变化主动结束在服进程。

CPU 限流可能推迟 wrapper 开始监听的时间。前 10 秒未连通时，Worker 记录「wrapper 首次连接延迟」，然后沿用 `worker.yml` 的 `recover.retry_backoff` 间隔进行有限重试，默认再等待 1、2、4、8、16、32、64 秒。这个设置在 Worker 启动时读取。重试只连接身份匹配的同一代进程。耗尽后保留进程与 PID 记录，单靠连接延迟不会触发停服或新启动。若受限创建探测本身超时，Worker 不能确认保护已经生效，会提前拒绝本次请求。

#### 确认内存耗尽记录

在实例的崩溃诊断中查看快照。Worker 检测到实例组本次运行的 `oom_kill` 增量时，即使 wrapper 一同退出，也会在 Worker 的实例 PID 文件旁原子保存 `<实例 UUID>.oom.json`，每个实例保留最近一条。文件含运行代号、观察时间、事件计数、可用的峰值和压力读数。网络故障时本地记录仍可查，面板快照按原机制尽力上报。恢复时补采的时间是发现事件的时间。

查看故障前后各层 `memory.events.local`、`memory.pressure` 和系统内核日志。父组的 `oom` 增加且子组的 `oom_kill` 增加时，可能是父组触顶、子组内进程被选中。只有 `high` 或压力时间增加时也会卡顿。手动强杀没有相应的内核计数增量，不会生成内核 OOM 记录。若整个用户组消失、系统已重启或旧版 PID 文件缺少基线，计数可能无法恢复，建议保留独立于该用户的系统日志。

#### 卡顿但没有 OOM 记录

在有已登记实例且启用健康巡检时，Worker 每轮按节点读取一次共享内存压力。日志中的「共享内存压力过高」包含压力最大的层级和 `memoryFullAvg10`，只说明近期有明显的内存停顿。巡检间隔内的短峰可能未被采到。拒绝启动时查看「拒绝 daemon 启动或重启」及面板返回的原因。

从独立管理会话按同一时间间隔对照以下指标。只读取计数，不要在内存紧张时切换 swap、批量重启服务或在线调低父组上限。

| 对照范围 | 观察项 |
| --- | --- |
| 主机 | `/proc/meminfo` 的可用内存、swap 容量和剩余量，`/proc/vmstat` 的 `pswpin`、`pswpout` 与 `pgscan_direct` 增量，`/proc/pressure/memory` 和 `/proc/pressure/io` |
| 实例组和祖先 | 沿 Worker、Java 的实际 cgroup 路径逐层对照 `memory.current`、`memory.max`、`memory.high` 和 `memory.pressure`，并记录本层的 `high` 与 `max` 事件增量。组被回收或重建时重新采基线 |
| CPU 与会话 | 同时比较 `cpu.stat` 中的 `nr_periods`、`nr_throttled` 和 `throttled_usec` 增量。登录失败另查 sshd 日志，连接被拒和内存耗尽应分别取证 |

#### 契约用例（「重启不连坐」的自动化验收）

`TestDaemonSubtreeSurvivesWorkerUnitCgroupKill`（`internal/worker/process/shutdown_cgroup_test.go`）是本项**唯一**的端到端防线：它把「Worker 关闭路径」与「单元级 cgroup SIGTERM」依次施加到真实 wrapper 子树上，断言 wrapper 与 java **存活**、可被下次启动接管，且显式 Stop 仍能停。

它需要**用户可写的 cgroup 子树**，否则会 `SKIP`（不是通过）。执行入口：

```bash
# 有 user systemd 的环境（把测试放进可写的 scope cgroup）
systemd-run --user --scope go test ./internal/worker/process/ \
  -run TestDaemonSubtreeSurvivesWorkerUnitCgroupKill -count=1 -v

# 若系统已有可写子树，也可直接指向它
JM_TEST_CGROUP_ROOT=/sys/fs/cgroup/jm-test \
  go test ./internal/worker/process/ \
  -run TestDaemonSubtreeSurvivesWorkerUnitCgroupKill -count=1 -v
```

**⚠️ CI 的限制（如实登记）**：GitHub 托管 runner 通常既无 user systemd session、也无 `/sys/fs/cgroup` 写权限，故 CI 里本用例会 SKIP。release 流水线有一道 `cgroup 隔离端到端契约` 步骤：能跑时**必须 PASS 且不得 SKIP**；不能跑时打 `::warning::` 明确声明「本项端到端契约**本次未验证**」——**绝不静默跳过**。上新机器或改动了 cgroup 隔离相关代码后，请按上面的入口在真机手工执行一次。

### 9.3 CP 直接启停的受控 POSIX 模板

仓库当前没有受控的 `start.sh` / `stop.sh`。需要在非 systemd 场景下直接管理 CP 时，使用仓库中的单入口模板 `scripts/cp-lifecycle.sh`，通过 `start` / `stop` 子命令避免两份启停逻辑漂移：

```bash
JM_CP_INSTALL_DIR=/opt/jianmanager-cp \
JM_CP_BINARY=/opt/jianmanager-cp/current/jianmanager-cp \
JM_CP_CONFIG=/opt/jianmanager-cp/control-plane.yml \
  sh scripts/cp-lifecycle.sh start

JM_CP_INSTALL_DIR=/opt/jianmanager-cp \
JM_CP_BINARY=/opt/jianmanager-cp/current/jianmanager-cp \
JM_CP_CONFIG=/opt/jianmanager-cp/control-plane.yml \
  sh scripts/cp-lifecycle.sh stop
```

模板要求 Linux `/proc`、`awk`、`readlink` 以及 `ss` 或 `netstat`。它会校验配置中的 `server.port` / `grpc.port`、PID 为正整数，并把 PID、进程 starttime、`/proc/<pid>/exe`、cwd、命令行关联的二进制和配置路径写入 0600 PID 文件；启停前后都校验端口归属。发现 stale PID 只清理 PID 文件，发现 PID reuse、身份变化或外部端口占用则拒绝发送信号。TERM 等待超时后，必须再次通过完整身份与端口校验才允许向同一 PID 发送 KILL；脚本不使用按命令行模糊匹配的批量杀进程命令。

目标机若没有该模板，不应直接修改生产目录或手工拼接启停脚本。应先在操作机审查版本与摘要，再按以下步骤由具备权限的运维人员同步到目标机的受控脚本目录（示例路径不等于生产路径）：

```bash
# 将示例账号和主机替换为实际目标，确认远端已有受控的 bin 目录
sha256sum scripts/cp-lifecycle.sh
scp scripts/cp-lifecycle.sh deploy@panel.example.com:cp-lifecycle.sh.new
ssh deploy@panel.example.com 'sha256sum cp-lifecycle.sh.new && sh -n cp-lifecycle.sh.new'
# 人工核对摘要一致，备份旧模板后再安装
ssh deploy@panel.example.com 'install -m 0755 cp-lifecycle.sh.new "$HOME/bin/cp-lifecycle.sh"'
```

同步前后应由运维确认安装根、二进制、配置、PID 文件和日志路径，并确保没有 systemd unit 或其他 supervisor 同时管理同一 CP。`scripts/cp-lifecycle.test.sh` 只使用临时目录和伪造 `ss`，不会连接或修改任何目标机。

## 10. 多节点

Control Plane 一台，Worker 多台：各 Worker 设相同 `JIANMANAGER_CONTROL_PLANE_GRPC`（指向同一 CP）、不同 `JIANMANAGER_NODE_NAME`；WS 令牌密钥经注册/心跳自动下发（FR-275），无需在各 Worker 同步 `JIANMANAGER_JWT_SECRET`。注册后在「节点」页统一可见、可分别调度实例。

## 11. Docker Compose

以下两种方式都运行一个面板和一个 Worker。需要 Docker Engine、Compose v2 和 Linux 容器环境。命令示例使用 Bash。请从同一版本选用 Compose 文件和镜像，保留同一个工作目录及 Compose 项目名。

### 使用预构建镜像

先在 [GitHub Packages](https://github.com/wcpe?tab=packages) 核对所选版本已提供相应镜像。`v0.26.0` 没有这组镜像。没有对应版本时使用下一节的源码构建流程。

| Linux amd64 / arm64 镜像 | 用法 |
|---|---|
| `ghcr.io/wcpe/jianmanager-control-plane` | Compose 服务 `control-plane`，提供管理台与 API |
| `ghcr.io/wcpe/jianmanager-worker` | Compose 服务 `worker-01`，管理游戏实例，内含 JRE 和对应架构的 Go mcbot |
| `ghcr.io/wcpe/jianmanager-jm` | 可选的独立远程命令行客户端，不需要随面板常驻 |

先通过密钥管理工具注入固定的 `JIANMANAGER_JWT_SECRET`，每次启动沿用同一个值。首次部署时在空目录里下载与镜像同一标签的 [docker-compose.ghcr.yml](https://github.com/wcpe/JianManager/blob/master/docker-compose.ghcr.yml)。请把 `vX.Y.Z` 换成提供此文件和镜像的实际 Release 标签。

```bash
: "${JIANMANAGER_JWT_SECRET:?请先配置会话密钥}"
export JM_VERSION="$(node scripts/release-metadata.mjs --print-version)"
export JM_IMAGE_TAG=vX.Y.Z
export COMPOSE_FILE=docker-compose.ghcr.yml
curl -fsSL "https://raw.githubusercontent.com/wcpe/JianManager/$JM_IMAGE_TAG/$COMPOSE_FILE" -o "$COMPOSE_FILE" &&
  docker compose pull
```

下载完成后，若希望跟随最新稳定版，可将 `JM_IMAGE_TAG` 改成 `latest` 再执行 `docker compose pull`。预构建版默认只在宿主回环接口映射 HTTP `8080` 与 gRPC `9100`。异机接入前先配置[访问与 TLS](wiki/networking.md)，再按需设置 `JM_BIND_IP`。同一 Compose 项目内，Worker 连接 `control-plane:9100`。

### 从源码构建

在仓库根目录用 `docker-compose.yml` 构建，首次构建需要下载依赖。请先检查该文件的端口映射，限制管理台和 gRPC 的访问范围。
源码 Compose 会把同一版本注入 Control Plane、Worker、内嵌 Worker 下载资产和 jmctl 清单，必须显式提供版本。构建前设置 JM_VERSION 为不带 v 的正式或开发版本。

```bash
: "${JIANMANAGER_JWT_SECRET:?请先配置会话密钥}"
export JM_VERSION="$(node scripts/release-metadata.mjs --print-version)"
export COMPOSE_FILE=docker-compose.yml
docker compose build
```

### 首次启动和接入

选择一种来源后，在**同一终端**继续。重新登录时请重新设置 `COMPOSE_FILE`、密钥和所需的镜像标签。

```bash
docker compose up -d control-plane
docker compose logs --tail 50 control-plane
```

在 `http://localhost:8080` 创建管理员并签发一次性注册凭据。新建 Worker 数据卷时在同一终端运行以下命令。

```bash
(
  read -rs -p '输入一次性注册凭据 ' JIANMANAGER_ENROLL_TOKEN || exit 1
  printf '\n'
  export JIANMANAGER_ENROLL_TOKEN
  docker compose up -d worker-01
)
docker compose logs --tail 50 worker-01
```

节点在线并写入身份后，再执行一次 `docker compose up -d worker-01`，让 Compose 使用已有身份和空注册凭据重新创建容器。请确认父终端和 Compose 环境文件中未保留注册凭据。日常启动用 `docker compose up -d`。停止服务可用 `docker compose down`。

### 升级与独立 CLI

管理 Docker 实例的 Worker 需要宿主 Docker Engine API 1.40 或更高版本。升级前在该节点使用服务账户运行 `docker version --format '{{.Server.APIVersion}}'`，检查服务端 API 和套接字权限。版本过低时先升级宿主引擎，再核对节点的 Docker 可用性和受管容器。有受管容器记录时，`jmctl upgrade --dry-run` 会核对节点归属、记录完整性、引擎端点、实际守护进程 ID 和 API 版本。Worker 首次为节点启动容器时会在实例目录保存独立的引擎绑定摘要，容器退出后保留。升级、切换前和中断续办时均复核，地址相同但守护进程变更也会阻止切换。请使用与原 Worker 相同的本机 Docker 连接配置。若无法核实或版本过低，先处理引擎再切换程序。不要用远程端点代替本机预检。

如旧节点缺少绑定，请在原 Worker 的运行环境中核实 `docker info --format '{{.ID}}'`，不要直接采用另一终端或另一套 Docker 环境的结果。按[单节点首次升级步骤](wiki/cli.md#升级与回退)确认 ID，预览不写入绑定，执行时复核后登记。已有绑定不允许用该参数替换。若引擎已重装或迁移，先确认原引擎和容器归属，不要删除记录强行升级。

只运行普通进程或 daemon 的节点无需另装 Docker。本机旧引擎的 API 在 1.24 至 1.39 之间、节点没有受管记录时，Worker 只读核对容器清单。确认无关后可继续停机。发现旧名称、管理标签、关联挂载或不完整清单时仍会阻止停机，请先核对容器归属。实例清单必须完整，合法空数组可表示空载，缺少数组、重复字段、未知状态、残缺条目或多段 JSON 都需先核实并恢复清单。

先安排维护窗口并备份数据，确认游戏已保存退出。预构建部署改为目标 `JM_IMAGE_TAG` 后运行 `docker compose pull`，本机构建部署切到目标源码后运行 `docker compose build`。再执行 `docker compose up -d` 和 `docker compose ps`，核对登录、节点身份、隧道和日志。切换镜像不会撤销已执行的数据库迁移。

容器中的 Control Plane 和 Worker 禁止直接替换自身二进制，升级必须切换 Compose 的镜像标签或源码版本后重建。Worker 运行层使用带 glibc 的 Temurin 21 JRE，以兼容按 Foojay 下载的 glibc JDK。

### 旧开发卷迁移

仅适用于旧版在开发模式下使用内置开发密钥保存凭据的场景。原来已用生产密钥的部署直接恢复原密钥，不要执行开发卷迁移。面板会话密钥 `JIANMANAGER_JWT_SECRET` 与凭据主密钥用途不同。

1. 停止旧服务并完整备份数据库、数据卷、密钥及原有配置，准备可恢复的隔离副本。先用隔离副本确认恢复流程。旧开发密钥公开过，迁移后应轮换相关外部凭据。
2. 通过密钥管理器生成并保存独立的 32 字节随机密钥，用 Base64 形式经 `JIANMANAGER_CLIENT_KEY_ENC_SECRET` 注入新配置，此后每次启动都需提供同一值。不要在命令行、日志或提交中写入实际密钥。
3. 选定新版本的 Compose 文件和镜像，沿用旧项目名与数据卷并确认服务均已停止。先运行第一条预检，核对需要迁移的字段数量。确认备份有效后才执行第二条。原生程序可运行 `control-plane migrate-dev-credentials --config FILE`，同样需要生产模式和原数据库。SQLite 路径为相对路径时，两次命令都必须增加 `--work-dir DIR`，DIR 是原服务工作目录的绝对路径。包含目录链接和 `..` 的相对路径按文件系统逐段解析，不能先手工消去链接层级。若无法确认目标，请用原服务实际打开的绝对路径重新预检。面板和离线迁移共用 SQLite 定位逻辑。普通路径会保留文件名中的井号、百分号和首尾空格。普通路径沿用旧驱动的行为，只处理 `_pragma`、`_txlock`、`_time_format` 和 `vfs`。比如 `demo.db?mode=memory` 仍打开磁盘文件 `demo.db`，只有 `:memory:` 或显式内存 URI 才会使用内存库。使用 `file:` URI 时，未转义的 `#` 开始片段，文件名中的井号写为 `%23`，空格写为 `%20`。路径只解码一次，查询参数与片段单独处理。拒绝不支持的远程 URI、无效转义和重复打开模式。确认配置、环境覆盖和卷映射都指向原库，记录预检输出中的目标标识，用它替换下方的 `TARGET_ID`。标识同时绑定数据库身份、当前凭据记录和目标密钥。SQLite 核对文件身份，MySQL 核对服务端身份和库名。预检和写入必须使用同一数据卷、同一组凭据和同一密钥。换卷、恢复备份、增删或改动凭据、改变密钥后，请重新预检再决定是否写入。

```sh
docker compose run --rm --no-deps control-plane migrate-dev-credentials --config configs/control-plane.yml
docker compose run --rm --no-deps control-plane migrate-dev-credentials --config configs/control-plane.yml --apply --target TARGET_ID
```

使用 MySQL 时，预检和写入都会检查涉及的凭据表是否支持事务。若仍使用 MyISAM 或无法核实引擎，请先在备份副本中核对表结构和迁移方案。工具不会自行更换存储引擎。

预检以只读方式打开 SQLite，不切换日志模式。离线迁移不接受内存库。执行写入时会在读取凭据前取得即时写锁。写入时在同一事务内重新计算确认标识，有变化会在首条更新之前拒绝。成功改写后旧标识失效。执行时仅重新加密使用旧开发密钥的字段，已使用目标密钥的字段保持不变。无法解密或写入时整个事务回滚。再次预检应显示零个待迁移字段。启动面板并核对对象存储、客户端密钥、助手及 MCP，再启动节点并确认连接。回退时一起恢复备份中的库、配置与原密钥。

### 独立 CLI 镜像

只需远程运维时可单独运行 `jm` 镜像。将容器可访问的面板 HTTPS 基址和个人令牌分别注入当前终端的 `JM_URL`、`JM_TOKEN`，以下命令只引用变量名。

```bash
docker run --rm -e JM_URL -e JM_TOKEN ghcr.io/wcpe/jianmanager-jm:latest whoami
```

宿主机的服务管理和应急操作请在对应主机上使用 `jmctl`。

### 环境变量要点

| 变量 | 服务 | 说明 |
|---|---|---|
| `JIANMANAGER_JWT_SECRET` | control-plane | 首次部署设置并妥善保存，预构建配置要求显式提供 |
| `JIANMANAGER_CONTROL_PLANE_GRPC` | worker | **正式键**，compose 内为 `control-plane:9100` |
| `JIANMANAGER_NODE_NAME` | worker | 节点显示名 |
| `JIANMANAGER_ENROLL_TOKEN` | worker | 新节点首次注册必填，后续保留数据卷即可 |

> 历史误写 `JIANMANAGER_CONTROL_PLANE`（无 `_GRPC` 后缀）在 Worker 侧仍作别名兼容（FR-354），新文档与 compose **只写** `JIANMANAGER_CONTROL_PLANE_GRPC`。

### 数据卷

- `cp-data` → CP 容器 `/app/data`（SQLite 等）
- `worker-01-data` → Worker `/app/data`（数据根）

`docker compose down` 保留具名卷。日常更新和排障不要加 `-v`，该选项会删除卷。重新启动时沿用原 Compose 项目名，否则可能挂到新卷。

示例只映射面板端口，未发布游戏端口。需要从宿主机外连接游戏服时，先在 `worker-01` 下按实际监听端口添加 `ports`，例如 `["25565:25565/tcp"]`，再在维护窗口重建该服务。核对游戏服在容器内的监听地址和宿主机的访问范围。

本节仅说明平台容器部署，未提供 Kubernetes 清单。实例的 Docker 运行方式见 [ADR-019](adr/019-docker-containerized-instances.md)。

## 12. Control Plane 一键安装脚本（FR-355）

从 GitHub Releases 下载面板二进制（**不做** systemd/Windows 服务化；完整运维见上文各节）。

### 产物档位（full / slim）

| 档位 | 资产名示例 | 内嵌 Worker | 体积（约） | 适用 |
|---|---|---|---|---|
| **full**（默认） | `control-plane-linux-amd64` | 是（双平台） | ~100MB+ | 离线/一键装节点、不想另下 Worker |
| **slim** | `control-plane-slim-linux-amd64` | **否** | 约减 40MB+ | 已有本机 Worker / 镜像源；体积敏感 |

本地构建：`make dist-full`（或 `make dist`）/ `make dist-slim` / `make dist-all`。  
ServerProbe 不属于发布内嵌资产；由 CP 在运行时缓存所选版本并向 Worker 分发。

```bash
# Linux x86-64，在仓库根目录执行。启动前按快速开始设置会话密钥。
sh scripts/install-cp.sh
./control-plane
# 按需选择精简版和安装目录
sh scripts/install-cp.sh --variant slim --install-dir /opt/jianmanager
```

```powershell
# Windows x64，在仓库根目录执行
.\scripts\install-cp.ps1
.\control-plane.exe
```

只下载脚本时，请从仓库获取 [Linux 脚本](https://github.com/wcpe/JianManager/blob/master/scripts/install-cp.sh) 或 [Windows 脚本](https://github.com/wcpe/JianManager/blob/master/scripts/install-cp.ps1)，阅读后再按实际位置执行。

离线：`--binary` / `-Binary`。自定义基址：`--download-url` 或 `JIANMANAGER_CP_DOWNLOAD_URL`。

### Worker 安装取二进制优先级

`scripts/embed/install-worker.sh` / `scripts/embed/install-worker.ps1`（面板「添加节点」一键命令同源）：

1. `--skip-download` / `-SkipDownload` 要求安装目录已有可用二进制。
2. 显式指定 `--binary` / `-Binary` 时使用指定文件。
3. 未指定以上参数时，优先查找安装目录和当前目录的完整候选文件。
4. 本地没有可用文件时使用安装命令提供的下载地址或 `JIANMANAGER_WORKER_DOWNLOAD_URL`。精简版面板配合离线节点时，可把同版 Worker 文件传到目标机，在安装时显式指定它。

Worker 仍推荐面板 **「节点 → 添加节点」** 生成的一键命令（见 §6）。

## 13. 应急：CP 与 Worker 全挂时用 jmctl

`jmctl` 的实例应急命令直连本机 daemon 的 Unix socket 或 Windows 命名管道，依靠宿主机访问权限，无需联网、登录面板或启动 Worker。

典型场景：CP 打不开、Worker 不再响应，但游戏服进程仍在 daemon 托管下运行。

### 13.1 安装

受管部署可使用安装根的轻量版或节点版本目录下的 `bin/jmctl`（Windows 为 `bin/jmctl.exe`）。原有脚本安装的 Worker 按以下方式获取救援工具。

- `install-worker.sh` / `install-worker.ps1` 装 Worker 时，自动把对应平台的 jmctl
  放到 `<Worker安装目录>/bin/jmctl[.exe]`（来源：CP 内嵌路由 `/downloads/jmctl-*`，
  不依赖 GitHub；`--no-jmctl` / `-NoJmctl` 可跳过；失败不阻断 Worker 安装；
  已存在且版本相同则跳过）。
- Worker 每次升级成功后会同步更新同目录 `bin/jmctl` 到同一目标版本
  （sha256 校验 + 原子替换；失败仅记日志，Windows 文件锁失败留待下次重试）。

> 使用原有脚本时先启动 CP，再安装 Worker。若装 Worker 时 CP
> 还没起来，jmctl 会跳过（Worker 安装不受影响），等 Worker 下次升级时自动补装；
> 也可届时手动取 `http://<CP>/downloads/jmctl-linux-amd64`（或 `-windows-amd64.exe`）。

无 Worker 的机器上单独使用（少见），可直接取 CP 下载端点或 Release 里的
`jmctl-<os>-amd64` 二进制，或 `make dist-jmctl` 本地构建。

### 13.2 使用

```bash
jmctl --version
jmctl server status
jmctl list
```

从列表核对目标并选择唯一的 UUID 前缀。按需要单独执行相应操作。进入紧急终端后，Ctrl+C 会请求优雅停服，连续两次会强制终止。

| 目的 | 命令（将 `UUID前缀` 替换为实际值） |
|---|---|
| 交互式紧急终端 | `jmctl emergency --instance UUID前缀` |
| 请求优雅停服后退出 | `jmctl stop UUID前缀` |
| 强制终止，可能丢失未保存的数据 | `jmctl kill UUID前缀` |

使用 `jmctl server status` 检查部署概况。可用 `--data-dir` 或 `JIANMANAGER_DATA_DIR` 指定节点数据根。`--pid-dir` 是兼容旧版本的参数。

多节点受管部署请用 `jmctl list --dir DIR --worker NAME` 限定范围。进入应急终端或发送停服命令时附上同样的目标参数。

> 恢复 CP 和 Worker 后，在面板核对节点心跳、实例状态与终端回执。服务重新运行并不能证明原游戏进程仍然存活。
