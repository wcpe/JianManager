package service

import (
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/testutil/memdb"
)

// 代理写入只发生在临时目录，停稳前禁止改文件。版本、审批、交付和回退由真实服务处理。
type jarDeliveryDriverFixture struct {
	transition func(bool)
	*rollbackDisk
	t       *testing.T
	target  uint
	current JarObservation
	calls   []string
	fault   string
}

func (d *jarDeliveryDriverFixture) WriteFile(ctx context.Context, id uint, path string, body []byte) error {
	require.True(d.t, d.current.Stopped)
	require.Equal(d.t, d.target, id)
	require.Contains(d.t, []string{"velocity.toml", "server.properties", "config/paper-global.yml"}, path)
	d.calls = append(d.calls, "config")
	return d.rollbackDisk.WriteFile(ctx, id, path, body)
}
func (d *jarDeliveryDriverFixture) Inspect(_ context.Context, p JarPlan) (JarObservation, error) {
	require.Equal(d.t, d.target, p.TargetID)
	require.Equal(d.t, "Sample.jar", p.Filename)
	return d.current, nil
}
func (d *jarDeliveryDriverFixture) Distribute(_ context.Context, p JarPlan) error {
	require.False(d.t, d.current.Stopped)
	d.calls = append(d.calls, "cache")
	if d.fault == "cache" {
		return errors.New("cache unavailable")
	}
	return nil
}
func (d *jarDeliveryDriverFixture) Stop(_ context.Context, p JarPlan, before JarObservation) error {
	require.Equal(d.t, before, d.current)
	d.calls = append(d.calls, "stop")
	if d.fault == "config_during_stop" {
		require.NoError(d.t, d.root.WriteFile("velocity.toml", []byte("show-max-players = 7"), 0600))
	}
	if d.fault != "still_running" {
		d.transition(false)
		d.current.Stopped = true
		d.current.Generation = ""
	}
	return nil
}
func (d *jarDeliveryDriverFixture) WriteStopped(ctx context.Context, p JarPlan, sum string, write func() error) error {
	if d.fault == "start_race" {
		d.current.Stopped = false
	}
	if !d.current.Stopped || d.current.SHA256 != sum {
		return ErrSafeReleaseBlocked
	}
	return write()
}
func (d *jarDeliveryDriverFixture) Install(_ context.Context, p JarPlan, before string) error {
	require.True(d.t, d.current.Stopped)
	require.Equal(d.t, before, d.current.SHA256)
	d.calls = append(d.calls, "install")
	if d.fault != "jar_readback" {
		d.current.SHA256 = p.SHA256
	}
	if d.fault == "ack_lost" {
		return errors.New("unknown install result")
	}
	return nil
}
func (d *jarDeliveryDriverFixture) Start(_ context.Context, p JarPlan) error {
	require.True(d.t, d.current.Stopped)
	require.Equal(d.t, p.SHA256, d.current.SHA256)
	d.calls = append(d.calls, "start")
	d.transition(true)
	d.current.Stopped = false
	d.current.Generation = gitops.ManifestDigest([]byte(fmt.Sprint(len(d.calls))))
	return nil
}
func (d *jarDeliveryDriverFixture) Confirm(_ context.Context, p JarPlan, before string) (JarObservation, error) {
	require.False(d.t, d.current.Stopped)
	d.calls = append(d.calls, "probe")
	if d.fault == "same_run" {
		d.current.Generation = before
	}
	result := d.current
	result.Runtime = &model.JarRuntimeEvidence{Platform: p.Platform, Plugin: p.Plugin, Version: p.Version, Enabled: true, CheckedAt: time.Now().UTC()}
	if p.Platform != "velocity" {
		started := time.Now().UTC()
		result.Runtime.ProcessStartedAt = &started
		result.Runtime.CheckedAt = started.Add(time.Millisecond)
		result.Runtime.ObservedMax = p.Settings.Max
		result.Runtime.MOTDVerified = true
	}
	if d.fault == "switch_after_probe" {
		d.current.Generation = gitops.ManifestDigest([]byte("replaced"))
	}
	if d.fault == "no_probe" {
		return JarObservation{}, errors.New("unavailable")
	}
	return result, nil
}

func TestJarDeliveryAndHistoricalRollback(t *testing.T) {
	for _, platform := range []string{"velocity", "paper", "folia"} {
		t.Run(platform, func(t *testing.T) { testJarDelivery(t, "", platform) })
	}
}
func TestJarReplayWithReference(t *testing.T) {
	testJarDelivery(t, "reference", "paper")
}
func TestJarRecoveryWhileActivatingRollback(t *testing.T) {
	testJarDelivery(t, "interrupted-rollback", "paper")
}
func TestJarDeliveryRejectsIncompleteEvidence(t *testing.T) {
	for _, fault := range []string{"drift", "jar_drift", "cfg_drift", "catalog", "concurrent", "revoked", "start_race", "config_during_stop", "identity_during_stop", "revision_during_stop", "cache", "still_running", "config_readback", "jar_readback", "ack_lost", "same_run", "switch_after_probe", "no_probe", "ticket", "jar_revoked", "jar_revoked_after_cache", "jar_revoked_after_stop", "missing_authorizer"} {
		t.Run(fault, func(t *testing.T) { testJarDelivery(t, fault, "velocity") })
	}
}
func testJarDelivery(t *testing.T, fault, platform string) {
	var (
		root        = "environments/test/instances/server/"
		path        = "velocity.toml"
		a           = "show-max-players = 20\n"
		b           = "show-max-players = 21\n"
		declaration = `apiVersion: jianmanager.io/v1alpha1
kind: MinecraftInstance
metadata: {id: server, namespace: test, environment: test, role: proxy}
spec:
  type: proxy-velocity
  runtimePath: runtime/server
  serverPort: 25561
  beacon: {namespace: test, serverId: server}
  sync: {filesRoot: files, allowedPaths: [velocity.toml]}
`
	)
	const companion = "config/paper-global.yml"
	yaml := "flags: true\n"
	reference := fault == "reference"
	if reference {
		yaml += "label: '${JM_GITOPS_VALUE_SAMPLE}'\n"
	}
	backend := platform != "velocity"
	initial := "show-max-players = 19\n"
	extraWrites := 0
	if backend {
		if !reference {
			extraWrites = 1
		}
		path = "server.properties"
		initial = "max-players=19\nmotd=Initial\n"
		a = "max-players=20\nmotd=Example\n"
		b = "max-players=21\nmotd=Changed\n"
		declaration = strings.NewReplacer("role: proxy", "role: backend", "  type: proxy-velocity\n", "", "[velocity.toml]", "[server.properties, 'config/**']").Replace(declaration)
	}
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
		objectsAt := map[string]string{root + "instance.yaml": declaration, root + "files/" + path: r.body}
		if backend {
			objectsAt[root+"files/"+companion] = yaml
		}
		for name, body := range objectsAt {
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
	require.NoError(t, db.AutoMigrate(&model.Asset{}, &model.ArtifactCatalogVersion{}, &model.ApprovalTicket{}, &model.ApprovalReceipt{}, &model.GitOpsSource{}, &model.GitOpsObservation{}, &model.GitOpsManagedFile{},
		&model.GitOpsBaseline{}, &model.GitOpsInstanceOverride{}, &model.GitOpsSecretReference{}, &model.GitOpsDrift{},
		&model.Node{}, &model.Instance{}, &model.ReleaseManifest{}, &model.ReleaseManifestItem{},
		&model.ReleaseArtifactLock{}, &model.ReleaseManifestTargetSnapshot{}, &model.ReleaseManifestVerification{},
		&model.RollbackOrder{}, &model.RollbackTarget{}, &model.DeliveryBatch{}, &model.DeliveryTarget{}, &model.DeliveryStep{}, &model.DeliveryEvent{}))
	remote := gitops.New(db, func() *http.Client { return client })
	t.Cleanup(remote.Close)
	node := model.Node{UUID: "sample-node", Name: "node", Host: "example.invalid", Status: model.NodeStatusOnline}
	require.NoError(t, db.Create(&node).Error)
	server := model.Instance{UUID: "sample-server", NodeID: node.ID, Name: "server", Type: model.InstanceTypeMinecraftJava, ProcessType: model.ProcessTypeDirect,
		Status: model.InstanceStatusRunning, Role: model.InstanceRoleProxy, ServerPort: 25561, WorkDir: "runtime/server", Tags: `["environment:test","namespace:test","platform:velocity"]`}
	if backend {
		server.Role = model.InstanceRoleBackend
		server.ProcessType = model.ProcessTypeDaemon
		server.Tags = `["environment:test","namespace:test","role:lobby","platform:` + platform + `"]`
	}
	require.NoError(t, db.Create(&server).Error)
	source := model.GitOpsSource{ID: 1, GitOpsBinding: model.GitOpsBinding{Owner: "team", Repo: "config", Branch: "main", Enabled: true, Revision: 7, PollSeconds: 300}, State: "ready"}
	managed := model.GitOpsManagedFile{InstanceID: server.ID, Path: path, Environment: "test", RepoPath: root + "files/" + path, SourceID: source.ID, BindingRevision: source.Revision}
	second := managed
	second.Path, second.RepoPath, second.ExpectedHash = companion, root+"files/"+companion, gitops.ManifestDigest([]byte(yaml))
	adopt := func(r revision, entry uint) {
		t.Helper()
		source.Commit, source.Tree = r.commit, r.tree
		managed.SourceCommit, managed.SourceTree, managed.ExpectedHash = r.commit, r.tree, gitops.ManifestDigest([]byte(r.body))
		managed.BatchID, managed.EntryID = entry, entry
		require.NoError(t, db.Save(&source).Error)
		require.NoError(t, db.Save(&managed).Error)
		if backend {
			second.SourceCommit, second.SourceTree, second.BatchID, second.EntryID = r.commit, r.tree, entry, entry+3
			require.NoError(t, db.Save(&second).Error)
		}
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
	require.NoError(t, dir.WriteFile(path, []byte(initial), 0600))
	if backend {
		require.NoError(t, dir.Mkdir("config", 0700))
		require.NoError(t, dir.WriteFile(companion, []byte("# before\n"+yaml), 0600))
	}
	disk := &jarDeliveryDriverFixture{rollbackDisk: &rollbackDisk{root: dir}, current: JarObservation{SHA256: gitops.ManifestDigest([]byte("original")), Generation: gitops.ManifestDigest([]byte("initial"))}, t: t, target: server.ID}
	disk.transition = func(start bool) {
		var live model.Instance
		require.NoError(t, db.First(&live, server.ID).Error)
		live.LifecycleRevision++
		live.Status, live.PID = model.InstanceStatusStopped, 0
		if start {
			live.Status, live.PID = model.InstanceStatusRunning, 123
		}
		if disk.fault == "identity_during_stop" {
			live.ServerPort++
		}
		if disk.fault == "revision_during_stop" {
			live.LifecycleRevision++
		}
		require.NoError(t, db.Save(&live).Error)
	}
	delivery := NewDeliveryService(db, nil, NewApprovalService(db))
	delivery.SetDevMode(true)
	delivery.SetFileAdapter(disk)
	delivery.SetContentResolver(manifests.ResolveContent)
	delivery.SetRollbackAuthorizer(authorized)
	rollback := gitops.NewRollbackService(db).WithReplay(manifests, delivery)
	delivery.SetRollbackObserver(rollback.SyncDelivery)

	ids := []uint{server.ID}
	delivery.SetJarDriver(manifests, disk)
	accountCanPublish := func(applicant, target uint) bool {
		if disk.fault == "jar_revoked" || (disk.fault == "jar_revoked_after_cache" && len(disk.calls) >= 1) ||
			(disk.fault == "jar_revoked_after_stop" && len(disk.calls) >= 2) {
			return false
		}
		return applicant == 7 && target == server.ID
	}
	executor := NewApprovalExecutor(db, delivery.approvals, nil)
	delivery.RegisterApproval(executor, func(applicant, reviewer uint, targets []uint) bool {
		return applicant == 7 && reviewer == 9 && len(targets) == 1 && allowed(targets[0]) && (disk.fault != "revoked" || len(disk.calls) == 0)
	})
	blobs := map[uint][]byte{}
	manifests.SetArtifactReader(func(_ context.Context, a model.Asset) error {
		if blob := blobs[a.ID]; blob == nil || gitops.ManifestDigest(blob) != a.SHA256 {
			return gitops.ErrMissingArtifactDigest
		}
		return nil
	})
	newLock := func(label string) gitops.ArtifactLockResult {
		t.Helper()
		data := []byte(label)
		row := model.Asset{Type: model.AssetTypePlugin, Filename: "Sample.jar", Size: int64(len(data)), RelPath: "fixtures/" + label + ".jar", SHA256: gitops.ManifestDigest(data)}
		require.NoError(t, db.Create(&row).Error)
		blobs[row.ID] = data
		version := model.ArtifactCatalogVersion{Type: row.Type, PackageKey: "sample", SourceKey: "local", Version: model.CatalogVersionText(label), VersionDigest: model.IdentityDigest(label), AssetID: row.ID, SHA256: row.SHA256, CreatedBy: 7}
		require.NoError(t, db.Create(&version).Error)
		lock, _, err := manifests.CreateArtifactLock(ctx, 7, gitops.ArtifactLockRequest{Entries: []gitops.ArtifactLockInput{{TargetID: server.ID, VersionID: version.ID}}})
		require.NoError(t, err)
		return lock
	}
	lockA, lockB := newLock("1.0"), newLock("2.0")
	publish := func(r revision, entry uint, lock gitops.ArtifactLockResult) *model.DeliveryBatch {
		t.Helper()
		adopt(r, entry)
		created, err := manifests.Create(ctx, 7, gitops.ManifestCreateRequest{Environment: "test", SourceCommit: r.commit, ExpectedRevision: source.Revision, TargetIDs: ids})
		require.NoError(t, err)
		mid := created.Manifest.ID
		proof, err := manifests.Verify(ctx, 7, mid)
		require.NoError(t, err)
		require.Equal(t, gitops.ManifestStateVerified, proof.State, proof.Reasons)
		input := DeliveryInput{ManifestID: fmt.Sprint(mid), TargetIDs: ids, Mode: "approval", IdempotencyKey: "release-" + r.commit, JarLockID: lock.ID, JarLockDigest: lock.Digest}
		wrong := input
		wrong.Mode = "auto"
		_, _, err = delivery.Create(wrong, 7)
		require.Error(t, err)
		wrong = input
		wrong.JarLockDigest = ""
		_, _, err = delivery.Create(wrong, 7)
		require.Error(t, err)
		delivery.SetJarAuthorizer(nil)
		_, _, err = delivery.Create(input, 7)
		require.ErrorIs(t, err, ErrDeliveryApprovalRequired)
		delivery.SetJarAuthorizer(func(uint, uint) bool { return false })
		_, _, err = delivery.Create(input, 7)
		require.ErrorIs(t, err, ErrDeliveryApprovalRequired)
		delivery.SetJarAuthorizer(accountCanPublish)
		batch, reused, err := delivery.Create(input, 7)
		require.NoError(t, err)
		require.False(t, reused)
		require.Equal(t, model.DeliveryBatchAwaitingApproval, batch.State)
		require.NotNil(t, batch.ApprovalID)
		again, reused, err := delivery.Create(input, 7)
		require.NoError(t, err)
		require.True(t, reused)
		require.Equal(t, batch.ID, again.ID)
		wrong = input
		wrong.JarLockID, wrong.JarLockDigest = "", ""
		_, _, err = delivery.Create(wrong, 7)
		require.Error(t, err)
		return batch
	}
	approve := func(batch *model.DeliveryBatch) error {
		t.Helper()
		require.NotNil(t, batch.ApprovalID)
		vote := DecideApprovalParams{TicketID: *batch.ApprovalID, ActorUserID: 9, Approve: true}
		ticket, err := delivery.approvals.Decide(ctx, vote)
		if disk.fault == "ticket" || disk.fault == "jar_revoked" || disk.fault == "missing_authorizer" {
			require.ErrorIs(t, err, ErrApprovalNotFound)
			pending, e := delivery.approvals.GetApproval(vote.TicketID, nil)
			require.NoError(t, e)
			require.Equal(t, model.ApprovalStatusPending, pending.Status)
			require.Nil(t, pending.ConsumedAt)
			return err
		}
		require.NoError(t, err)
		require.Contains(t, ticket.PayloadFrozen, batch.JarLockID)
		require.Contains(t, ticket.PayloadFrozen, batch.JarSHA256)
		result := executor.Execute(ctx, ticket.ID)
		require.Error(t, executor.Execute(ctx, ticket.ID))
		var receipts []model.ApprovalReceipt
		require.NoError(t, db.Where("ticket_id = ?", ticket.ID).Find(&receipts).Error)
		require.Len(t, receipts, 1)
		return result
	}
	assertActive := func(batch *model.DeliveryBatch, content, version string) string {
		t.Helper()
		got, err := delivery.Get(batch.ID)
		require.NoError(t, err)
		require.True(t, gitops.VerifiedJarReceipt(*got, server.ID))
		var receipt model.JarReceipt
		require.NoError(t, json.Unmarshal([]byte(got.JarReceipt), &receipt))
		require.Equal(t, disk.current.Generation, receipt.Generation)
		require.Equal(t, version, receipt.Version)
		require.Equal(t, gitops.ManifestDigest([]byte(version)), receipt.SHA256)
		expected := []model.ReleaseManifestItem{{Path: path, Digest: gitops.ManifestDigest([]byte(content))}}
		if backend {
			expected = append(expected, model.ReleaseManifestItem{Path: companion, Digest: second.ExpectedHash})
			raw, e := dir.ReadFile(companion)
			require.NoError(t, e)
			if reference {
				require.Equal(t, "# before\n"+yaml, string(raw))
			} else {
				require.Equal(t, yaml, string(raw))
			}
			require.True(t, receipt.Runtime.MOTDVerified)
			for _, fault := range []string{"missing", "changed-platform", "wrong-limit", "old-generation", "stale"} {
				var changed model.JarReceipt
				require.NoError(t, json.Unmarshal([]byte(got.JarReceipt), &changed))
				switch fault {
				case "missing":
					changed.Runtime = nil
				case "changed-platform":
					changed.Runtime.Platform = "velocity"
				case "wrong-limit":
					changed.Runtime.ObservedMax++
				case "old-generation":
					var base jarBaseline
					require.NoError(t, json.Unmarshal([]byte(got.JarBaseline), &base))
					changed.Generation = base.Process.Generation
				case "stale":
					changed.Runtime.CheckedAt = got.CreatedAt.Add(-time.Minute)
				}
				body, e := json.Marshal(changed)
				require.NoError(t, e)
				stale := *got
				stale.JarReceipt = string(body)
				require.False(t, gitops.VerifiedJarReceipt(stale, server.ID), fault)
			}
		}
		require.Equal(t, deliveryFilesDigest(expected), receipt.ConfigDigest)
		raw, err := dir.ReadFile(path)
		require.NoError(t, err)
		require.Equal(t, content, string(raw))
		return receipt.Generation
	}
	batchA := publish(first, 1, lockA)
	require.Empty(t, disk.calls)
	if !reference && fault != "" && fault != "interrupted-rollback" {
		disk.fault = fault
		switch fault {
		case "missing_authorizer":
			delivery.SetJarAuthorizer(nil)
		case "drift":
			disk.current.Generation = gitops.ManifestDigest([]byte("changed"))
		case "jar_drift":
			disk.current.SHA256 = gitops.ManifestDigest([]byte("different"))
		case "cfg_drift":
			require.NoError(t, dir.WriteFile(path, []byte("show-max-players = 5"), 0600))
		case "catalog":
			clear(blobs)
		case "config_readback":
			disk.corrupt = true
		case "ticket":
			require.NoError(t, db.Model(&model.DeliveryBatch{}).Where("id = ?", batchA.ID).Update("jar_lock_id", lockB.ID).Error)
		case "concurrent":
			other := model.DeliveryBatch{UUID: "other", IdempotencyKey: "another-publish", State: model.DeliveryBatchApplying}
			require.NoError(t, db.Create(&other).Error)
			require.NoError(t, db.Create(&model.DeliveryTarget{BatchID: other.ID, TargetID: server.ID, State: model.DeliveryTargetStatePrepared}).Error)
		}
		require.Error(t, approve(batchA))
		got, err := delivery.Get(batchA.ID)
		require.NoError(t, err)
		require.Empty(t, got.JarReceipt)
		require.NotEqual(t, model.DeliveryBatchSucceeded, got.State)
		switch fault {
		case "ticket", "drift", "jar_drift", "cfg_drift", "catalog", "jar_revoked", "missing_authorizer":
			require.Empty(t, disk.calls)
		case "revoked", "concurrent", "cache", "jar_revoked_after_cache":
			require.Equal(t, []string{"cache"}, disk.calls)
		case "jar_revoked_after_stop":
			require.Equal(t, []string{"cache", "stop"}, disk.calls)
			require.Empty(t, disk.writes)
		case "start_race", "config_during_stop", "identity_during_stop", "revision_during_stop", "still_running":
			require.Empty(t, disk.writes)
		case "config_readback":
			require.NotContains(t, disk.calls, "install")
		case "ack_lost", "jar_readback":
			require.NotContains(t, disk.calls, "start")
		default:
			require.Contains(t, disk.calls, "probe")
		}
		return
	}
	require.NoError(t, approve(batchA))
	runA := assertActive(batchA, a, "1.0")
	batchB := publish(next, 2, lockB)
	require.NoError(t, approve(batchB))
	runB := assertActive(batchB, b, "2.0")
	require.NotEqual(t, runA, runB)
	var history model.ReleaseManifest
	require.NoError(t, db.Where("source_commit = ?", first.commit).First(&history).Error)
	request := gitops.RollbackCreateRequest{Environment: "test", TargetManifestID: history.ID, HistoryDeliveryID: batchA.ID, TargetIDs: ids, IdempotencyKey: "return-to-first"}
	_, _, err = rollback.Create(ctx, 7, request, allowed)
	require.Error(t, err)
	if reference {
		adopt(first, 3)
	} else {
		adopt(revert, 3)
	}
	order, _, err := rollback.Create(ctx, 7, request, allowed)
	require.NoError(t, err)
	require.Equal(t, lockA.ID, order.JarLockID)
	require.Equal(t, lockA.Digest, order.JarLockDigest)
	require.Equal(t, batchA.ID, order.HistoryDeliveryID)
	_, err = rollback.Approve(ctx, 8, order.ID, order.TargetRevision, "reviewed")
	require.NoError(t, err)
	// 历史回退审批完成后若申请人降级，不得代其创建制品交付批次。
	delivery.SetJarAuthorizer(func(uint, uint) bool { return false })
	_, err = rollback.Execute(ctx, 8, order.ID, allowed)
	require.ErrorIs(t, err, ErrDeliveryApprovalRequired)
	require.Len(t, disk.writes, 2+extraWrites)
	delivery.SetJarAuthorizer(accountCanPublish)
	pending, err := rollback.Execute(ctx, 8, order.ID, allowed)
	require.NoError(t, err)
	require.Equal(t, model.RollbackStatusPaused, pending.State)
	require.Equal(t, "DELIVERY_APPROVAL_REQUIRED", pending.FailureCode)
	require.Len(t, disk.writes, 2+extraWrites)
	restore, err := delivery.Get(pending.DeliveryID)
	require.NoError(t, err)
	require.Equal(t, lockA.ID, restore.JarLockID)
	if fault == "interrupted-rollback" {
		require.NoError(t, db.Model(restore).Update("state", model.DeliveryBatchApplying).Error)
		require.NoError(t, db.Model(&model.ApprovalTicket{}).Where("id=?", *restore.ApprovalID).Update("status", model.ApprovalStatusExecuting).Error)
		var target model.DeliveryTarget
		require.NoError(t, db.Where("batch_id=?", restore.ID).First(&target).Error)
		require.NoError(t, db.Model(&target).Updates(map[string]any{"current_step": "activate", "state": model.DeliveryTargetStateReadbackOK, "applied_digest": target.ExpectedDigest}).Error)
		_, _, e := delivery.approvals.RecoverInterruptedExecutions()
		require.NoError(t, e)
		for range 3 {
			require.NoError(t, delivery.RecoverInterruptedPairs(ctx))
			require.NoError(t, rollback.RecoverInterrupted(ctx))
		}
		current, e := rollback.Get(ctx, 7, order.ID)
		require.NoError(t, e)
		require.Equal(t, model.RollbackStatusPaused, current.State)
		require.Equal(t, "RECEIPT_UNCONFIRMED", current.FailureCode)
		require.NoError(t, db.First(&target, target.ID).Error)
		require.Equal(t, "activate", target.CurrentStep)
		require.Equal(t, target.ExpectedDigest, target.AppliedDigest)
		require.False(t, applyingPair(db, server.ID))
		require.Len(t, disk.writes, 2+extraWrites)
		return
	}
	require.NoError(t, approve(restore))
	runReplay := assertActive(restore, a, "1.0")
	require.NotEqual(t, runA, runReplay)
	require.NotEqual(t, runB, runReplay)
	final, err := rollback.Get(ctx, 7, order.ID)
	require.NoError(t, err)
	require.Equal(t, model.RollbackStatusSucceeded, final.State)
	again, err := rollback.Execute(ctx, 7, order.ID, allowed)
	require.NoError(t, err)
	require.Equal(t, restore.ID, again.DeliveryID)
	calls := []string{"cache", "stop", "config", "install", "start", "probe"}
	firstCalls := slices.Clone(calls)
	if backend && !reference {
		firstCalls = slices.Insert(firstCalls, 2, "config")
	}
	require.Equal(t, append(append(firstCalls, calls...), calls...), disk.calls)
	require.Len(t, disk.writes, 3+extraWrites)
}
