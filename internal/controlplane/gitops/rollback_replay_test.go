package gitops

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// 只替代执行器。历史清单、重放清单、审批及交付回执均通过隔离库中的真实模型校验。
type replayFixture struct {
	afterQueue         func()
	t                  *testing.T
	db                 *gorm.DB
	ctx                context.Context
	manifests          *ManifestService
	svc                *RollbackService
	history            model.ReleaseManifest
	input              RollbackCreateRequest
	managed            model.GitOpsManagedFile
	files              map[string]string
	queued, started    int
	queueErr, startErr error
	batchState         model.DeliveryBatchState
	targetState        model.DeliveryTargetState
}

func newReplayFixture(t *testing.T) *replayFixture {
	t.Helper()
	return replayTargets(t, false)
}

func replayTargets(t *testing.T, withProxy bool) *replayFixture {
	t.Helper()
	const root = "environments/test/instances/server/"
	const body = "motd=sample"
	files := map[string]string{
		root + "instance.yaml": `apiVersion: jianmanager.io/v1alpha1
kind: MinecraftInstance
metadata: {id: server, namespace: test, environment: test, role: backend}
spec:
  type: minecraft-folia
  runtimePath: runtime/server
  serverPort: 25561
  beacon: {namespace: test, serverId: server}
  sync: {filesRoot: files, allowedPaths: [server.properties, 'config/**']}
`,
		root + "files/server.properties": body,
	}
	manifests, ctx, in := topologyReleaseFixture(t, files)
	db := manifests.db
	require.NoError(t, db.AutoMigrate(&model.GitOpsManagedFile{}, &model.RollbackOrder{}, &model.RollbackTarget{},
		&model.DeliveryBatch{}, &model.DeliveryTarget{}))
	proxy, id := in.TargetIDs[0], in.TargetIDs[1]
	in.TargetIDs = []uint{id}
	in.ArtifactLockID = ""
	in.Environment = "test"
	require.NoError(t, db.Model(&model.Instance{}).Where("id = ?", id).Updates(map[string]any{
		"server_port": 25561, "work_dir": "runtime/server", "tags": `["environment:test","namespace:test"]`,
	}).Error)

	row := model.GitOpsManagedFile{InstanceID: id, Path: "server.properties", Environment: in.Environment,
		RepoPath: root + "files/server.properties", SourceID: singletonID, BindingRevision: in.ExpectedRevision,
		SourceCommit: in.SourceCommit, SourceTree: remoteTree, ExpectedHash: importSum(body), BatchID: 1, EntryID: 1}
	require.NoError(t, db.Create(&row).Error)
	var proxyRow model.GitOpsManagedFile
	if withProxy {
		const proxyRoot = "environments/test/instances/proxy/"
		files[proxyRoot+"instance.yaml"] = `apiVersion: jianmanager.io/v1alpha1
kind: MinecraftInstance
metadata: {id: proxy, namespace: test, environment: test, role: proxy}
spec:
  type: proxy-velocity
  runtimePath: runtime/proxy
  serverPort: 25562
  beacon: {namespace: test, serverId: proxy}
  sync: {filesRoot: files, allowedPaths: [velocity.toml]}
`
		files[proxyRoot+"files/velocity.toml"] = "show-max-players = 18"
		require.NoError(t, db.Model(&model.Instance{}).Where("id = ?", proxy).Updates(map[string]any{
			"server_port": 25562, "work_dir": "runtime/proxy", "tags": `["environment:test","namespace:test","platform:velocity"]`,
		}).Error)
		proxyRow = row
		proxyRow.ID, proxyRow.InstanceID, proxyRow.BatchID, proxyRow.EntryID = 0, proxy, 3, 3
		proxyRow.Path, proxyRow.RepoPath = "velocity.toml", proxyRoot+"files/velocity.toml"
		proxyRow.ExpectedHash = importSum(files[proxyRow.RepoPath])
		require.NoError(t, db.Create(&proxyRow).Error)
		in.TargetIDs = append(in.TargetIDs, proxy)
	}
	created, err := manifests.Create(ctx, 7, in)
	require.NoError(t, err)
	proof, err := manifests.Verify(ctx, 7, created.Manifest.ID)
	require.NoError(t, err)
	require.Equal(t, ManifestStateVerified, proof.State, proof.Reasons)
	history, err := manifests.Get(ctx, created.Manifest.ID)
	require.NoError(t, err)
	old := model.DeliveryBatch{UUID: "example-history", CreatedBy: 7, ManifestID: fmt.Sprint(history.ID),
		ManifestDigest: history.Digest, IdempotencyKey: "history-delivery", Mode: "auto", State: model.DeliveryBatchSucceeded}
	require.NoError(t, db.Create(&old).Error)
	require.NoError(t, db.Create(&model.DeliveryTarget{BatchID: old.ID, TargetID: id, State: model.DeliveryTargetStateReadbackOK,
		ExpectedDigest: row.ExpectedHash, AppliedDigest: row.ExpectedHash}).Error)

	if withProxy {
		require.NoError(t, db.Create(&model.DeliveryTarget{BatchID: old.ID, TargetID: proxy, State: model.DeliveryTargetStateReadbackOK,
			ExpectedDigest: proxyRow.ExpectedHash, AppliedDigest: proxyRow.ExpectedHash}).Error)
		// 后一批确实交付过，但它只覆盖后端，不能替代整组的前序清单。
		single := in
		single.TargetIDs = []uint{id}
		subset, err := manifests.Create(ctx, 7, single)
		require.NoError(t, err)
		proof, err := manifests.Verify(ctx, 7, subset.Manifest.ID)
		require.NoError(t, err)
		require.Equal(t, ManifestStateVerified, proof.State, proof.Reasons)
		last := model.DeliveryBatch{UUID: "example-partial", CreatedBy: 7, ManifestID: fmt.Sprint(subset.Manifest.ID),
			ManifestDigest: subset.Manifest.Digest, IdempotencyKey: "partial-delivery", Mode: "auto", State: model.DeliveryBatchSucceeded}
		require.NoError(t, db.Create(&last).Error)
		require.NoError(t, db.Create(&model.DeliveryTarget{BatchID: last.ID, TargetID: id, State: model.DeliveryTargetStateReadbackOK,
			ExpectedDigest: row.ExpectedHash, AppliedDigest: row.ExpectedHash}).Error)
	}

	// 模拟恢复提交已经确认接管，原提交的内容和交付记录仍独立保留。
	require.NoError(t, db.Model(&model.GitOpsSource{}).Where("id = ?", singletonID).
		Updates(map[string]any{"commit_sha": remoteTip, "tree_sha": remoteNewTree}).Error)
	row.SourceCommit, row.SourceTree, row.BatchID, row.EntryID = remoteTip, remoteNewTree, 2, 2
	require.NoError(t, db.Save(&row).Error)
	if withProxy {
		proxyRow.SourceCommit, proxyRow.SourceTree, proxyRow.BatchID, proxyRow.EntryID = remoteTip, remoteNewTree, 4, 4
		require.NoError(t, db.Save(&proxyRow).Error)
	}
	remote, _ := remoteFixture(t, func(req *http.Request, route string) *http.Response {
		require.Equal(t, http.MethodGet, req.Method)
		switch route {
		case "git/commits/" + remoteTip:
			return response(200, remoteObject(remoteTip, remoteNewTree, remoteBase))
		case "git/trees/" + remoteNewTree + "?recursive=1":
			var entries []string
			for name, text := range files {
				entries = append(entries, fixtureEntry(name, "100644", text))
			}
			return remoteListing(remoteNewTree, entries...)
		}
		for _, text := range files {
			if route == "git/blobs/"+fixtureBlobSHA(text) {
				return fixtureBlob(text)
			}
		}
		t.Fatal("unexpected remote request")
		return nil
	})
	manifests.remote = &Service{ctx: ctx, store: repository{db}, github: remote.github}
	f := &replayFixture{t: t, db: db, ctx: ctx, manifests: manifests, history: *history, managed: row, files: files,
		input:      RollbackCreateRequest{Environment: in.Environment, TargetManifestID: history.ID, TargetIDs: in.TargetIDs, IdempotencyKey: "example-replay"},
		batchState: model.DeliveryBatchSucceeded, targetState: model.DeliveryTargetStateReadbackOK}
	f.svc = NewRollbackService(db).WithReplay(manifests, f)
	return f
}

func (f *replayFixture) allowed(id uint) bool { return slices.Contains(f.input.TargetIDs, id) }

func (f *replayFixture) create() *RollbackOrderView {
	f.t.Helper()
	o, reused, err := f.svc.Create(f.ctx, 7, f.input, f.allowed)
	require.NoError(f.t, err)
	require.False(f.t, reused)
	require.Equal(f.t, model.RollbackStatusAwaitingApproval, o.State)
	return o
}

func (f *replayFixture) approve(id uint) {
	f.t.Helper()
	o, err := f.svc.Approve(f.ctx, 8, id, f.history.Revision, "复核配置")
	require.NoError(f.t, err)
	require.Equal(f.t, model.RollbackStatusApproved, o.State)
	require.EqualValues(f.t, 8, o.ApprovedBy)
}

func (f *replayFixture) QueueRollback(ctx context.Context, o model.RollbackOrder, targets []uint) (uint, error) {
	f.t.Helper()
	f.queued++
	if f.queueErr != nil {
		return 0, f.queueErr
	}
	require.Equal(f.t, f.input.TargetIDs, targets)
	require.Equal(f.t, model.RollbackApprovalApproved, o.ApprovalState)
	require.NotEqual(f.t, o.CreatedBy, o.ApprovedBy)
	mid := fmt.Sprint(o.ReplayManifestID)
	items, _, err := f.manifests.Items(ctx, o.ReplayManifestID, "", "")
	require.NoError(f.t, err)
	require.Len(f.t, items, len(targets))
	batch := model.DeliveryBatch{UUID: "example-current", CreatedBy: o.CreatedBy, ManifestID: mid, ManifestDigest: o.ReplayDigest,
		IdempotencyKey: fmt.Sprintf("rollback-%d-%s", o.ID, o.RequestDigest), Mode: "auto", State: model.DeliveryBatchPending}
	require.NoError(f.t, f.db.Create(&batch).Error)
	for _, item := range items {
		require.Contains(f.t, targets, item.TargetID)
		content, err := f.manifests.ResolveContent(ctx, mid, item.TargetID, item.Path)
		require.NoError(f.t, err)
		require.Equal(f.t, item.Digest, ManifestDigest(content))
		row := model.DeliveryTarget{BatchID: batch.ID, TargetID: item.TargetID, State: model.DeliveryTargetStatePending, ExpectedDigest: ManifestDigest(content)}
		require.NoError(f.t, f.db.Create(&row).Error)
	}
	if f.afterQueue != nil {
		f.afterQueue()
	}
	return batch.ID, nil
}

func (f *replayFixture) StartRollback(bid uint) error {
	f.t.Helper()
	f.started++
	require.NoError(f.t, f.db.Model(&model.DeliveryBatch{}).Where("id = ?", bid).Update("state", f.batchState).Error)
	values := map[string]any{"state": f.targetState}
	if f.targetState == model.DeliveryTargetStateReadbackOK || f.targetState == model.DeliveryTargetStateActivated {
		values["applied_digest"] = gorm.Expr("expected_digest")
	}
	require.NoError(f.t, f.db.Model(&model.DeliveryTarget{}).Where("batch_id = ?", bid).Updates(values).Error)
	return f.startErr
}

func TestRollbackReplayApprovedCommitAndReadback(t *testing.T) {
	f := newReplayFixture(t)
	candidates, total, err := f.svc.Candidates(f.ctx, 7, f.input.Environment, f.managed.InstanceID, 1, 10)
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	require.Len(t, candidates, 1)
	require.True(t, candidates[0].Available)
	require.Equal(t, f.input.TargetIDs, candidates[0].TargetIDs)
	o := f.create()
	require.Equal(t, remoteTip, o.GitCommit)
	require.NotEqual(t, o.TargetManifestID, o.ReplayManifestID)
	require.Equal(t, f.history.ID, o.SourceManifestID)
	require.Equal(t, f.history.Digest, o.HistoryDigest)
	current, err := f.manifests.Get(f.ctx, o.ReplayManifestID)
	require.NoError(t, err)
	require.Equal(t, ManifestStateVerified, current.State)
	require.Equal(t, o.ReplayDigest, current.Digest)
	require.NotEqual(t, o.HistoryDigest, o.ReplayDigest)
	require.Equal(t, remoteNewTree, current.SourceTree)
	f.approve(o.ID)
	done, err := f.svc.Execute(f.ctx, 8, o.ID, f.allowed)
	require.NoError(t, err)
	require.Positive(t, done.DeliveryID)
	require.Equal(t, model.RollbackStatusSucceeded, done.State)
	targets, _, err := f.svc.Targets(f.ctx, 7, o.ID, "", 1, 10)
	require.NoError(t, err)
	require.Len(t, targets, 1)
	require.Equal(t, "disk_written_pending_restart", targets[0].Reason)
	require.Equal(t, model.RollbackStatusSucceeded, targets[0].State)
	repeated, err := f.svc.Execute(f.ctx, 7, o.ID, f.allowed)
	require.NoError(t, err)
	require.Equal(t, done.DeliveryID, repeated.DeliveryID)
	require.Equal(t, 1, f.queued)
	require.Equal(t, 1, f.started)
}

func TestRollbackReplayAccessAndApproval(t *testing.T) {
	f := newReplayFixture(t)
	deny := func(uint) bool { return false }
	restricted := WithManifestTargetAccess(f.ctx, deny)
	hidden, total, err := f.svc.Candidates(restricted, 7, "test", 0, 1, 10)
	require.NoError(t, err)
	require.Empty(t, hidden)
	require.Zero(t, total)
	_, _, err = f.svc.Create(f.ctx, 7, f.input, deny)
	require.Error(t, err)
	_, _, err = f.svc.Create(f.ctx, 8, f.input, f.allowed)
	require.ErrorIs(t, err, ErrNotFound)
	o := f.create()
	_, _, err = f.svc.Create(f.ctx, 7, f.input, deny)
	require.ErrorIs(t, err, ErrForbidden)
	_, err = f.svc.Approve(f.ctx, 7, o.ID, f.history.Revision, "自审")
	require.ErrorIs(t, err, ErrForbidden)
	_, err = f.svc.Approve(f.ctx, 8, o.ID, f.history.Revision+1, "修订过期")
	require.ErrorIs(t, err, ErrApprovalStale)
	_, err = f.svc.Approve(restricted, 8, o.ID, f.history.Revision, "无目标权限")
	require.Error(t, err)
	_, err = f.svc.Execute(f.ctx, 7, o.ID, f.allowed)
	require.ErrorIs(t, err, ErrRollbackConflict)
	f.approve(o.ID)
	for _, actor := range []uint{0, 9} {
		_, err = f.svc.Execute(f.ctx, actor, o.ID, f.allowed)
		require.ErrorIs(t, err, ErrForbidden)
	}
	_, err = f.svc.Execute(restricted, 8, o.ID, f.allowed)
	require.ErrorIs(t, err, ErrForbidden)
	_, err = f.svc.Execute(f.ctx, 7, o.ID, deny)
	require.ErrorIs(t, err, ErrForbidden)
	require.Zero(t, f.queued)
}

func TestRollbackReplayGuardsBeforeApproval(t *testing.T) {
	for _, kind := range []string{"no_delivery", "old_commit", "new_content", "binding", "unavailable_lock", "bad_receipt", "unrelated_digest", "not_ready", "wrong_snapshot"} {
		t.Run(kind, func(t *testing.T) {
			f := newReplayFixture(t)
			var update *gorm.DB
			switch kind {
			case "no_delivery":
				update = f.db.Model(&model.DeliveryBatch{}).Where("created_by = ?", 7).Update("state", model.DeliveryBatchFailed)
			case "old_commit":
				update = f.db.Model(&model.GitOpsSource{}).Where("id = ?", singletonID).Update("commit_sha", f.history.SourceCommit)
			case "new_content":
				f.files[f.managed.RepoPath] = "motd=drifted"
				update = f.db.Model(&f.managed).Update("expected_hash", importSum("motd=drifted"))
			case "binding":
				update = f.db.Model(&f.managed).Update("source_tree", remoteTree)
			case "unavailable_lock":
				update = f.db.Model(&model.ReleaseArtifactLock{}).Where("id = ?", f.history.ArtifactLockID).Update("available", false)
			case "bad_receipt":
				update = f.db.Model(&model.DeliveryTarget{}).Where("target_id = ?", f.managed.InstanceID).Update("applied_digest", importSum("other"))
			case "unrelated_digest":
				update = f.db.Model(&model.DeliveryTarget{}).Where("target_id = ?", f.managed.InstanceID).Updates(map[string]any{
					"expected_digest": importSum("unrelated"), "applied_digest": importSum("unrelated"),
				})
			case "not_ready":
				update = f.db.Model(&model.GitOpsSource{}).Where("id = ?", singletonID).Update("state", "failed")
			case "wrong_snapshot":
				update = f.db.Model(&model.ReleaseManifestTargetSnapshot{}).Where("manifest_id = ?", f.history.ID).Update("snapshot_digest", importSum("other"))
			}
			require.NoError(t, update.Error)
			require.EqualValues(t, 1, update.RowsAffected)
			_, _, err := f.svc.Create(f.ctx, 7, f.input, f.allowed)
			require.Error(t, err)
			var count int64
			require.NoError(t, f.db.Model(&model.RollbackOrder{}).Count(&count).Error)
			require.Zero(t, count)
		})
	}
}

func TestRollbackReplayRechecksOnApprovalAndExecute(t *testing.T) {
	for _, kind := range []string{"old_items", "new_items", "history_receipt", "projection", "source", "not_ready", "lifecycle"} {
		for _, phase := range []string{"approve", "execute"} {
			t.Run(kind+"_"+phase, func(t *testing.T) {
				f := newReplayFixture(t)
				o := f.create()
				if phase == "execute" {
					f.approve(o.ID)
				}
				var change *gorm.DB
				switch kind {
				case "old_items", "new_items":
					mid := o.TargetManifestID
					if kind == "new_items" {
						mid = o.ReplayManifestID
					}
					change = f.db.Model(&model.ReleaseManifestItem{}).Where("manifest_id = ?", mid).Update("digest", importSum("unexpected"))
				case "history_receipt":
					change = f.db.Model(&model.DeliveryTarget{}).Where("target_id = ?", f.managed.InstanceID).Update("state", model.DeliveryTargetStatePending)
				case "projection":
					change = f.db.Model(&f.managed).Update("expected_hash", importSum("changed"))
				case "source":
					change = f.db.Model(&model.GitOpsSource{}).Where("id = ?", singletonID).Update("commit_sha", remoteRoot)
				case "not_ready":
					change = f.db.Model(&model.GitOpsSource{}).Where("id = ?", singletonID).Update("state", "failed")
				case "lifecycle":
					change = f.db.Model(&model.Instance{}).Where("id = ?", f.managed.InstanceID).Update("lifecycle_revision", gorm.Expr("lifecycle_revision + 1"))
				}
				require.NoError(t, change.Error)
				require.EqualValues(t, 1, change.RowsAffected)
				var err error
				if phase == "execute" {
					_, err = f.svc.Execute(f.ctx, 8, o.ID, f.allowed)
				} else {
					_, err = f.svc.Approve(f.ctx, 8, o.ID, f.history.Revision, "复核")
				}
				require.Error(t, err)
				require.Zero(t, f.queued)
				require.Zero(t, f.started)
			})
		}
	}
}

func TestRollbackReplayReflectsDeliveryStates(t *testing.T) {
	tests := []struct {
		name         string
		batch        model.DeliveryBatchState
		target       model.DeliveryTargetState
		want         model.RollbackOrderStatus
		code, reason string
	}{
		{"wait", model.DeliveryBatchAwaitingApproval, model.DeliveryTargetStatePending, model.RollbackStatusPaused, "DELIVERY_APPROVAL_REQUIRED", ""},
		{"pause", model.DeliveryBatchPaused, model.DeliveryTargetStatePending, model.RollbackStatusPaused, "DELIVERY_PAUSED", ""},
		{"failed", model.DeliveryBatchFailed, model.DeliveryTargetStateFailed, model.RollbackStatusFailed, "DELIVERY_FAILED", ""},
		{"cancelled", model.DeliveryBatchCancelled, model.DeliveryTargetStatePending, model.RollbackStatusFailed, "DELIVERY_FAILED", ""},
		{"applied", model.DeliveryBatchApplying, model.DeliveryTargetStateApplied, model.RollbackStatusRunning, "", ""},
		{"active", model.DeliveryBatchSucceeded, model.DeliveryTargetStateActivated, model.RollbackStatusSucceeded, "", "activated"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newReplayFixture(t)
			o := f.create()
			f.approve(o.ID)
			f.batchState, f.targetState = tc.batch, tc.target
			result, err := f.svc.Execute(f.ctx, 7, o.ID, f.allowed)
			require.NoError(t, err)
			require.Equal(t, tc.want, result.State)
			require.Equal(t, tc.code, result.FailureCode)
			rows, _, err := f.svc.Targets(f.ctx, 7, o.ID, "", 1, 10)
			require.NoError(t, err)
			require.Len(t, rows, 1)
			require.Equal(t, tc.want, rows[0].State)
			require.Equal(t, tc.code, rows[0].FailureCode)
			require.Equal(t, tc.reason, rows[0].Reason)
			_, err = f.svc.Cancel(f.ctx, 7, o.ID, "已有交付")
			require.ErrorIs(t, err, ErrRollbackConflict)
		})
	}
}

func TestRollbackReplayDispatchAndReceiptFailures(t *testing.T) {
	f := newReplayFixture(t)
	o := f.create()
	f.approve(o.ID)
	f.queueErr = errors.New("queue unavailable")
	_, err := f.svc.Execute(f.ctx, 7, o.ID, f.allowed)
	require.ErrorIs(t, err, f.queueErr)
	saved, err := f.svc.Get(f.ctx, 7, o.ID)
	require.NoError(t, err)
	require.Equal(t, model.RollbackStatusPaused, saved.State)
	require.Equal(t, "DISPATCH_UNCONFIRMED", saved.FailureCode)
	require.Zero(t, saved.DeliveryID)
	require.Zero(t, f.started)
	f.queueErr = nil
	f.batchState, f.targetState = model.DeliveryBatchApplying, model.DeliveryTargetStateApplied
	active, err := f.svc.Execute(f.ctx, 7, o.ID, f.allowed)
	require.NoError(t, err)
	require.Equal(t, model.RollbackStatusRunning, active.State)
	id := active.DeliveryID
	require.NoError(t, f.db.Model(&model.DeliveryBatch{}).Where("id = ?", id).Update("state", model.DeliveryBatchSucceeded).Error)
	require.ErrorIs(t, f.svc.SyncDelivery(f.ctx, id), ErrInputChanged)
	row := f.db.Model(&model.DeliveryTarget{}).Where("batch_id = ?", id)
	require.NoError(t, row.Updates(map[string]any{"state": model.DeliveryTargetStateReadbackOK, "applied_digest": importSum("wrong")}).Error)
	require.ErrorIs(t, f.svc.SyncDelivery(f.ctx, id), ErrInputChanged)
	saved, err = f.svc.Get(f.ctx, 7, o.ID)
	require.NoError(t, err)
	require.Equal(t, model.RollbackStatusRunning, saved.State)
	require.NoError(t, row.Update("expected_digest", importSum("wrong")).Error)
	require.ErrorIs(t, f.svc.SyncDelivery(f.ctx, id), ErrInputChanged)
	require.NoError(t, row.Update("expected_digest", f.managed.ExpectedHash).Error)
	require.NoError(t, row.Update("applied_digest", f.managed.ExpectedHash).Error)
	require.NoError(t, f.svc.SyncDelivery(f.ctx, id))
	saved, err = f.svc.Get(f.ctx, 7, o.ID)
	require.NoError(t, err)
	require.Equal(t, model.RollbackStatusSucceeded, saved.State)
	require.Equal(t, 1, f.started)
}

func TestRollbackReplayPreviousBatchMustCoverAllTargets(t *testing.T) {
	f := replayTargets(t, true)
	o := f.create()
	require.Len(t, o.TargetIDs, 2)
	require.True(t, o.SourceManifestID == 0 || o.SourceManifestID == f.history.ID, "单目标交付不能代表整个前序范围")
	f.approve(o.ID)
	done, err := f.svc.Execute(f.ctx, 7, o.ID, f.allowed)
	require.NoError(t, err)
	require.Equal(t, model.RollbackStatusSucceeded, done.State)
	rows, _, err := f.svc.Targets(f.ctx, 7, o.ID, "", 1, 10)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	for _, row := range rows {
		require.Equal(t, model.RollbackStatusSucceeded, row.State)
		require.Equal(t, "disk_written_pending_restart", row.Reason)
	}
}

func TestRollbackReplayStartErrorKeepsBoundDelivery(t *testing.T) {
	f := newReplayFixture(t)
	o := f.create()
	f.approve(o.ID)
	f.batchState, f.targetState = model.DeliveryBatchFailed, model.DeliveryTargetStateFailed
	f.startErr = errors.New("delivery stopped")
	_, err := f.svc.Execute(f.ctx, 8, o.ID, f.allowed)
	require.ErrorIs(t, err, f.startErr)
	saved, err := f.svc.Get(f.ctx, 7, o.ID)
	require.NoError(t, err)
	require.Positive(t, saved.DeliveryID)
	require.Equal(t, model.RollbackStatusFailed, saved.State)
	require.Equal(t, "DELIVERY_FAILED", saved.FailureCode)
	again, err := f.svc.Execute(f.ctx, 8, o.ID, f.allowed)
	require.NoError(t, err)
	require.Equal(t, saved.DeliveryID, again.DeliveryID)
	require.Equal(t, 1, f.queued)
}

func TestRollbackReplayRejectsUnrelatedDelivery(t *testing.T) {
	f := newReplayFixture(t)
	o := f.create()
	f.approve(o.ID)
	f.batchState, f.targetState = model.DeliveryBatchApplying, model.DeliveryTargetStateApplied
	running, err := f.svc.Execute(f.ctx, 7, o.ID, f.allowed)
	require.NoError(t, err)
	id := running.DeliveryID
	batch := f.db.Model(&model.DeliveryBatch{}).Where("id = ?", id)
	require.NoError(t, batch.Update("manifest_digest", f.history.Digest).Error)
	require.ErrorIs(t, f.svc.SyncDelivery(f.ctx, id), ErrInputChanged)
	require.NoError(t, batch.Update("manifest_digest", o.ReplayDigest).Error)
	require.NoError(t, f.db.Where("batch_id = ?", id).Delete(&model.DeliveryTarget{}).Error)
	require.ErrorIs(t, f.svc.SyncDelivery(f.ctx, id), ErrTargetDrifted)
	got, err := f.svc.Get(f.ctx, 7, o.ID)
	require.NoError(t, err)
	require.Equal(t, model.RollbackStatusRunning, got.State)
}

func TestRollbackReplayReviewVisibility(t *testing.T) {
	f := replayTargets(t, true)
	single := f.input
	single.TargetIDs = []uint{f.managed.InstanceID}
	single.IdempotencyKey = "single-review"
	allowed, _, err := f.svc.Create(f.ctx, 7, single, f.allowed)
	require.NoError(t, err)
	both := f.create()

	// 部分目标可见时整单不可见，列表先过滤再计算总数与分页。
	restricted := WithRollbackReviewer(f.ctx, func(id uint) bool { return id == f.managed.InstanceID })
	all := WithRollbackReviewer(f.ctx, f.allowed)
	denied := WithRollbackReviewer(f.ctx, func(uint) bool { return false })
	for _, ctx := range []context.Context{f.ctx, denied, restricted} {
		_, err = f.svc.Get(ctx, 8, both.ID)
		require.ErrorIs(t, err, ErrNotFound)
		_, _, err = f.svc.Targets(ctx, 8, both.ID, "", 1, 10)
		require.ErrorIs(t, err, ErrNotFound)
	}
	for _, ctx := range []context.Context{f.ctx, denied} {
		rows, total, err := f.svc.List(ctx, 8, "", "test", 1, 10)
		require.NoError(t, err)
		require.Empty(t, rows)
		require.Zero(t, total)
	}
	rows, total, err := f.svc.List(restricted, 8, string(model.RollbackStatusAwaitingApproval), "test", 1, 1)
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	require.Len(t, rows, 1)
	require.Equal(t, allowed.ID, rows[0].ID)
	rows, total, err = f.svc.List(restricted, 8, "", "test", 2, 1)
	require.NoError(t, err)
	require.Empty(t, rows)
	require.EqualValues(t, 1, total)
	rows, total, err = f.svc.List(all, 8, "", "test", 1, 10)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	require.EqualValues(t, 2, total)
	detail, err := f.svc.Get(all, 8, both.ID)
	require.NoError(t, err)
	require.ElementsMatch(t, both.TargetIDs, detail.TargetIDs)
	targets, count, err := f.svc.Targets(all, 8, both.ID, "", 1, 10)
	require.NoError(t, err)
	require.Len(t, targets, 2)
	require.EqualValues(t, 2, count)
	// 查看回退单不授予申请人的清单读取权限，也不授予撤单权限。
	_, err = f.manifests.GetVisible(all, 8, both.ReplayManifestID)
	require.ErrorIs(t, err, ErrNotFound)
	_, err = f.svc.Approve(restricted, 8, both.ID, f.history.Revision, "只持有部分目标权限")
	require.ErrorIs(t, err, ErrForbidden)
	_, err = f.svc.Cancel(all, 8, both.ID, "无权撤单")
	require.ErrorIs(t, err, ErrNotFound)
	saved, err := f.svc.Get(f.ctx, 7, both.ID)
	require.NoError(t, err)
	require.Equal(t, model.RollbackStatusAwaitingApproval, saved.State)
	require.Zero(t, f.queued)
}

func TestRollbackReplayCandidatesFilterBeforePaging(t *testing.T) {
	f := replayTargets(t, true)
	// 最新的整组重放清单对仅有后端权限的操作者不可见。第一页应能显示较早的单目标历史。
	f.create()
	ctx := WithManifestTargetAccess(f.ctx, func(id uint) bool { return id == f.managed.InstanceID })
	rows, total, err := f.svc.Candidates(ctx, 7, "test", 0, 1, 1)
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	require.Len(t, rows, 1)
	require.Equal(t, []uint{f.managed.InstanceID}, rows[0].TargetIDs)
	require.True(t, rows[0].Available)
	rest, total, err := f.svc.Candidates(ctx, 7, "test", 0, 2, 1)
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	require.Empty(t, rest)
}

func TestRollbackReplayRecoverBeforeAndAfterBinding(t *testing.T) {
	for _, stage := range []string{"claimed", "queued", "bound", "started", "completed", "changed"} {
		t.Run(stage, func(t *testing.T) {
			f := newReplayFixture(t)
			o := f.create()
			f.approve(o.ID)
			var row model.RollbackOrder
			require.NoError(t, f.db.First(&row, o.ID).Error)
			require.NoError(t, f.db.Model(&row).Update("state", model.RollbackStatusRunning).Error)
			var id uint
			if stage != "claimed" {
				var err error
				id, err = f.QueueRollback(f.ctx, row, f.input.TargetIDs)
				require.NoError(t, err)
				if stage != "queued" {
					require.NoError(t, f.db.Model(&row).Update("delivery_id", id).Error)
				}
				switch stage {
				case "started":
					require.NoError(t, f.db.Model(&model.DeliveryBatch{}).Where("id = ?", id).Update("state", model.DeliveryBatchApplying).Error)
				case "completed":
					require.NoError(t, f.StartRollback(id))
				case "changed":
					require.NoError(t, f.db.Model(&model.DeliveryTarget{}).Where("batch_id = ?", id).Update("expected_digest", importSum("different")).Error)
				}
			}
			started := f.started
			for i := 0; i < 2; i++ {
				require.NoError(t, f.svc.RecoverInterrupted(f.ctx))
			}
			require.Equal(t, started, f.started)
			saved, err := f.svc.Get(f.ctx, 7, o.ID)
			require.NoError(t, err)
			require.Equal(t, id, saved.DeliveryID)
			switch stage {
			case "started", "changed":
				require.Equal(t, model.RollbackStatusPaused, saved.State)
				_, err = f.svc.Execute(f.ctx, 7, o.ID, f.allowed)
				require.ErrorIs(t, err, ErrRollbackConflict)
				require.Zero(t, f.started)
				return
			case "completed":
				require.Equal(t, model.RollbackStatusSucceeded, saved.State)
			case "claimed":
				require.Equal(t, "DISPATCH_UNCONFIRMED", saved.FailureCode)
			default:
				require.Equal(t, deliveryNotStarted, saved.FailureCode)
			}
			done, err := f.svc.Execute(f.ctx, 7, o.ID, f.allowed)
			require.NoError(t, err)
			require.Equal(t, model.RollbackStatusSucceeded, done.State)
			require.Equal(t, 1, f.queued)
			require.Equal(t, 1, f.started)
		})
	}
}

func TestRollbackReplayRechecksActorsAtEveryBoundary(t *testing.T) {
	for _, boundary := range []int{1, 2, 3} {
		f := newReplayFixture(t)
		o := f.create()
		calls := 0
		ctx := WithRollbackAuthorization(f.ctx, func(a, b uint, ids []uint) bool {
			require.EqualValues(t, 7, a)
			require.EqualValues(t, 8, b)
			require.Equal(t, f.input.TargetIDs, ids)
			calls++
			return calls != boundary
		})
		_, err := f.svc.Approve(ctx, 8, o.ID, f.history.Revision, "review")
		if boundary != 1 {
			require.NoError(t, err)
			_, err = f.svc.Execute(ctx, 8, o.ID, f.allowed)
		}
		require.ErrorIs(t, err, ErrForbidden)
		require.Equal(t, boundary, calls)
		require.Zero(t, f.started)
		if boundary == 3 {
			got, err := f.svc.Get(f.ctx, 7, o.ID)
			require.NoError(t, err)
			require.Equal(t, deliveryNotStarted, got.FailureCode)
		} else {
			require.Zero(t, f.queued)
		}
	}
}

func TestRollbackReplayClientDisconnectedAfterQueue(t *testing.T) {
	f := newReplayFixture(t)
	o := f.create()
	f.approve(o.ID)
	ctx, cancel := context.WithCancel(f.ctx)
	defer cancel()
	f.afterQueue = cancel
	_, err := f.svc.Execute(ctx, 8, o.ID, f.allowed)
	require.ErrorIs(t, err, ErrRollbackConflict)
	got, err := f.svc.Get(f.ctx, 7, o.ID)
	require.NoError(t, err)
	require.Positive(t, got.DeliveryID)
	require.Equal(t, model.RollbackStatusPaused, got.State)
	require.Equal(t, deliveryNotStarted, got.FailureCode)
	require.Equal(t, 1, f.queued)
	require.Zero(t, f.started)
}

func TestReplayAcrossObservedBinding(t *testing.T) {
	for _, change := range []string{"matching", "wrong_repo", "wrong_tree", "later_observation", "binding_changed_again"} {
		t.Run(change, func(t *testing.T) {
			f := newReplayFixture(t)
			require.NoError(t, f.db.AutoMigrate(&model.GitOpsObservation{}))
			var src model.GitOpsSource
			require.NoError(t, f.db.First(&src, singletonID).Error)
			src.Revision++
			require.NoError(t, f.db.Save(&src).Error)
			f.managed.BindingRevision = src.Revision
			require.NoError(t, f.db.Save(&f.managed).Error)
			seen := model.GitOpsObservation{Owner: strings.ToLower(src.Owner), Repo: strings.ToLower(src.Repo), Branch: "previous", Commit: f.history.SourceCommit, Tree: f.history.SourceTree, ObservedAt: f.history.CreatedAt.Add(-time.Minute)}
			switch change {
			case "wrong_repo":
				seen.Repo = "unrelated"
			case "wrong_tree":
				seen.Tree = remoteNewTree
			case "later_observation":
				seen.ObservedAt = f.history.CreatedAt.Add(time.Minute)
			}
			require.NoError(t, f.db.Create(&seen).Error)
			if change != "matching" && change != "binding_changed_again" {
				_, _, err := f.svc.Create(f.ctx, 7, f.input, f.allowed)
				require.ErrorIs(t, err, ErrSourceChanged)
				return
			}
			o := f.create()
			require.NotEqual(t, o.TargetManifestID, o.ReplayManifestID)
			if change == "binding_changed_again" {
				require.NoError(t, f.db.Model(&src).Update("revision", src.Revision+1).Error)
				_, err := f.svc.Approve(f.ctx, 8, o.ID, f.history.Revision, "复核")
				require.Error(t, err)
				return
			}
			f.approve(o.ID)
			_, err := f.svc.Execute(f.ctx, 8, o.ID, f.allowed)
			require.NoError(t, err)
			require.Equal(t, 1, f.queued)
		})
	}
}
