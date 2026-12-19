# Folia observed-region API 契约

## `GET /api/v1/instances/:id/metrics` 增量字段

保留现有实例指标字段，增加：

```json
{
  "observedRegionsAvailable": true,
  "observedRegionsFreshness": "fresh|stale|unavailable|not_folia",
  "observedRegions": [
    {
      "worldName": "world",
      "foliaRegionId": 12,
      "regionSequence": 4,
      "observed": true,
      "centerChunkX": 10,
      "centerChunkZ": -4,
      "playerCount": 1,
      "entityCount": 23,
      "chunkCount": 49,
      "sampleCount": 120,
      "tpsAvg": 19.8,
      "tpsP95": 18.4,
      "tpsP99": 17.9,
      "msptAvg": 12.5,
      "msptP95": 18.0,
      "msptP99": 22.0,
      "lastSeenMs": 1766188800000
    }
  ]
}
```

- `not_folia`：`observedRegionsAvailable=false`，`observedRegions=[]`。
- `unavailable`：探针未部署/断连；不返回伪 0。
- `stale`：最近样本超过 TTL；保留必要的最后快照时必须标 stale，不得标 fresh。
- region 数量、字符串长度和响应总字节由服务端硬限制；超限截断时返回 `observedRegionsTruncated=true`。
- 权限复用 `instance.read`；不可见实例返回 404，缺权限返回 403。

## 历史曲线

FR-583 首版不新增 region 历史曲线端点。若后续要求历史趋势，必须新增独立 `region` 维度或专用端点，不能把 region 值塞入 `world` 字段；届时另行更新此契约和数据库唯一索引。
