package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// ScenarioCompleteStepID 是 mcbot 场景自然结束后补发的合成动作步骤标识。
// 它只用于控制面感知场景已收束并自动收尾运行，不写入动作失败账本。
const ScenarioCompleteStepID = "__scenario_complete__"

// botLoadRunEventRecord 是写入 bot_load_run_events 的通用事件描述。
type botLoadRunEventRecord struct {
	Type           model.BotLoadRunEventType
	OccurredAt     time.Time
	StageIndex     *int
	ActionRunID    string
	BotUUID        string
	ExecutorNodeID *uint
	StepID         string
	Payload        any
	LegacyJSON     string
}

// insertBotLoadRunEvent 追加一条运行事件。
func insertBotLoadRunEvent(db *gorm.DB, sessionID uint, runUUID string, rec botLoadRunEventRecord) error {
	payloadJSON, err := EncodeJSON(rec.Payload)
	if err != nil {
		return fmt.Errorf("序列化运行事件负载失败: %w", err)
	}
	if rec.OccurredAt.IsZero() {
		rec.OccurredAt = time.Now().UTC()
	}
	ev := &model.BotLoadRunEvent{
		StressSessionID: sessionID,
		RunUUID:         runUUID,
		Type:            rec.Type,
		OccurredAt:      rec.OccurredAt.UTC(),
		StageIndex:      rec.StageIndex,
		ExecutorNodeID:  rec.ExecutorNodeID,
		PayloadJSON:     payloadJSON,
	}
	if rec.ActionRunID != "" {
		value := rec.ActionRunID
		ev.ActionRunID = &value
	}
	if rec.BotUUID != "" {
		value := rec.BotUUID
		ev.BotUUID = &value
	}
	if rec.StepID != "" {
		value := rec.StepID
		ev.StepID = &value
	}
	if strings.TrimSpace(rec.LegacyJSON) != "" {
		value := rec.LegacyJSON
		ev.LegacyJSON = &value
	}
	if err := db.Create(ev).Error; err != nil {
		return fmt.Errorf("写入运行事件失败: %w", err)
	}
	return nil
}

// persistReportReadyRunEvent 按会话幂等写入 report-ready 事件。
func persistReportReadyRunEvent(ctx context.Context, db *gorm.DB, sessionID uint) error {
	if db == nil {
		return nil
	}
	var sess model.BotStressSession
	if err := db.WithContext(ctx).Select("id", "uuid").First(&sess, sessionID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrBotStressSessionNotFound
		}
		return fmt.Errorf("查询会话失败: %w", err)
	}
	var count int64
	if err := db.WithContext(ctx).Model(&model.BotLoadRunEvent{}).
		Where("stress_session_id = ? AND type = ?", sessionID, model.BotLoadRunEventReportReady).
		Count(&count).Error; err != nil {
		return fmt.Errorf("查询 report-ready 事件失败: %w", err)
	}
	if count > 0 {
		return nil
	}
	return insertBotLoadRunEvent(db.WithContext(ctx), sessionID, sess.UUID, botLoadRunEventRecord{
		Type:       model.BotLoadRunEventReportReady,
		OccurredAt: time.Now().UTC(),
		Payload:    map[string]any{"reportReady": true, "formats": []string{"json", "csv"}},
	})
}

// decodeVerdictReasons 解析会话保存的稳定判定理由。
func decodeVerdictReasons(raw string) []BotLoadVerdictReason {
	if strings.TrimSpace(raw) == "" {
		return []BotLoadVerdictReason{}
	}
	var reasons []BotLoadVerdictReason
	if err := json.Unmarshal([]byte(raw), &reasons); err != nil || reasons == nil {
		return []BotLoadVerdictReason{}
	}
	return reasons
}

// encodeVerdictReasons 返回可安全序列化的理由数组（nil 视为空数组）。
func encodeVerdictReasons(reasons []BotLoadVerdictReason) []BotLoadVerdictReason {
	if reasons == nil {
		return []BotLoadVerdictReason{}
	}
	return reasons
}
