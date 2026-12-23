package service

import (
	"context"
	"encoding/json"
	"fmt"

	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

type botLoadBarrierCountScope struct {
	stageIndex int
	cohortKey  string
	barrierKey string
	round      int64
}

type botLoadBarrierCountPayload struct {
	StageIndex int    `json:"stageIndex"`
	CohortKey  string `json:"cohortKey"`
	BarrierKey string `json:"barrierKey"`
	Round      int64  `json:"round"`
	Expected   int    `json:"expected"`
	Arrived    int    `json:"arrived"`
	Released   int    `json:"released"`
	TimedOut   int    `json:"timedOut"`
}

// loadBotLoadBarrierCounts 从 append-only barrier 事件按 scope 恢复当前聚合计数。
func loadBotLoadBarrierCounts(ctx context.Context, db *gorm.DB, sessionID uint) (map[string]int64, error) {
	counts := map[string]int64{
		"waiting": 0, "arrived": 0, "released": 0, "timedOut": 0,
	}
	if db == nil {
		return counts, nil
	}
	var rows []model.BotLoadRunEvent
	if err := db.WithContext(ctx).
		Select("payload_json", "stage_index", "step_id").
		Where("stress_session_id = ? AND type = ?", sessionID, model.BotLoadRunEventBarrier).
		Order("id ASC").
		Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("查询运行屏障事件失败: %w", err)
	}
	type scopeCounts struct {
		expected int64
		arrived  int64
		released int64
		timedOut int64
	}
	byScope := make(map[botLoadBarrierCountScope]*scopeCounts)
	for _, row := range rows {
		var payload botLoadBarrierCountPayload
		if json.Unmarshal([]byte(row.PayloadJSON), &payload) != nil {
			continue
		}
		stageIndex := payload.StageIndex
		if row.StageIndex != nil {
			stageIndex = *row.StageIndex
		}
		barrierKey := payload.BarrierKey
		if barrierKey == "" && row.StepID != nil {
			barrierKey = *row.StepID
		}
		if barrierKey == "" {
			barrierKey = "barrier"
		}
		round := payload.Round
		if round <= 0 {
			round = 1
		}
		scope := botLoadBarrierCountScope{
			stageIndex: stageIndex,
			cohortKey:  payload.CohortKey,
			barrierKey: barrierKey,
			round:      round,
		}
		current := byScope[scope]
		if current == nil {
			current = &scopeCounts{}
			byScope[scope] = current
		}
		if int64(payload.Expected) > current.expected {
			current.expected = int64(payload.Expected)
		}
		if int64(payload.Arrived) > current.arrived {
			current.arrived = int64(payload.Arrived)
		}
		if int64(payload.Released) > current.released {
			current.released = int64(payload.Released)
		}
		if int64(payload.TimedOut) > current.timedOut {
			current.timedOut = int64(payload.TimedOut)
		}
	}
	for _, scope := range byScope {
		counts["arrived"] += scope.arrived
		counts["released"] += scope.released
		counts["timedOut"] += scope.timedOut
		if waiting := scope.expected - scope.arrived; waiting > 0 {
			counts["waiting"] += waiting
		}
	}
	return counts, nil
}
