# 管理台页面索引

点击页面名称直达操作说明。第二列是**你自己部署的面板**中的路径，不能拼在文档站域名后。`:id` 表示列表中选中的对象。例如实例编号为 42 时，文件回收站在 `/instances/42/files/trash`。邀请和授权页面应使用流程生成的完整链接。

本手册跟随 `master`。发布版请核对相应标签。工作区按权限显示，部分入口只在详情、账号菜单或设置内出现。缺少入口时先核对 [权限和资源范围](access.md)，再检查节点、实例类型、探针能力和版本。

第一次使用请从 [安装与验收](installation.md) 开始。需要脚本接入时看 [命令行与接口](cli.md)。

## 登录与授权

| 页面 | 面板路径 | 可以做什么 |
|---|---|---|
| [首次使用](workspace.md#首次使用) | `/setup` | 创建首个管理员，按安装配置引导节点接入和来源验收 |
| [版本更新](workspace.md#版本更新) | `/whats-new` | 历史版本、已读状态和可重复查看的操作指引 |
| [登录](workspace.md#登录) | `/login` | 使用个人账号进入面板 |
| [接受邀请](workspace.md#接受邀请) | `/invite` | 使用邀请链接开通个人账号 |
| [设备授权](access.md#设备授权) | `/device` | 核对命令行登录请求并授权或拒绝 |
| [授权外部客户端](access.md#授权外部客户端) | `/oauth/authorize` | 检查 OAuth 客户端和请求范围 |

## 服务器运维

| 页面 | 面板路径 | 可以做什么 |
|---|---|---|
| [首页](workspace.md#首页) | `/` | 查看节点健康与集群摘要，定位异常资源 |
| [AI 助手](assistant.md#ai-助手) | `/assistant` | 查集群摘要、发起运维对话与继续最近会话 |
| [对话历史](assistant.md#对话历史) | `/assistant/history` | 检索本人会话，编辑自己的消息或回退对话 |
| [节点](nodes.md#节点) | `/nodes` | 注册机器，检查隧道、资源、端口与维护状态 |
| [服务器](servers.md#服务器) | `/instances` | 按节点、环境、标签和状态查找实例，执行批量操作 |
| [创建实例向导](servers.md#创建实例向导) | `/instances/new` | 指定节点、启动方式与运行参数，复核后创建 |
| [实例控制台](console.md#实例控制台) | `/instances/:id` | 查看运行状态、终端、配置、插件、监控及备份 |
| [实例文件](console.md#实例文件) | `/instances/:id/files` | 独立打开文件管理，查找、上传和编辑文件 |
| [文件回收站](console.md#文件回收站) | `/instances/:id/files/trash` | 找回误删文件或永久清理 |
| [分组管理](servers.md#分组管理) | `/networks` | 建立服务器群组、分配成员角色和整组启停 |
| [网络拓扑](servers.md#网络拓扑) | `/networks/topology` | 核对代理、后端、禁用连线和 GitOps、Beacon 的归属差异 |
| [超级工作台](workspace.md#超级工作台) | `/super` | 将多台服务器的终端与指标放在同一画布 |
| [导播台](workspace.md#导播台) | `/director` | 用预设创建场景，切换或轮播值班画面 |

## 观测与自动化

| 页面 | 面板路径 | 可以做什么 |
|---|---|---|
| [监控总览](observability.md#监控总览) | `/monitor` | 对齐资源曲线，定位到节点、实例或世界 |
| [统计分析](observability.md#统计分析) | `/statistics` | 查看资源分布、玩家趋势、服务水平与分发统计 |
| [日志中心](observability.md#日志中心) | `/logs` | 从多台实例的输出中定位错误，查看上下文与导出 |
| [告警](observability.md#告警) | `/alerts` | 设置指标阈值，跟进触发和恢复事件 |
| [待办中心](automation.md#待办中心) | `/inbox` | 按优先级查看需处理事项 |
| [执行管线](automation.md#执行管线) | `/pipelines` | 跟踪审批、任务和目标步骤 |
| [审批中心](automation.md#审批中心) | `/approvals` | 查看本人申请，核对待审批操作及最终执行结果 |
| [任务中心](automation.md#任务中心) | `/tasks` | 跟踪后台操作的步骤、进度和错误 |
| [定时任务](automation.md#定时任务) | `/schedules` | 为实例安排启停、命令或备份，查询执行记录 |
| [备份](backups.md#备份) | `/backups` | 创建全量或增量备份，停服恢复，配置世界备份策略 |
| [配置基线](configuration.md#配置基线) | `/config-baselines` | 比较集群模板与现场内容，处理配置漂移 |
| [配置纳管](configuration.md#配置纳管) | `/config-adopt` | 扫描现有文件，将选中的配置登记到平台 |
| [配置文件](configuration.md#配置文件) | `/config-files` | 建立逻辑配置文件、管理元数据与回收站 |
| [配置文件详情](configuration.md#配置文件详情) | `/config-files/:id` | 编辑分组与实例层，预览最终值并追溯来源 |
| [配置交付](configuration.md#配置交付) | `/config-deliveries` | 查找交付单，比较成功、失败与离线目标数量 |
| [交付单详情](configuration.md#交付单详情) | `/config-deliveries/:id` | 审批、分批放量、观察、暂停与回滚 |
| [探针托管](configuration.md#探针托管) | `/probe/managed` | 管理探针自身配置、分批下发并对账 |
| [通知中心](observability.md#通知中心) | `/notifications` | 查找站内消息与告警，跳转到关联任务 |

## GitOps

| 页面 | 面板路径 | 可以做什么 |
|---|---|---|
| [GitOps](gitops.md#gitops-入口) | `/gitops` | 打开当前账号有权查看的首个入口 |
| [GitHub 配置源](gitops.md#github-配置源) | `/gitops/source` | 绑定仓库与发布分支，检查同步进度 |
| [操作引导](gitops.md#操作引导) | `/gitops/guide` | 新手检查、两台外部主机接入与首份基线 |
| [分批发布](gitops.md#分批发布) | `/gitops/fleet` | 单台试发、跨节点分批、回执核验与逆序回退 |
| [发布工作台](gitops.md#发布工作台) | `/gitops/workbench` | 批量上传、差异预览、暂存、晋级、应急、[跨服排空](gitops.md#多入口排空)与[退役](gitops.md#退役与归档)修复 |
| [GitOps 工作区](gitops.md#gitops-工作区) | `/gitops/workspaces` | 检出分支、编辑个人草稿、预检引用、推送和[变更审查](gitops.md#在面板审查分支) |
| [导入预览](gitops.md#导入预览) | `/gitops/imports` | 比较仓库、旧平台与实例采集结果，处理冲突 |
| [受管文件](gitops.md#受管文件) | `/gitops/managed` | 按实例查来源与摘要，接管文件或生成基础配置清单 |
| [插件配置](gitops.md#插件配置四层继承) | `/gitops/plugins` | 查看字段来源和影响范围，按实例审查并接管配置 |
| [配置漂移](gitops.md#配置漂移) | `/gitops/drift` | 依环境、实例与状态查样本，按需重新采样 |
| [制品版本](nodes.md#制品版本) | `/runtime-assets/versions` | 登记、引用、节点缓存分发与实例插件运行版本查验 |
| [发布清单](gitops.md#发布清单) | `/gitops/manifests` | 按环境和状态定位提交 |
| [清单详情](gitops.md#清单详情) | `/gitops/manifests/:id` | 验证清单，申请配置交付或关联插件 JAR |
| [交付批次](gitops.md#交付批次) | `/gitops/deliveries` | 按清单编号和批次状态跟踪 GitOps 变更 |
| [批次详情](gitops.md#批次详情) | `/gitops/deliveries/:id` | 核对写入、进程代次、运行版本与目标回执 |
| [历史回退](gitops.md#历史回退) | `/gitops/rollback` | 查找历史版本，选择实例并申请回退 |
| [回退详情](gitops.md#回退详情) | `/gitops/rollback/:id` | 复核目标与修订，检查关联交付和生效情况 |

## 运营与分发

| 页面 | 面板路径 | 可以做什么 |
|---|---|---|
| [玩家](players.md#玩家) | `/players` | 查看在线玩家、事件、封禁记录和白名单 |
| [Bot](players.md#bot) | `/bots` | 管理机器人，准备命令模板与压测会话 |
| [压测会话](players.md#压测会话) | `/bots/sessions/:id` | 核对实时流、事件、判定和报告 |
| [客户端分发](distribution.md#客户端分发) | `/client-channels` | 管理频道、拉取密钥、版本与启动器接入 |
| [客户端发布向导](distribution.md#客户端发布向导) | `/client-channels/:id/publish` | 选择文件、设置同步与清理规则、预览并发布 |
| [客户端分发运维](distribution.md#客户端分发运维) | `/client-dist-ops` | 从分发流量定位客户端故障，检查处置影响 |

## 平台管理

| 页面 | 面板路径 | 可以做什么 |
|---|---|---|
| [用户](access.md#用户) | `/users` | 创建或邀请成员，调整角色、密码和启用状态 |
| [用户组](access.md#用户组) | `/groups` | 分配成员、组管理员与实例、Bot、存储配额 |
| [权限配置](access.md#权限配置) | `/permissions` | 编辑角色模板、用户绑定和单独覆盖，预览有效权限 |
| [我的令牌](access.md#我的令牌) | `/my-tokens` | 签发和吊销个人设备令牌 |
| [OAuth 授权](access.md#oauth-授权) | `/oauth-grants` | 查看外部应用的授权范围、有效期并撤销 |
| [运行时资产](nodes.md#运行时资产) | `/runtime-assets` | 制品文件、存储对账、JDK 运行时三个标签，可按链接直达 |
| [探针版本库](nodes.md#探针版本库) | `/artifact-versions` | 同步或上传 ServerProbe，缓存并选择默认版本 |
| [模板](nodes.md#模板) | `/templates` | 复用启动命令和核心下载配置 |
| [存储](platform.md#存储) | `/storage` | 查看平台数据根占用、归档分布和临时缓存 |
| [文件存储配置](distribution.md#文件存储配置) | `/artifact-storages` | 选择分发制品的存储位置，迁移已有对象 |
| [备份仓库](backups.md#备份仓库) | `/backup-storages` | 配置外部存储后端并验证连接 |
| [Agent Token](assistant.md#agent-token) | `/agent-tokens` | 为外部自动化分配资源、能力、有效期和策略 |
| [MCP 活动](assistant.md#mcp-活动) | `/mcp-activity` | 核对最近调用、错误与[私网接入](networking.md#wireguard-与私网-https) |
| [Agent 调用流水](assistant.md#agent-调用流水) | `/agent-call-logs` | 逐次查看客户端、传输方式、结果与耗时 |
| [审计日志](platform.md#审计日志) | `/audit` | 按人员、操作、目标和时间追溯变更 |
| [设置](platform.md#设置) | `/settings` | 调整个人外观、系统参数、采集策略和邮件配置 |
| [AI 助手设置](assistant.md#ai-助手设置) | `/settings/ai` | 配置供应商、模型、默认模型和外部 MCP 连接 |
| [数据库](platform.md#数据库) | `/database` | 只读浏览表结构与记录，按列过滤问题数据 |
| [系统更新](platform.md#系统更新) | `/system-update` | 检查新版本、预缓存 Worker、升级和回退组件 |
| [关于](platform.md#关于) | `/about` | 查看与复制面板、前端版本，阅读项目开源协议 |
| [开源许可](platform.md#开源许可) | `/licenses` | 查询依赖包、版本、许可证与作者 |

## 旧地址与新入口

旧书签会重定向。保存新地址前先核对目标实例和筛选条件。

| 旧路径 | 当前页面 | 说明 |
|---|---|---|
| `/managed-configs` | [探针托管](configuration.md#探针托管) | 配置与下发 |
| `/managed-matrix` | [探针托管](configuration.md#探针托管) | 对账矩阵 |
| `/monitoring` | [监控总览](observability.md#监控总览) | 保留查询参数 |
| `/observability` | [监控总览](observability.md#监控总览) | 保留查询参数 |
| `/stats` | [统计分析](observability.md#统计分析) | 保留查询参数 |
| `/client-dist-monitor` | [客户端分发运维](distribution.md#客户端分发运维) | 查看分发监控 |
| `/client-dist-security` | [客户端分发运维](distribution.md#客户端分发运维) | 查看画像和处置 |
| `/mcp-sessions` | [MCP 活动](assistant.md#mcp-活动) | 改为按令牌查看活动 |
