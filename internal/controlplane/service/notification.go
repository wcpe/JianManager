package service

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"gorm.io/gorm/clause"
	"log/slog"
	"time"

	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// ErrNotificationNotFound 站内信不存在（或不属于当前用户）。
var ErrNotificationNotFound = errors.New("站内信不存在")

// NotificationService 站内信服务。
// 投递给用户的消息（任务完成/失败等），支持列表、未读计数、标记已读。
type NotificationService struct {
	db *gorm.DB
}

// NewNotificationService 创建站内信服务。
func NewNotificationService(db *gorm.DB) *NotificationService {
	return &NotificationService{db: db}
}

// Create 投递一条站内信给 userID。taskID 可空（非任务类通知）。
func (s *NotificationService) Create(userID uint, level model.NotificationLevel, title, body, taskID string) error {
	n := &model.Notification{
		UserID: userID,
		Level:  level,
		Title:  title,
		Body:   body,
		TaskID: taskID,
	}
	tx := s.db
	if taskID != "" {
		// 升级前已投递的行没有 delivery_key，不能因为补偿任务再发一次。
		var legacy int64
		if err := s.db.Model(&model.Notification{}).Where("user_id = ? AND task_id = ? AND delivery_key IS NULL", userID, taskID).Count(&legacy).Error; err != nil || legacy > 0 {
			return err
		}
		key := fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%d/%s", userID, taskID))))
		n.DeliveryKey = &key
		tx = tx.Clauses(clause.OnConflict{DoNothing: true})
	}
	if err := tx.Create(n).Error; err != nil {
		return fmt.Errorf("创建站内信失败: %w", err)
	}
	return nil
}

// List 列出某用户的站内信（倒序）。onlyUnread 为 true 时只返回未读。limit 默认 50。
func (s *NotificationService) List(userID uint, onlyUnread bool, limit int) ([]model.Notification, error) {
	if limit <= 0 {
		limit = 50
	}
	q := s.db.Where("user_id = ?", userID)
	if onlyUnread {
		q = q.Where("read_at IS NULL")
	}
	var out []model.Notification
	if err := q.Order("created_at DESC, id DESC").Limit(limit).Find(&out).Error; err != nil {
		return nil, fmt.Errorf("查询站内信失败: %w", err)
	}
	return out, nil
}

// UnreadCount 返回某用户的未读站内信数量。
func (s *NotificationService) UnreadCount(userID uint) (int64, error) {
	var n int64
	if err := s.db.Model(&model.Notification{}).
		Where("user_id = ? AND read_at IS NULL", userID).Count(&n).Error; err != nil {
		return 0, fmt.Errorf("统计未读站内信失败: %w", err)
	}
	return n, nil
}

// MarkRead 把某用户的一条站内信标记为已读。归属不符或不存在返回 ErrNotificationNotFound。
func (s *NotificationService) MarkRead(userID, id uint) error {
	now := time.Now()
	res := s.db.Model(&model.Notification{}).
		Where("id = ? AND user_id = ? AND read_at IS NULL", id, userID).
		Update("read_at", now)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		// 可能已读（幂等成功）或不存在/越权。区分一下：存在且属于该用户 → 幂等返回 nil。
		var cnt int64
		s.db.Model(&model.Notification{}).Where("id = ? AND user_id = ?", id, userID).Count(&cnt)
		if cnt == 0 {
			return ErrNotificationNotFound
		}
	}
	return nil
}

// MarkAllRead 把某用户的所有未读站内信标记为已读，返回受影响条数。
func (s *NotificationService) MarkAllRead(userID uint) (int64, error) {
	now := time.Now()
	res := s.db.Model(&model.Notification{}).
		Where("user_id = ? AND read_at IS NULL", userID).
		Update("read_at", now)
	if res.Error != nil {
		return 0, res.Error
	}
	return res.RowsAffected, nil
}

// ReconcileTasks retries missing in-app receipts, never the original operation.
// A terminal task is the durable record. No second task or external send is issued.
func (s *NotificationService) ReconcileTasks(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		if err := s.restoreMissing(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("站内任务回执待复查")
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// 同一申请人、审批、交付任务三者都匹配，才由交付任务负责终态通知。
// 同时用于即时投递和补偿扫描，孤立执行任务仍保留自己的通知。
const deliveryOwnsNotice = `EXISTS (
 SELECT 1 FROM delivery_batches b JOIN tasks j ON j.task_id=b.task_id
 WHERE b.approval_id=tasks.approval_id AND b.created_by=tasks.created_by
 AND j.created_by=tasks.created_by AND j.kind='gitops_delivery'
 AND (tasks.state='succeeded' OR j.state=tasks.state)
)`

func (s *NotificationService) delegated(t *model.Task) bool {
	if t.Kind != model.TaskKindApprovalExecute || t.ApprovalID == 0 || !s.db.Migrator().HasTable(&model.DeliveryBatch{}) {
		return false
	}
	var n int64
	return s.db.Model(&model.Task{}).Where("id = ?", t.ID).Where(deliveryOwnsNotice).Count(&n).Error == nil && n != 0
}

func (s *NotificationService) restoreMissing(ctx context.Context) error {
	var rows []model.Task
	q := s.db.WithContext(ctx).Model(&model.Task{})
	if q.Migrator().HasTable(&model.DeliveryBatch{}) {
		q = q.Where("kind <> ? OR approval_id IS NULL OR approval_id = 0 OR NOT "+deliveryOwnsNotice, model.TaskKindApprovalExecute)
	}
	err := q.Select("id,task_id,created_by,state").
		Where("created_by > 0 AND state IN ? AND updated_at >= ?", []string{"failed", "succeeded", "canceled"}, time.Now().Add(-24*time.Hour)).
		Where("NOT EXISTS (SELECT 1 FROM notifications n WHERE n.task_id = tasks.task_id AND n.user_id = tasks.created_by)").
		Order("updated_at DESC").Limit(100).Find(&rows).Error
	if err != nil {
		return err
	}
	for _, r := range rows {
		level := map[model.TaskState]model.NotificationLevel{model.TaskStateSucceeded: model.NotificationLevelSuccess, model.TaskStateFailed: model.NotificationLevelError, model.TaskStateCanceled: model.NotificationLevelInfo}[r.State]
		if err = s.Create(r.CreatedBy, level, fmt.Sprintf("任务 #%d", r.ID), "", r.TaskID); err != nil {
			return err
		}
	}
	return nil
}
