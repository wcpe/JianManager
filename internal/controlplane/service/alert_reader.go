package service

import (
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"maps"
	"slices"
	"time"
)

// Scope before counting, paginating or changing read/acknowledgement state.
// Internal maintenance callers omit access. HTTP handlers always supply it.
func scopedAlerts(db *gorm.DB, access ...*UserAccess) *gorm.DB {
	q := db.Model(&model.AlertEvent{})
	if len(access) == 0 {
		return q
	}
	a := access[0]
	if a == nil || a.UserID == 0 || !(a.Can("alert.read") || a.Can("alert.manage")) {
		return q.Where("1=0")
	}
	ids, limited, err := NewAuthzService(db).AccessibleInstanceIDs(a)
	if err != nil {
		q.AddError(err)
		return q
	}
	if !limited {
		return q
	}
	// Match the metric evaluator. Baseline and saturation use the explicit
	// dimension, even if a rule's default target type differs.
	const dimension = `(SELECT CASE WHEN alert_events.trigger_type IN ('baseline','saturation')
 AND r.scope IN ('node','instance') THEN r.scope ELSE r.target_type END
 FROM alert_rules r WHERE r.id=alert_events.rule_id AND r.deleted_at IS NULL)`
	const instance = "(" + dimension + "='instance' AND target_id IN ?)"
	const node = dimension + "='node'"
	if !a.Can("node.read") || a.TokenScopedInstanceIDs != nil {
		return q.Where(instance, ids)
	}
	if a.TokenScopedNodeIDs == nil {
		return q.Where(instance+" OR "+node, ids)
	}
	return q.Where(instance+" OR ("+node+" AND target_id IN ?)", ids, slices.Collect(maps.Keys(a.TokenScopedNodeIDs)))
}

// Legacy global reads are a migration baseline. All new reads are personal.
func unseenAlerts(q *gorm.DB, user uint) *gorm.DB {
	return q.Where("read = ? AND (acknowledged_by IS NULL OR acknowledged_by <> ?) AND NOT EXISTS (SELECT 1 FROM alert_readers ar WHERE ar.event_id = alert_events.id AND ar.user_id = ? AND (alert_events.last_fired_at IS NULL OR ar.read_at >= alert_events.last_fired_at) AND (alert_events.resolved_at IS NULL OR ar.read_at >= alert_events.resolved_at))", false, user, user)
}
func (s *AlertService) UnreadFor(user uint, access ...*UserAccess) (int64, error) {
	var count int64
	err := unseenAlerts(scopedAlerts(s.db, access...), user).Count(&count).Error
	return count, err
}
func (s *AlertService) applyAlertReads(user uint, events []model.AlertEvent) error {
	if user == 0 || len(events) == 0 {
		return nil
	}
	ids := make([]uint, len(events))
	for i := range events {
		ids[i] = events[i].ID
	}
	var seen []model.AlertReader
	if err := s.db.Model(&model.AlertReader{}).Where("user_id = ? AND event_id IN ?", user, ids).Find(&seen).Error; err != nil {
		return err
	}
	set := map[uint]time.Time{}
	for _, row := range seen {
		set[row.EventID] = row.ReadAt
	}
	for i := range events {
		e := &events[i]
		at, ok := set[e.ID]
		current := ok && (e.LastFiredAt == nil || !e.LastFiredAt.After(at)) && (e.ResolvedAt == nil || !e.ResolvedAt.After(at))
		e.Read = e.Read || current || (e.AcknowledgedBy != nil && *e.AcknowledgedBy == user)
	}
	return nil
}
func (s *AlertService) MarkReadFor(user, eventID uint, access ...*UserAccess) error {
	if user == 0 {
		return ErrNotificationNotFound
	}
	q := scopedAlerts(s.db, access...).Select("id")
	if eventID != 0 {
		q = q.Where("id = ?", eventID)
	} else {
		q = unseenAlerts(q, user)
	}
	var events []model.AlertEvent
	result := q.FindInBatches(&events, 200, func(tx *gorm.DB, _ int) error {
		rows := make([]model.AlertReader, 0, len(events))
		for _, e := range events {
			rows = append(rows, model.AlertReader{UserID: user, EventID: e.ID, ReadAt: time.Now()})
		}
		return tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "user_id"}, {Name: "event_id"}}, DoUpdates: clause.AssignmentColumns([]string{"read_at"})}).Create(&rows).Error
	})
	if result.Error != nil {
		return result.Error
	}
	if eventID != 0 && result.RowsAffected == 0 {
		return ErrNotificationNotFound
	}
	return nil
}
