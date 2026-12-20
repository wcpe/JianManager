# Folia 已观测区域快照（FR-583）

## GET `/api/v1/instances/:id/metrics?observedRegions=true`

浏览器使用已登录用户身份和 `instance.read` 权限；实例须在可见范围内。无请求体。省略区域参数时沿用原指标响应，不额外下发探针查询。显式请求时在原响应上增加以下字段，不增加持久化或历史查询端点：

```ts
type Sample = {
  worldName: string
  playerCount: number | null
  entityCount: number | null
  chunkCount: number | null
  sampleCount: number | null
  tpsAvg: number | null
  tpsP95: number | null
  tpsP99: number | null
  msptAvg: number | null
  msptP95: number | null
  msptP99: number | null
}

type RegionFields = {
  observedRegionsAvailable: boolean
  observedRegionsFreshness: 'fresh' | 'stale' | 'unavailable' | 'not_folia'
  observedRegionsTruncated: boolean
  observedRegionsCollectedAtMs: number | null
  observedRegions: Array<Sample & {
    foliaRegionId: string
    regionSequence: string
    observed: true
    lastSeenMs: number | null
  }>
  observedRegionWorlds: Array<Sample & { activeRegions: number | null }>
}
```

- `fresh` 表示本拍可用（包括暂无区域的空数组）；`not_folia` 表示非 Folia；`stale` 表示采样已过期；`unavailable` 表示不能得到有效样本，例如旧 Worker、探针离线或查询超时。只有 `fresh` 置可用位。旧 CP 没有这些扩展字段时视作未知。非 Folia 和身份未知不展示区域卡片。
- 区域标识、序号为十进制字符串，仅当前进程内有效，不当作地图坐标。区域只代表采样期间观测到的活动区域。实体和区块是快照计数；MSPT 单位毫秒，TPS 单位次/秒。单区域的 P95/P99 表示最差 5%/1% 段均值的近似读数；世界分位由探针对区域均值求分位，不通过平均区域分位数推算。
- 采样时间与最后一次区域 tick 均为 Unix 毫秒。Prometheus 不提供最后 tick 时间，返回 null；缺测数值为 null，实际零值保留。每组最多 64 条，世界名最多 128 字节，区域载荷限 32 KiB，触限明确标记。不得返回中心区块坐标、个人标识或原始探针载荷。
- 沿用既有错误语义：无有效身份 401，无权限 403 `FORBIDDEN`，实例不可见 404 `NOT_FOUND`，实例编号非法 400 `INVALID_REQUEST`（区域开关只识别小写 `true`，其余值按普通请求处理），整体指标请求失败 503 `METRICS_UNAVAILABLE`。仅区域回退失败不影响其余指标。
