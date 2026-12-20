package directprobe

// 区域维度随玩家移动而变化，采集和响应两端必须同时限制单个实例的单拍开销。
const (
	MaxObservedRegions    = 64
	MaxRegionWorldBytes   = 128
	MaxRegionPayloadBytes = 32 << 10
)
