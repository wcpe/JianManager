package service

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/testutil/testdb"
	"github.com/wcpe/JianManager/proto/workerpb"
)

func TestInboxReviewTerminalTask(t *testing.T) {
	db := testdb.New(t)
	svc := newTaskSvc(t, db)
	job, err := svc.CreateTask("finished", 1, "jdk_install", "install", "", 4)
	require.NoError(t, err)
	require.NoError(t, svc.MarkFailed(job.TaskID, "failed"))
	var first, got model.Task
	require.NoError(t, db.First(&first, job.ID).Error)
	require.ErrorIs(t, svc.MarkRunning(job.TaskID), ErrTaskAlreadyTerminal)
	svc.SetStage(job.TaskID, 85, "late")
	require.NoError(t, db.First(&got, job.ID).Error)
	require.Equal(t, first, got)
}
func TestInboxReviewWorkerOwnership(t *testing.T) {
	db := testdb.New(t)
	svc := newTaskSvc(t, db)
	node := model.Node{UUID: "source", Name: "source"}
	require.NoError(t, db.Create(&node).Error)
	job, err := svc.CreateTask("owned", node.ID, "jdk_install", "download", "", 5)
	require.NoError(t, err)
	require.NoError(t, svc.MarkRunning(job.TaskID))
	for _, r := range []struct{ node, state string }{{"another", "failed"}, {"source", "unknown"}, {"source", "pending"}} {
		require.NoError(t, svc.IngestSnapshots(r.node, []*workerpb.TaskSnapshot{{TaskId: job.TaskID, State: r.state, RecentLogLines: []string{"0\tunexpected"}}}))
	}
	got, logs, err := svc.Get(nil, job.TaskID)
	require.NoError(t, err)
	require.Equal(t, model.TaskStateRunning, got.State)
	require.Empty(t, logs)
}
func TestInboxReviewDeliveryProjection(t *testing.T) {
	for _, tc := range []string{"missing task", "empty job id", "failed task", "failed ticket", "rejected ticket", "duplicate notification", "old read", "detached job", "rollback link"} {
		t.Run(tc, func(t *testing.T) {
			db := testdb.New(t)
			tasks := newTaskSvc(t, db)
			feed := NewNotificationFeedService(db, tasks.notifications, NewAlertService(db))
			who := InboxScope{Access: &UserAccess{UserID: 7, IsPlatformAdmin: true}, Auth: NewAuthzService(db)}
			inst := model.Instance{UUID: "local", Name: "local", Tags: `["environment:test"]`}
			require.NoError(t, db.Create(&inst).Error)
			ticket := model.ApprovalTicket{ApplicantUserID: 7, ApplicantKind: "human", Action: "gitops.delivery.apply", TargetType: "delivery_batch", TargetID: "8", Status: "succeeded", ExpiresAt: time.Now().Add(time.Hour)}
			batch := model.DeliveryBatch{ID: 8, UUID: "test", State: "succeeded", CreatedBy: 7, TaskID: "publish"}
			if tc == "empty job id" {
				batch.TaskID = ""
			}
			if tc == "failed ticket" {
				ticket.Status = "failed"
			}
			if tc == "rejected ticket" {
				ticket.Status = "rejected"
				batch.State = "awaiting_approval"
			}
			require.NoError(t, db.Create(&ticket).Error)
			batch.ApprovalID = &ticket.ID
			require.NoError(t, db.Create(&batch).Error)
			require.NoError(t, db.Create(&model.DeliveryTarget{BatchID: 8, TargetID: inst.ID, State: "activated", ExpectedDigest: strings.Repeat("a", 64), AppliedDigest: strings.Repeat("a", 64)}).Error)
			if tc != "missing task" && tc != "empty job id" {
				_, err := tasks.CreateTask("publish", 0, TaskKindGitOpsDelivery, "publish", "", 7)
				require.NoError(t, err)
				if tc == "failed task" {
					require.NoError(t, tasks.MarkFailed("publish", "stopped"))
				} else {
					require.NoError(t, tasks.MarkSucceeded("publish", ""))
				}
			}
			load := func(view string) InboxResponse {
				r, e := feed.Inbox(t.Context(), who, InboxFilter{View: view})
				require.NoError(t, e)
				return r
			}
			if tc == "detached job" {
				_, err := tasks.createTask("detached", 0, 0, model.TaskKindApprovalExecute, "sample", "", 7, 999)
				require.NoError(t, err)
				require.Equal(t, 1, load("summary").Active)
				return
			}
			if tc == "rollback link" {
				o := model.RollbackOrder{CreatedBy: 7, TargetIDsJSON: fmt.Sprintf("[%d]", inst.ID), State: "succeeded", DeliveryID: 8, Environment: "test"}
				require.NoError(t, db.Create(&o).Error)
				result := load("pipelines")
				require.Len(t, result.Items, 1)
				require.Equal(t, "rollback", result.Items[0].Label)
				require.Equal(t, fmt.Sprintf("/gitops/rollback/%d?environment=test", o.ID), result.Items[0].Steps[0].Href)
				return
			}
			if tc == "duplicate notification" {
				_, err := tasks.createTask("execute", 0, 0, model.TaskKindApprovalExecute, "sample", "", 7, ticket.ID)
				require.NoError(t, err)
				require.NoError(t, tasks.MarkSucceeded("execute", ""))
				require.NoError(t, tasks.notifications.restoreMissing(t.Context()))
				n, err := tasks.notifications.UnreadCount(7)
				require.NoError(t, err)
				require.EqualValues(t, 1, n)
				item := load("all").Items[0]
				require.NoError(t, feed.MarkInbox(t.Context(), who, item.Key, item.Version, false))
				n, err = tasks.notifications.UnreadCount(7)
				require.NoError(t, err)
				require.Zero(t, n)
				return
			}
			if tc == "old read" {
				_, err := feed.MarkAllRead(7)
				require.NoError(t, err)
				require.Empty(t, load("unread").Items)
				return
			}
			it := load("pipelines").Items[0]
			if tc == "rejected ticket" {
				require.Equal(t, "rejected", it.State)
				return
			}
			require.Equal(t, "unconfirmed", it.State)
			require.Equal(t, 1, load("summary").Pending)
			if tc == "failed task" {
				require.Equal(t, "failed", it.Steps[len(it.Steps)-1].State)
			}
		})
	}
}
func TestInboxReviewScopedFeed(t *testing.T) {
	db := testdb.New(t)
	notify := NewNotificationService(db)
	feed := NewNotificationFeedService(db, notify, NewAlertService(db))
	require.NoError(t, notify.Create(7, "info", "sample", "", ""))
	rule := model.AlertRule{Name: "sample", TargetType: "instance"}
	require.NoError(t, db.Create(&rule).Error)
	for _, id := range []uint{1, 2} {
		require.NoError(t, db.Create(&model.Instance{ID: id, Name: fmt.Sprint(id), UUID: fmt.Sprint(id)}).Error)
		require.NoError(t, db.Create(&model.AlertEvent{RuleID: rule.ID, TargetID: id, Level: "critical", FiredAt: time.Now()}).Error)
	}
	messages := feed.ForViewer(&UserAccess{UserID: 7, Nodes: map[string]struct{}{"notification.read": {}}})
	rows, n, err := messages.Feed(7, FeedFilter{})
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	require.Equal(t, FeedSourceMessage, rows[0].Source)
	require.Error(t, messages.MarkRead(7, FeedSourceAlert, 1))
	require.Error(t, messages.MarkRead(7, FeedSourceAlert, 0))
	scoped := feed.ForViewer(&UserAccess{UserID: 7, IsPlatformAdmin: true, TokenScopedInstanceIDs: map[uint]struct{}{1: {}}})
	n, err = scoped.UnreadCount(7)
	require.NoError(t, err)
	require.EqualValues(t, 2, n)
	require.Error(t, scoped.MarkRead(7, FeedSourceAlert, 2))
	n, err = scoped.MarkAllRead(7)
	require.NoError(t, err)
	require.EqualValues(t, 2, n)
	n, err = feed.UnreadCount(7)
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
}

func TestInboxReviewNoPhantomCancelOrForeignLogs(t *testing.T) {
	db := testdb.New(t)
	tasks := newTaskSvc(t, db)
	_, err := tasks.createTask("review", 1, 2, model.TaskKindApprovalExecute, "task", "", 7, 2)
	require.NoError(t, err)
	require.ErrorIs(t, tasks.Cancel(nil, "review"), ErrWorkflowTask)
	token := &UserAccess{UserID: 7, IsPlatformAdmin: true, TokenScopedInstanceIDs: map[uint]struct{}{1: {}}}
	_, _, err = tasks.Get(token, "review")
	require.ErrorIs(t, err, ErrTaskNotFound)
	require.ErrorIs(t, tasks.Cancel(token, "review"), ErrTaskNotFound)
	_, n, err := tasks.List(token, TaskListFilter{})
	require.NoError(t, err)
	require.Zero(t, n)
}

func TestInboxReviewLegacyNotification(t *testing.T) {
	db := testdb.New(t)
	require.NoError(t, db.Create(&model.Notification{UserID: 7, TaskID: "legacy", Title: "old", Level: "success"}).Error)
	svc := NewNotificationService(db)
	require.NoError(t, svc.Create(7, "success", "new", "", "legacy"))
	n, err := svc.UnreadCount(7)
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
}

func TestInboxReviewConcurrentTerminalUpdates(t *testing.T) {
	db := testdb.New(t)
	// 共享连接以模拟同一行写入串行化，避免 SQLite 文件锁引入无关的 busy 错误。
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	svc := newTaskSvc(t, db)
	job, err := svc.CreateTask("contended", 0, "backup_create", "sample", "", 7)
	require.NoError(t, err)
	require.NoError(t, svc.MarkRunning(job.TaskID))
	begin := make(chan struct{})
	done := make(chan error, 12)
	for i := range 12 {
		go func() {
			<-begin
			if i%2 == 0 {
				done <- svc.MarkSucceeded(job.TaskID, "complete")
			} else {
				done <- svc.MarkFailed(job.TaskID, "stopped")
			}
		}()
	}
	close(begin)
	for range 12 {
		require.NoError(t, <-done)
	}
	task, _, err := svc.Get(nil, job.TaskID)
	require.NoError(t, err)
	var rows []model.Notification
	require.NoError(t, db.Where("task_id = ?", job.TaskID).Find(&rows).Error)
	require.Len(t, rows, 1)
	if task.State == model.TaskStateSucceeded {
		require.Empty(t, task.Error)
		require.Equal(t, model.NotificationLevelSuccess, rows[0].Level)
	} else {
		require.Equal(t, model.TaskStateFailed, task.State)
		require.Empty(t, task.Result)
		require.Equal(t, model.NotificationLevelError, rows[0].Level)
	}
}

func TestInboxRollbackNotStarted(t *testing.T) {
	db := testdb.New(t)
	feed := NewNotificationFeedService(db, NewNotificationService(db), NewAlertService(db))
	who := InboxScope{Access: &UserAccess{UserID: 7, IsPlatformAdmin: true}, Auth: NewAuthzService(db)}
	inst := model.Instance{UUID: "target", Name: "target", Tags: `["environment:test"]`}
	require.NoError(t, db.Create(&inst).Error)
	b := model.DeliveryBatch{UUID: "batch", State: model.DeliveryBatchPending, CreatedBy: 7, TaskID: "pending"}
	require.NoError(t, db.Create(&b).Error)
	require.NoError(t, db.Create(&model.DeliveryTarget{BatchID: b.ID, TargetID: inst.ID, State: "pending"}).Error)
	require.NoError(t, db.Create(&model.Task{TaskID: b.TaskID, Kind: TaskKindGitOpsDelivery, CreatedBy: 7, State: "pending"}).Error)
	order := model.RollbackOrder{CreatedBy: 7, ApprovedBy: 8, TargetIDsJSON: fmt.Sprintf("[%d]", inst.ID), State: model.RollbackStatusPaused, DeliveryID: b.ID, FailureCode: "DELIVERY_NOT_STARTED", Environment: "test"}
	require.NoError(t, db.Create(&order).Error)
	for _, view := range []string{"summary", "todo", "pipelines"} {
		out, err := feed.Inbox(t.Context(), who, InboxFilter{View: view})
		require.NoError(t, err)
		require.Equal(t, 1, out.Pending)
		require.Zero(t, out.Active)
		if view != "summary" {
			require.Len(t, out.Items, 1)
			require.Equal(t, "paused", out.Items[0].State)
			require.Equal(t, fmt.Sprintf("/gitops/rollback/%d?environment=test", order.ID), out.Items[0].Href)
		}
	}
}

func TestInboxApprovalRequiredOnlyCountsActionableTicket(t *testing.T) {
	db := testdb.New(t)
	feed := NewNotificationFeedService(db, NewNotificationService(db), NewAlertService(db))
	who := InboxScope{Access: &UserAccess{UserID: 8, Nodes: map[string]struct{}{"instance.read": {}, "release.read": {}, "release.write": {}, "release.rollback": {}}, AccessibleGroups: map[uint]struct{}{1: {}}}, Auth: NewAuthzService(db), ReviewRollback: func(*AuthzService, uint, []uint, bool) bool { return true }}
	inst := model.Instance{UUID: "local", Name: "target", Tags: `["environment:test"]`}
	require.NoError(t, db.Create(&inst).Error)
	require.NoError(t, db.Create(&model.GroupInstance{GroupID: 1, InstanceID: inst.ID}).Error)
	b := model.DeliveryBatch{UUID: "batch", State: "awaiting_approval", CreatedBy: 7}
	require.NoError(t, db.Create(&b).Error)
	require.NoError(t, db.Create(&model.DeliveryTarget{BatchID: b.ID, TargetID: inst.ID, State: "pending"}).Error)
	order := model.RollbackOrder{CreatedBy: 7, ApprovedBy: 8, TargetIDsJSON: fmt.Sprintf("[%d]", inst.ID), State: "paused", DeliveryID: b.ID, FailureCode: "DELIVERY_APPROVAL_REQUIRED", Environment: "test"}
	require.NoError(t, db.Create(&order).Error)
	result, err := feed.Inbox(t.Context(), who, InboxFilter{View: "all"})
	require.NoError(t, err)
	require.Equal(t, 0, result.Pending)
	require.Len(t, result.Items, 1)
	require.Equal(t, "rollback", result.Items[0].Kind)
}

func TestInboxRecentStepKeepsOldBatchActive(t *testing.T) {
	db := testdb.New(t)
	feed := NewNotificationFeedService(db, NewNotificationService(db), NewAlertService(db))
	who := InboxScope{Access: &UserAccess{UserID: 7, IsPlatformAdmin: true}, Auth: NewAuthzService(db)}
	old := time.Now().Add(-10 * 24 * time.Hour)
	inst := model.Instance{UUID: "local", Name: "target", Tags: `["environment:test"]`}
	require.NoError(t, db.Create(&inst).Error)
	b := model.DeliveryBatch{UUID: "batch", State: "applying", CreatedBy: 7, TaskID: "publish", UpdatedAt: old}
	require.NoError(t, db.Create(&b).Error)
	target := model.DeliveryTarget{BatchID: b.ID, TargetID: inst.ID, State: "prepared", UpdatedAt: old}
	require.NoError(t, db.Create(&target).Error)
	require.NoError(t, db.Create(&model.DeliveryStep{TargetID: target.ID, Name: "apply", State: "running"}).Error)
	require.NoError(t, db.Create(&model.Task{TaskID: b.TaskID, Kind: TaskKindGitOpsDelivery, CreatedBy: 7, State: "running", UpdatedAt: old}).Error)
	for _, view := range []string{"summary", "all", "todo"} {
		out, err := feed.Inbox(t.Context(), who, InboxFilter{View: view})
		require.NoError(t, err)
		require.Equal(t, 1, out.Active)
		require.Zero(t, out.Pending)
	}
	require.NoError(t, db.Model(&b).UpdateColumn("state", "failed").Error)
	for _, view := range []string{"summary", "all", "todo"} {
		out, err := feed.Inbox(t.Context(), who, InboxFilter{View: view})
		require.NoError(t, err)
		require.Equal(t, 1, out.Pending)
		require.Zero(t, out.Active)
	}
}

func TestInboxScopedAlertRecurrence(t *testing.T) {
	db := testdb.New(t)
	alerts := NewAlertService(db)
	instanceReader := &UserAccess{UserID: 8, IsPlatformAdmin: true, TokenScopedInstanceIDs: map[uint]struct{}{1: {}}}
	require.NoError(t, db.Create(&model.Instance{ID: 1, UUID: "sample", Name: "sample"}).Error)
	rule := model.AlertRule{Name: "rule", TargetType: "instance", Scope: "node", TriggerType: model.AlertTriggerBaseline}
	require.NoError(t, db.Create(&rule).Error)
	event := model.AlertEvent{RuleID: rule.ID, TargetID: 1, TriggerType: model.AlertTriggerBaseline, FiredAt: time.Now()}
	require.NoError(t, db.Create(&event).Error)
	require.Error(t, alerts.MarkReadFor(8, event.ID, instanceReader))
	require.NoError(t, alerts.MarkReadFor(7, event.ID))
	require.NoError(t, db.Model(&model.AlertReader{}).Where("user_id = ?", 7).Update("read_at", time.Now().Add(-time.Hour)).Error)
	require.NoError(t, db.Model(&event).Update("last_fired_at", time.Now().Add(-time.Minute)).Error)
	n, err := alerts.UnreadFor(7)
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	require.NoError(t, alerts.MarkReadFor(7, event.ID))
	n, err = alerts.UnreadFor(7)
	require.NoError(t, err)
	require.Zero(t, n)
}

func TestInboxCrashSignalFollowsEpisode(t *testing.T) {
	db := testdb.New(t)
	feed := NewNotificationFeedService(db, NewNotificationService(db), NewAlertService(db))
	who := InboxScope{Access: &UserAccess{UserID: 7, IsPlatformAdmin: true}, Auth: NewAuthzService(db)}
	inst := model.Instance{UUID: "local", Name: "sample", Tags: `["namespace:prod","environment:dev"]`, Status: model.InstanceStatusCrashed}
	require.NoError(t, db.Create(&inst).Error)
	load := func() InboxResponse {
		out, err := feed.Inbox(t.Context(), who, InboxFilter{View: "todo"})
		require.NoError(t, err)
		require.Equal(t, 1, out.Urgent)
		require.Len(t, out.Items, 1)
		return out
	}
	initial := load()
	require.NoError(t, feed.MarkInbox(t.Context(), who, initial.Items[0].Key, initial.Items[0].Version, false))
	require.NoError(t, db.Model(&inst).Update("updated_at", time.Now().Add(time.Minute)).Error)
	same := load()
	require.Equal(t, initial.Signal, same.Signal)
	require.True(t, same.Items[0].Read)
	require.NoError(t, db.Model(&inst).Update("lifecycle_revision", 2).Error)
	next := load()
	require.NotEqual(t, same.Signal, next.Signal)
	require.False(t, next.Items[0].Read)
	require.NoError(t, db.Create(&model.InstanceCrashSnapshot{InstanceID: inst.ID, OccurredAt: time.Now()}).Error)
	require.NotEqual(t, next.Signal, load().Signal)
}

func TestInboxApprovalJobMismatchAcrossViews(t *testing.T) {
	db := testdb.New(t)
	scope := InboxScope{Access: &UserAccess{UserID: 7, IsPlatformAdmin: true}, Auth: NewAuthzService(db)}
	feed := NewNotificationFeedService(db, NewNotificationService(db), NewAlertService(db))
	ticket := model.ApprovalTicket{ApplicantUserID: 7, ApplicantKind: "human", Action: "sample.review", TargetType: "sample", TargetID: "1", Status: "succeeded"}
	require.NoError(t, db.Create(&ticket).Error)
	require.NoError(t, db.Create(&model.Task{ApprovalID: ticket.ID, CreatedBy: 7, TaskID: "sample", Kind: model.TaskKindApprovalExecute, State: "failed"}).Error)
	for _, view := range []string{"summary", "todo", "all"} {
		out, err := feed.Inbox(t.Context(), scope, InboxFilter{View: view})
		require.NoError(t, err)
		require.Equal(t, 1, out.Pending)
		if view != "summary" {
			require.Len(t, out.Items, 1)
			require.Equal(t, "unconfirmed", out.Items[0].State)
		}
	}
}
