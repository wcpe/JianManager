# 命令行与接口

| 需要做什么 | 使用入口 | 连接对象 |
|---|---|---|
| 远程查看节点和实例 | `jm` | 面板 HTTPS，使用个人身份 |
| 面板和 Worker 都不可用时检查本机 daemon | `jmctl` | 节点本机的 Unix socket 或 Windows 命名管道 |
| 开发业务集成 | [API 文档](https://github.com/wcpe/JianManager/blob/master/docs/API.md) | 面板提供的 HTTP 接口 |
| 外部智能工具读取运维信息 | [Agent 接入](assistant.md) | 面板 MCP 端点或获准的接口 |

## 安装和登录 jm

从 [Releases](https://github.com/wcpe/JianManager/releases) 下载对应平台的 `jm`，核对摘要后将其以 `jm` 或 `jm.exe` 放入自己的命令搜索路径。已有 Node.js 的机器也可运行 `npm install -g @jianmanager/jm`。避免重复安装不同来源的同名命令。

将示例地址替换为面板基址，保留 HTTPS，不加 `/api/v1`。在终端执行以下只读验证。

```bash
jm config set-url https://panel.example.com
jm auth login
jm auth status
jm list nodes
jm list instances
```

登录时到 [设备授权](access.md) 确认代码。根据列表中的实际实例 ID 执行 `jm instance status 42` 或 `jm instance metrics 42`。需要原始接口响应时可用 `jm api GET /api/v1/instances`。浏览器可访问但命令返回空列表时检查账号和资源范围。

设备停用前执行 `jm auth logout`，并在「我的令牌」核对吊销状态。无图形环境或系统凭据存储不可用时，检查 [CLI 包说明](https://github.com/wcpe/JianManager/blob/master/packages/jm-npm/README.md)，不要把个人令牌写入公共脚本。

## 本机应急 jmctl

只能在有管理权限的 Worker 机器上操作。先确认当前用户、数据根和目标进程。普通面板故障不意味着游戏进程已退出，避免重复拉起。

```bash
jmctl --version
jmctl server status
jmctl list
```

使用非默认位置时给命令加 `--data-dir` 和节点实际数据目录。确认列出的 UUID 前缀唯一后，按 [部署指南](../DEPLOY.md) 第 13 节进入紧急终端。注意该终端的中断键具有停服语义。恢复面板与 Worker 后核对心跳、进程状态和玩家连接。
