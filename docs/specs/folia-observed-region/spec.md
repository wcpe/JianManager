# 功能规格：Folia observed-region 实例展示

> 状态：已交付（未发布） · 关联 PRD：FR-583 · [接口契约](api.md)

## 1. 背景与目标

ServerProbe 当前已经提供 Folia 已观测 region 的真实快照，但 JianManager 只消费世界级指标。FR-583 将 region 的真实 TPS/MSPT、玩家、实体和已加载区块接入 Worker、gRPC、CP 实时 API 和实例详情页，且不把已观测 region 伪装成全局服务器负载。

## 2. 需求（要什么）

- 消费 ServerProbe 的 `ObservedRegionMetrics` 和 `ObservedRegionWorldMetrics`：世界、进程内的区域标识与序号、玩家/实体/区块/样本数、TPS/MSPT 均值与近似分位、最后观测时间。中心区块坐标不发给控制面或浏览器。
- 只展示采样窗口内有真实 tick/玩家观测的 region；region 合并/拆分由 `regionSequence` 区分，过期由 `folia.observed-region-expire-seconds`（默认 60 秒）表达。
- 非 Folia 实例、探针未部署、探针断连、region 过期、字段缺测分别呈现不同状态；不得把缺测写成 0。
- 对 region 数量、名称/label 长度和总载荷设置硬上限，防止心跳、桥帧和时序库高基数放大。
- 范围外：修改 ServerProbe 上游采集逻辑（当前 FR-49 已实现）；把 region 明细纳入平台级默认聚合；记录玩家身份、坐标或原始探针 JSON。

## 3. 设计（怎么做）

- Worker 解析 Prometheus 的 `serverprobe_folia_observed_region_*` 与 `serverprobe_folia_observed_world_*`。`tps` 和 `mspt_seconds` 以 `quantile` 区分读数，后者由秒换算为毫秒。上游托管快照暂不包含区域时，仅在监控页显式请求时通过既有桥读取固定的 `server_status`，从 `result.content` 中提取 `latestMetricSnapshot.server`，此处 MSPT 已是毫秒。不要额外开启监听或在心跳中发起诊断。
- `proto/worker.proto` 增加独立 `ObservedRegionMetric`，不复用 `WorldMetric`；通过仓库标准 proto 生成流程更新 pb。
- CP 实时实例指标响应增加 `observedRegions` 与 freshness/availability 语义。首版不落独立 region 历史时序，避免在字段契约未稳定前引入高基数持久化；若验收明确需要历史，另立 region 维度与 TTL 设计。
- 前端新增独立 `ObservedRegionPanel` 受控视图，通过 metrics 接线展示表格和共享 `TimeSeriesChart`；非 Folia capability 完全不渲染区域区块，Folia 但无数据渲染明确缺测/不可用。

## 4. 任务拆分

- [x] 对照上游区域模型、导出器和托管快照核实字段、单位和过期契约。
- [x] 扩展 Worker parser、typed snapshot、heartbeat 和 proto 生成物。
- [x] 扩展 CP 实时指标 DTO、路由和 scope/上限测试。
- [x] 新增前端类型、取数接线、区域面板、i18n 和 DOM 测试。
- [x] 完成真实 Folia + ServerProbe 与非 Folia 对照验收。
- [x] 文档同步：PRD 状态、API、时序旧 RCON 口径、CHANGELOG 和本规格验收记录。

## 5. 验收标准

- Worker parser 覆盖多 region、非法/重复 labels、region sequence、过期、缺字段、上限、探针断连和老探针兼容。
- gRPC/CP round-trip 覆盖真实字段、非 Folia 不返回伪 region、instance.read 越权 403、过期/断点和载荷上限。
- 前端 DOM 覆盖 Folia 数据、非 Folia 隐藏、不可用/过期状态、长名称、中英文、暗亮、窄屏和图表 tooltip/crosshair 缺测语义。
- 真机使用隔离 CP + Worker + SQLite、非 mock Vite、真实 Folia + ServerProbe：至少两个 region 产生真实不同样本，验证采集、断连恢复、过期、重启恢复；使用真实 Paper/非 Folia 验证区域区块完全不显示。
- 验收不得提交玩家名/UUID、坐标、密码、token、原始线程/命令或原始探针 payload。

## 6. 真机验收记录

- 隔离 Control Plane、Worker、SQLite、真实托管探针与无模拟的 Chromium。仅将实验用进程监听地址限制在回环，未改动测量、路由或权限。Folia 的两个活动区域来自两个世界，窗口过期后列表清空；测试玩家重登、服务重启并恢复托管桥后均恢复为两个区域。Paper 对照返回非 Folia，不显示面板。
- 浏览器覆盖中英文、亮暗色与四档视口；实测详情对连续采样绘制趋势。缺测、旧版本、部分失败、重组晚到、权限及名称和负载上限另有自动化回归。区域明细每组最多 64 条，每实例快照 32 KiB；同一节点心跳中的区域附加量合计最多 256 KiB。
- 仅对区域观测负责；不证明探针包含全部区域，不对区域数据做长期存储。

## 7. 边界

- 上游契约以 ServerProbe 的已观测区域模型、指标导出器与托管桥源码为准，不把全局或世界指标当作分区明细。
- Region 是动态高基数维度；首版选择实时快照而非持久化历史，后续若要趋势必须单独设计 TTL、唯一键和存储上限。
- 仅针对实时快照，旧客户端不传参数时不增加查询。不以区域的 TPS/MSPT 回填全服；全局 tick 健康不代表各区域均未过载。
