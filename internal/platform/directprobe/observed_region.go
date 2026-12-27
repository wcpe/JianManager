package directprobe

import "time"

// 区域维度随玩家移动而变化，采集和响应两端必须同时限制单个实例的单拍开销。
const (
	// MaxObservedRegions 分别限制区域明细和世界汇总的条数。
	MaxObservedRegions = 64
	// MaxRegionWorldBytes 按 UTF-8 字节限制世界名，不裁切世界名以免身份碰撞。
	MaxRegionWorldBytes = 128
	// MaxRegionPayloadBytes 限制单份区域快照的传输大小。
	MaxRegionPayloadBytes = 32 << 10
	// ObservedRegionTTL 是区域来源快照的保鲜窗口，与探针默认保留窗口一致。
	ObservedRegionTTL = 60 * time.Second
)
