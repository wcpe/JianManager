# JianManager 部署指南

面向运维：如何用发布产物部署并运行 JianManager。开发构建见仓库根 [README.md](../README.md)。

## 1. 产物与组件

发布包（`jianmanager-vX.Y.Z-<os>-<arch>.tar.gz` / `.zip`）解压后含：

| 文件 | 说明 |
|---|---|
| `control-plane`(`.exe`) | Control Plane：唯一面向浏览器的 HTTP 入口，已内嵌前端 UI（单二进制） |
| `worker`(`.exe`) | Worker Node：受 Control Plane 通过 gRPC 调度，管理本机游戏服进程、终端、指标、Bot |
| `jm` | 人类侧命令行客户端：经 CP HTTPS + 用户令牌（`jmut_`）做日常运维，也可 `npm i -g @jianmanager/jm` 获取 |
| `jmctl`(`.exe`) | 紧急控制台：CP 与 Worker 全挂时本机直连 daemon socket 做最后救援（无网络面，见 §10） |
| `control-plane.yml` / `worker.yml` | 配置样例 |
| `README.md` / `DEPLOY.md` / `CHANGELOG.md` | 文档 |

`jm` 不内嵌在 CP 二进制里：它是独立演进的人类侧工具，随 Release 单独发布（另有 npm 包）。
`jmctl` 则**内嵌**在 CP 里（`make embed-jmctl`，~3MB）：Worker 安装与升级时经 CP 的
`/downloads/jmctl-*` 路由同步分发到 `<Worker安装目录>/bin/`——jmctl 只操作本机 daemon 的
pid/socket，和 Worker 同机部署才有意义，与 CP 同版本发布保证协议兼容。

三进程模型：`浏览器 →(HTTP/WS)→ Control Plane →(gRPC)→ Worker Node →(spawn)→ Bot Worker(Node.js)`。
Bot Worker 是 Node.js 子进程，其 dist 已内嵌 Control Plane，Worker 注册后**自动下发**到本机，无需手动准备文件（FR-308，见 §6）。

## 2. 环境要求

- Control Plane / Worker：对应平台的可执行文件即可运行，无需额外运行时（纯 Go 静态二进制，内置 SQLite）。
- 运行 Minecraft 等游戏服：目标 Worker 机需要对应 JDK。现代 Paper（1.18+）需 Java 17/21——可在节点托管便携 JDK（见 §7），无需系统预装。
- Bot 功能：Worker 机需要 Node.js >=22.13.0——可在节点「运行时」页一键安装托管 Node，无需系统预装（见 §6）。
- 数据库：默认 SQLite（零依赖）；生产可切 MySQL（见 §4）。

## 3. 快速部署（单机）

同一台机器跑 Control Plane + 一个 Worker。

```bash
# 1. Control Plane（HTTP :8080，gRPC :9100）
export JIANMANAGER_JWT_SECRET="$(openssl rand -hex 32)"   # 务必设置；只签用户会话，无需与 Worker 同步（FR-275）
./control-plane
#   首次启动后浏览器打开 http://<本机IP>:8080，按引导创建管理员（§5）

# 2. Worker Node（另开终端；仅出站反向隧道，WS :9102 仅本机探针桥）
export JIANMANAGER_CONTROL_PLANE_GRPC="127.0.0.1:9100"     # Control Plane 的 gRPC 地址
# 首次启动前在面板「添加节点」签发一次性令牌，使用终端安全输入或部署工具注入。
read -rs -p 'Enrollment token: ' JIANMANAGER_ENROLL_TOKEN
export JIANMANAGER_ENROLL_TOKEN
./worker
```

Worker 启动即向 Control Plane 注册，前端「节点」页应显示在线 + 实时 CPU/内存/磁盘。

## 4. Control Plane 配置

读取顺序：当前目录 `control-plane.yml` / `configs/control-plane.yml`（`.yml` 优先、找不到回退 `.yaml`，FR-224），再被 `JIANMANAGER_` 前缀环境变量覆盖（`.` → `_`）。

```yaml
server:
  host: 0.0.0.0
  port: 8080          # 浏览器访问端口（API + UI）
  dev_mode: false
grpc:
  port: 9100          # Worker 连接的 gRPC 端口
database:
  driver: sqlite      # sqlite | mysql
  dsn: data/jianmanager.db   # MySQL 示例: user:pass@tcp(host:3306)/jianmanager?charset=utf8mb4&parseTime=True
jwt:
  secret: CHANGE_ME   # 必改；签用户登录会话（自 FR-275 起不再需要与 Worker 同步）
  # ws_secret: 留空即可——CP↔Worker WS 令牌密钥（终端/探针桥，FR-275/ADR-061）：生产未配时
  # 自动生成并持久化到数据根 etc/ws-token-secret.key，经注册/心跳自动下发给 Worker，零配置可用。
  # 显式配置仅用于过渡兼容（如设为旧 jwt.secret 值以兼容未升级的 Worker）。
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
| `JIANMANAGER_GRPC_TLS_ENABLED` | grpc.tls.enabled | `false`，启用前按 §8 同步准备各节点 |
| `JIANMANAGER_GRPC_TLS_CERT_FILE` | grpc.tls.cert_file | 空，启用时必填，PEM 格式的服务端证书链路径 |
| `JIANMANAGER_GRPC_TLS_KEY_FILE` | grpc.tls.key_file | 空，启用时必填，与证书配对的 PEM 私钥路径 |
| `JIANMANAGER_GRPC_TRUSTED_CIDRS` | grpc.trusted_cidrs | 空，逗号分隔的可信私有网段，仅用于明文世界备份 |
| `JIANMANAGER_DATABASE_DRIVER` | database.driver | sqlite |
| `JIANMANAGER_DATABASE_DSN` | database.dsn | data/jianmanager.db |
| `JIANMANAGER_JWT_SECRET` | jwt.secret | dev-secret-change-me（**必改**；只签用户会话，不再下发 Worker） |
| `JIANMANAGER_JWT_WS_SECRET` | jwt.ws_secret | 空（生产自动生成持久化 + 注册自动下发 Worker；仅过渡兼容时显式配，FR-275/ADR-061） |
| `JIANMANAGER_DATA_DIR` | 数据根（资产/缓存） | 进程目录下 `data/` |
| `JIANMANAGER_CLIENT_KEY_ENC_SECRET` | client_dist.key_enc_secret | 空（env 优先；未配时生产自动生成并持久化，dev 兜底；不阻断建密钥，见下） |

> **拉取密钥可逆加密密钥（FR-192，见 ADR-044）**：让管理员可在频道页**查看拉取密钥明文 + 复制**（解决「忘记密钥只能轮换→已分发玩家集体断更」）。鉴权仍只用哈希比对、行为不变；另存一份 AES-256-GCM 可逆加密副本。密钥来源优先级为：`JIANMANAGER_CLIENT_KEY_ENC_SECRET`（32 字节 base64，生成示例 `openssl rand -base64 32`）环境变量注入优先；生产未配置时自动生成并持久化到数据根 `etc/client-key-enc.key`；`dev_mode: true` 时使用内置开发密钥兜底。自动生成或持久化失败时优雅降级为密钥不可查看，拉取密钥创建、改值与鉴权不被阻断。注：更换此密钥后旧加密副本解不开（按「不可查看」处理，不崩；密钥版本化为后续事项）。
>
> **客户端分发信任模型（FR-087，见 ADR-054）**：当前统一为 HTTPS 传输 + 拉取密钥鉴权 + sha256 完整性校验；manifest 不再签名，也不再需要配置签名私钥。验签 / `JIANMANAGER_CLIENT_SIGN_PRIVKEY` / Ed25519 签名私钥相关方案已由 ADR-054 废弃，不作为现行部署项。

## 5. 首次启动引导

首次访问 `http://<cp>:8080` 会进入引导页，创建首个管理员账号（FR-017）。完成后用该账号登录。无需预置 bootstrap 配置。

## 6. Worker Node 配置

Worker 全部用环境变量配置（也可放 `worker.yml` 同名键）：

| 环境变量 | 说明 | 默认 |
|---|---|---|
| `JIANMANAGER_CONTROL_PLANE_GRPC` | `control_plane`，Control Plane gRPC 地址 `host:9100` | `localhost:9100` |
| `JIANMANAGER_GRPC_TLS_ENABLED` | `grpc.tls.enabled`，注册、心跳、反向隧道及其他出站 gRPC 共用 | `false` |
| `JIANMANAGER_GRPC_TLS_CA_FILE` | `grpc.tls.ca_file`，节点本地的 PEM 格式 CA 文件路径，指定后仅信任该文件 | 空，使用系统根证书 |
| `JIANMANAGER_GRPC_TLS_SERVER_NAME` | `grpc.tls.server_name`，证书应覆盖的 DNS 名或 IP，不带端口 | 空，按拨号地址推导 |
| `JIANMANAGER_ENROLL_TOKEN` | 无本地身份时提供一次性节点注册令牌，勿写入 `worker.yml` | 空 |
| `JIANMANAGER_JWT_SECRET` | 历史兼容项，Worker 不再使用；新 CP 会在注册时自动下发 WS 令牌密钥并持久化到 `etc/node-identity.json` | — |
| `JIANMANAGER_NODE_NAME` | 节点显示名 | node-01 |
| `JIANMANAGER_NODE_UUID` | 固定节点 UUID（留空则首次生成；重装后想复用既有节点须显式指定） | 自动 |
| `JIANMANAGER_HOST` | 节点信息展示地址；不用于 CP 拨号 | 自动 |
| `JIANMANAGER_WS_PORT` | Worker WS 端口（本机探针 plugin-bridge + 本机终端回环桥，浏览器不直连） | 9102 |
| `JIANMANAGER_DATA_DIR` | 数据根（游戏服在 `var/servers/`、JDK 在 `opt/jdks/`） | 进程目录下 `data/` |
| `JIANMANAGER_BOT_WORKER_PATH` | 显式覆盖 Bot Worker 入口 `index.js` 路径（指定后固定该入口、不再自愈下发；仅仓库式部署等特殊场景需要，见下） | 留空自动解析（数据根自愈副本优先） |
| `JIANMANAGER_DISABLE_JDK` | 设为 `1` 关闭托管 JDK 能力 | 启用 |
| `JIANMANAGER_JDK_TEMURIN_BASE` | 一键安装 Temurin 的下载基址（国内可换镜像） | `https://api.adoptium.net` |
| `JIANMANAGER_JDK_CORRETTO_BASE` | 一键安装 Corretto 的下载基址 | `https://corretto.aws` |
| `JIANMANAGER_JDK_ZULU_BASE` | 一键安装 Zulu 的元数据 API 基址 | `https://api.azul.com` |

### Bot Worker（Node.js，自动下发）

Bot 功能由 Node.js 子进程承载。bot-worker 的 dist 已内嵌 Control Plane 二进制（FR-308，见 ADR-072；取代 ADR-070）：Worker 注册成功后经 gRPC（`FetchBotWorkerArchive`）自动拉取并物化到 `<数据根>/opt/bot-worker/`（sha256 校验 + 原子换入；指纹一致跳过；CP 不可达时回退本地已有副本，只告警不阻断启动）。**发布包部署无需手动准备 bot-worker 文件**，只需在 Worker 机备好两项运行时：

1. **Node.js >=22.13.0**：推荐在节点「运行时」页一键安装托管 Node 22（FR-299）；Worker spawn 时优先用本机扫描到的最高版 Node，无候选回退 PATH 中的 `node`（FR-300）。旧 Node 20 不再满足 bot-worker 当前运行时与工具链要求。
2. **Bot 运行时依赖**（`mineflayer`、`mineflayer-pathfinder`）：不随归档分发，在节点「全局包管理」安装（FR-307）。该页面把依赖安装到 `<数据根>/opt/runtimes/global` 受控普通项目，npm 使用 `--prefix`、pnpm 使用 `--dir`，统一落 `global/node_modules` 并应用平台安全 overrides；它是节点共享依赖根，不是 npm/pnpm 真全局安装。缺装时 Bot 启动会返回明确的安装指引，不会裸崩。

入口解析顺序：`JIANMANAGER_BOT_WORKER_PATH` 显式覆盖（指定后不再自愈下发）> 数据根自愈副本 > 仓库相对路径 `apps/bot-worker/dist/index.js`（旧布局 `bot-worker/dist/index.js` 兼容）。依赖链接仅在新 `<runtimes>/global/node_modules` 同时具备 mineflayer 与 mineflayer-pathfinder 后才切换；否则旧 `<runtimes>/global/lib/node_modules` 依赖完整时继续兼容。任一新包操作都会使用新受控根，确认两项 Bot 依赖均已安装且 Bot 正常后再人工清理旧目录。

**仓库式部署回退（按源码运行）**：从仓库检出运行 Worker 时，可自行构建并显式指定入口：

```bash
cd apps/bot-worker
npm install
npm run build          # 产出 dist/index.js
# 然后在 Worker 进程设置：
export JIANMANAGER_BOT_WORKER_PATH="$(pwd)/dist/index.js"
```

### 终端 / 探针监控 401 排查（FR-275/276，见 ADR-061）

终端页显示「**终端令牌被节点拒绝**……WS 令牌密钥与平台不一致」（而非普通「连接已断开」）时，按序核对：

1. **节点是否已升级并重启**：新版 Worker 在注册时自动获取 WS 令牌密钥（心跳持续自愈），重启节点即可；CP 与 Worker 建议同批升级。
2. **手动/旧版部署**：旧版 Worker 仍用本地 `jwt_secret` 校验——将其设为与 CP 一致；或在 CP 显式设 `jwt.ws_secret` 为旧 `jwt.secret` 值过渡（逃生口），待节点升级后移除。
3. **CP 密钥被轮换过**（改了 `jwt.ws_secret` 或删了数据根 `etc/ws-token-secret.key`）：在网 Worker 会经心跳 ≤1 拍自愈；**已下发的探针桥长期 token 会失效**，需对受影响实例走「探针在线更新」（FR-068）或重建服重发探针配置，插件桥监控才能恢复。
4. 普通「连接已断开/连接 Worker 失败」是网络类问题（端口不可达、实例未运行），与密钥无关，按网络与端口章节排查。

## 7. JDK 托管（运行现代 Minecraft 服）

现代 Paper 需 Java 17/21。可让 Worker 托管便携 JDK（无需系统装 Java）：把解压好的 JDK 放到 Worker 数据根 `opt/jdks/<名>/`，节点会扫描并登记；在「一键搭建」向导里为实例绑定该 JDK（向导默认绑定节点最高版本已装 JDK）。也可用系统 Java（向导 JDK 选「不指定」），但需自行保证版本匹配。

## 8. 网络与端口

| 端口 | 进程 | 谁访问 |
|---|---|---|
| 8080 | Control Plane HTTP/WS | 浏览器、运维（含终端 `/ws/terminal` 中转） |
| 9100 | Control Plane gRPC | 各 Worker → CP（含反向隧道建立） |
| 9102 | Worker WebSocket | 本机探针 plugin-bridge 与本机终端回环桥（**浏览器和 CP 均不直连**） |

要点：浏览器只访问 Control Plane（8080）——终端一律经 CP `/ws/terminal` 中转，携带 CP 签发的一次性 token，**不再直连** Worker 的 9102。指令下发只经 Worker 主动建立的 **gRPC 反向隧道**（Worker 只出站连 9100、零入站端口要求，NAT/内网可接入）；无隧道时节点不可调用，CP 不拨号 Worker 地址。终端/探针桥 token 用专用 **WS 令牌密钥**签发校验（FR-275/ADR-061，经注册/心跳自动下发 Worker）；`JIANMANAGER_JWT_SECRET` 只签用户会话、无需 CP 与 Worker 一致，令牌 401 排查见 §6。反向代理（HTTPS）时请透传 `X-Forwarded-Proto`，终端会据此选 `wss://`。

### 8.1 启用节点链路 TLS

两端默认关闭 TLS，便于升级既有部署。跨不可信网络前应先启用 TLS。控制面在原 gRPC 端口使用单向 TLS 1.2 或更高版本，Worker 校验控制面证书，控制面继续校验节点身份。启用后同一端口只接受 TLS。面板 HTTPS、安装脚本及二进制下载的安全性需要单独保障，请使用可信 HTTPS 地址或离线分发。

1. 先将两端升级到支持 TLS 的版本。为控制面准备一份 PEM 证书链（叶证书在前，随后为中间证书）与匹配的私钥。证书的 SAN 应覆盖 Worker 拨号使用的主机名或 IP。私钥仅放在控制面并限制读取权限。使用私有 CA 时，通过可信渠道将 CA 公共证书预先分发到各节点。
2. 把以下配置合并到已有的 `grpc` 段。以下示例通过内网 IP 拨号，按证书中的 DNS 名验证身份。若拨号地址已在 SAN 中，可以留空 `server_name`。公共 CA 可留空 `ca_file`。

```yaml
# control-plane.yml
grpc:
  port: 9100
  tls:
    enabled: true
    cert_file: /etc/jianmanager/tls/fullchain.pem
    key_file: /etc/jianmanager/tls/server.key
  trusted_cidrs: []
```

```yaml
# worker.yml
control_plane: 10.24.8.5:9100
grpc:
  tls:
    enabled: true
    ca_file: /etc/jianmanager/tls/ca.pem
    server_name: cp.example.com
```

3. 在维护窗口暂停节点操作，停止待切换的 Worker，先重启控制面，再启动各 Worker。检查节点上线、心跳刷新并试用终端。更换证书、CA 或调整传输配置后重启相应进程。若证书校验失败，排查系统时间、完整证书链、SAN 和本机 CA 路径。程序不会降级为明文。若需回滚，应先恢复可信网络隔离，再同步恢复两端原配置并重启。

**新节点安装**。启用 TLS 的控制面在「添加节点」生成的安装命令中附带 `--grpc-tls`（Windows 为 `-GrpcTls`）。手动连接命令会设置 `JIANMANAGER_GRPC_TLS_ENABLED=true`。安装脚本不会从控制面下载 CA。需要私有 CA 或指定证书名时，在目标节点预设上述环境变量，或向安装命令追加 `--grpc-tls-ca-file /etc/jianmanager/tls/ca.pem --grpc-tls-server-name cp.example.com`（Windows 为 `-GrpcTlsCAFile 'C:\JianManager\tls\ca.pem' -GrpcTlsServerName cp.example.com`）。证书路径建议使用绝对路径，并确保服务账号可读。

没有配置及节点身份的 Worker 可直接用 `./worker --grpc-tls --grpc-tls-ca-file /etc/jianmanager/tls/ca.pem --grpc-tls-server-name cp.example.com` 启动向导，在终端输入控制面地址和一次性令牌。首次 setup 先校验本地 TLS 设置，再将开关、CA 路径和证书名写入 `worker.yml`，然后发起加密注册。注册握手失败时配置仍保留，修正后请通过环境变量提供有效令牌再启动。

已有配置或本地身份的 Worker 会跳过 setup，直接读取 YAML 或服务环境，忽略向导的命令行参数。预置 `worker.yml` 但尚未注册的节点，请核对 `control_plane` 和 `grpc.tls`，并通过 `JIANMANAGER_ENROLL_TOKEN` 提供一次性令牌。systemd 和 Windows 服务安装会保存显式 TLS 环境变量，后续修改时也要核对服务环境对 YAML 的覆盖。

### 8.2 明文连接上的世界备份限制

世界备份派发会传输仓库口令及对象存储凭据。建议所有节点启用 TLS。仅当底层网络已隔离且全程可信时，才考虑为明文连接配置 `grpc.trusted_cidrs`。控制面按已认证反向隧道的实际 TCP 对端判断，回环免配置。其余私有地址即使位于同一机房也需要明确列出，节点自报的 `host` 不参与判断。若经过代理或 NAT，请核实控制面实际看到的地址及代理后方整段链路的信任边界。

```yaml
# 仅合并至控制面的 grpc 段，按现场需要缩小范围
grpc:
  trusted_cidrs: ["10.24.8.0/24", "fd12:3456:789a::/64"]
```

对应环境变量为 `JIANMANAGER_GRPC_TRUSTED_CIDRS=10.24.8.0/24,fd12:3456:789a::/64`。只接受网络地址对齐且完整位于 RFC 1918 或 IPv6 ULA（`fc00::/7`）内的网段。非法配置会阻止控制面启动。未获准的明文隧道在派发世界备份前返回 `FailedPrecondition`，其他 RPC 不受这份名单限制。放行网段本身不会加密流量。

## 9. 升级与备份

- **升级**：停 Control Plane 与 Worker，替换二进制，重启。SQLite/MySQL 表结构由 GORM 自动迁移。daemon 方式启动的游戏服为脱离进程，Worker 重启会经 PID 文件重连恢复，不影响在运行的游戏服。
- **备份**：定期备份 Control Plane 数据库（SQLite 即 `data/jianmanager.db` 文件）与各 Worker 数据根 `var/servers/`（游戏存档）。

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

使用 TLS 时，先按 §8.1 在目标机的安装根预置 `control-plane.yml` 或 `worker.yml` 及各自需要的证书文件，再通过 SSH 脚本部署。操作机上的 `JIANMANAGER_GRPC_TLS_*` 不会自动传到远端。

```bash
# CP（普通用户目标）
JM_SSH_HOST=<cp-host> JM_SSH_USER=<user> JM_SERVICE_SCOPE=user scripts/deploy-cp.sh

# 新 Worker 首次仍需 CP 地址与一次性 token；已安装 Worker 更新无需二者
JM_SSH_HOST=<worker-host> JM_SSH_USER=<user> JM_SERVICE_SCOPE=user \
  JM_CONTROL_PLANE=<cp-host>:9100 JM_ENROLL_TOKEN=<jmet_...> scripts/deploy-worker.sh

# 先在目标机列出 <安装根>/versions/，再显式指定目录名回滚
JM_SSH_HOST=<cp-host> JM_SSH_USER=<user> scripts/rollback-cp.sh <版本目录名>
JM_SSH_HOST=<worker-host> JM_SSH_USER=<user> JM_INSTALL_DIR=/home/<user>/jianmanager-node2 \
  scripts/rollback-worker.sh <版本目录名>
```

新版本健康检查失败时脚本会恢复先前 `current`；但数据库 schema、CP 制品数据和 Worker 身份不会随回滚倒退。版本化模型仅覆盖 `user` scope；`system` scope 仍是旧的直接二进制加 `.bak` 更新方式。

### 9.2 新 Worker 机器的 systemd 部署（必须带 `KillMode=process`）

> **这一节请务必读完再上新机器。** 漏掉 `KillMode=process` 的后果是：`systemctl restart` / `stop` 该 unit 时，systemd 向整个 cgroup 发信号，**连坐杀掉该机上全部游戏服**（wrapper + java）。

#### 为什么必须带

四层模型 `CP → Worker → wrapper(setsid 游离) → sh -c → java` 承诺「重启 Worker 不牵连服务器」。`setsid` 让 wrapper 逃出 Worker 的**进程组**，但逃不出 systemd 的 **cgroup**：`KillMode=control-group`（systemd 默认值）会在停止 unit 时向该 unit cgroup 内的**全部**进程发 SIGTERM。

运行期还有一层防护（wrapper 自迁到单元同级的 `jianmanager-daemons/`，见 [ADR-097](adr/097-daemon-cgroup-isolation.md)），但它**有失效场景**：当 Worker 所在单元归 root（如手工把 Worker 跑在 `/system.slice/ssh.service` 里）时，非特权用户对源与目标的**共同祖先**（cgroup 根）没有写权限，内核拒绝迁移——此时 **`KillMode=process` 是唯一防线**。2026-10-09 真机事故正是这两层同时失效：实际 unit 是手工 `systemd-run` 创建的 transient 单元（未带该项，落到默认 `control-group`），13 个实例又因源单元归 root 无法运行期隔离。

#### 正确做法

**方式 A（推荐）：用安装脚本** —— `scripts/embed/install-worker.sh` 生成的 unit 已含 `KillMode=process`：

```bash
scripts/embed/install-worker.sh --service --service-scope user \
  --control-plane <cp-host>:9100 --token <jmet_...>
```

（`--token` 亦可用环境变量 `JIANMANAGER_ENROLL_TOKEN` 传入，避免明文出现在命令行与进程列表）

或用仓库的版本化部署 `scripts/deploy-worker.sh`（首次部署会内部调用 `install-worker.sh`，同样带该项）：

```bash
JM_SSH_HOST=<worker-host> JM_SSH_USER=<user> JM_SERVICE_SCOPE=user \
  JM_CONTROL_PLANE=<cp-host>:9100 JM_ENROLL_TOKEN=<jmet_...> scripts/deploy-worker.sh
```

**方式 B：手工创建 unit** —— 必须在 `[Service]` 段显式写上：

```ini
[Service]
Type=simple
WorkingDirectory=<安装根>
ExecStart=<安装根>/jianmanager-worker
Restart=always
RestartSec=5
KillMode=process      # ← 必须；漏掉则重启 unit 会杀掉全部游戏服
```

> ⚠️ **不要**用 `systemd-run --unit=... <worker>` 直接拉起 Worker：这样创建的是 transient 单元，**不带** `KillMode=process`，落到默认 `control-group`。若确需 `systemd-run`，必须显式加 `-p KillMode=process`。

#### 部署后验证（务必执行）

```bash
# user 档
systemctl --user show <unit> -p KillMode
# 期望输出：KillMode=process
# system 档
systemctl show <unit> -p KillMode
```

若输出 `KillMode=control-group`，对**已在运行**的单元可用 drop-in 补上（无需重启、不中断服务）：

```bash
systemctl --user edit <unit>          # system 档去掉 --user
# 写入：
#   [Service]
#   KillMode=process
systemctl --user daemon-reload
systemctl --user show <unit> -p KillMode   # 复核：应变为 process
```

该 drop-in 对**同名 transient 单元被重新创建**后依然生效（已实测），故是一次性补救而非临时措施。

#### 启动自检（新版 Worker 自动告警）

新版 Worker 启动时会读取自身单元的生效 `KillMode`，若发现**无保护**则打印告警，提示补 `KillMode=process`；有保护时打印一行 INFO。该自检：

- **只告警、不阻断启动**——单元属性属运维决策，且风险只在重启 unit 时才兑现，不应因此拒绝服务；
- 覆盖**任何**部署方式（含手工 `systemd-run`、手写 unit 等不走脚本的场景）；
- 非 systemd 环境（前台运行、容器、cgroup v1）与任何查询失败（`systemctl` 缺失、D-Bus 不可达、超时）一律静默跳过，不引入新的失败面；
- 可用 `JM_DAEMON_CGROUP_ISOLATION=0` 关闭（该开关同时关闭运行期隔离，此时不再告警以免误导）。

#### 契约用例（「重启不连坐」的自动化验收）

`TestDaemonSubtreeSurvivesWorkerUnitCgroupKill`（`internal/worker/process/shutdown_cgroup_test.go`）是本项**唯一**的端到端防线：它把「Worker 关闭路径」与「单元级 cgroup SIGTERM」依次施加到真实 wrapper 子树上，断言 wrapper 与 java **存活**、可被下次启动接管，且显式 Stop 仍能停。

它需要**用户可写的 cgroup 子树**，否则会 `SKIP`（不是通过）。执行入口：

```bash
# 有 user systemd 的环境（把测试放进可写的 scope cgroup）
systemd-run --user --scope go test ./internal/worker/process/ \
  -run TestDaemonSubtreeSurvivesWorkerUnitCgroupKill -count=1 -v

# 若系统已有可写子树，也可直接指向它
JM_TEST_CGROUP_ROOT=/sys/fs/cgroup/<你的可写子树> \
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
sha256sum scripts/cp-lifecycle.sh
scp scripts/cp-lifecycle.sh <用户>@<目标机>:/tmp/cp-lifecycle.sh.new
ssh <用户>@<目标机> 'install -m 0755 /tmp/cp-lifecycle.sh.new <受控脚本目录>/cp-lifecycle.sh'
ssh <用户>@<目标机> 'sh -n <受控脚本目录>/cp-lifecycle.sh'
```

同步前后应由运维确认安装根、二进制、配置、PID 文件和日志路径，并确保没有 systemd unit 或其他 supervisor 同时管理同一 CP。`scripts/cp-lifecycle.test.sh` 只使用临时目录和伪造 `ss`，不会连接或修改任何目标机。

## 10. 多节点

Control Plane 一台，Worker 多台：各 Worker 设相同 `JIANMANAGER_CONTROL_PLANE_GRPC`（指向同一 CP）、不同 `JIANMANAGER_NODE_NAME`；WS 令牌密钥经注册/心跳自动下发（FR-275），无需在各 Worker 同步 `JIANMANAGER_JWT_SECRET`。注册后在「节点」页统一可见、可分别调度实例。

## 11. Docker Compose（FR-354）

用仓库根目录的 `Dockerfile.control-plane`、`Dockerfile.worker` 与 `docker-compose.yml` 在本机构建并启动 **CP + 一个 Worker**（开发/试用；生产请改密钥并评估数据卷备份）。

> **Worker 运行时基座**：`Dockerfile.worker` 使用 **Alpine 3.21**，镜像内预装 **musl Node.js ≥22.13**（主仓 `nodejs`，构建时校验 `node -v`）与 `openjdk21-jre`。Bot Fleet / FR-369 依赖 PATH 或托管扫描拿到可执行 Node；勿在 Alpine Worker 上仅挂载 glibc 官方 Node 二进制（会 `fcntl64`/无法 exec，容量侧表现为 `LEGACY_WORKER`）。

### 前置

- Docker Engine + Compose v2（`docker compose version`）
- 构建需拉取 Go/Node 基础镜像与依赖，首次较慢

### 构建与启停

```bash
make docker       # docker compose build
make docker-up    # docker compose up -d
make docker-down  # docker compose down

# 或直接
docker compose build
docker compose up -d
docker compose logs -f control-plane
```

浏览器打开 `http://localhost:8080`：首次进入引导创建管理员，之后登录。

### 环境变量要点

| 变量 | 服务 | 说明 |
|---|---|---|
| `JIANMANAGER_JWT_SECRET` | control-plane | **生产必改**；compose 默认仅为开发占位 |
| `JIANMANAGER_CONTROL_PLANE_GRPC` | worker | **正式键**，compose 内为 `control-plane:9100` |
| `JIANMANAGER_NODE_NAME` | worker | 节点显示名 |
| `JIANMANAGER_ENROLL_TOKEN` | worker | 首次注册前从宿主机环境注入，注册成功后可移除 |
| `JIANMANAGER_GRPC_TLS_ENABLED` | 两端 | 默认 `false`，设置为 `true` 时同时启用 |
| `JIANMANAGER_GRPC_TLS_CERT_FILE`、`JIANMANAGER_GRPC_TLS_KEY_FILE` | control-plane | 分别指向控制面容器内的证书链与私钥 |
| `JIANMANAGER_GRPC_TRUSTED_CIDRS` | control-plane | 默认空，明文跨容器连接不属于回环，参见 §8.2 |
| `JIANMANAGER_GRPC_TLS_CA_FILE`、`JIANMANAGER_GRPC_TLS_SERVER_NAME` | worker | 可选的节点容器内 CA 路径及证书校验名，默认按 `control-plane` 校验 |

> 历史误写 `JIANMANAGER_CONTROL_PLANE`（无 `_GRPC` 后缀）在 Worker 侧仍作别名兼容（FR-354），新文档与 compose **只写** `JIANMANAGER_CONTROL_PLANE_GRPC`。

### TLS 证书挂载

将证书放在构建上下文之外。以下 `docker-compose.override.yml` 示例只把 CA 挂载给 Worker。使用系统根时移除 Worker 的 CA 挂载及对应环境变量。

```yaml
services:
  control-plane:
    volumes:
      - /etc/jianmanager/tls/fullchain.pem:/run/tls/fullchain.pem:ro
      - /etc/jianmanager/tls/server.key:/run/tls/server.key:ro
  worker-01:
    volumes:
      - /etc/jianmanager/tls/ca.pem:/run/tls/ca.pem:ro
```

在 Compose 的 `.env` 中配置容器内路径。若证书包含 `control-plane` 这个 DNS 名，可省略 `JIANMANAGER_GRPC_TLS_SERVER_NAME`。

```dotenv
JIANMANAGER_GRPC_TLS_ENABLED=true
JIANMANAGER_GRPC_TLS_CERT_FILE=/run/tls/fullchain.pem
JIANMANAGER_GRPC_TLS_KEY_FILE=/run/tls/server.key
JIANMANAGER_GRPC_TLS_CA_FILE=/run/tls/ca.pem
JIANMANAGER_GRPC_TLS_SERVER_NAME=cp.example.com
```

先执行 `docker compose config --quiet` 校验配置，再执行 `docker compose up -d` 应用环境变更。仅重启现有容器不会更新容器环境变量。

### 数据卷

- `cp-data` → CP 容器 `/app/data`（SQLite 等）
- `worker-01-data` → Worker `/app/data`（数据根）

`docker compose down` **不删**具名卷；清数据用 `docker compose down -v`。

### 不做的范围

不推 GHCR 官方镜像、不提供 Kubernetes 清单；实例「用 Docker 跑游戏服」见 ADR-019，与本节平台自身容器化部署无关。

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
# Linux / macOS — 完整版（默认）
curl -fsSL https://raw.githubusercontent.com/wcpe/JianManager/dev/scripts/install-cp.sh | sh
# 或指定安装目录
sh scripts/install-cp.sh --install-dir /opt/jianmanager
# 精简版
sh scripts/install-cp.sh --variant slim --install-dir /opt/jianmanager
# 镜像基址
JIANMANAGER_CP_DOWNLOAD_URL=https://mirror.example/jm/releases/latest/download \
  sh scripts/install-cp.sh --variant slim
sh scripts/install-cp.sh --start
```

```powershell
# Windows PowerShell
irm https://raw.githubusercontent.com/wcpe/JianManager/dev/scripts/install-cp.ps1 | iex
.\scripts\install-cp.ps1 -InstallDir C:\jianmanager
.\scripts\install-cp.ps1 -Variant slim -InstallDir C:\jianmanager
```

离线：`--binary` / `-Binary`。自定义基址：`--download-url` 或 `JIANMANAGER_CP_DOWNLOAD_URL`。

### Worker 安装取二进制优先级

`scripts/embed/install-worker.sh` / `scripts/embed/install-worker.ps1`（面板「添加节点」一键命令同源）：

1. **安装目录已有**完整 `jianmanager-worker`（或当前目录的 `worker-<os>-<arch>` 等候选）→ **不下载**  
2. 显式 `--binary` / `-Binary`  
3. 否则 `--download-url` / `JIANMANAGER_WORKER_DOWNLOAD_URL`（镜像）或默认 GitHub / 面板传入的 CP-local 地址  

精简版 CP 场景：把 release 里的 `worker-linux-amd64` 与 CP 放在同一目录，再跑安装脚本，不会去外网拉 Worker。

Worker 仍推荐面板 **「节点 → 添加节点」** 生成的一键命令（见 §6）。

## 13. 应急：CP 与 Worker 全挂时用 jmctl

`jmctl` 是**纯本机**工具：直连 daemon 的 Unix socket / Windows 命名管道，无网络面、无鉴权
（能在本机读写该 socket 即等同宿主级运维权限）。它不依赖 CP、Worker、数据库或 gRPC。

典型场景：CP 打不开、Worker 不再响应，但游戏服进程仍在 daemon 托管下运行。

### 13.1 安装

jmctl **随 Worker 分发**，一般无需单独安装：

- `install-worker.sh` / `install-worker.ps1` 装 Worker 时，自动把对应平台的 jmctl
  放到 `<Worker安装目录>/bin/jmctl[.exe]`（来源：CP 内嵌路由 `/downloads/jmctl-*`，
  不依赖 GitHub；`--no-jmctl` / `-NoJmctl` 可跳过；失败不阻断 Worker 安装；
  已存在且版本相同则跳过）。
- Worker 每次升级成功后会同步更新同目录 `bin/jmctl` 到同一目标版本
  （sha256 校验 + 原子替换；失败仅记日志，Windows 文件锁失败留待下次重试）。

> 注意顺序：**先起 CP，再装 Worker**。jmctl 来自 CP 内嵌路由，若装 Worker 时 CP
> 还没起来，jmctl 会跳过（Worker 安装不受影响），等 Worker 下次升级时自动补装；
> 也可届时手动取 `http://<CP>/downloads/jmctl-linux-amd64`（或 `-windows-amd64.exe`）。

无 Worker 的机器上单独使用（少见），可直接取 CP 下载端点或 Release 里的
`jmctl-<os>-amd64` 二进制，或 `make dist-jmctl` 本地构建。

### 13.2 使用

```bash
jmctl list                                    # 列出本机全部 daemon 实例
jmctl emergency --instance <uuid 前缀>         # 交互式紧急终端（Ctrl+C 优雅停服，连按两次强杀）
jmctl stop <uuid 前缀>                         # 优雅停服后退出
jmctl kill <uuid 前缀>                         # 强制终止
jmctl --version                               # 确认手上这份的版本
```

PID 目录默认取数据根下 `var/servers`，可用 `--pid-dir` 或 `JIANMANAGER_DATA_DIR` 覆盖。

> 停止服务后 daemon 会按既有策略回收；恢复 CP/Worker 后实例状态以它们的心跳为准，
> 必要时在面板上重新校准。本工具不写入任何业务数据。
