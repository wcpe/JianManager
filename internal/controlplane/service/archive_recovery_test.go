package service

import (
	"context"
	"encoding/json"
	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
	"testing"
	"time"
)

func TestArchiveJobSeparateHumanRolesAndRevision(t *testing.T) {
	desk, _, _ := newDesk(t)
	require.NoError(t, desk.db.AutoMigrate(&model.ArchiveJob{}))
	desk.ArchiveAccess = func(actor, group uint, review bool) bool { return group == 3 && (actor == 7 || actor == 8 && review) }
	job := model.ArchiveJob{Kind: "purge", Source: 4, Destination: 4, GroupID: 3, OwnerID: 7, Name: "test-old", State: "review", Revision: 1, Digest: deskDigest("test")}
	require.NoError(t, desk.db.Create(&job).Error)
	a := ArchiveInput{Confirmation: jobView(job).Confirmation, Revision: 1, Digest: job.Digest}
	for _, action := range []string{"approve", "execute"} {
		_, e := desk.ActArchive(t.Context(), 7, job.ID, action, a)
		require.Error(t, e)
	}
	_, e := desk.ActArchive(t.Context(), 9, job.ID, "reject", a)
	require.Error(t, e)
	out, e := desk.ActArchive(t.Context(), 8, job.ID, "reject", a)
	require.NoError(t, e)
	require.Equal(t, "rejected", out.State)
	_, e = desk.ActArchive(t.Context(), 7, job.ID, "cancel", a)
	require.Error(t, e)
}

func TestRebuildRejectsArbitraryLaunchCommands(t *testing.T) {
	spec := LaunchSpec{CoreKind: "vanilla", CoreJar: "server.jar", MemoryMb: 768}
	raw, _ := json.Marshal(spec)
	cmd, e := deriveStartCommand(&spec)
	require.NoError(t, e)
	i := &model.Instance{Name: "test-before", Type: model.InstanceTypeMinecraftJava, Role: model.InstanceRoleBackend, ProcessType: model.ProcessTypeDaemon, LaunchSpec: string(raw), StartCommand: cmd, ServerPort: 21230}
	require.NoError(t, validateRebuild(i, "test-after"))
	for _, k := range []string{"prod-after", "test-before", "test-../escape"} {
		require.Error(t, validateRebuild(i, k))
	}
	i.StartCommand += " extra"
	require.Error(t, validateRebuild(i, "test-after"))
}

func TestInterruptedOperationsRevokeDelegationAndHoldThroughRestart(t *testing.T) {
	s, _, _ := newDesk(t)
	db := s.db
	require.NoError(t, db.AutoMigrate(&model.OperationPlan{}, &model.ArchiveJob{}, &model.OperationHold{}))
	o := model.OperationPlan{Kind: "drain", State: "held", Busy: "stop", Revision: 4, Delegated: true, TargetID: 2}
	require.NoError(t, db.Create(&o).Error)
	require.NoError(t, db.Create(&model.OperationHold{OperationID: o.ID, InstanceID: 2}).Error)
	job := model.ArchiveJob{Kind: "purge", State: "running", Revision: 2}
	require.NoError(t, db.Create(&job).Error)
	for range 3 {
		require.NoError(t, s.Recover())
		var current model.OperationPlan
		require.NoError(t, db.First(&current, o.ID).Error)
		require.Empty(t, current.Busy)
		require.Equal(t, "CHECK_STATE", current.Failure)
		require.False(t, current.Delegated)
		require.EqualValues(t, 5, current.Revision)
		require.Equal(t, "held", current.State)
		require.True(t, opHold(db, 2))
		var task model.ArchiveJob
		require.NoError(t, db.First(&task, job.ID).Error)
		require.Equal(t, "interrupted", task.State)
		require.EqualValues(t, 3, task.Revision)
	}
}

func TestRetentionProtectsRetirementAndRemainingReplica(t *testing.T) {
	s, _, _ := newDesk(t)
	db := s.db
	require.NoError(t, db.AutoMigrate(&model.OperationPlan{}, &model.ArchiveJob{}, &model.OperationHold{}, &model.InstanceSnapshot{}, &model.Backup{}))
	back := model.Backup{InstanceID: 2, Status: model.BackupStatusCompleted}
	require.NoError(t, db.Create(&back).Error)
	snap := model.InstanceSnapshot{InstanceID: 2, RootBackupID: back.ID, Kind: model.SnapshotKindManual, State: model.SnapshotStateCompleted, CreatedAt: time.Now().AddDate(0, 0, -65)}
	require.NoError(t, db.Create(&snap).Error)
	scope := scopePlan{Members: []opMember{{ID: 2, NodeID: 1, Role: "target"}}}
	raw, _ := json.Marshal(scope)
	h, _ := json.Marshal(operationLog{Backups: map[uint]uint{2: snap.ID}})
	o := model.OperationPlan{TargetID: 2, OwnerID: 7, Kind: "retire", State: "detached", Scope: string(raw), Receipts: string(h), Reason: "test"}
	o.Digest = deskDigest([]any{o.OwnerID, o.AgentToken, o.Kind, o.Reason, scope})
	require.NoError(t, db.Create(&o).Error)
	svc := NewSnapshotService(db, NewBackupService(db, nil), nil)
	require.True(t, nodeHasRetiredData(db, 1))
	for _, r := range []model.ArchiveJob{{Kind: "copy", Source: 1, Destination: 2}, {Kind: "purge", Source: 1, Destination: 1}} {
		r.ArchiveID = o.ID
		r.State = "completed"
		require.NoError(t, db.Create(&r).Error)
	}
	require.False(t, nodeHasRetiredData(db, 1))
	require.True(t, nodeHasRetiredData(db, 2))
	n := model.Node{ID: 2, UUID: "example-replica", Name: "replica", Status: model.NodeStatusOffline}
	require.NoError(t, db.Create(&n).Error)
	_, err := NewNodeService(db).Delete(2, true)
	require.ErrorContains(t, err, "归档")
	require.Zero(t, svc.pruneInstanceOnce(2))
	require.ErrorIs(t, svc.Delete(snap.ID), ErrDeskBlocked)
	require.ErrorIs(t, svc.backups.Delete(back.ID), ErrDeskBlocked)
	require.ErrorIs(t, svc.backups.DeleteForSnapshotCascade(back.ID), ErrDeskBlocked)
	require.NoError(t, db.Create(&model.ArchiveJob{ArchiveID: o.ID, Kind: "purge", State: "completed", Source: 2, Destination: 2}).Error)
	require.False(t, nodeHasRetiredData(db, 2))
	require.False(t, retiredSnapshotHeld(db, &snap))
}

func TestMaintenanceHoldStopsAlternateWriters(t *testing.T) {
	svc, id := newBatchGateHarness(t)
	db := svc.db
	require.NoError(t, db.AutoMigrate(&model.OperationHold{}))
	var inst model.Instance
	require.NoError(t, db.First(&inst, id).Error)
	term := NewTerminalService(db, "", "")
	require.True(t, term.terminalInputAllowed(inst.UUID))
	require.NoError(t, db.Create(&model.OperationHold{InstanceID: id, OperationID: 37}).Error)
	require.False(t, term.terminalInputAllowed(inst.UUID))
	for _, request := range []InstanceBatchRequest{{Action: InstanceBatchStart}, {Action: InstanceBatchCommand, Command: "list"}, {Action: InstanceBatchStop, drainNodeID: inst.NodeID}} {
		require.ErrorIs(t, svc.delegateBatchOne(request, &inst), ErrDeskBlocked)
	}
	_, e := NewScheduleService(db).Create(CreateScheduleRequest{InstanceID: id, Action: "start"})
	require.ErrorIs(t, e, ErrDeskBlocked)
	require.ErrorIs(t, NewScheduleExecutorImpl(db, nil, nil, nil).ExecuteSchedule(&model.Schedule{InstanceID: id, Action: "command"}), ErrDeskBlocked)
}

func TestLostArchiveAcknowledgementReconcilesWithoutReplay(t *testing.T) {
	for _, kind := range []string{"copy", "purge"} {
		t.Run(kind, func(t *testing.T) {
			require.Equal(t, "interrupted", archiveResult(archiveMutationReceipt(kind, nil, context.DeadlineExceeded)))
			require.Equal(t, "interrupted", archiveResult(archiveMutationReceipt(kind, nil, nil)))
			_, _, e := reconcileReplica(kind, &workerpb.VerifyArchiveResponse{})
			require.ErrorIs(t, e, ErrDeskBlocked)
			_, _, e = reconcileReplica(kind, &workerpb.VerifyArchiveResponse{Absent: true, Verified: true, RestoredFiles: 3})
			require.ErrorIs(t, e, ErrDeskBlocked)
			exists := &workerpb.VerifyArchiveResponse{Verified: true, RestoredFiles: 3}
			missing := &workerpb.VerifyArchiveResponse{Absent: true}
			committed, unchanged := exists, missing
			if kind == "purge" {
				committed, unchanged = missing, exists
			}
			state, _, e := reconcileReplica(kind, committed)
			require.NoError(t, e)
			require.Equal(t, "completed", state)
			state, _, e = reconcileReplica(kind, unchanged)
			require.NoError(t, e)
			require.Equal(t, "failed", state)
		})
	}
}
