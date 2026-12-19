# ServerProbe 深诊浏览器 API 契约

## 统一响应

所有成功 HTTP 响应均返回：

```json
{
  "available": true,
  "reasonCode": "",
  "data": {},
  "collectedAt": "2026-12-20T00:00:00Z",
  "truncated": false
}
```

`available=false` 时 `data` 为空对象或空数组，`reasonCode` 使用固定值：`INSTANCE_STOPPED`、`PROBE_NOT_DEPLOYED`、`PROBE_DISCONNECTED`、`UNSUPPORTED_TOOL`、`TIMEOUT`、`UPSTREAM_ERROR`。不可用仍返回 HTTP 200，便于页面渲染降级。空查询结果是 `available=true` 的空集合。

## 权限与范围

所有端点要求登录、人类权限 `instance.read` 和实例可访问性；线程/取证要求 `monitor.read`，玩家要求 `player.read`，日志要求 `log.read`。越权实例返回 404，缺权限返回 403。浏览器不得提交任意 `tool`、原始 JSON-RPC、命令或未定义参数。

## 端点

### GET `/api/v1/instances/:id/probe/diagnostics`

列出当前实例可用的固定诊断类别、探针连接状态和降级原因。

响应 `data`：

```json
{
  "connected": true,
  "categories": ["threads", "players", "logs", "evidence"],
  "limits": { "maxRows": 200, "maxBytes": 262144, "timeoutMs": 5000 }
}
```

### POST `/api/v1/instances/:id/probe/diagnostics/threads`

请求：

```json
{ "mode": "top|dump|deadlocks", "limit": 100 }
```

`limit` 范围 1–200；响应只保留受控线程名称、状态、CPU/阻塞摘要和有界栈文本，默认按 256 KiB 总字节截断。

### POST `/api/v1/instances/:id/probe/diagnostics/player`

请求：

```json
{ "name": "玩家名" }
```

玩家名称最大 64 个字符；响应只返回当前诊断契约允许的最小位置、血量、背包摘要和区块摘要，不返回 IP、聊天历史或未脱敏 UUID。

### POST `/api/v1/instances/:id/probe/diagnostics/logs`

请求：

```json
{ "query": "关键词", "from": "2026-12-20T00:00:00Z", "to": "2026-12-20T00:05:00Z", "limit": 100 }
```

查询词最大 256 个字符，窗口最大 1 小时，结果最多 200 行/256 KiB；正文按统一日志脱敏器处理。

### POST `/api/v1/instances/:id/probe/diagnostics/evidence`

请求使用当前 ServerProbe 取证工具冻结的结构化字段，禁止任意原始工具参数。若当前探针版本没有该类别，返回 `available=false` + `UNSUPPORTED_TOOL`。

## 错误

- `400 INVALID_REQUEST`：结构、枚举、长度、时间窗口或数量上限非法。
- `403 FORBIDDEN`：缺少类别权限。
- `404 NOT_FOUND`：实例不存在或对当前用户不可见。
- `500 INTERNAL_ERROR`：CP 内部故障；不得将上游正文直接回给浏览器。
