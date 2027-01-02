package service

import (
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/testutil/memdb"
)

// 只模拟上游 Git 对象和已接管的来源行。HTTP 传输没有网络回退，交付在测试目录写盘。
func TestRollbackIntegrationHistoryThroughDelivery(t *testing.T) {
	t.Run("automatic", func(t *testing.T) { testHistoryThroughDelivery(t, false) })
	t.Run("approval_center", func(t *testing.T) { testHistoryThroughDelivery(t, true) })
}

func testHistoryThroughDelivery(t *testing.T, requireTicket bool) {
	const (
		root        = "environments/test/instances/server/"
		path        = "server.properties"
		a           = "motd=release-a\n"
		b           = "motd=release-b\n"
		declaration = `apiVersion: jianmanager.io/v1alpha1
kind: MinecraftInstance
metadata: {id: server, namespace: test, environment: test, role: backend}
spec:
  type: minecraft-folia
  runtimePath: runtime/server
  serverPort: 25561
  beacon: {namespace: test, serverId: server}
  sync: {filesRoot: files, allowedPaths: [server.properties, 'config/**']}
`
	)
	// 恢复提交与历史提交具有相同树，提交本身不同。
	type revision struct{ commit, tree, body string }
	first := revision{strings.Repeat("a", 40), strings.Repeat("d", 40), a}
	next := revision{strings.Repeat("b", 40), strings.Repeat("e", 40), b}
	revert := revision{strings.Repeat("c", 40), first.tree, a}
	objects := map[string]any{}
	parents := []map[string]string{}
	for _, r := range []revision{first, next, revert} {
		objects["commits/"+r.commit] = map[string]any{"sha": r.commit, "tree": map[string]string{"sha": r.tree},
			"parents": parents, "committer": map[string]string{"date": "2026-01-01T12:00:00Z"}}
		parents = []map[string]string{{"sha": r.commit}}
		var tree []map[string]any
		for name, body := range map[string]string{root + "instance.yaml": declaration, root + "files/" + path: r.body} {
			oid := fmt.Sprintf("%x", sha1.Sum([]byte(fmt.Sprintf("blob %d\x00%s", len(body), body))))
			tree = append(tree, map[string]any{"path": name, "mode": "100644", "type": "blob", "size": len(body), "sha": oid})
			objects["blobs/"+oid] = map[string]any{"sha": oid, "size": len(body), "encoding": "base64", "content": base64.StdEncoding.EncodeToString([]byte(body))}
		}
		objects["trees/"+r.tree+"?recursive=1"] = map[string]any{"sha": r.tree, "truncated": false, "tree": tree}
	}
	client := &http.Client{Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		key := strings.TrimPrefix(req.URL.RequestURI(), "/repos/team/config/git/")
		object, ok := objects[key]
		if req.Method != http.MethodGet || !ok {
			return nil, fmt.Errorf("unexpected Git request")
		}
		raw, err := json.Marshal(object)
		if err != nil {
			return nil, err
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(string(raw)))}, nil
	})}
	db := memdb.Open(t)
	require.NoError(t, db.AutoMigrate(&model.GitOpsSource{}, &model.GitOpsObservation{}, &model.GitOpsManagedFile{},
		&model.GitOpsBaseline{}, &model.GitOpsInstanceOverride{}, &model.GitOpsSecretReference{}, &model.GitOpsDrift{},
		&model.Node{}, &model.Instance{}, &model.ReleaseManifest{}, &model.ReleaseManifestItem{},
		&model.ReleaseArtifactLock{}, &model.ReleaseManifestTargetSnapshot{}, &model.ReleaseManifestVerification{},
		&model.RollbackOrder{}, &model.RollbackTarget{}, &model.DeliveryBatch{}, &model.DeliveryTarget{}, &model.DeliveryStep{}, &model.DeliveryEvent{}))
	remote := gitops.New(db, func() *http.Client { return client })
	t.Cleanup(remote.Close)
	node := model.Node{UUID: "sample-node", Name: "node", Host: "example.invalid", Status: model.NodeStatusOnline}
	require.NoError(t, db.Create(&node).Error)
	server := model.Instance{UUID: "sample-server", NodeID: node.ID, Name: "server", Type: model.InstanceTypeMinecraftJava, ProcessType: model.ProcessTypeDirect,
		Status: model.InstanceStatusRunning, Role: model.InstanceRoleBackend, ServerPort: 25561, WorkDir: "runtime/server", Tags: `["environment:test","namespace:test"]`}
	require.NoError(t, db.Create(&server).Error)
	source := model.GitOpsSource{ID: 1, GitOpsBinding: model.GitOpsBinding{Owner: "team", Repo: "config", Branch: "main", Enabled: true, Revision: 7, PollSeconds: 300}, State: "ready"}
	managed := model.GitOpsManagedFile{InstanceID: server.ID, Path: path, Environment: "test", RepoPath: root + "files/" + path, SourceID: source.ID, BindingRevision: source.Revision}
	adopt := func(r revision, entry uint) {
		t.Helper()
		source.Commit, source.Tree = r.commit, r.tree
		managed.SourceCommit, managed.SourceTree, managed.ExpectedHash = r.commit, r.tree, gitops.ManifestDigest([]byte(r.body))
		managed.BatchID, managed.EntryID = entry, entry
		require.NoError(t, db.Save(&source).Error)
		require.NoError(t, db.Save(&managed).Error)
	}
	allowed := func(id uint) bool { return id == server.ID }
	authorized := func(owner, reviewer uint, ids []uint) bool {
		return owner == 7 && reviewer == 8 && len(ids) == 1 && allowed(ids[0])
	}
	ctx := gitops.WithRollbackAuthorization(gitops.WithManifestTargetAccess(t.Context(), allowed), authorized)
	manifests := gitops.NewManifestService(db, remote, nil)
	dir, err := os.OpenRoot(t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, dir.Close()) })
	require.NoError(t, dir.WriteFile(path, []byte("motd=original\n"), 0600))
	disk := &rollbackDisk{root: dir}
	delivery := NewDeliveryService(db, nil, nil)
	delivery.SetDevMode(true)
	delivery.SetFileAdapter(disk)
	delivery.SetContentResolver(manifests.ResolveContent)
	delivery.SetRollbackAuthorizer(authorized)
	rollback := gitops.NewRollbackService(db).WithReplay(manifests, delivery)
	delivery.SetRollbackObserver(rollback.SyncDelivery)

	ids := []uint{server.ID}
	assertReadback := func(bid uint, want string) {
		t.Helper()
		got, err := dir.ReadFile(path)
		require.NoError(t, err)
		require.Equal(t, want, string(got))
		batch, err := delivery.Get(bid)
		require.NoError(t, err)
		require.Equal(t, model.DeliveryBatchSucceeded, batch.State)
		targets, _, err := delivery.Targets(bid, "", 1, 5)
		require.NoError(t, err)
		require.Len(t, targets, 1)
		require.Equal(t, model.DeliveryTargetStateReadbackOK, targets[0].State)
		require.Equal(t, gitops.ManifestDigest(got), targets[0].ExpectedDigest)
		require.Equal(t, targets[0].ExpectedDigest, targets[0].AppliedDigest)
	}
	publish := func(r revision, entry uint) uint {
		t.Helper()
		adopt(r, entry)
		created, err := manifests.Create(ctx, 7, gitops.ManifestCreateRequest{Environment: "test", SourceCommit: r.commit, ExpectedRevision: source.Revision, TargetIDs: ids})
		require.NoError(t, err)
		mid := created.Manifest.ID
		proof, err := manifests.Verify(ctx, 7, mid)
		require.NoError(t, err)
		require.Equal(t, gitops.ManifestStateVerified, proof.State, proof.Reasons)
		batch, reused, err := delivery.Create(DeliveryInput{ManifestID: fmt.Sprint(mid), TargetIDs: ids, Mode: "auto", IdempotencyKey: "release-" + r.commit}, 7)
		require.NoError(t, err)
		require.False(t, reused)
		require.NoError(t, delivery.Execute(batch.ID))
		assertReadback(batch.ID, r.body)
		return mid
	}
	history := publish(first, 1)
	current := publish(next, 2)
	input := gitops.RollbackCreateRequest{Environment: "test", TargetManifestID: history, TargetIDs: ids, IdempotencyKey: "recover-first"}
	_, _, err = rollback.Create(ctx, 7, input, allowed)
	require.ErrorIs(t, err, gitops.ErrInputChanged)
	adopt(revert, 3)
	order, reused, err := rollback.Create(ctx, 7, input, allowed)
	require.NoError(t, err)
	require.False(t, reused)
	require.Equal(t, current, order.SourceManifestID)
	require.Equal(t, history, order.TargetManifestID)
	require.NotEqual(t, history, order.ReplayManifestID)
	require.Equal(t, revert.commit, order.GitCommit)
	_, err = rollback.Approve(ctx, 7, order.ID, order.TargetRevision, "self")
	require.ErrorIs(t, err, gitops.ErrForbidden)
	_, err = rollback.Approve(ctx, 8, order.ID, order.TargetRevision, "checked")
	require.NoError(t, err)
	require.Len(t, disk.writes, 2)
	var executor *ApprovalExecutor
	if requireTicket {
		require.NoError(t, db.AutoMigrate(&model.ApprovalTicket{}, &model.ApprovalReceipt{}))
		delivery.approvals = NewApprovalService(db)
		delivery.SetDevMode(false)
		executor = NewApprovalExecutor(db, delivery.approvals, nil)
		delivery.RegisterApproval(executor, func(owner, reviewer uint, targets []uint) bool {
			return owner == 7 && reviewer == 9 && len(targets) == 1 && allowed(targets[0])
		})
	}
	done, err := rollback.Execute(ctx, 8, order.ID, allowed)
	require.NoError(t, err)
	if requireTicket {
		require.Equal(t, model.RollbackStatusPaused, done.State)
		require.Equal(t, "DELIVERY_APPROVAL_REQUIRED", done.FailureCode)
		batch, err := delivery.Get(done.DeliveryID)
		require.NoError(t, err)
		require.NotNil(t, batch.ApprovalID)
		decide := DecideApprovalParams{TicketID: *batch.ApprovalID, ActorUserID: 7, Approve: true, ActorCanSelfDecide: true}
		_, err = delivery.approvals.Decide(ctx, decide)
		require.ErrorIs(t, err, ErrApprovalSelfDecision)
		decide.ActorUserID, decide.ActorIsUserToken = 9, true
		_, err = delivery.approvals.Decide(ctx, decide)
		require.ErrorIs(t, err, ErrApprovalAgentCannotDecide)
		decide.ActorIsUserToken = false
		ticket, err := delivery.approvals.Decide(ctx, decide)
		require.NoError(t, err)
		require.Len(t, disk.writes, 2)
		require.NoError(t, executor.Execute(ctx, ticket.ID))
		require.Error(t, executor.Execute(ctx, ticket.ID))
		ticket, err = delivery.approvals.GetApproval(ticket.ID, nil)
		require.NoError(t, err)
		require.Equal(t, model.ApprovalStatusSucceeded, ticket.Status)
		var receipts []model.ApprovalReceipt
		require.NoError(t, db.Where("ticket_id = ?", ticket.ID).Find(&receipts).Error)
		require.Len(t, receipts, 1)
		require.Equal(t, model.ApprovalReceiptOK, receipts[0].Outcome)
		done, err = rollback.Get(ctx, 7, order.ID)
		require.NoError(t, err)
	}
	require.Equal(t, model.RollbackStatusSucceeded, done.State)
	assertReadback(done.DeliveryID, a)
	rows, _, err := rollback.Targets(ctx, 7, order.ID, "", 1, 5)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, "disk_written_pending_restart", rows[0].Reason)
	again, err := rollback.Execute(ctx, 7, order.ID, allowed)
	require.NoError(t, err)
	require.Equal(t, done.DeliveryID, again.DeliveryID)
	require.Equal(t, []string{path, path, path}, disk.writes)
}

func TestRollbackDeliveryClosedApproval(t *testing.T) {
	for _, kind := range []string{"rejected", "withdrawn", "expired", "failed", "recovery"} {
		t.Run(kind, func(t *testing.T) {
			f := newRollbackDeliveryFixture(t)
			f.approvalCenter(t)
			svc := f.service
			approvals := svc.approvals
			exec := NewApprovalExecutor(svc.db, approvals, nil)
			authorized := true
			svc.RegisterApproval(exec, func(owner, reviewer uint, ids []uint) bool {
				return authorized && owner == f.order.CreatedBy && reviewer == 10 && len(ids) == 1 && ids[0] == f.target
			})
			bid := f.queue(t)
			b, err := svc.Get(bid)
			require.NoError(t, err)
			tid := *b.ApprovalID
			want := model.DeliveryBatchCancelled
			switch kind {
			case "rejected":
				_, err = approvals.Decide(t.Context(), DecideApprovalParams{TicketID: tid, ActorUserID: 10})
			case "withdrawn":
				_, err = approvals.Withdraw(tid, b.CreatedBy)
			case "expired":
				// 边界相等时仍然待审，向前推进测试时钟后再巡检，避免依赖系统时钟分辨率。
				var ticket model.ApprovalTicket
				require.NoError(t, svc.db.First(&ticket, tid).Error)
				now := ticket.ExpiresAt
				approvals.now = func() time.Time { return now }
				count, e := approvals.ExpireStale()
				require.NoError(t, e)
				require.Zero(t, count)
				pending, e := svc.Get(bid)
				require.NoError(t, e)
				require.Equal(t, model.DeliveryBatchAwaitingApproval, pending.State)
				now = now.Add(time.Second)
				count, err = approvals.ExpireStale()
				require.NoError(t, err)
				require.EqualValues(t, 1, count)
			case "failed":
				_, err = approvals.Decide(t.Context(), DecideApprovalParams{TicketID: tid, ActorUserID: 10, Approve: true})
				require.NoError(t, err)
				authorized = false
				require.Error(t, exec.Execute(t.Context(), tid))
				want = model.DeliveryBatchFailed
			case "recovery":
				require.NoError(t, svc.db.Model(&model.ApprovalTicket{}).Where("id = ?", tid).Update("status", model.ApprovalStatusRejected).Error)
				err = svc.ReconcileDeliveryTickets(0)
			}
			require.NoError(t, err)
			b, err = svc.Get(bid)
			require.NoError(t, err)
			require.Equal(t, want, b.State)
			var order model.RollbackOrder
			require.NoError(t, svc.db.First(&order, f.order.ID).Error)
			require.Equal(t, model.RollbackStatusFailed, order.State)
			require.NoError(t, svc.ReconcileDeliveryTickets(0))
			require.Empty(t, f.disk.writes)
		})
	}
}
