package service

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/testutil/testdb"
	"github.com/wcpe/JianManager/proto/workerpb"
)

func TestApprovalCancellationKeepsOneNotice(t *testing.T) {
	for _, action := range []string{"withdraw", "reject", "expire", "previous"} {
		t.Run(action, func(t *testing.T) {
			db := testdb.New(t)
			notices := NewNotificationService(db)
			tasks := NewTaskService(db)
			tasks.SetNotificationService(notices)
			approvals := NewApprovalService(db)
			s := NewDeliveryService(db, tasks, approvals)
			id := uint(1)
			req := model.DeliveryBatch{UUID: uuid.NewString(), Mode: "approval", TaskID: uuid.NewString(), CreatedBy: 7, ManifestID: "sample", State: model.DeliveryBatchAwaitingApproval, IdempotencyKey: uuid.NewString()}
			req.PolicyDigest = deliveryPolicyDigest(req.ManifestID, []uint{id}, req.Mode)
			require.NoError(t, db.Create(&req).Error)
			target := model.DeliveryTarget{TargetID: id, BatchID: req.ID, State: model.DeliveryTargetStatePending}
			require.NoError(t, db.Create(&target).Error)
			for _, name := range []string{"prepare", "apply", "readback", "activate"} {
				require.NoError(t, db.Create(&model.DeliveryStep{TargetID: target.ID, Name: name, State: model.DeliveryStepPending}).Error)
			}
			ticket, _, e := approvals.SubmitApproval(SubmitApprovalParams{ApplicantUserID: req.CreatedBy, ApplicantKind: model.ApprovalApplicantHuman, Action: deliveryApprovalAction, TargetType: "delivery_batch", TargetID: fmt.Sprint(req.ID), Reason: "check cancellation", Payload: deliveryApprovalPayload(&req, []uint{id})})
			require.NoError(t, e)
			require.NoError(t, db.Model(&req).Update("approval_id", ticket.ID).Error)
			_, e = tasks.CreateTask(req.TaskID, 0, TaskKindGitOpsDelivery, "publish", req.ManifestID, req.CreatedBy)
			require.NoError(t, e)
			switch action {
			case "withdraw", "previous":
				_, e = approvals.Withdraw(ticket.ID, req.CreatedBy)
			case "reject":
				approvals.reviewDelivery = func(row *model.ApprovalTicket, actor uint) bool { return row.ID == ticket.ID && actor == 9 }
				_, e = approvals.Decide(t.Context(), DecideApprovalParams{TicketID: ticket.ID, ActorUserID: 9})
			case "expire":
				approvals.now = func() time.Time { return ticket.ExpiresAt.Add(time.Second) }
				_, e = approvals.ExpireStale()
			}
			require.NoError(t, e)
			if action == "previous" {
				require.NoError(t, db.Model(&req).Update("state", model.DeliveryBatchCancelled).Error)
				require.NoError(t, db.Model(&target).Updates(map[string]any{"state": "failed", "last_error": "APPROVAL_CLOSED"}).Error)
				require.NoError(t, tasks.MarkFailed(req.TaskID, "审批已结束，未交付"))
				_, e := notices.MarkAllRead(req.CreatedBy)
				require.NoError(t, e)
			}
			for i := 0; i < 2; i++ {
				require.NoError(t, s.ReconcileDeliveryTickets(ticket.ID))
				require.NoError(t, s.repairClosedTasks(t.Context()))
				require.NoError(t, notices.restoreMissing(t.Context()))
			}
			b, e := s.Get(req.ID)
			require.NoError(t, e)
			require.Equal(t, model.DeliveryBatchCancelled, b.State)
			var job model.Task
			require.NoError(t, db.Where("task_id=?", req.TaskID).First(&job).Error)
			require.Equal(t, model.TaskStateCanceled, job.State)
			require.Empty(t, job.Error)
			var tt model.DeliveryTarget
			require.NoError(t, db.First(&tt, target.ID).Error)
			require.Equal(t, model.DeliveryTargetStateSkipped, tt.State)
			var skipped int64
			require.NoError(t, db.Model(&model.DeliveryStep{}).Where("target_id=? AND state=?", target.ID, "skipped").Count(&skipped).Error)
			require.EqualValues(t, 4, skipped)
			var messages []model.Notification
			require.NoError(t, db.Where("user_id=? AND task_id=?", req.CreatedBy, req.TaskID).Find(&messages).Error)
			require.Len(t, messages, 1)
			require.Equal(t, model.NotificationLevelInfo, messages[0].Level)
			require.Equal(t, action == "previous", messages[0].ReadAt != nil)
		})
	}
}

func TestHistoryNeedsEveryReadback(t *testing.T) {
	first, last := strings.Repeat("a", 64), strings.Repeat("b", 64)
	files := []model.ReleaseManifestItem{{Path: "config/sample.yml", Digest: first}, {Path: "server.properties", Digest: last}}
	now := time.Now()
	r := &deliveryRecord{batch: model.DeliveryBatch{ID: 1, Mode: "auto", UpdatedAt: now}, targets: []model.DeliveryTarget{{ID: 12, TargetID: 5, ExpectedDigest: first, AppliedDigest: last, State: model.DeliveryTargetStateActivated}}, files: map[uint][]model.ReleaseManifestItem{5: files}, job: model.Task{State: model.TaskStateCanceled, UpdatedAt: now.Add(time.Minute), CancelRequested: true}}
	r.steps = map[uint]map[string]model.DeliveryStep{12: {"prepare": {Receipt: "paths_checked"}, "apply": {Receipt: "written:2"}, "readback": {Receipt: last}, "activate": {State: model.DeliveryStepSucceeded, Receipt: "disk_written_pending_restart:2"}}}
	r.events = []model.DeliveryEvent{{Kind: "delivery.created"}, {Kind: "delivery.target_activated", TargetID: &r.targets[0].ID, Payload: fmt.Sprintf(`{"files":2,"lastDigest":"%s","activation":"disk_written_pending_restart"}`, last)}, {Kind: "delivery.finished"}}
	require.Nil(t, r.historicalProof(nil))
	digest := deliveryFilesDigest(files)
	v := &deliveryRecord{batch: model.DeliveryBatch{ID: 2, CreatedAt: now.Add(time.Hour)}, targets: []model.DeliveryTarget{{ID: 13, TargetID: 5, ExpectedDigest: digest, AppliedDigest: digest, State: model.DeliveryTargetStateReadbackOK}}, files: r.files, job: model.Task{State: model.TaskStateSucceeded}}
	v.steps = map[uint]map[string]model.DeliveryStep{13: {"readback": {Receipt: digest}, "activate": {State: model.DeliveryStepSkipped, Receipt: "disk_written_pending_restart:2"}}}
	v.events = []model.DeliveryEvent{{Kind: "delivery.target_readback", TargetID: &v.targets[0].ID, Payload: fmt.Sprintf(`{"files":2,"digest":"%s","activation":"disk_written_pending_restart"}`, digest)}}
	for _, f := range files {
		require.Nil(t, r.historicalProof([]*deliveryRecord{v}))
		v.events = append(v.events, model.DeliveryEvent{Kind: "delivery.file_readback", TargetID: &v.targets[0].ID, Payload: fmt.Sprintf(`{"instanceId":5,"path":"%s","digest":"%s"}`, f.Path, f.Digest)})
	}
	proof := r.historicalProof([]*deliveryRecord{v})
	require.NotNil(t, proof)
	require.Equal(t, 2, proof.FileCount)
	require.Equal(t, historicalReadback, proof.Kind)
	v.job.State = model.TaskStateFailed
	require.Nil(t, r.historicalProof([]*deliveryRecord{v}))
	v.job.State = model.TaskStateSucceeded
	v.events[1].Payload = strings.ReplaceAll(v.events[1].Payload, first, last)
	require.Nil(t, r.historicalProof([]*deliveryRecord{v}))
}

func TestRuntimeRequiresFreshLiveValue(t *testing.T) {
	now := time.Now().UTC()
	c := runtimeCandidate{platform: "velocity", inst: model.Instance{UUID: "sample", ServerPort: 25565}, target: model.DeliveryTarget{AppliedDigest: strings.Repeat("a", 64)}, max: 32, batch: model.DeliveryBatch{UpdatedAt: now.Add(-time.Minute)}}
	r := &workerpb.SafeLifecycleReceipt{ProcessId: uuid.NewString(), InstanceUuid: "sample", CheckedAtMs: now.UnixMilli(), State: "RUNNING"}
	require.Nil(t, c.proof(r))
	obs := workerpb.VelocityObservation{ServerPort: 25565, ObservedMax: 32, ConfiguredMax: 32, ProcessStartedMs: now.Add(-time.Second).UnixMilli(), FileModifiedMs: now.Add(-30 * time.Second).UnixMilli(), ConfigDigest: c.target.AppliedDigest}
	r.Velocity = &obs
	require.NotNil(t, c.proof(r))
	obs.ObservedMax = 31
	require.Nil(t, c.proof(r))
	obs.ObservedMax = 32
	obs.FileModifiedMs = obs.ProcessStartedMs
	require.Nil(t, c.proof(r))
	obs.FileModifiedMs = now.Add(-2 * time.Second).UnixMilli()
	obs.ConfigDigest = strings.Repeat("b", 64)
	require.Nil(t, c.proof(r))
	obs.ConfigDigest = c.target.AppliedDigest
	r.CheckedAtMs = now.Add(-20 * time.Second).UnixMilli()
	require.Nil(t, c.proof(r))
	r.CheckedAtMs = now.UnixMilli()
	c.batch.UpdatedAt = now
	require.Nil(t, c.proof(r))
	require.Nil(t, velocityDelta([]byte("show-max-players=16"), []byte("show-max-players=32\nonline-mode=false")))
	require.Nil(t, velocityDelta([]byte("show-max-players=32"), []byte("show-max-players=32")))
	require.NotNil(t, velocityDelta([]byte("show-max-players=16"), []byte("show-max-players=32")))
}

func TestCancellationRetainsSubmittedOrder(t *testing.T) {
	db := testdb.New(t)
	s := NewDeliveryService(db, NewTaskService(db), NewApprovalService(db))
	ids := []uint{9, 3}
	b := model.DeliveryBatch{UUID: uuid.NewString(), State: model.DeliveryBatchAwaitingApproval, Mode: "approval", ManifestID: "demo", TaskID: uuid.NewString(), CreatedBy: 17}
	b.PolicyDigest = deliveryPolicyDigest(b.ManifestID, ids, b.Mode)
	require.NoError(t, db.Create(&b).Error)
	for _, id := range ids {
		row := model.DeliveryTarget{BatchID: b.ID, TargetID: id, State: model.DeliveryTargetStatePending}
		require.NoError(t, db.Create(&row).Error)
		for _, name := range []string{"prepare", "apply", "readback", "activate"} {
			require.NoError(t, db.Create(&model.DeliveryStep{TargetID: row.ID, Name: name, State: model.DeliveryStepPending}).Error)
		}
	}
	_, err := s.tasks.CreateTask(b.TaskID, 0, TaskKindGitOpsDelivery, "publish", b.ManifestID, b.CreatedBy)
	require.NoError(t, err)
	ticket, _, err := s.approvals.SubmitApproval(SubmitApprovalParams{ApplicantUserID: b.CreatedBy, ApplicantKind: model.ApprovalApplicantHuman, Action: deliveryApprovalAction, TargetType: "delivery_batch", TargetID: fmt.Sprint(b.ID), Reason: "check order", Payload: deliveryApprovalPayload(&b, ids)})
	require.NoError(t, err)
	require.NoError(t, db.Model(&b).Update("approval_id", ticket.ID).Error)
	_, err = s.approvals.Withdraw(ticket.ID, b.CreatedBy)
	require.NoError(t, err)
	require.NoError(t, s.ReconcileDeliveryTickets(ticket.ID))
	var actual model.DeliveryBatch
	require.NoError(t, db.First(&actual, b.ID).Error)
	require.Equal(t, model.DeliveryBatchCancelled, actual.State)
}

func TestMissingPreimageCannotProveRuntime(t *testing.T) {
	row := model.DeliveryTarget{ID: 7}
	r := deliveryRecord{steps: map[uint]map[string]model.DeliveryStep{row.ID: {"apply": {Receipt: "written:1,unchanged:0"}}}}
	require.Nil(t, r.configChange(row, "velocity.toml"))
	require.False(t, r.singleConfig(row, "velocity.toml"))
	db := testdb.New(t)
	b := model.DeliveryBatch{UUID: uuid.NewString(), State: model.DeliveryBatchSucceeded, TaskID: "job", CreatedBy: 13}
	require.NoError(t, db.Create(&b).Error)
	proof := &model.DeliveryVerification{Kind: runtimeVerified}
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return saveVerification(tx, b, proof) }))
	require.ErrorIs(t, db.Transaction(func(tx *gorm.DB) error { return saveVerification(tx, b, proof) }), ErrDeliveryBatchState)
}

func TestVerifiedPipelineDoesNotExposeTask(t *testing.T) {
	db := testdb.New(t)
	now := time.Now()
	owner := uint(7)
	digest := strings.Repeat("c", 64)
	target := model.Instance{Name: "example", UUID: uuid.NewString(), Tags: `["environment:test","namespace:test"]`}
	require.NoError(t, db.Create(&target).Error)
	require.NoError(t, db.Create(&model.GroupInstance{GroupID: 3, InstanceID: target.ID}).Error)
	start := now.Add(-time.Minute)
	b := model.DeliveryBatch{UUID: uuid.NewString(), CreatedBy: owner, State: model.DeliveryBatchSucceeded, Mode: "auto", ManifestDigest: digest, TaskID: "example", UpdatedAt: now.Add(-2 * time.Minute),
		Verification: &model.DeliveryVerification{Kind: runtimeVerified, CheckedAt: now, ManifestDigest: digest, Generation: digest, ProcessStartedAt: &start, ObservedMax: 60, FileCount: 1, TargetCount: 1}}
	require.NoError(t, db.Create(&b).Error)
	require.NoError(t, db.Create(&model.Task{TaskID: b.TaskID, CreatedBy: owner, Kind: TaskKindGitOpsDelivery, State: model.TaskStateSucceeded}).Error)
	require.NoError(t, db.Create(&model.DeliveryTarget{BatchID: b.ID, TargetID: target.ID, State: model.DeliveryTargetStateReadbackOK, ExpectedDigest: digest, AppliedDigest: digest}).Error)
	scope := InboxScope{Access: &UserAccess{UserID: owner, Nodes: map[string]struct{}{"release.read": {}, "instance.read": {}}, AccessibleGroups: map[uint]struct{}{3: {}}}, Auth: NewAuthzService(db)}
	feed := NewNotificationFeedService(db, NewNotificationService(db), NewAlertService(db))
	out, e := feed.Inbox(t.Context(), scope, InboxFilter{View: "pipelines"})
	require.NoError(t, e)
	require.Len(t, out.Items, 1)
	item := out.Items[0]
	require.Equal(t, runtimeVerified, item.State)
	require.Equal(t, 60, item.MaxPlayers)
	for _, step := range item.Steps {
		require.NotContains(t, step.Href, "/tasks")
	}
	scope.Access.UserID = 8
	out, e = feed.Inbox(t.Context(), scope, InboxFilter{View: "pipelines"})
	require.NoError(t, e)
	require.Empty(t, out.Items)
}

func TestPausedActivationRequiresEvidence(t *testing.T) {
	db := testdb.New(t)
	scope := InboxScope{Access: &UserAccess{UserID: 5, IsPlatformAdmin: true}, Auth: NewAuthzService(db)}
	feed := NewNotificationFeedService(db, NewNotificationService(db), NewAlertService(db))
	i := model.Instance{Name: "sample", UUID: uuid.NewString(), Tags: `["environment:test"]`}
	require.NoError(t, db.Create(&i).Error)
	b := model.DeliveryBatch{UUID: uuid.NewString(), CreatedBy: 5, State: model.DeliveryBatchPaused}
	require.NoError(t, db.Create(&b).Error)
	target := model.DeliveryTarget{BatchID: b.ID, TargetID: i.ID, State: model.DeliveryTargetStateActivated}
	require.NoError(t, db.Create(&target).Error)
	step := model.DeliveryStep{TargetID: target.ID, Name: "activate", State: model.DeliveryStepSucceeded, Receipt: "disk_written_pending_restart:1"}
	require.NoError(t, db.Create(&step).Error)
	for _, want := range []string{"unconfirmed", "failed"} {
		r, e := feed.Inbox(t.Context(), scope, InboxFilter{View: "pipelines"})
		require.NoError(t, e)
		require.Len(t, r.Items, 1)
		require.Equal(t, "paused", r.Items[0].State)
		require.Len(t, r.Items[0].Steps, 1)
		require.Equal(t, want, r.Items[0].Steps[0].State)
		require.NoError(t, db.Model(&step).Update("state", model.DeliveryStepFailed).Error)
	}
}

func TestBackendProofBindsPlatformGenerationAndObservedSettings(t *testing.T) {
	for _, platform := range []string{"paper", "folia"} {
		t.Run(platform, func(t *testing.T) {
			cfg := runtimeDelta("server.properties", []byte("max-players=19\nmotd=A\n"), []byte("motd=B\nmax-players=20\n"))
			require.NotNil(t, cfg)
			now := time.Now()
			inst := model.Instance{UUID: uuid.NewString(), Role: model.InstanceRoleBackend, ServerPort: 25565, Tags: fmt.Sprintf(`["environment:test","namespace:test","platform:%s"]`, platform)}
			c := runtimeCandidate{inst: inst, platform: runtimePlatform(&inst), semantic: cfg.Semantic, max: 20, motd: cfg.MOTD, batch: model.DeliveryBatch{UpdatedAt: now.Add(-time.Minute)}}
			live := &workerpb.BackendObservation{ServerPort: 25565, ObservedMax: 20, ConfigDigest: strings.Repeat("f", 64), SemanticDigest: cfg.Semantic, MotdDigest: cfg.MOTD, ProcessStartedMs: now.Add(-time.Second).UnixMilli()}
			r := &workerpb.SafeLifecycleReceipt{ProcessId: uuid.NewString(), CheckedAtMs: now.UnixMilli(), State: "RUNNING", InstanceUuid: inst.UUID, Backend: live}
			proof := c.proof(r)
			require.NotNil(t, proof)
			require.True(t, proof.MOTDVerified)
			require.Equal(t, platform, proof.Platform)
			require.Equal(t, 20, proof.ObservedMax)
			p := JarPlan{Plugin: "Sample", Version: "1.0", Platform: platform}
			p.Settings.Semantic, p.Settings.Max, p.Settings.MOTD = c.semantic, 20, c.motd
			entry := &model.JarRuntimeEvidence{Plugin: "Sample", Version: "1.0", Enabled: true, Platform: platform}
			require.True(t, verifyJarBackend(&inst, p, proof.Generation, r, entry))
			require.False(t, verifyJarBackend(&inst, p, strings.Repeat("d", 64), r, entry))
			entry.Enabled = false
			require.False(t, verifyJarBackend(&inst, p, proof.Generation, r, entry))
			r.Backend = nil
			require.Nil(t, c.proof(r))
			r.Backend = live
			live.ObservedMax = 21
			require.Nil(t, c.proof(r))
			live.ObservedMax = 20
			live.MotdDigest = ""
			require.Nil(t, c.proof(r))
			live.MotdDigest = cfg.MOTD
			live.SemanticDigest = cfg.After
			require.Nil(t, c.proof(r))
			live.SemanticDigest = cfg.Semantic
			live.ProcessStartedMs = c.batch.UpdatedAt.UnixMilli()
			require.Nil(t, c.proof(r))
			inst.Tags = `["platform:paper","platform:folia"]`
			require.Empty(t, runtimePlatform(&inst))
			inst.Tags = `["platform:velocity"]`
			require.Empty(t, runtimePlatform(&inst))
		})
	}
}

func TestDeliveryVisibilityRequiresAllTargetsBeforePaging(t *testing.T) {
	db := testdb.New(t)
	s := NewDeliveryService(db, nil, nil)
	var visible uint
	for n, ids := range [][]uint{{3}, {3, 5}, {5}, {}} {
		b := model.DeliveryBatch{UUID: uuid.NewString(), IdempotencyKey: uuid.NewString(), State: model.DeliveryBatchSucceeded}
		require.NoError(t, db.Create(&b).Error)
		for _, id := range ids {
			require.NoError(t, db.Create(&model.DeliveryTarget{BatchID: b.ID, TargetID: id}).Error)
		}
		if n == 0 {
			visible = b.ID
		}
		require.Equal(t, n == 0, s.BatchVisible(b.ID, []uint{3}, true))
		require.False(t, s.BatchVisible(b.ID, nil, true))
	}
	rows, total, e := s.ListVisible("", "", 1, 1, []uint{3}, true)
	require.NoError(t, e)
	require.EqualValues(t, 1, total)
	require.Len(t, rows, 1)
	require.Equal(t, visible, rows[0].ID)
}

func TestDeliveryScopeTracksDeployment(t *testing.T) {
	db := testdb.New(t)
	auth := NewAuthzService(db)
	auth.SetDeployment(&Deployment{Role: DevelopmentPlane})
	i := model.Instance{Name: "sample", UUID: uuid.NewString(), Tags: `["environment:test","namespace:test"]`}
	require.NoError(t, db.Create(&i).Error)
	require.NoError(t, db.Create(&model.GroupInstance{GroupID: 1, InstanceID: i.ID}).Error)
	for _, a := range []*UserAccess{{IsPlatformAdmin: true}, {AccessibleGroups: map[uint]struct{}{1: {}}}} {
		for _, probe := range []struct {
			tags    string
			allowed bool
		}{
			{`["environment:test","namespace:test"]`, true},
			{`["environment:prod","namespace:prod"]`, false},
			{`["environment:test","namespace:prod"]`, false},
		} {
			require.NoError(t, db.Model(&i).Update("tags", probe.tags).Error)
			ids, scoped, e := auth.DeliveryScope(a)
			require.NoError(t, e)
			require.True(t, scoped)
			require.Equal(t, probe.allowed, slices.Contains(ids, i.ID))
		}
	}
}

func TestInterruptedPairReleasesOnlyAfterTicketRecovery(t *testing.T) {
	for _, state := range []model.DeliveryBatchState{model.DeliveryBatchPreparing, model.DeliveryBatchApplying} {
		t.Run(string(state), func(t *testing.T) {
			db := testdb.New(t)
			tickets := NewApprovalService(db)
			tasks := NewTaskService(db)
			s := NewDeliveryService(db, tasks, tickets)
			b := model.DeliveryBatch{UUID: uuid.NewString(), TaskID: uuid.NewString(), CreatedBy: 3, State: state, JarLockID: strings.Repeat("f", 64)}
			require.NoError(t, db.Create(&b).Error)
			_, e := tasks.CreateTask(b.TaskID, 0, TaskKindGitOpsDelivery, "publish", "sample", b.CreatedBy)
			require.NoError(t, e)
			ticket := model.ApprovalTicket{Action: deliveryApprovalAction, ApplicantUserID: b.CreatedBy, TargetID: fmt.Sprint(b.ID), TargetType: "delivery_batch", Status: model.ApprovalStatusExecuting}
			require.NoError(t, db.Create(&ticket).Error)
			require.NoError(t, db.Model(&b).Update("approval_id", ticket.ID).Error)
			target := model.DeliveryTarget{TargetID: 5, BatchID: b.ID, AppliedDigest: strings.Repeat("e", 64), State: model.DeliveryTargetStateReadbackOK}
			require.NoError(t, db.Create(&target).Error)
			require.NoError(t, s.RecoverInterruptedPairs(t.Context()))
			require.True(t, applyingPair(db, target.TargetID))
			_, _, e = tickets.RecoverInterruptedExecutions()
			require.NoError(t, e)
			for range 3 {
				require.NoError(t, s.RecoverInterruptedPairs(t.Context()))
			}
			require.False(t, applyingPair(db, target.TargetID))
			var row model.DeliveryTarget
			require.NoError(t, db.First(&row, target.ID).Error)
			require.Equal(t, target.AppliedDigest, row.AppliedDigest)
			require.Equal(t, "PAIRED_DELIVERY_UNCONFIRMED", row.LastError)
			var events []model.DeliveryEvent
			require.NoError(t, db.Where("batch_id=?", b.ID).Find(&events).Error)
			require.Len(t, events, 1)
			require.Equal(t, "delivery.interrupted", events[0].Kind)
			var job model.Task
			require.NoError(t, db.Where("task_id=?", b.TaskID).First(&job).Error)
			require.Equal(t, model.TaskStateFailed, job.State)
			require.Error(t, s.Execute(b.ID))
		})
	}
}

func TestOwnDeliveryNeedsLiveDevelopmentAdmin(t *testing.T) {
	for _, mode := range []string{"allow", "closed", "member", "token", "agent", "revoked", "changed-target", "direct"} {
		t.Run(mode, func(t *testing.T) {
			db := testdb.New(t)
			a := NewApprovalService(db)
			svc := NewDeliveryService(db, NewTaskService(db), a)
			svc.SetDevMode(mode != "closed")
			svc.SetDeployment(&Deployment{Role: DevelopmentPlane})
			svc.RegisterApproval(nil, func(owner, reviewer uint, ids []uint) bool { return owner == reviewer && len(ids) == 1 })
			user := model.User{Username: "example", Role: model.RolePlatformAdmin}
			if mode == "member" {
				user.Role = model.RoleMember
			}
			require.NoError(t, db.Create(&user).Error)
			i := model.Instance{Name: "example", UUID: uuid.NewString(), Tags: `["environment:test","namespace:test"]`, Status: model.InstanceStatusRunning}
			require.NoError(t, db.Create(&i).Error)
			m := model.ReleaseManifest{CreatedBy: user.ID, Environment: "test", Revision: 1, State: "verified", Digest: strings.Repeat("a", 64)}
			require.NoError(t, db.Create(&m).Error)
			require.NoError(t, db.Create(&model.ReleaseManifestTargetSnapshot{ManifestID: m.ID, TargetID: i.ID, Authorized: true, Online: true}).Error)
			require.NoError(t, db.Create(&model.ReleaseManifestItem{ManifestID: m.ID, Kind: "config", TargetID: i.ID, Source: "git", Path: "server.properties", Digest: strings.Repeat("a", 64)}).Error)
			b, _, e := svc.Create(DeliveryInput{ManifestID: fmt.Sprint(m.ID), TargetIDs: []uint{i.ID}, Mode: "approval", IdempotencyKey: uuid.NewString()}, user.ID)
			require.NoError(t, e)
			ticket, e := a.GetApproval(*b.ApprovalID, nil)
			require.NoError(t, e)
			if mode == "direct" {
				_, e = svc.Approve(b.ID, 1, "确认", user.ID)
				require.NoError(t, e)
				return
			}
			request := DecideApprovalParams{TicketID: ticket.ID, ActorUserID: user.ID, ActorCanSelfDecide: true, Approve: true, ActorIsAgent: mode == "agent", ActorIsUserToken: mode == "token"}
			require.Equal(t, mode != "closed" && mode != "member", a.CanReviewOwnDelivery(ticket, user.ID))
			_, e = a.Decide(t.Context(), request)
			switch mode {
			case "closed", "member":
				require.ErrorIs(t, e, ErrApprovalSelfDecision)
				return
			case "agent", "token":
				require.ErrorIs(t, e, ErrApprovalAgentCannotDecide)
				return
			}
			require.NoError(t, e)
			_, e = a.ClaimForExecution(t.Context(), ticket.ID)
			require.NoError(t, e)
			claimed, e := a.GetApproval(ticket.ID, nil)
			require.NoError(t, e)
			require.NoError(t, svc.validateDeliveryTicket(b, 0, claimed))
			if mode == "revoked" {
				require.NoError(t, db.Model(&user).Update("role", model.RoleMember).Error)
			}
			if mode == "changed-target" {
				require.NoError(t, db.Model(&i).Update("tags", `["environment:prod","namespace:prod"]`).Error)
			}
			if mode != "allow" {
				require.Error(t, svc.validateDeliveryTicket(b, 0, claimed))
			}
		})
	}
}
