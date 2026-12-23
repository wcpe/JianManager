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

// BotLoadActionFilter 是压测动作账本的查询过滤。
type BotLoadActionFilter struct {
	BotUUID  string
	StepID   string
	Status   string
	Page     int
	PageSize int
}

// BotLoadActionView 是动作账本单行投影。
// Result 保留 Worker 回执原文（仅透传合法 JSON），便于外部断言探针事件与负载。
type BotLoadActionView struct {
	ID               uint            `json:"id"`
	BotUUID          string          `json:"botUuid"`
	BotName          string          `json:"botName"`
	CohortKey        string          `json:"cohortKey"`
	StepID           string          `json:"stepId"`
	ActionRunID      string          `json:"actionRunId"`
	Attempt          int             `json:"attempt"`
	Status           string          `json:"status"`
	ErrorCode        string          `json:"errorCode,omitempty"`
	Message          string          `json:"message,omitempty"`
	DurationMS       int64           `json:"durationMs"`
	CorrelationToken string          `json:"correlationToken,omitempty"`
	StartedAt        time.Time       `json:"startedAt"`
	EndedAt          *time.Time      `json:"endedAt,omitempty"`
	Result           json.RawMessage `json:"result,omitempty"`
	UpdatedAt        time.Time       `json:"updatedAt"`
}

// BotLoadActionListResult 是动作账本分页结果。
type BotLoadActionListResult struct {
	Items    []BotLoadActionView `json:"items"`
	Total    int64               `json:"total"`
	Page     int                 `json:"page"`
	PageSize int                 `json:"pageSize"`
}

// actionLedgerRow 是联表扫描行；列名与 Select 别名一一对应。
type actionLedgerRow struct {
	ID               uint
	BotUUID          string
	BotName          string
	CohortKey        string
	StepID           string
	ActionRunID      string
	Attempt          int
	Status           string
	ErrorCode        string
	Message          string
	DurationMS       int64
	CorrelationToken string
	StartedAt        time.Time
	EndedAt          *time.Time
	ResultJSON       string
	UpdatedAt        time.Time
}

// ListActions 分页查询会话的动作账本。
// 先校验会话存在（与其它投影端点一致，未知会话返回 404 而非空列表），
// 过滤条件全部下推 SQL，Total 是真实命中数。
func (s *ActionResultService) ListActions(ctx context.Context, sessionID uint, filter BotLoadActionFilter) (*BotLoadActionListResult, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("动作账本服务未初始化")
	}
	if sessionID == 0 {
		return nil, ErrBotStressSessionNotFound
	}
	var session model.BotStressSession
	if err := s.db.WithContext(ctx).Select("id").First(&session, sessionID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrBotStressSessionNotFound
		}
		return nil, fmt.Errorf("查询压测会话失败: %w", err)
	}

	page, pageSize := normalizeProjectionPage(filter.Page, filter.PageSize)
	base := s.db.WithContext(ctx).Table("bot_load_action_results AS action_results").
		Joins("JOIN bots ON bots.id = action_results.bot_id").
		Where("action_results.stress_session_id = ?", sessionID)
	if botUUID := strings.TrimSpace(filter.BotUUID); botUUID != "" {
		base = base.Where("bots.uuid = ?", botUUID)
	}
	if stepID := strings.TrimSpace(filter.StepID); stepID != "" {
		base = base.Where("action_results.step_id = ?", stepID)
	}
	if status := strings.TrimSpace(filter.Status); status != "" {
		base = base.Where("action_results.status = ?", status)
	}

	var total int64
	if err := base.Count(&total).Error; err != nil {
		return nil, fmt.Errorf("统计动作账本失败: %w", err)
	}
	rows := make([]actionLedgerRow, 0, pageSize)
	if err := base.Select(`action_results.id, bots.uuid AS bot_uuid, bots.name AS bot_name,
			action_results.cohort_key, action_results.step_id, action_results.action_run_id,
			action_results.attempt, action_results.status, action_results.error_code,
			action_results.message, action_results.duration_ms, action_results.correlation_token,
			action_results.started_at, action_results.ended_at, action_results.result_json,
			action_results.updated_at`).
		Order("action_results.id DESC").
		Offset((page - 1) * pageSize).
		Limit(pageSize).
		Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("查询动作账本失败: %w", err)
	}

	items := make([]BotLoadActionView, 0, len(rows))
	for _, row := range rows {
		view := BotLoadActionView{
			ID: row.ID, BotUUID: row.BotUUID, BotName: row.BotName, CohortKey: row.CohortKey,
			StepID: row.StepID, ActionRunID: row.ActionRunID, Attempt: row.Attempt,
			Status: row.Status, ErrorCode: row.ErrorCode, Message: row.Message,
			DurationMS: row.DurationMS, CorrelationToken: row.CorrelationToken,
			StartedAt: row.StartedAt, EndedAt: row.EndedAt, UpdatedAt: row.UpdatedAt,
		}
		if strings.TrimSpace(row.ResultJSON) != "" && json.Valid([]byte(row.ResultJSON)) {
			view.Result = json.RawMessage(row.ResultJSON)
		}
		items = append(items, view)
	}
	return &BotLoadActionListResult{Items: items, Total: total, Page: page, PageSize: pageSize}, nil
}
