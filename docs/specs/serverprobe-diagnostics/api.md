# ServerProbe 实例深诊 API（FR-582）

会话端点以 `/api/v1/instances/:id/probe/diagnostics` 为根；不改变外部 Agent 的接口或授权。身份、`instance.read`、`monitor.read`、当前用户组对实例的可见范围均为必需。玩家类另需 `player.read`，日志与取证类另需 `log.read`。目录只给出当前会话获准且当前探针支持的类别，不信任探针声明授予权限。不接收任意工具名、业务域、命令或 JSON-RPC。

## 响应与限制

```ts
type Response<T> = {
  available: boolean
  reasonCode: '' | 'INSTANCE_STOPPED' | 'PROBE_NOT_DEPLOYED' | 'PROBE_DISCONNECTED' | 'UNSUPPORTED_TOOL' | 'TIMEOUT' | 'UPSTREAM_ERROR' | 'UNAVAILABLE'
  data: T | null
  collectedAt: string
  truncated: boolean
}
type Directory = { categories: ('threads' | 'player' | 'logs' | 'evidence')[] }
type ThreadPage = { threads: { id: number; name: string; state: string; cpuTimeNanos: number | null; stack: string[] }[] }
type Player = { online: boolean; ping: number | null; health: number | null; foodLevel: number | null; xpLevel: number | null; gameMode: string; inventoryCount: number | null }
type LogPage = { lines: { lineNumber: number | null; offset: number | null; text: string }[]; nextOffset: number | null; lineNumbersExact: boolean }
type Evidence = { records: { capturedAtMs: number; direction: 'INGRESS' | 'EGRESS'; packetType: string; length: number }[]; hasNextPage: boolean }
```

HTTP 200：成功使用 `available=true`，无匹配返回空集合；探针离线、实例未运行、超时、服务不支持、结果不合法时 `available=false`、固定原因码、`data=null`，不回显底层错误。采集时刻为 UTC RFC3339。请求和返回不缓存，所有列表查询 `limit` 默认 50，范围 1–200，输入 JSON 上限 4 KiB，投影后总响应不超过 256 KiB。线程、日志和取证行均显式限长，触及上限显示截断。只记录类别、实例、操作者、结果码、耗时和截断标志，禁止记录查询词和原文。无有效身份 401，无权限 403 `FORBIDDEN`，实例不可见 404 `NOT_FOUND`，非法编号、枚举、未知键、非法或超限输入 400 `INVALID_REQUEST`，内部故障 500 `INTERNAL_ERROR`。

单次控制面查询（含寻址、翻页与空页状态复核）共用 8 秒预算。节点对单条同步命令的回执等待不超过 5 秒，若调用剩余期限更短则取较小值。`truncated` 也表示有内容被隐藏或裁剪，不代表一定有下一页。通用限流先于会话校验，命中时返回 429 和 `Retry-After`，诊断响应仍禁止缓存。

## 目录与四类查询

- `GET` 根路径，无参数，返回 `Response<Directory>`。类别来源为本地固定只读集合与 `tools/list` 的交集。用户启动查询后取数，不后台自动申请详情。
- `POST /threads`：`{mode:'top'|'dump'|'deadlocks',limit?:number,threadId?:number}`。分别使用 `thread_top`、`thread_dump`、`thread_deadlocks`。可选正整数 `threadId` 仅限 dump，在控制面过滤再限量。返回 `Response<ThreadPage>`；每条线程最多保留 8 个类名与方法名摘要，每帧最多 100 字节；未知线程名以线程编号代替，不回传文件路径、锁名或完整原始线程栈。
- `POST /player`：`{name:string}`，非空，最长 64 字符。`player_lookup` 返回 `Response<Player>`，离线为 `online=false`。只提供状态和背包数量，不含姓名、UUID、地址、坐标、聊天、物品名和事件明细。
- `POST /logs`：`{mode:'tail'|'search',query?:string,limit?:number,offset?:number}`。`log_tail` 取末尾行，`log_search` 送 `keyword/sinceOffset/maxLines`；仅检索允许非负字节偏移且要求非空关键词，最长 256 字符。上游不支持任意时间过滤，不假装支持。返回 `Response<LogPage>`，仅保留经脱敏和限长的行摘要及定位信息，敏感行整体隐藏。尾部仅提供行号（`offset=null`），检索仅提供字节偏移（`lineNumber=null`、`lineNumbersExact=false`）。只用前进的 `nextOffset` 继续检索，不用行号代替；无可用游标时为 `null`。
- `POST /evidence`：`{sinceMs:number,untilMs:number,direction?:'INGRESS'|'EGRESS',limit?:number}`，正整数 Unix 毫秒，时间递增，跨度最多一小时。只读 `network_forensics_query` 查已有记录，返回 `Response<Evidence>`。不触发采集，不返回地址、玩家、通道、载荷、指纹或原始报文，取证服务不可用与无匹配区分。

探针每页最多 100 条，控制面按探针返回的成对游标最多取两页。任一页为空时通过只读 `network_forensics_status` 区分取证不可用和无匹配；已关闭采集但仍可查到的历史记录可正常展示。