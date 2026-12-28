# JianManager 文档

[在线手册](https://jianmanager.wcpe.top/) · [管理台页面索引](wiki/pages.md) · [下载与版本](https://github.com/wcpe/JianManager/releases) · [更新日志](../CHANGELOG.md)

## 部署和使用

第一次部署建议按「启动面板 → 接入节点 → 建立实例 → 验证备份」走一遍。已经在面板里时，用 [页面索引](wiki/pages.md) 按菜单名称或地址定位。命令、路径与功能跟随当前分支，使用发布版时请切换到相同标签。

| 要完成的任务 | 从这里开始 |
|---|---|
| 下载、校验、启动和首次登录 | [快速开始](QUICKSTART.md) · [安装方式与验收](wiki/installation.md) · [工作区](wiki/workspace.md) |
| 配置面板、Worker、系统服务或 Docker | [部署指南](DEPLOY.md) · [反向代理与节点连接](wiki/networking.md) |
| 安装 Java、开服、导入旧服和联通群组 | [节点与运行时](wiki/nodes.md) · [创建与接管实例](INSTANCES.md) · [服务器与群组](wiki/servers.md) |
| 查看终端、插件、文件和回收站 | [实例控制台](wiki/console.md) |
| 定位卡顿、告警和操作失败 | [监控与统计](wiki/observability.md) · [日志系统](LOGS.md) · [任务、定时与审批](wiki/automation.md) |
| 备份、升级和恢复 | [备份与恢复](wiki/backups.md) · [日常运维与排障](OPERATIONS.md) · [系统维护](wiki/platform.md) |
| 同步服务器配置与探针 | [配置中心](wiki/configuration.md) · [GitOps 发布](wiki/gitops.md) |
| 管理玩家与客户端 | [玩家与 Bot](wiki/players.md) · [客户端分发与更新器](wiki/distribution.md) |
| 创建账号、分配权限、接入自动化 | [账号与授权](wiki/access.md) · [命令行与接口](wiki/cli.md) · [AI 助手与 Agent](wiki/assistant.md) |

## 开发与维护

| 位置 | 内容与维护方式 |
|---|---|
| `wiki/` | 按操作主题组织用户手册，同类页面用二级标题。新增页面的功能、使用条件、操作、验证和风险写在同一个主题里 |
| [部署](DEPLOY.md)、[日志](LOGS.md) 等固定入口 | 保持现有文件名与链接，参数与长命令在原处维护，专题手册引用它们 |
| [PRD](PRD.md) · [详细规格](specs/README.md) | 需求状态、功能设计与验收条件 |
| [架构](ARCHITECTURE.md) · [决策记录](adr/README.md) | 当前架构、历史选择和取代关系 |
| [API](API.md) · [OpenAPI](openapi/) | 接口契约及机器可读描述 |
| [开发规范](CONVENTIONS.md) · [贡献指南](CONTRIBUTING.md) · [生命周期](LIFECYCLE.md) | 开发、测试、交付和发布 |
| [文档站](../website/README.md) · [导航清单](../website/guides.json) | 站点直接读取手册原文，收录范围在导航清单登记 |
| [安全报告](../SECURITY.md) · [问题反馈](https://github.com/wcpe/JianManager/issues/new/choose) | 按问题类型选择合适的渠道 |

已有用户手册原地更新。功能规格、决策、开发记录各归原位。脱敏的演示图片放在 [screenshots](screenshots/)，一次性测试输出留在本地。
