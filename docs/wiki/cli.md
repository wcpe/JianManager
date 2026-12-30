# 命令行与接口

| 需要做什么 | 使用入口 | 连接对象 |
|---|---|---|
| 远程查看节点和实例 | `jm` | 面板 HTTPS，使用个人身份 |
| 安装、启停、升级或维护本机部署 | [jmctl 菜单与命令](#本机管理-jmctl) | 本机服务管理器和受限本机通道 |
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

## 本机管理 jmctl

[安装和接入](installation.md#用-jmctl-安装)后，直接运行安装根的 `jmctl` 打开菜单。先选部署，再选面板或节点。下面用 `DIR` 表示安装根，`default` 表示首个节点名。有多个部署时用 `--dir DIR` 选定目标，多个节点时用 `--name` 指明节点。

### 查看状态与管理服务

| 目的 | 命令 |
|---|---|
| 总览与诊断 | `jmctl status`、`jmctl doctor`。面板初始化、节点身份和隧道连接分别核对 |
| 面板地址、版本、端口与目录 | `jmctl info` 或 `jmctl cp info`，用 `jmctl cp open` 打开浏览器 |
| 进程日志 | `jmctl logs` 默认看面板，`jmctl logs worker --name default -f` 跟踪节点 |
| 管理单项 | 在 `jmctl cp` 或 `jmctl worker` 后加 `start`、`stop`、`restart`、`enable` 或 `disable`，分别用于启动、停止、重启、开启或关闭自启 |
| 管理整套部署 | `jmctl start`、`jmctl stop --all`、`jmctl restart`、`jmctl enable`、`jmctl disable` 默认预览。核对列表后追加 `--yes --expected-plan HASH` 执行 |
| 查看机器人状态 | `jmctl bot status --dir DIR --name default --json` 查询节点回执。单独检查配置可用 `--config FILE`，只有收到分片就绪回执才能确认可用 |

整套启动、重启或启用自启会跳过待注册的节点。整套重启只处理运行中的服务。将预览返回的 `fingerprint` 填入 `--expected-plan`。菜单自动携带该指纹。确认前部署修订、运行代次或影响有变化时，请重新预览。面板离线时，已有身份的节点在重连期间仍可核对负载并安全停机。重启节点后请确认隧道和原实例均已恢复。

**先确认停机范围。** `jmctl stop UUID` 直接请求停止单个游戏实例。重启一个节点时用 `jmctl worker restart --name default --preview --json` 查看影响。整套操作也要逐个核对节点。direct、Docker 或 Bot 会话可能中断，确认后重新运行相同操作，去掉 `--preview`，按需逐项附上 `--accept-impact FINGERPRINT`，填入本次预览返回的指纹。`--yes` 不能替代这一步。

Bot 列出连接数和脱敏会话摘要。空闲分片无需确认业务中断，仍需等待原进程退出。负载改变时重新预览，影响未知或退出超时先查日志。恢复后核对 daemon 接管、游戏状态和玩家连接。直接在系统服务管理器停机可能绕过检查。

### 修正尚未注册节点的 TLS 信任

同机安装会在保存节点绑定前检查服务端证书、地址和信任链。使用私有 CA 时，请在安装节点时指定 `--grpc-tls-ca-file FILE`，证书名称和连接地址不同时再指定 `--grpc-tls-server-name HOST`。

对于已有的同机 TLS 面板，如果待注册节点尚未取得身份、没有未决凭据且已停机，可先运行 `jmctl worker fix-tls --dir DIR --name default --grpc-tls-ca-file FILE` 预览。核对证书和面板地址后，加 `--yes` 重新核验并写入。这个操作只修正 TLS 信任，保留原地址和加密连接。已注册的节点不能用它换绑。

### 找回面板账号

`jmctl cp users` 在终端为每个用户名加引号，空白、分隔符和换行等字符按转义形式显示。在脚本里使用 `--json` 读取原始名称，重置密码时核对精确用户名。

在已有管理员的受管部署中，以具备本机管理权限的账户运行以下命令。将 `NAME` 换成实际用户名。

```text
jmctl cp users
jmctl cp reset-password --user NAME
```

按提示隐藏输入两次新密码。重置会解锁账号并使旧会话失效。自动化或 JSON 模式加 `--password-stdin`，由受保护的输入流提供一行密码。不要把密码写进命令行或日志。首次创建管理员仍在浏览器中完成。

### 修改端口或日志

```text
jmctl cp config show
jmctl cp config check
jmctl cp config set --http-port 8081 --dry-run
jmctl cp config set --http-port 8081
jmctl cp restart
jmctl cp info
```

节点将 `cp` 换成 `worker`，多节点加 `--name default`。两者支持 `--log-level`（debug、info、warn、error）和 `--log-format`（json、text）。面板还支持 `--grpc-port`，需核对同机节点的绑定和远程节点连接地址。节点支持 `--ws-port`，修改后核对 ServerProbe 回连。

`check` 核对磁盘配置和本机引用，运行时端口归属用 `doctor` 检查。`config restore --dry-run` 预览恢复上次修改，去掉 `--dry-run` 后执行。备份或配置被另行更改时先核对差异。修改和恢复都不会自动重启，重启后还要检查环境变量和面板设置是否覆盖配置。

### 升级与回退

重启和版本切换会比较停机前后应保活的实例、守护进程与游戏进程代次。即使节点已经连上面板，原实例缺失或换代时仍会报告部分完成，暂停后续组件。请查看 `jmctl status` 或 `jmctl doctor`，逐个核对实例和日志。若中断时服务随系统启动，先重新预览，按当次影响确认停机。程序回退不回退数据库和存档。

面板停机命令失去应答时，先检查服务状态。若原代仍在运行，请等待系统服务管理器完成操作。工具提示需确认时，执行 `jmctl rollback --dir DIR --dry-run` 查看当前计划，核实系统不再有待执行的停机请求，再按提示使用 `--expected-plan`。不要反复发送停止命令。

建议先留好[数据快照](#备份与恢复)，另行备份外部数据库和存档。以升级整套本机部署为例，先执行前两条，核对版本、来源、影响和备份条件，再执行第三条。

```text
jmctl check-update --dir DIR
jmctl upgrade --dir DIR --dry-run
jmctl upgrade --dir DIR
```

- `update` 是 `upgrade` 的别名。轻量版默认查最新正式版，可加 `--version VERSION` 锁定版本，或加 `--source SOURCE` 读取已解压制品目录。full 单文件使用内嵌版本。检查和执行时使用相同来源。
- 只升级一个组件用 `jmctl upgrade cp --dry-run` 或 `jmctl upgrade worker --name default --dry-run`。去掉 `--dry-run` 执行。脚本可用 `--expected-plan` 复核预览的计划指纹，另用 `--accept-impact` 确认每个受影响节点。
- 整套升级依次处理面板、各节点、根工具。中途失败先核对已完成的组件和当前版本，再按提示续办。原本停止的组件保持停止。
- `jmctl rollback --dry-run` 预览切回上一个程序版本，也可指定 `cp` 或 `worker --name default`。核对后去掉 `--dry-run`，无需制品参数。**程序回退不撤销数据库迁移，也不恢复配置。** 如新版已迁移数据，先确认旧版可读。

### 备份与恢复

先停止这套部署的受管服务，确认无未决注册。按上文预览并确认停机。快照包含受管配置、标准 SQLite 库及其附属文件、面板密钥、导入后由本机保管的 TLS 文件、节点身份和绑定。已解除托管的组件不再参与新快照。请在本机私有存放，保留原路径及登记记录。游戏存档、外部数据库、外部 TLS 文件和一次性注册凭据不在快照内。

若恢复中断，请保持停机，使用原快照再次执行 `jmctl restore --dir DIR --from SNAPSHOT --yes`。完成前受管服务不能启动，其他修改也会被拒绝。不要手动删除恢复记录。

```text
jmctl backup --dir DIR
jmctl backup list --dir DIR
jmctl restore --dir DIR --from SNAPSHOT
```

可用 `jmctl backup --dir DIR --output SNAPSHOT` 指定新的私有快照目录，父目录须已存在。默认快照及登记记录保存在安装根的 `.jmctl/backups` 下。`SNAPSHOT` 换成登记的快照目录。`restore` 默认只校验和预览。确认同一部署、相同组件和版本后，加 `--yes` 执行。工具先保存恢复前的快照，再覆盖和复核，服务保持停止。核对配置与身份后再启动。

空主库或只有 WAL、SHM、回滚日志的文件集不能作为恢复来源。恢复前单独留存的受损文件只供排查。已停机的登记服务即使丢失配置，也可从同一部署已登记且验证通过的快照补回。目标必须在本地磁盘，空间不足时先释放空间，再用原快照续办。

### 导入旧部署

旧部署默认只读。支持单面板、单节点或分别使用独立数据目录的一组面板和节点。面板使用旧目录内的 SQLite 和原会话密钥，节点需要已保存身份和原面板地址。新旧目录须互相独立，新目录为空。省略 `--destination` 时在旧路径后加 `-managed`。

1. 用 `jmctl import --dir OLD --destination NEW` 预览，核对组件、数据、版本和阻塞原因。轻量版离线导入时加 `--source SOURCE`。特别核对 SQLite 路径。旧面板未指定 DSN 时使用工作目录的 `data/jianmanager.db`，单独改变数据根不会改变这个默认值。核对原 `service.env` 以外的环境覆盖，目录导入无法推断服务管理器另行注入的值。
2. 备份原部署，停用旧服务、自启任务和脚本，确认相关进程与实例均已退出，再次预览。
3. 确认后执行 `jmctl import --dir OLD --destination NEW --yes --apply`，保留预览所用的来源参数。这里的 `--apply` 只注册手动启动的服务。省略它时需另行注册。
4. 核对新目录中的私有备份及 `jmctl status --dir NEW`，再启动并验证账号、身份和连接。旧工作目录保留防重复导入标记。失败时按回执核对两边服务，切勿同时运行新旧两套。

导入时会按面板的配置解析规则核对数据库。大小写冲突的重复键、指向节点复制范围内的面板数据库均会阻止发布。发布中断后，保留两边目录及标记，按原目录、目标和制品来源重新运行导入预览。核对后再加 `--yes` 续办。

## 本机应急 jmctl

只能在有管理权限的 Worker 机器上操作。先确认当前用户、数据根和目标进程。普通面板故障不意味着游戏进程已退出，避免重复拉起。

```bash
jmctl --version
jmctl server status
jmctl list
```

使用非默认位置时给命令加 `--data-dir` 和节点实际数据目录。确认列出的 UUID 前缀唯一后，按 [部署指南](../DEPLOY.md) 第 13 节进入紧急终端。注意该终端的中断键具有停服语义。恢复面板与 Worker 后核对心跳、进程状态和玩家连接。
