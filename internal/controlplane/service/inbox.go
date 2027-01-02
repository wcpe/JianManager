package service

import (
	"context"
	"crypto/sha256"
	"fmt"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Inbox entries are derived from current source states. Read and archive never
// decide a ticket, acknowledge an incident or restart an interrupted operation.
type InboxItem struct {
	RuntimePlatform string      `json:"runtimePlatform,omitempty"`
	MOTDVerified    bool        `json:"motdVerified,omitempty"`
	RuntimePlugin   string      `json:"runtimePlugin,omitempty"`
	RuntimeVersion  string      `json:"runtimeVersion,omitempty"`
	MaxPlayers      int         `json:"observedMax,omitempty"`
	Key             string      `json:"key"`
	Kind            string      `json:"kind"`
	Label           string      `json:"label"`
	State           string      `json:"state"`
	Priority        int         `json:"priority"`
	Environment     string      `json:"environment,omitempty"`
	Targets         []uint      `json:"targets,omitempty"`
	At              time.Time   `json:"at"`
	Started         time.Time   `json:"started"`
	Expires         *time.Time  `json:"expires,omitempty"`
	Href            string      `json:"href"`
	Running         bool        `json:"running"`
	Mine            bool        `json:"mine"`
	Progress        *int        `json:"progress,omitempty"`
	Count           int         `json:"count,omitempty"`
	Read            bool        `json:"read"`
	Archived        bool        `json:"archived"`
	Muted           bool        `json:"muted"`
	Steps           []InboxStep `json:"steps,omitempty"`
	Version         string      `json:"version"`
	sourceIDs       []uint
	episode         uint
	generation      uint64
}
type InboxStep struct {
	Label  string    `json:"label"`
	State  string    `json:"state"`
	At     time.Time `json:"at"`
	Href   string    `json:"href,omitempty"`
	Target uint      `json:"target,omitempty"`
}
type InboxResponse struct {
	Signal      string                `json:"signal,omitempty"`
	Urgent      int                   `json:"urgent"`
	Pending     int                   `json:"pending"`
	Active      int                   `json:"active"`
	Incidents   int                   `json:"incidents"`
	HealthKnown bool                  `json:"healthKnown"`
	Items       []InboxItem           `json:"items,omitempty"`
	Total       int                   `json:"total"`
	Preferences model.InboxPreference `json:"preferences"`
}
type InboxFilter struct {
	View, Kind, Environment, Key, Priority string
	Instance                               uint
	Page, Size                             int
}
type InboxMarkRequest struct {
	Key      string `json:"key"`
	Version  string `json:"version"`
	Archived bool   `json:"archived"`
}
type InboxScope struct {
	ReviewRollback func(auth *AuthzService, owner uint, ids []uint, paired bool) bool
	Supports       func(action string) bool

	Access *UserAccess
	Auth   *AuthzService
	Review func(auth *AuthzService, owner uint, ids []uint, paired bool) bool
}
type inboxView struct {
	InboxScope
	db            *gorm.DB
	now           time.Time
	full          bool
	history       bool
	env           map[uint]string
	crashPriority map[uint]int
	items         []InboxItem
	jobs          map[string]model.Task
	executions    map[uint]model.Task
	linked        map[uint]bool
	notes         map[string][]model.Notification
}

func inboxKey(kind string, id uint) string { return fmt.Sprintf("%s-%d", kind, id) }
func (v *inboxView) allowed(ids []uint) bool {
	for _, id := range ids {
		if _, ok := v.env[id]; !ok {
			return false
		}
	}
	return true
}
func (v *inboxView) loadInstances() error {
	v.crashPriority = make(map[uint]int)
	ids, restricted, err := v.Auth.AccessibleInstanceIDs(v.Access)
	if err != nil {
		return err
	}
	var rows []model.Instance
	q := v.db.Select("id,uuid,name,tags,status,updated_at,lifecycle_revision")
	if restricted {
		q = q.Where("id IN ?", ids)
	}
	if err = q.Find(&rows).Error; err != nil {
		return err
	}
	// Heartbeats update the instance timestamp. A read marker must survive them.
	var crashed []uint
	if v.Access.Can("instance.read") {
		for _, r := range rows {
			if r.Status == model.InstanceStatusCrashed && v.Auth.deployment.accepts(&r) {
				crashed = append(crashed, r.ID)
			}
		}
	}
	snapshots := map[uint]model.InstanceCrashSnapshot{}
	for len(crashed) > 0 {
		n := min(400, len(crashed))
		var hits []model.InstanceCrashSnapshot
		if err := v.db.Select("id,instance_id,occurred_at").Where("instance_id IN ?", crashed[:n]).Order("id").Find(&hits).Error; err != nil {
			return err
		}
		for _, hit := range hits {
			snapshots[hit.InstanceID] = hit
		}
		crashed = crashed[n:]
	}
	for _, r := range rows {
		if !v.Auth.deployment.accepts(&r) {
			continue
		}
		env := model.EnvFromTags(model.ParseTags(r.Tags))
		if productionInstance(&r) {
			env = "prod"
		}
		v.env[r.ID] = env
		p := 1
		switch {
		case v.Auth.deployment.simulated(&r):
			p = 2
		case v.Auth.deployment.protects(&r) || env == "gateway":
			p = 0
		case env == "test" || env == "dev":
			p = 2
		}
		v.crashPriority[r.ID] = p
		if r.Status == model.InstanceStatusCrashed && v.Access.Can("instance.read") {
			snapshot := snapshots[r.ID]
			at := snapshot.OccurredAt
			if at.IsZero() {
				at = r.UpdatedAt
			}
			v.items = append(v.items, InboxItem{episode: snapshot.ID, generation: r.LifecycleRevision, Key: inboxKey("crash", r.ID), Kind: "alert", Label: "instance_crash", State: "crashed", Priority: p, Targets: []uint{r.ID}, At: at, Href: fmt.Sprintf("/instances/%d", r.ID)})
		}
	}
	return nil
}
func (v *inboxView) incidents() error {
	if !v.Access.Can("alert.read") && !v.Access.Can("alert.manage") {
		return nil
	}
	var events []model.AlertEvent
	q := v.db.Where("resolved = ?", false)
	if v.history {
		q = q.Or("resolved_at >= ? OR fired_at >= ?", v.now.AddDate(0, 0, -7), v.now.AddDate(0, 0, -7))
	}
	if err := q.Omit("message").Preload("Rule", func(tx *gorm.DB) *gorm.DB { return tx.Select("id,target_type,scope") }).Order("fired_at desc, id desc").Find(&events).Error; err != nil {
		return err
	}
	if v.full {
		if err := v.readAlerts(events); err != nil {
			return err
		}
	}
	seen := map[string]int{}
	for i, r := range v.items {
		seen[r.Key] = i
	}
	if v.Access.Can("node.read") && v.Access.TokenScopedInstanceIDs == nil {
		var offline []model.Node
		if err := v.db.Select("id,last_heartbeat,updated_at").Where("status = ? AND last_heartbeat IS NOT NULL", model.NodeStatusOffline).Find(&offline).Error; err != nil {
			return err
		}
		for _, r := range offline {
			if v.Access.TokenScopedNodeIDs != nil {
				if _, ok := v.Access.TokenScopedNodeIDs[r.ID]; !ok {
					continue
				}
			}
			key := inboxKey("offline", r.ID)
			seen[key] = len(v.items)
			v.items = append(v.items, InboxItem{Key: key, episode: uint(r.LastHeartbeat.UnixNano()), Label: "node_offline", Kind: "alert", State: "offline", Priority: 0, At: *r.LastHeartbeat, Href: fmt.Sprintf("/nodes?node=%d", r.ID)})
		}
	}
	for _, r := range events {
		label := "metric"
		switch r.TriggerType {
		case "instance_crash", "node_offline", "log_keyword", "backup_failed", "disk", "capacity_trend":
			label = r.TriggerType
		}
		key := inboxKey("alert", r.ID)
		target := []uint{}
		href := "/alerts"
		scope := r.Rule.TargetType
		if r.TriggerType == model.AlertTriggerBaseline || r.TriggerType == model.AlertTriggerSaturation {
			if r.Rule.ID != 0 {
				scope = ruleScope(&r.Rule)
			}
		}
		switch scope {
		case "instance":
			if !v.allowed([]uint{r.TargetID}) {
				continue
			}
			target = []uint{r.TargetID}
			if !r.Resolved && label == "instance_crash" {
				key = inboxKey("crash", r.TargetID)
			}
		case "node":
			if !r.Resolved && label == "node_offline" {
				key = inboxKey("offline", r.TargetID)
			}
			if v.Access.TokenScopedNodeIDs != nil {
				if _, ok := v.Access.TokenScopedNodeIDs[r.TargetID]; !ok {
					continue
				}
			}
			if v.Access.TokenScopedInstanceIDs != nil || !v.Access.Can("node.read") {
				continue
			}
		default:
			if !v.Access.IsPlatformAdmin || v.Access.TokenScopedNodeIDs != nil || v.Access.TokenScopedInstanceIDs != nil {
				continue
			}
		}
		if !r.Resolved && r.DedupKey != "" && !strings.HasPrefix(key, "crash-") && !strings.HasPrefix(key, "offline-") {
			key = fmt.Sprintf("event-%x", sha256.Sum256([]byte(fmt.Sprintf("%d/%d/%s", r.RuleID, r.TargetID, r.DedupKey))))
		}
		p, state, at := 2, "open", r.FiredAt
		if r.LastFiredAt != nil {
			at = *r.LastFiredAt
		}
		if r.Level == model.AlertLevelCritical || r.TriggerType == model.AlertTriggerNodeOffline {
			p = 0
		} else if r.Level == model.AlertLevelWarn && v.now.Sub(r.FiredAt) >= 10*time.Minute {
			p = 1
		}
		if len(target) > 0 && label == "instance_crash" {
			if priority, ok := v.crashPriority[r.TargetID]; ok && priority != 1 {
				p = priority
			}
		}
		if r.Acknowledged {
			p, state = 2, "acknowledged"
		}
		if r.Resolved {
			p, state = 3, "resolved"
			if r.ResolvedAt != nil {
				at = *r.ResolvedAt
			}
		}
		if i, ok := seen[key]; ok {
			prior := &v.items[i]
			prior.Count += max(1, r.Count)
			if (prior.State == "crashed" || prior.State == "offline") && len(prior.sourceIDs) == 0 && r.Acknowledged {
				prior.Priority, prior.State = 2, state
			}
			if p < prior.Priority {
				prior.Priority, prior.State = p, state
			}
			prior.Read = (prior.Read || len(prior.sourceIDs) == 0) && r.Read
			prior.sourceIDs = append(prior.sourceIDs, r.ID)
			if len(prior.sourceIDs) == 1 || prior.episode > r.ID {
				prior.episode = r.ID
			}
			if at.After(prior.At) {
				prior.At = at
			}
			continue
		}
		seen[key] = len(v.items)
		v.items = append(v.items, InboxItem{Key: key, Kind: "alert", Label: label, State: state, Priority: p, Targets: target, At: at, Started: r.FiredAt, Href: href, Count: max(1, r.Count), Read: r.Read, sourceIDs: []uint{r.ID}, episode: r.ID})
	}
	return nil
}
func (v *inboxView) readAlerts(rows []model.AlertEvent) error {
	for len(rows) > 0 {
		n := min(len(rows), 400)
		if err := NewAlertService(v.db).applyAlertReads(v.Access.UserID, rows[:n]); err != nil {
			return err
		}
		rows = rows[n:]
	}
	return nil
}
func (v *inboxView) tasks() error {
	if !v.Access.Can("task.read") {
		return nil
	}
	v.jobs = map[string]model.Task{}
	v.executions = map[uint]model.Task{}
	v.linked = map[uint]bool{}
	v.notes = map[string][]model.Notification{}
	q := scopedTasks(v.db.Select("id,task_id,kind,state,instance_id,node_id,progress,cancel_requested,created_at,updated_at,created_by,approval_id"), v.Access)
	active := []string{"pending", "running"}
	since := v.now.AddDate(0, 0, -7)
	if v.history {
		q = q.Where("state IN ? OR updated_at >= ?", active, since)
	} else {
		q = q.Where("state IN ? OR (updated_at >= ? AND kind IN ?)", active, since, []string{model.TaskKindApprovalExecute, TaskKindGitOpsDelivery})
	}
	var rows []model.Task
	if err := q.Order("id").Find(&rows).Error; err != nil {
		return err
	}
	var ids []string
	for _, r := range rows {
		if r.InstanceID != 0 && !v.allowed([]uint{r.InstanceID}) {
			continue
		}
		v.jobs[r.TaskID] = r
		if r.Kind == model.TaskKindApprovalExecute && r.ApprovalID != 0 {
			v.executions[r.ApprovalID] = r
		}
		if v.full && v.Access.Can("notification.read") && r.CreatedBy == v.Access.UserID {
			ids = append(ids, r.TaskID)
		}
	}
	for len(ids) > 0 {
		n := min(400, len(ids))
		var notes []model.Notification
		if err := v.db.Select("id,task_id,read_at").Where("user_id = ? AND task_id IN ?", v.Access.UserID, ids[:n]).Order("id").Find(&notes).Error; err != nil {
			return err
		}
		for _, note := range notes {
			v.notes[note.TaskID] = append(v.notes[note.TaskID], note)
		}
		ids = ids[n:]
	}
	return nil
}

func (v *inboxView) attachTask(it *InboxItem, r model.Task, label string) {
	v.linked[r.ID] = true
	if r.UpdatedAt.After(it.At) {
		it.At = r.UpdatedAt
	}
	if !v.full {
		return
	}
	if label != "" {
		it.Steps = append(it.Steps, InboxStep{label, string(r.State), r.UpdatedAt, "/tasks?task=" + url.QueryEscape(r.TaskID), 0})
	}
	for _, note := range v.notes[r.TaskID] {
		it.Read = (it.Read || len(it.sourceIDs) == 0) && note.ReadAt != nil
		it.sourceIDs = append(it.sourceIDs, note.ID)
	}
}

func (v *inboxView) standaloneTasks() error {
	for _, r := range v.jobs {
		if v.linked[r.ID] || (!v.history && r.State.IsTerminal()) {
			continue
		}
		var ids []uint
		if r.InstanceID != 0 {
			ids = []uint{r.InstanceID}
		}
		state, p := string(r.State), 3
		if r.State == model.TaskStateFailed {
			p = 2
		}
		if !r.State.IsTerminal() {
			if r.CancelRequested {
				state = "canceling"
			} else if v.now.Sub(r.UpdatedAt) > 30*time.Minute {
				p, state = 1, "stale"
			}
		}
		label := "task"
		switch r.Kind {
		case "jdk_install", "runtime_install", "pkg_install", "provision", "binary_provision", "clone", "import", "backup_create", "backup_restore", "world_backup", "world_restore", "artifact_migrate", "binary_upgrade", "snapshot_create", "snapshot_rollback", "approval_execute", "capacity_run":
			label = r.Kind
		}
		item := InboxItem{Key: inboxKey("task", r.ID), Label: label, Kind: "task", State: state, Mine: r.CreatedBy == v.Access.UserID, Targets: ids, Priority: p, At: r.UpdatedAt, Started: r.CreatedAt, Running: !r.State.IsTerminal(), Href: "/tasks?task=" + url.QueryEscape(r.TaskID)}
		v.attachTask(&item, r, "")
		if item.Running {
			value := min(100, max(0, r.Progress))
			item.Progress = &value
		}
		v.items = append(v.items, item)
	}
	return nil
}
func (v *inboxView) messages() error {
	if !v.Access.Can("notification.read") || !v.history {
		return nil
	}
	var rows []model.Notification
	q := v.db.Select("id,level,created_at,read_at").Where("user_id = ? AND created_at >= ?", v.Access.UserID, v.now.AddDate(0, 0, -7))
	if v.Access.Can("task.read") {
		q = q.Where("task_id = '' OR task_id IS NULL OR NOT EXISTS (SELECT 1 FROM tasks t WHERE t.task_id = notifications.task_id)")
	}
	if err := q.Find(&rows).Error; err != nil {
		return err
	}
	for _, r := range rows {
		p := 3
		if r.Level == "error" || r.Level == "warning" {
			p = 2
		}
		v.items = append(v.items, InboxItem{Key: inboxKey("message", r.ID), Label: "message", Kind: "message", State: string(r.Level), Mine: true, Priority: p, At: r.CreatedAt, Read: r.ReadAt != nil, Href: "/notifications?view=history", sourceIDs: []uint{r.ID}})
	}
	return nil
}
func (s *NotificationFeedService) Inbox(ctx context.Context, scope InboxScope, f InboxFilter) (InboxResponse, error) {
	v := inboxView{InboxScope: scope, db: s.db.WithContext(ctx), env: map[uint]string{}, now: time.Now(), full: f.View != "summary", history: f.View != "summary" && f.View != "active" && f.View != "todo"}
	var out InboxResponse
	if scope.Access == nil || scope.Access.UserID == 0 || scope.Auth == nil {
		return out, ErrNotificationNotFound
	}
	for _, load := range []func() error{v.loadInstances, v.incidents, v.tasks, v.releases, v.standaloneTasks, v.messages, v.rolling} {
		if err := load(); err != nil {
			return out, err
		}
	}
	return v.finish(f)
}
func (v *inboxView) finish(f InboxFilter) (InboxResponse, error) {
	out := InboxResponse{HealthKnown: v.Access.Can("instance.read") && v.Access.Can("node.read") && (v.Access.Can("alert.read") || v.Access.Can("alert.manage"))}
	if err := v.db.Where("user_id = ?", v.Access.UserID).Limit(1).Find(&out.Preferences).Error; err != nil {
		return out, err
	}
	p := out.Preferences
	marks := map[string]model.InboxMark{}
	if v.full {
		var rows []model.InboxMark
		if err := v.db.Where("user_id = ? AND updated_at >= ?", v.Access.UserID, v.now.AddDate(0, 0, -8)).Find(&rows).Error; err != nil {
			return out, err
		}
		for _, m := range rows {
			marks[m.ItemKey] = m
		}
	}
	var signal *InboxItem
	for _, item := range v.items {
		if item.Running && item.Priority > 1 && v.now.Sub(item.At) > 30*time.Minute {
			item.State, item.Priority = "stale", 1
		}
		if item.Priority <= 1 {
			if signal == nil || item.Priority < signal.Priority || item.Priority == signal.Priority && (item.At.After(signal.At) || item.At.Equal(signal.At) && item.Key < signal.Key) {
				signal = &item
			}
			out.Pending++
			if item.Priority == 0 {
				out.Urgent++
			}
		}
		if item.Running {
			out.Active++
		}
		if item.Kind == "alert" && item.State != "resolved" {
			out.Incidents++
		}
		if !v.full {
			continue
		}
		if item.Started.IsZero() {
			item.Started = item.At
		}
		if len(item.Targets) > 0 {
			item.Environment = v.env[item.Targets[0]]
			for _, id := range item.Targets {
				if item.Environment != v.env[id] {
					item.Environment = "mixed"
				}
			}
		}
		versionAt := item.At.UnixNano()
		if item.Label == "instance_crash" && len(item.sourceIDs) == 0 {
			versionAt = 0
		}
		item.Version = fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%s/%s/%d/%d/%v/%v/%d/%d", item.Key, item.State, item.Priority, versionAt, item.sourceIDs, item.Steps, item.generation, item.episode))))
		if m, ok := marks[item.Key]; ok && m.Version == item.Version {
			item.Read = true
			item.Archived = m.Archived && item.Priority >= 2 && !item.Running
		}
		item.Muted = item.Priority >= 2 && (p.QuietUntil != nil && p.QuietUntil.After(v.now) || p.MuteSuccess && item.Priority == 3 || p.MuteTasks && item.Kind == "task" || p.MuteAlerts && item.Kind == "alert")
		if f.Kind != "" && item.Kind != f.Kind || f.Key != "" && f.Key != item.Key || f.Priority != "" && f.Priority != strconv.Itoa(item.Priority) || f.Instance > 0 && !slices.Contains(item.Targets, f.Instance) || f.Environment != "" && item.Environment != f.Environment {
			continue
		}
		switch f.View {
		case "todo":
			if item.Priority > 1 {
				continue
			}
		case "active":
			if !item.Running {
				continue
			}
		case "archive":
			if !item.Archived {
				continue
			}
		case "updates":
			if item.Archived || item.Muted || item.Priority < 2 || item.Running {
				continue
			}
		case "pipelines":
			if item.Kind != "delivery" && item.Kind != "rollback" && item.Kind != "task" && item.Kind != "rolling" && item.Kind != "approval" && item.Kind != "config" {
				continue
			}
		case "unread":
			if item.Read || item.Archived {
				continue
			}
		case "all":
			if item.Archived {
				continue
			}
		}
		out.Items = append(out.Items, item)
	}
	if signal != nil {
		out.Signal = fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%s/%s/%d/%d/%d", signal.Key, signal.State, signal.Priority, signal.episode, signal.generation))))[:16]
	}
	slices.SortFunc(out.Items, func(a, b InboxItem) int {
		if f.View == "todo" && a.Priority != b.Priority {
			return a.Priority - b.Priority
		}
		if f.View == "todo" {
			if a.Expires == nil && b.Expires != nil {
				return 1
			}
			if b.Expires == nil && a.Expires != nil {
				return -1
			}
			if a.Expires != nil && b.Expires != nil && !a.Expires.Equal(*b.Expires) {
				return a.Expires.Compare(*b.Expires)
			}
		}
		if n := b.At.Compare(a.At); n != 0 {
			return n
		}
		return strings.Compare(a.Key, b.Key)
	})
	out.Total = len(out.Items)
	if f.Size > 0 {
		start := min(max(0, f.Page-1)*f.Size, out.Total)
		out.Items = out.Items[start:min(start+f.Size, out.Total)]
	}
	return out, nil
}

func (s *NotificationFeedService) SavePreferences(user uint, p model.InboxPreference) error {
	p.UserID = user
	return s.db.Clauses(clause.OnConflict{UpdateAll: true}).Create(&p).Error
}
func (s *NotificationFeedService) MarkInbox(ctx context.Context, scope InboxScope, key, version string, archive bool) error {
	return s.MarkInboxBatch(ctx, scope, []InboxMarkRequest{{key, version, archive}})
}
func (s *NotificationFeedService) MarkInboxBatch(ctx context.Context, scope InboxScope, req []InboxMarkRequest) error {
	if len(req) < 1 || len(req) > 100 {
		return ErrNotificationNotFound
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		scoped := *s
		scoped.db = tx
		if scope.Auth == nil {
			return ErrNotificationNotFound
		}
		auth := NewAuthzService(tx)
		auth.SetDeployment(scope.Auth.deployment)
		scope.Auth = auth
		out, err := scoped.Inbox(ctx, scope, InboxFilter{View: "item"})
		if err != nil {
			return err
		}
		allowed := make(map[string]InboxItem, len(out.Items))
		for _, it := range out.Items {
			allowed[it.Key] = it
		}
		for _, r := range req {
			it, ok := allowed[r.Key]
			if !ok || it.Version != r.Version || r.Archived && (it.Priority < 2 || it.Running) {
				return ErrNotificationNotFound
			}
			delete(allowed, r.Key)
			for _, id := range it.sourceIDs {
				if it.Kind == "alert" {
					if err := NewAlertService(tx).MarkReadFor(scope.Access.UserID, id); err != nil {
						return err
					}
				}
				if it.Kind != "alert" {
					if err := NewNotificationService(tx).MarkRead(scope.Access.UserID, id); err != nil {
						return err
					}
				}
			}
			m := model.InboxMark{UserID: scope.Access.UserID, ItemKey: it.Key, Version: it.Version, Archived: r.Archived}
			if err := tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(&m).Error; err != nil {
				return err
			}
		}
		return nil
	})
}
