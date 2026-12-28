# 反向代理与节点连接

下面用 `panel.example.com` 表示浏览器访问的站点，`grpc.example.com` 表示节点访问的面板 gRPC 地址。把示例域名、证书和路径换成部署值。两者可以解析到同一台主机。文档站域名不参与面板通信。

## 按连接方向检查

| 谁发起 | 目的地 | 如何确认 |
|---|---|---|
| 浏览器 | 面板的 HTTPS 入口，反代到 HTTP 8080 | 能登录、刷新深层页面并打开终端 |
| Worker 安装程序 | 面板提供的脚本和二进制地址，或指定镜像 | 在目标机器上能解析主机且证书有效 |
| Worker | 面板 gRPC 9100 | 节点在线、隧道可用，能读取实例目录 |
| 本机探针、终端桥 | Worker 本地 9102 | 实例终端和探针数据分别可用 |
| 玩家或游戏代理 | 对应的游戏入口及后端端口 | 能进入预期服务器并看到正确世界 |

反向隧道由 Worker 主动建立，防火墙仅需允许它访问指定管理端点。不要为了修复终端而把 9102 暴露到公网。只有游戏端口需要按玩家访问方式另行开放。

## 面板反向代理

将面板站点的根路径转发到面板 HTTP 服务，保留请求路径、查询串和 `Host`，由可信代理设置 `X-Forwarded-Proto`。允许 WebSocket 升级并为长连接设置合适的空闲超时。文件上传还要核对代理的请求体大小限制。浏览器能登录但终端反复断开时，先查 `/ws/terminal` 的升级与超时。

在 `control-plane.yml` 的现有配置块内合并以下字段。此处假设 HTTPS 代理与面板同机，Worker 直连独立的 gRPC 端口。普通 HTTP 反代不会自动转发 9100。

```yaml
server:
  host: 127.0.0.1
  port: 8080
oauth:
  issuer_url: https://panel.example.com
enroll:
  script_base_url: https://panel.example.com
  advertise_grpc: grpc.example.com:9100
grpc:
  port: 9100
  tls:
    enabled: true
    cert_file: /etc/jianmanager/grpc-chain.pem
    key_file: /etc/jianmanager/grpc-key.pem
```

`issuer_url` 是稳定的外部基址，不带尾斜杠。修改后重新生成节点安装命令，核对下载地址和 gRPC 地址。若代理与面板不在同一网络命名空间，请选代理确实可达的监听地址。Compose 默认映射两个端口，先限制管理入口的可访问范围。

## Worker 校验证书

面板读取证书链和私钥。Worker 只需用信任的根证书校验服务端。以下为 `worker.yml` 中的对应字段。

```yaml
control_plane: grpc.example.com:9100
grpc:
  tls:
    enabled: true
    ca_file: /etc/jianmanager/root-ca.pem
    server_name: grpc.example.com
```

- 使用系统已信任的证书时可省略 `ca_file`。显式提供 PEM 文件时会用它替换系统根集合。`server_name` 应与证书中的名称匹配，不能带协议或端口。
- 首次接入可先写好上面的配置，再按 [安装步骤](installation.md) 传入注册凭据。删除示例中的回环地址覆盖，或将 `JIANMANAGER_CONTROL_PLANE_GRPC` 改为相同的目标。旧服务环境中的变量也可能覆盖文件。
- 从明文切到 TLS 时，安排维护窗口，同时准备好两端，先重启面板再逐台核对 Worker。证书错误时检查文件可读性、信任链、主机名和时间。勿以关闭校验作为恢复手段。

## 节点在线但操作失败

先在「节点」查看隧道，再试一次只读文件列表。如果只有存储验证或世界备份失败，核对操作要求的可信传输条件。回环、TLS 和面板显式授权的私网段各有适用范围。容器中的 `control-plane:9100` 并非回环地址。不要把所有内网都设为可信。

终端或探针返回 401 时按 [部署指南](../DEPLOY.md) 第 6 节检查专用 WS 令牌密钥下发与节点身份。浏览器登录失败时单独检查面板会话和外部基址。
