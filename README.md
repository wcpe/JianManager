<div align="center">

<img src="apps/control-plane-web/public/brand/jianmanager-mark.svg" alt="" width="80" height="80">

# JianManager

**自托管的多节点游戏服务器管理面板，支持 Minecraft 群组服搭建、监控、备份与客户端分发。**

A self-hosted game server panel for deploying, monitoring and backing up Minecraft networks across multiple hosts.

[在线手册](https://jianmanager.wcpe.top/) · [快速开始](docs/QUICKSTART.md) · [页面索引](docs/wiki/pages.md) · [下载](https://github.com/wcpe/JianManager/releases/latest) · [更新日志](CHANGELOG.md) · [参与贡献](CONTRIBUTING.md)

[![Release](https://img.shields.io/github/v/release/wcpe/JianManager)](https://github.com/wcpe/JianManager/releases/latest)
[![Release Pipeline](https://github.com/wcpe/JianManager/actions/workflows/release.yml/badge.svg)](https://github.com/wcpe/JianManager/actions/workflows/release.yml)
[![CI](https://github.com/wcpe/JianManager/actions/workflows/ci.yml/badge.svg?branch=master)](https://github.com/wcpe/JianManager/actions/workflows/ci.yml)
[![Go](https://img.shields.io/badge/Go-1.26.2+-00ADD8?logo=go&logoColor=white)](go.mod)
[![License](https://img.shields.io/badge/license-MIT-blue)](LICENSE)

</div>

Control Plane 将 React 控制台嵌入一个 Go 二进制，默认使用 SQLite，也支持 MySQL。Worker 从节点主动建立 gRPC 反向隧道，家用宽带、内网和云主机都可以接入。管理通道无需给节点做入站端口映射，游戏端口按玩家访问需求单独配置。

> 在线手册和此页跟随 `master`。使用已发布版本时，请对照 [Release](https://github.com/wcpe/JianManager/releases) 对应标签的文档。

## ✨ 核心特性

**部署与接入**
- **单二进制**：前端经 `go:embed` 内嵌，Control Plane 一个文件即整个面板；默认附带 SQLite
- **节点零入站接入**：Worker 主动建立 gRPC 反向隧道，NAT / 内网机器免端口映射；无隧道时节点不可调用
- **一键装节点**：面板生成安装命令，目标机粘贴执行即注册上线（systemd / Windows 双平台，完整版面板内嵌 Worker，可以在受限网络中分发）
- **SSH 推送部署**：Linux 普通用户通过 `deploy-cp.sh` / `deploy-worker.sh` 获得永久版本目录、显式回滚与配置/数据/节点身份无损迁移
- **在线自更新**：面板内检查新版 / 一键升级 / 回滚上一版（CP 与全部节点）

**实例与 Minecraft**
- **实例全生命周期**：创建 / 启动 / 停止 / 重启，状态机驱动；direct / 守护进程 / **Docker 容器**（资源限额）三种运行方式
- **一键搭建群组服**：选版本即搭 Paper 子服 / Velocity 代理，核心下载、初始配置、探针部署全程任务中心可观测；版本-JDK 兼容与启动前同步预检把配置错误拦在启动之前
- **导入现有服务器**：浏览节点目录 → 探测核心 / 端口 / JDK → 就地接管或搬入托管区
- **崩溃可诊断**：启动失败原因横幅、退出快照（退出码 + 尾部日志）、状态光晕一眼分辨运行态
- **内存水位守卫**：CP 预警 + Worker 实时双闸，降低节点内存耗尽的风险

**终端与文件**
- **Web 终端**：xterm.js 实时终端经面板中转直达实例 stdin/stdout，页签切换连接不断
- **资源管理器**：在线浏览 / 编辑 / 上传（流式 + 进度）/ 下载 / 打包，jar 反编译速览
- **备份恢复**：手动 / 定时备份，支持 S3 兼容对象存储做异地端点

**运行时与资产**
- **托管多 JDK**：foojay 多厂商多版本一键下载安装、自动扫描已装 JDK、实例级绑定
- **Go Bot 运行时**：Worker 直接管理 Go mcbot，通过本机 gRPC 编排 Bot
- **制品缓存**：服务端核心 / 探针等制品节点级缓存，重复建服秒命中

**可观测与运营**
- **监控**：节点 / 实例 CPU · 内存 · TPS · MSPT 时序图表，进程级采集，探针（ServerProbe）深度指标
- **告警与通知**：阈值告警 + Webhook；任务中心 + 站内信收敛全部长任务进度与终态
- **日志与审计**：平台日志中心（API 错误自动落库可追查）、审计日志含失败操作与错误内容、操作名中英双语
- **Bot 平台**：原生 Go mcbot 托管与场景编排
- **客户端 OTA 分发**：整合包发布 / 分块上传 / HTTPS 拉取 / 拉取密钥鉴权 / SHA-256 校验，玩家侧启动器增量更新

**安全与体验**
- 用户组权限模型 · JWT 会话与 WS 令牌密钥隔离 · 出站代理（受限网络下载）· `jmctl` 应急控制台（面板不可用时本机直连守护进程）· 双主题明暗模式 · 中英 i18n

## 🚀 快速开始

| 我要做什么 | 从这里开始 |
|---|---|
| 在本机安装面板和第一个节点 | [安装 `jmctl`](docs/wiki/cli.md#安装命令行工具)，再用 [`jmctl install --apply`](docs/wiki/installation.md#用-jmctl-安装) |
| 给已有面板添加 Worker | 在节点机用 [`jmctl install worker`](docs/wiki/installation.md#用-jmctl-安装)，也可用面板「添加节点」生成的命令 |
| 从自己的电脑管理已有面板 | [安装 `jm` 并登录](docs/wiki/cli.md#安装命令行工具)，按需执行 `jm list instances` |
| 用容器运行面板和节点 | [Docker Compose](docs/DEPLOY.md#11-docker-compose) 支持拉取 GHCR 镜像或从源码构建 |

独立 CLI 提供 Windows PowerShell 和 Linux 一键安装，原生程序不需要 Node.js。使用 npm 或 GitHub Packages 时选择 `@wcpe/jm`、`@wcpe/jmctl`。请先确认目标版本已发布到所选渠道。`v0.26.0` 的 `jmctl` 仅支持应急操作，使用该版时可按以下步骤手动部署。

1. 从 [最新版本](https://github.com/wcpe/JianManager/releases/latest) 下载 Linux 或 Windows x64 完整版 Control Plane 和 `checksums.txt`。按 [首次启动指南](docs/QUICKSTART.md) 校验文件、配置 `JIANMANAGER_JWT_SECRET` 并启动面板。
2. 在本机打开 `http://127.0.0.1:8080` 创建管理员。进入「节点 → 添加节点」，在目标机执行面板生成的命令。命令包含一次性注册凭据，切勿公开。
3. 确认节点在线，按目标核心要求准备 JDK。在「实例」中[搭建 Paper 或 Velocity，或导入已有服务器](docs/INSTANCES.md)。

需要 Bot 时，在执行节点部署兼容的 Go [`mcbot`](docs/DEPLOY.md#bot-workergo-mcbot)。`control-plane` 和 `worker` 是常驻服务，`mcbot` 由节点按需启动。两种 CLI 可按需独立安装。

### 界面预览

> 下列截图来自前端 MSW mock 模式，仅作界面示意（非生产真机数据）。

| 登录 | 首页总览 | 节点 |
|:---:|:---:|:---:|
| ![登录](docs/screenshots/login.jpg) | ![首页](docs/screenshots/dashboard.jpg) | ![节点](docs/screenshots/nodes.jpg) |

| 实例列表 | 服务器控制台 |
|:---:|:---:|
| ![实例](docs/screenshots/instances.jpg) | ![控制台](docs/screenshots/console.jpg) |

### 其他部署方式

| 用途 | 操作入口 |
|---|---|
| 更新独立命令或受管部署 | [升级与移除 CLI](docs/wiki/cli.md#升级与移除-cli) · [部署升级与回退](docs/wiki/cli.md#升级与回退) |
| 远程 Linux 部署、升级与版本回滚 | [部署指南 §9](docs/DEPLOY.md#9-升级与备份) |
| 从源码构建面板与节点 | [贡献指南](docs/CONTRIBUTING.md) 与 `task dist` |
| 制作离线安装和更新包 | `task pack` 后运行 `task pack:verify`，参见[双平台分发](docs/wiki/installation.md#内部便携包) |
| 节点离线、终端断开或备份恢复 | [日常运维与排障](docs/OPERATIONS.md) |

## 🏗 架构

```
 浏览器（React SPA，go:embed 内嵌）
     │  HTTP / WS（终端经面板中转）
     ▼
 Control Plane（Go，×1）────── SQLite / MySQL
     ▲  gRPC 反向隧道（Worker 只出站）
     │
 Worker Node（Go，×N）
     ├── 进程管理（direct / 守护进程 / Docker）
     ├── ServerProbe 探针桥（TPS/MSPT 等深度指标）
     └── Go mcbot（本机 gRPC Unix socket）
```

| 进程 | 语言 | 数量 | 职责 |
|---|---|---|---|
| Control Plane | Go | 1 | API、认证、调度、数据库、前端托管、制品分发 |
| Worker Node | Go | N | 游戏服进程管理、终端、指标采集、文件操作、Bot 编排 |
| mcbot | Go | 按需 | 原生协议连接、Bot 行为与场景执行 |

## ⚙️ 配置

浏览器访问 Control Plane 的 HTTP/WS 服务（默认 `8080`），节点出站连接其 gRPC 服务（默认 `9100`）。Worker 的 `9102` 供本机终端桥和探针使用。请根据实际访问方限制端口范围。

面板与节点分别读取 [control-plane.yml](configs/control-plane.yml) 和 [worker.yml](configs/worker.yml)。会话密钥只在面板配置，生产模式会拒绝空值和开发默认值。WS 令牌密钥由面板独立管理。详见 [部署指南](docs/DEPLOY.md) 与 [安全说明](SECURITY.md)。

## 🧑‍💻 开发

多语言 monorepo，[go-task](https://taskfile.dev) 统一命令面（Windows / Linux 同套动词）：

```bash
task            # 列出全部任务
task dev:cp     # 起 Control Plane（--dev 反代前端 dev server）
task dev:web    # 前端 Vite dev server
task dev:mock   # 前端 mock 模式（MSW 有状态假后端，无需真后端即可跑整站）
task build         # 编译全部 Go 包和前端两应用
task dist          # 两个平台的控制面与 Worker 独立程序
task pack          # 构建并校验 Linux x86-64 和 Windows x64 便携包
task pack:linux    # 只生成 Linux 便携包
task pack:windows  # 只生成 Windows 便携包
task pack:verify   # 核对最近生成的便携版本
task clean         # 回收构建产物，保留运行数据和便携版本
task test       # Go + 前端全部测试
task lint       # go vet + tsc + eslint
task web:e2e    # Playwright 真浏览器整站 E2E（mock 模式）
```

```
apps/                  # 可运行外壳：control-plane / worker / jm / jmctl（Go）
                       #             control-plane-web / ui-museum（React）
packages/              # 共享 JS 库：ui / devmock / tsconfig / eslint-config（pnpm workspace）
                       #             jm-npm（jm 和 jmctl 的 npm 启动器与平台包）
internal/              # Go 内部包（controlplane / worker / platform）
proto/                 # gRPC Protobuf 定义
docs/                  # 用户手册、架构、API 与开发规格
website/               # Docusaurus 文档站，独立 pnpm 工作区
```

CI 在 PR、master push 与正式 tag 上运行前端 lint、vitest、构建、E2E 及 Go 编译、vet、Linux 和 Windows 分片测试。`client-updater` 按 updater-core 和 wedge 矩阵执行 Gradle build，含单元测试与 JAR。独立 Qodana 工作流以 Community linter 扫描 JVM 子项目，提供参考报告，不阻断 release verify-ci。发布工作流从正式标签派生版本，构建并验证二进制。各发布渠道的制品以对应 Release、包和镜像标签为准。

版本规则：正式 Git tag / Release 为 `vX.Y.Z`，二进制内部版本为裸 `X.Y.Z`；开发构建为 `X.Y.Z-dev+g<sha>`，均由 Git tag 派生，无人工维护的版本号。提交信息遵循 Conventional Commits（中文描述），详见 [docs/CONVENTIONS.md](docs/CONVENTIONS.md)。

## 📚 文档

| 文档 | 内容 |
|---|---|
| [文档地图](docs/README.md) | 按任务查手册、技术参考和开发规范 |
| [管理台页面索引](docs/wiki/pages.md) | 按页面名称或路径查功能、操作与权限 |
| [安装与验收](docs/wiki/installation.md) | Linux、Windows、容器、跨主机接入与验证 |
| [QUICKSTART.md](docs/QUICKSTART.md) | 下载、校验、首启和节点注册 |
| [INSTANCES.md](docs/INSTANCES.md) | 搭建群组服或导入已有目录 |
| [OPERATIONS.md](docs/OPERATIONS.md) | 备份、升级和常见故障 |
| [DEPLOY.md](docs/DEPLOY.md) | 部署与运维手册（发布产物 / systemd / 网络与密钥 / 排障） |
| [ARCHITECTURE.md](docs/ARCHITECTURE.md) | 系统架构（进程模型 / 通信协议 / 数据模型） |
| [API.md](docs/API.md) | REST API 参考 |
| [LOGS.md](docs/LOGS.md) | 日志系统说明书（进程文本 / 实例检索分析 / 实时跟随 / 排障） |
| [PRD.md](docs/PRD.md) | 产品需求与功能索引 |
| [CONVENTIONS.md](docs/CONVENTIONS.md) | 编码与协作规范 |

## 反馈与贡献

- 使用问题、功能建议和文档纠错请[选择对应模板](https://github.com/wcpe/JianManager/issues/new/choose)，附上版本和脱敏后的最小示例。
- 疑似安全问题请走 [私下报告流程](SECURITY.md#4-漏洞报告)。请勿在公开 Issue 或 PR 提供敏感细节。
- 提交前阅读 [贡献指南](CONTRIBUTING.md)、[协作约定](CODE_OF_CONDUCT.md) 和 [文档站说明](website/README.md)。自动化工具入口为 [AGENTS.md](AGENTS.md) 与 [CLAUDE.md](CLAUDE.md)。

## 📄 许可证

[MIT](LICENSE)
