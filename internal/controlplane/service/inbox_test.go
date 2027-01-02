package service

import (
	"encoding/json"
	"fmt"
	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/testutil/testdb"
	"strings"
	"testing"
	"time"
)

func TestInboxNoiseIsolationAndRecovery(t *testing.T) {
	db := testdb.New(t)
	notify := NewNotificationService(db)
	alerts := NewAlertService(db)
	feed := NewNotificationFeedService(db, notify, alerts)
	ctx := t.Context()
	who := &UserAccess{UserID: 3, IsPlatformAdmin: true}
	scope := InboxScope{Access: who, Auth: NewAuthzService(db)}
	load := func(view string) InboxResponse {
		r, err := feed.Inbox(ctx, scope, InboxFilter{View: view, Size: 30})
		require.NoError(t, err)
		return r
	}
	var mail []model.Notification
	for i := 0; i < 1000; i++ {
		mail = append(mail, model.Notification{UserID: 3, Level: model.NotificationLevelSuccess, Title: "routine"})
	}
	require.NoError(t, db.CreateInBatches(&mail, 80).Error)
	r := load("summary")
	require.Zero(t, r.Pending)
	require.Empty(t, r.Items)
	rule := model.AlertRule{Name: "metric", TargetType: "instance"}
	require.NoError(t, db.Create(&rule).Error)
	target := model.Instance{UUID: "test-inbox", Name: "example", Tags: `["environment:prod"]`, Status: model.InstanceStatusCrashed}
	require.NoError(t, db.Create(&target).Error)
	var events []model.AlertEvent
	for i := 0; i < 100; i++ {
		events = append(events, model.AlertEvent{RuleID: rule.ID, TargetID: target.ID, DedupKey: "same", TriggerType: "instance_crash", Level: "critical", FiredAt: time.Now(), Message: "details stay private"})
	}
	require.NoError(t, db.CreateInBatches(&events, 35).Error)
	for i := 0; i < 2; i++ {
		require.NoError(t, db.Create(&model.ApprovalTicket{ApplicantUserID: 6, TargetType: "instance", TargetID: fmt.Sprint(target.ID), Action: "instance_stop", PayloadHash: fmt.Sprintf("%064d", i+1), Status: "pending", ExpiresAt: time.Now().Add(time.Hour), IdempotencyKey: fmt.Sprint(i)}).Error)
	}
	r = load("todo")
	require.Equal(t, 3, r.Pending)
	require.Equal(t, 1, r.Urgent)
	require.Equal(t, 100, r.Items[0].Count)
	it := r.Items[0]
	require.Error(t, feed.MarkInbox(ctx, scope, it.Key, it.Version, true))
	require.NoError(t, feed.MarkInbox(ctx, scope, it.Key, it.Version, false))
	require.True(t, load("todo").Items[0].Read)
	_, err := feed.MarkAllRead(3)
	require.NoError(t, err)
	n, err := feed.UnreadCount(3)
	require.NoError(t, err)
	require.Zero(t, n)
	who.UserID = 6
	n, err = feed.UnreadCount(6)
	require.NoError(t, err)
	require.EqualValues(t, 100, n)
	r = load("todo")
	require.False(t, r.Items[0].Read)
	require.Equal(t, 1, r.Pending)
	who.IsPlatformAdmin = false
	require.Zero(t, load("summary").Pending)
	require.Error(t, feed.MarkInbox(ctx, scope, it.Key, it.Version, false))
	who.IsPlatformAdmin = true
	who.UserID = 3
	require.NoError(t, db.Model(&model.Instance{}).Where("id = ?", target.ID).Update("status", "RUNNING").Error)
	require.NoError(t, db.Model(&model.AlertEvent{}).Where("rule_id = ?", rule.ID).Update("resolved", true).Error)
	require.NoError(t, db.Model(&model.ApprovalTicket{}).Where("applicant_user_id = ?", 6).Update("expires_at", time.Now().Add(-time.Hour)).Error)
	require.Zero(t, load("summary").Pending)
	require.Error(t, feed.MarkInbox(ctx, scope, it.Key, it.Version, false))
}

func TestInboxPipelinesAndPreferences(t *testing.T) {
	db := testdb.New(t)
	ctx := t.Context()
	notify := NewNotificationService(db)
	feed := NewNotificationFeedService(db, notify, NewAlertService(db))
	access := &UserAccess{UserID: 7, IsPlatformAdmin: true}
	scope := InboxScope{Access: access, Auth: NewAuthzService(db)}
	load := func(view string) InboxResponse {
		out, err := feed.Inbox(ctx, scope, InboxFilter{View: view})
		require.NoError(t, err)
		return out
	}
	tasks := NewTaskService(db)
	job, err := tasks.CreateTask("example", 0, "backup_create", "sample", "private", 7)
	require.NoError(t, err)
	require.Equal(t, 1, load("summary").Active)
	require.NoError(t, tasks.MarkSucceeded(job.TaskID, "{}"))
	for i := 0; i < 2; i++ {
		require.NoError(t, notify.restoreMissing(ctx))
	}
	require.NoError(t, notify.Create(7, "success", "another receipt", "", job.TaskID))
	n, err := notify.UnreadCount(7)
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	items := load("updates").Items
	require.Len(t, items, 1)
	mark := items[0]
	require.NoError(t, feed.MarkInbox(ctx, scope, mark.Key, mark.Version, true))
	require.Empty(t, load("updates").Items)
	require.Len(t, load("archive").Items, 1)
	require.NoError(t, feed.MarkInbox(ctx, scope, mark.Key, mark.Version, false))
	require.NoError(t, feed.SavePreferences(7, model.InboxPreference{MuteSuccess: true}))
	require.Empty(t, load("updates").Items)
	require.Len(t, load("all").Items, 1)
	access.UserID = 8
	require.False(t, load("summary").Preferences.MuteSuccess)
	require.NoError(t, db.Model(&model.Task{}).Where("id = ?", job.ID).Updates(map[string]any{"state": "running", "updated_at": time.Now().Add(-time.Hour)}).Error)
	require.Equal(t, 1, load("todo").Pending)
}

func TestInboxBatchRejectsStaleAndSeparatesOwners(t *testing.T) {
	db := testdb.New(t)
	ctx := t.Context()
	notify := NewNotificationService(db)
	feed := NewNotificationFeedService(db, notify, NewAlertService(db))
	scope := InboxScope{Access: &UserAccess{UserID: 4, IsPlatformAdmin: true}, Auth: NewAuthzService(db)}
	for i := 0; i < 2; i++ {
		require.NoError(t, notify.Create(4, "info", "sample", "", ""))
	}
	load := func() InboxResponse {
		r, err := feed.Inbox(ctx, scope, InboxFilter{View: "unread"})
		require.NoError(t, err)
		return r
	}
	r := load()
	require.Len(t, r.Items, 2)
	marks := []InboxMarkRequest{{r.Items[0].Key, r.Items[0].Version, false}, {r.Items[1].Key, "changed", false}}
	require.Error(t, feed.MarkInboxBatch(ctx, scope, marks))
	require.Len(t, load().Items, 2)
	marks[1].Version = r.Items[1].Version
	require.NoError(t, feed.MarkInboxBatch(ctx, scope, marks))
	require.Empty(t, load().Items)
	scope.Access.UserID = 5
	require.Error(t, feed.MarkInboxBatch(ctx, scope, marks))
}

func TestInboxDeliveryOneActionAcrossApprovalAndSteps(t *testing.T) {
	db := testdb.New(t)
	ctx := t.Context()
	feed := NewNotificationFeedService(db, NewNotificationService(db), NewAlertService(db))
	scope := InboxScope{Access: &UserAccess{UserID: 8, IsPlatformAdmin: true}, Auth: NewAuthzService(db)}
	target := model.Instance{UUID: "sample", Name: "example", Tags: `["environment:test"]`, Status: model.InstanceStatusRunning}
	require.NoError(t, db.Create(&target).Error)
	ticket := model.ApprovalTicket{ApplicantUserID: 7, Action: deliveryApprovalAction, TargetType: "delivery_batch", TargetID: "3", Status: "pending", ExpiresAt: time.Now().Add(time.Hour)}
	ticket.ApplicantKind = model.ApprovalApplicantHuman
	batch := model.DeliveryBatch{ID: 3, UUID: "sample", State: "awaiting_approval", CreatedBy: 7, TaskID: "sample", Mode: "approval", ManifestID: "1"}
	batch.PolicyDigest = deliveryPolicyDigest(batch.ManifestID, []uint{target.ID}, batch.Mode)
	payload := deliveryApprovalPayload(&batch, []uint{target.ID})
	raw, err := json.Marshal(payload)
	require.NoError(t, err)
	ticket.PayloadFrozen = string(raw)
	ticket.PayloadHash, err = hashApprovalPayload(payload)
	require.NoError(t, err)
	require.NoError(t, db.Create(&ticket).Error)
	batch.ApprovalID = &ticket.ID
	require.NoError(t, db.Create(&batch).Error)
	row := model.DeliveryTarget{BatchID: 3, TargetID: target.ID, State: "pending"}
	require.NoError(t, db.Create(&row).Error)
	require.NoError(t, db.Create(&model.Task{Kind: TaskKindGitOpsDelivery, TaskID: "sample", State: "pending", CreatedBy: 7}).Error)
	require.NoError(t, db.Create(&model.Task{Kind: "approval_execute", ApprovalID: ticket.ID, TaskID: "execution", State: "running", CreatedBy: 7}).Error)
	load := func(view string) InboxResponse {
		r, err := feed.Inbox(ctx, scope, InboxFilter{View: view})
		require.NoError(t, err)
		return r
	}
	require.Zero(t, load("summary").Pending)
	scope.Review = func(_ *AuthzService, user uint, ids []uint, _ bool) bool {
		return user == 7 && len(ids) == 1 && ids[0] == target.ID
	}
	require.Equal(t, 1, load("summary").Pending)
	require.Equal(t, "/approvals?view=all&ticket="+fmt.Sprint(ticket.ID), load("todo").Items[0].Href)
	require.NoError(t, db.Model(&ticket).Update("payload_frozen", "{}").Error)
	require.Zero(t, load("summary").Pending)
	require.NoError(t, db.Model(&ticket).Update("payload_frozen", string(raw)).Error)
	scope.Access.UserID = 7
	require.Zero(t, load("summary").Pending)
	require.Zero(t, load("summary").Active)
	require.NoError(t, db.Model(&batch).Update("state", "applying").Error)
	require.NoError(t, db.Model(&ticket).Update("status", "executing").Error)
	require.Equal(t, 1, load("summary").Active)
	require.Len(t, load("pipelines").Items, 1)
	require.NoError(t, db.Model(&row).Updates(map[string]any{"current_step": "activate", "state": "readback_ok"}).Error)
	require.Equal(t, "activating", load("pipelines").Items[0].State)
	require.NoError(t, db.Model(&row).Update("current_step", "").Error)
	require.NoError(t, db.Model(&batch).Update("state", "succeeded").Error)
	require.NoError(t, db.Model(&ticket).Update("status", "succeeded").Error)
	require.NoError(t, db.Model(&model.Task{}).Where("task_id IN ?", []string{"sample", "execution"}).Update("state", "succeeded").Error)
	require.NoError(t, db.Model(&row).Update("state", "readback_ok").Error)
	require.Equal(t, "unconfirmed", load("pipelines").Items[0].State)
	require.NoError(t, db.Model(&row).Updates(map[string]any{"expected_digest": strings.Repeat("b", 64), "applied_digest": strings.Repeat("b", 64)}).Error)
	require.Equal(t, "pending_restart", load("pipelines").Items[0].State)
	require.NoError(t, db.Model(&row).Update("state", "activated").Error)
	require.Equal(t, "unconfirmed", load("pipelines").Items[0].State, "单独的目标状态不能证明进程实际生效")
	// A successful batch alone is insufficient for combined releases.
	digest := strings.Repeat("a", 64)
	batch.JarLockID, batch.JarLockDigest, batch.JarSHA256 = digest, digest, digest
	batch.JarPlugin, batch.JarVersion = "Sample", "1.0"
	baseline, err := json.Marshal(jarBaseline{Plan: JarPlan{Plugin: batch.JarPlugin, Version: batch.JarVersion, TargetID: target.ID, SHA256: digest}, Process: JarObservation{Generation: strings.Repeat("b", 64)}})
	require.NoError(t, err)
	batch.JarBaseline = string(baseline)
	require.NoError(t, db.Save(&batch).Error)
	require.Equal(t, "unconfirmed", load("pipelines").Items[0].State)
	require.Equal(t, 1, load("summary").Pending)
	body, err := json.Marshal(model.JarReceipt{Plugin: batch.JarPlugin, Version: batch.JarVersion, TargetID: target.ID, Generation: digest, JarLockID: digest, JarLockDigest: digest, SHA256: digest, ConfigDigest: digest, State: "activated"})
	require.NoError(t, err)
	require.NoError(t, db.Model(&batch).Update("jar_receipt", string(body)).Error)
	require.Equal(t, "unconfirmed", load("pipelines").Items[0].State)
	require.NoError(t, db.Model(&row).Updates(map[string]any{"expected_digest": digest, "applied_digest": digest}).Error)
	pair := load("pipelines").Items[0]
	require.Equal(t, "combined", pair.Label)
	require.Equal(t, "activated", pair.State)
	require.Zero(t, load("summary").Pending)
}

func TestInboxMergedCrashUsesDeploymentPurpose(t *testing.T) {
	db := testdb.New(t)
	auth := NewAuthzService(db)
	feed := NewNotificationFeedService(db, NewNotificationService(db), NewAlertService(db))
	scope := InboxScope{Access: &UserAccess{UserID: 3, IsPlatformAdmin: true}, Auth: auth}
	rule := model.AlertRule{Name: "sample", TargetType: "instance"}
	require.NoError(t, db.Create(&rule).Error)
	item := model.Instance{UUID: "demo", Name: "sample", Status: model.InstanceStatusCrashed, Tags: `["environment:prod","namespace:prod"]`}
	require.NoError(t, db.Create(&item).Error)
	event := model.AlertEvent{RuleID: rule.ID, TargetID: item.ID, TriggerType: "instance_crash", Level: "critical", FiredAt: time.Now()}
	require.NoError(t, db.Create(&event).Error)
	auth.SetDeployment(&Deployment{Role: DevelopmentPlane, simulations: map[string]struct{}{item.UUID: {}}})
	load := func() InboxItem {
		r, e := feed.Inbox(t.Context(), scope, InboxFilter{View: "all", Size: 30})
		require.NoError(t, e)
		require.Len(t, r.Items, 1)
		return r.Items[0]
	}
	require.Equal(t, 2, load().Priority)
	auth.SetDeployment(&Deployment{Role: ProductionPlane})
	require.NoError(t, db.Model(&item).Update("tags", "[]").Error)
	require.NoError(t, db.Delete(&event).Error)
	require.Zero(t, load().Priority)
}
