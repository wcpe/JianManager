package service

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/testutil/memdb"
)

type deskFixture struct {
	generation string
	values     map[string]deskValue
	actions    []string
	failed     bool
	revoked    bool
}

func (d *deskFixture) Inspect(context.Context, *model.Instance) (string, error) {
	return d.generation, nil
}
func (d *deskFixture) Read(_ context.Context, _ *model.Instance, p string) (deskValue, error) {
	return d.values[p], nil
}
func (d *deskFixture) Prepare(context.Context, *model.Instance, deskFile) error { return nil }
func (d *deskFixture) Write(_ context.Context, _ *model.Instance, f deskFile) error {
	d.actions = append(d.actions, "write")
	d.values[f.Path] = f.After
	if d.failed {
		return ErrDeskBlocked
	}
	return nil
}
func (d *deskFixture) Stop(context.Context, *model.Instance, string) error {
	d.actions = append(d.actions, "stop")
	return nil
}
func (d *deskFixture) Start(context.Context, *model.Instance) error {
	d.actions = append(d.actions, "start")
	d.generation = gitops.ManifestDigest([]byte(d.generation))
	return nil
}
func (d *deskFixture) Verify(context.Context, *model.Instance, string, []deskFile) (string, error) {
	d.actions = append(d.actions, "verify")
	return d.generation, nil
}

func newDesk(t *testing.T) (*ReleaseDesk, *deskFixture, DeskRequest) {
	t.Helper()
	db := memdb.Open(t)
	require.NoError(t, db.AutoMigrate(&model.ReleaseOperation{}, &model.Instance{}, &model.Node{}, &model.DeliveryBatch{}, &model.DeliveryTarget{}, &model.GitOpsWorkspace{}, &model.GitOpsWorkspaceFile{}, &model.GitOpsWorkspaceCommit{}, &model.GitOpsSource{}, &model.GitOpsObservation{}))
	original, err := deskText("velocity.toml", "show-max-players = 50")
	require.NoError(t, err)
	d := &deskFixture{generation: strings.Repeat("a", 64), values: map[string]deskValue{"velocity.toml": original}}
	s := &ReleaseDesk{db: db, node: d, allowed: func(actor, target uint, review bool) bool {
		return (target == 1 || target == 2) && (!review && actor == 7 || review && actor == 8 && !d.revoked)
	}}
	for n, env := range []string{"prod", "test"} {
		i := model.Instance{ID: uint(n + 1), Name: env + "-velocity", UUID: env + "-proxy", NodeID: 1, ServerPort: 25564 + n, Type: model.InstanceTypeMinecraftJava, Role: model.InstanceRoleProxy, ProcessType: model.ProcessTypeDaemon, Status: model.InstanceStatusRunning, Tags: fmt.Sprintf(`["environment:%s","namespace:%s","platform:velocity"]`, env, env)}
		require.NoError(t, db.Create(&i).Error)
	}
	remote := gitops.New(db, func() *http.Client {
		return &http.Client{Transport: roundTripperFunc(func(*http.Request) (*http.Response, error) { return nil, ErrDeskBlocked })}
	})
	t.Cleanup(remote.Close)
	s.source = remote
	s.ws = gitops.NewWorkspaceService(db).WithRemote(remote)
	src := model.GitOpsSource{ID: 1, GitOpsBinding: model.GitOpsBinding{Owner: "team", Repo: "sample", Branch: "main", Enabled: true, Revision: 1, PollSeconds: 300}, State: "ready", Commit: strings.Repeat("a", 40), Tree: strings.Repeat("b", 40)}
	require.NoError(t, db.Save(&src).Error)
	w := model.GitOpsWorkspace{ID: 3, SourceID: 1, OwnerID: 7, Branch: "draft", SourceRevision: 1, HeadCommit: src.Commit, HeadTree: src.Tree, BaseCommit: src.Commit, BaseTree: src.Tree, RootPath: "work", State: "ready", Revision: 1}
	require.NoError(t, db.Create(&w).Error)
	return s, d, DeskRequest{Kind: "emergency", Live: true, Target: 1, Path: "velocity.toml", Before: original.SHA256, Content: "show-max-players = 51", Reason: "restore capacity"}
}

func TestDeskEmergencyIndependentApprovalAndRecovery(t *testing.T) {
	s, d, req := newDesk(t)
	ctx := t.Context()
	o, e := s.Request(ctx, 7, req)
	require.NoError(t, e)
	a := DeskAction{Digest: o.Digest, Confirmation: o.InstanceName}
	require.Equal(t, "review", o.State)
	_, e = s.Act(ctx, 7, o.ID, "execute", a)
	require.Error(t, e)
	_, e = s.Act(ctx, 7, o.ID, "approve", a)
	require.Error(t, e)
	_, e = s.Act(ctx, 9, o.ID, "approve", a)
	require.Error(t, e)
	_, e = s.Act(ctx, 8, o.ID, "approve", DeskAction{Digest: "different"})
	require.Error(t, e)
	ready, e := s.Act(ctx, 8, o.ID, "approve", a)
	require.NoError(t, e)
	require.Equal(t, "ready", ready.State)
	_, e = s.Act(ctx, 8, o.ID, "execute", a)
	require.Error(t, e)
	_, e = s.Act(ctx, 7, o.ID, "execute", DeskAction{Digest: o.Digest})
	require.Error(t, e)
	require.Empty(t, d.actions)
	done, e := s.Act(ctx, 7, o.ID, "execute", a)
	require.NoError(t, e)
	require.Equal(t, "pending_restart", done.State)
	require.True(t, done.NeedsSync)
	require.Equal(t, []string{"write"}, d.actions)
	require.Equal(t, req.Content, d.values[req.Path].Text)
	_, e = s.Act(ctx, 7, o.ID, "execute", a)
	require.Error(t, e)
	_, e = s.Act(ctx, 7, o.ID, "sync", a)
	require.Error(t, e)
	restored, e := s.Request(ctx, 7, DeskRequest{Kind: "rollback", Target: 1, Reason: "restore original", Live: true, ParentID: o.ID})
	require.NoError(t, e)
	a.Digest = restored.Digest
	_, e = s.Act(ctx, 8, restored.ID, "approve", a)
	require.NoError(t, e)
	_, e = s.Act(ctx, 7, restored.ID, "execute", a)
	require.NoError(t, e)
	require.Equal(t, req.Before, d.values[req.Path].SHA256)
	require.Equal(t, []string{"write", "write"}, d.actions)
	rows, e := s.List(ctx, 7, 1)
	require.NoError(t, e)
	body, e := json.Marshal(rows)
	require.NoError(t, e)
	require.NotContains(t, string(body), "show-max")
}
func TestDeskFences(t *testing.T) {
	for _, fault := range []string{"config", "generation", "binding", "access", "expired", "modified", "concurrent", "disconnected", "interrupted", "wrong-instance"} {
		t.Run(fault, func(t *testing.T) {
			s, d, in := newDesk(t)
			ctx := t.Context()
			o, e := s.Request(ctx, 7, in)
			require.NoError(t, e)
			a := DeskAction{Digest: o.Digest, Confirmation: o.InstanceName}
			_, e = s.Act(ctx, 8, o.ID, "approve", a)
			require.NoError(t, e)
			row := s.db.Model(&model.ReleaseOperation{}).Where("id = ?", o.ID)
			switch fault {
			case "config":
				d.values[in.Path] = deskValue{SHA256: strings.Repeat("0", 64)}
			case "generation":
				d.generation = strings.Repeat("b", 64)
			case "binding":
				require.NoError(t, s.db.Model(&model.Instance{}).Where("id = ?", 1).Update("node_id", 3).Error)
			case "access":
				d.revoked = true
			case "expired":
				o.ExpiresAt = time.Now().Add(-time.Minute)
				o.Digest = operationDigest(&o.ReleaseOperation)
				a.Digest = o.Digest
				require.NoError(t, row.Updates(map[string]any{"expires_at": o.ExpiresAt, "digest": o.Digest}).Error)
			case "modified":
				require.NoError(t, row.Update("plan", "{}").Error)
			case "concurrent":
				require.NoError(t, s.db.Create(&model.ReleaseOperation{InstanceID: 1, State: "running"}).Error)
			case "disconnected":
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
			case "interrupted":
				require.NoError(t, row.Update("state", "running").Error)
				require.NoError(t, s.Recover())
			case "wrong-instance":
				a.Confirmation = "test-velocity"
			}
			_, e = s.Act(ctx, 7, o.ID, "execute", a)
			require.Error(t, e)
			require.Empty(t, d.actions)
		})
	}
}
func TestDeskProductionControl(t *testing.T) {
	s, d, in := newDesk(t)
	instance := NewInstanceService(s.db, nil, nil)
	require.ErrorIs(t, instance.Start(1), ErrProductionConfirmation)
	require.ErrorIs(t, instance.Stop(1), ErrProductionConfirmation)
	require.ErrorIs(t, instance.Restart(1), ErrProductionConfirmation)
	require.ErrorIs(t, instance.Kill(1), ErrProductionConfirmation)
	require.ErrorIs(t, instance.SendCommand(1, "/minecraft:stop"), ErrProductionConfirmation)
	for _, a := range []InstanceBatchAction{InstanceBatchStop, InstanceBatchStart, InstanceBatchRestart, InstanceBatchKill, InstanceBatchCommand} {
		e := NewInstanceBatchService(s.db, nil).delegateBatchOne(InstanceBatchRequest{Action: a, Command: "end"}, &model.Instance{Name: "sample", Tags: `["environment:prod","namespace:prod"]`})
		require.ErrorIs(t, e, ErrProductionConfirmation)
	}
	for _, cmd := range []string{"STOP", "velocity shutdown", "/bukkit:reload", "say hello\nstop", "/restart"} {
		require.True(t, productionCommand(cmd))
	}
	require.False(t, productionCommand("list"))
	in.Kind = "restart"
	in.Live = false
	o, e := s.Request(t.Context(), 7, in)
	require.NoError(t, e)
	a := DeskAction{Digest: o.Digest, Confirmation: o.InstanceName}
	_, e = s.Act(t.Context(), 8, o.ID, "approve", a)
	require.NoError(t, e)
	require.Empty(t, d.actions)
	done, e := s.Act(t.Context(), 7, o.ID, "execute", a)
	require.NoError(t, e)
	require.Equal(t, "verified", done.State)
	require.Equal(t, []string{"stop", "start", "verify"}, d.actions)
}
func TestDeskImportAndSnapshot(t *testing.T) {
	s, d, _ := newDesk(t)
	ctx := t.Context()
	files := []DeskUpload{{"sample/velocity.toml", []byte("show-max-players = 51")}, {"sample/plugins/Example/config.yml", []byte("radius: 3")}}
	preview, e := s.Import(ctx, 7, 3, 2, 1, files, "", nil)
	require.NoError(t, e)
	require.Len(t, preview.Items, 2)
	require.Empty(t, d.actions)
	rows, e := s.ws.Files(ctx, 3, 7, "")
	require.NoError(t, e)
	require.Empty(t, rows)
	selected := []string{preview.Items[0].RepoPath, preview.Items[1].RepoPath}
	_, e = s.Import(ctx, 7, 3, 2, 1, files, "wrong", selected)
	require.Error(t, e)
	result, e := s.Import(ctx, 7, 3, 2, 1, files, preview.Digest, selected)
	require.NoError(t, e)
	require.EqualValues(t, 2, result.Revision)
	_, e = s.Import(ctx, 7, 3, 2, 1, files, preview.Digest, selected)
	require.Error(t, e)
	rows, e = s.ws.Files(ctx, 3, 7, "")
	require.NoError(t, e)
	require.Len(t, rows, 2)
	raw := map[string]string{}
	for _, f := range rows {
		raw[f.Path] = f.Content
	}
	b, _ := json.Marshal(raw)
	c := model.GitOpsWorkspaceCommit{WorkspaceID: 3, Commit: strings.Repeat("a", 40), Tree: strings.Repeat("b", 40), AuthorID: 7, ChangedFiles: string(b), SnapshotDigest: gitops.ManifestDigest(b)}
	require.NoError(t, s.db.Create(&c).Error)
	require.NoError(t, s.db.Model(&model.GitOpsWorkspace{}).Where("id = ?", 3).Update("state", "ready").Error)
	versions, e := s.Versions(ctx, 7, 3)
	require.NoError(t, e)
	require.Len(t, versions, 1)
	d.values["plugins/Example/config.yml"], e = deskText("plugins/Example/config.yml", "radius: 1")
	require.NoError(t, e)
	req := DeskRequest{Target: 2, Kind: "test", Reason: "review sample", WorkspaceID: 3, Commit: c.Commit}
	o, e := s.Request(ctx, 7, req)
	require.NoError(t, e)
	require.Equal(t, "ready", o.State)
	require.Empty(t, d.actions)
	_, e = s.Request(ctx, 7, DeskRequest{Target: 1, ParentID: o.ID, Kind: "promote", Reason: "missing test"})
	require.Error(t, e)
	done, e := s.Act(ctx, 7, o.ID, "execute", DeskAction{Digest: o.Digest, Confirmation: o.InstanceName})
	require.NoError(t, e)
	require.Equal(t, "verified", done.State)
	require.Equal(t, []string{"stop", "write", "write", "start", "verify"}, d.actions)
	_, e = s.Request(ctx, 7, DeskRequest{Target: 1, ParentID: o.ID, Kind: "promote", Reason: "missing Git"})
	require.Error(t, e)
}
func zipSample(t *testing.T, files map[string]string) []byte {
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for k, v := range files {
		item, e := w.Create(k)
		require.NoError(t, e)
		_, e = io.WriteString(item, v)
		require.NoError(t, e)
	}
	require.NoError(t, w.Close())
	return b.Bytes()
}
func TestDeskRejectsInvalidUploads(t *testing.T) {
	s, d, _ := newDesk(t)
	for _, pair := range []DeskUpload{
		{"../config/file.yml", []byte("a: b")}, {"plugins/Example/playerdata/world.yml", []byte("a: b")}, {"plugins/Test.jar", []byte("bad")},
		{"extra.zip", zipSample(t, map[string]string{"parent/../secret.yml": "no"})}, {"config/settings.yml", []byte("password: sample")},
		{"environments/prod/instances/other/files/velocity.toml", []byte("value = 1")}, {"config/a.json", []byte("{")},
	} {
		_, e := s.Import(t.Context(), 7, 3, 2, 1, []DeskUpload{pair}, "", nil)
		require.Error(t, e, pair.Path)
	}
	jar := zipSample(t, map[string]string{"plugin.yml": "name: Example\nversion: 1.2.3"})
	archive := zipSample(t, map[string]string{"plugins/Example.jar": string(jar), "plugins/Example/settings.yml": "range: 5", "logs/latest.log": "skip"})
	summary, e := s.Import(t.Context(), 7, 3, 2, 1, []DeskUpload{{"release.zip", archive}}, "", nil)
	require.NoError(t, e)
	require.Len(t, summary.Items, 2)
	require.Equal(t, 1, summary.Ignored)
	require.Empty(t, d.actions)
}

// Source transport serves real Git-shaped objects without network fallback.
func deskRemote(t *testing.T, s *ReleaseDesk, files map[string]string, move *bool) {
	t.Helper()
	head, tree := strings.Repeat("a", 40), strings.Repeat("b", 40)
	objects := map[string]any{}
	objects["git/commits/"+head] = map[string]any{"sha": head, "tree": map[string]string{"sha": tree}, "parents": []string{}, "committer": map[string]string{"date": "2026-01-01T10:00:00Z"}}
	var entries []map[string]any
	for name, body := range files {
		oid := fmt.Sprintf("%x", sha1.Sum([]byte(fmt.Sprintf("blob %d\x00%s", len(body), body))))
		entries = append(entries, map[string]any{"sha": oid, "path": name, "size": len(body), "type": "blob", "mode": "100644"})
		objects["git/blobs/"+oid] = map[string]any{"sha": oid, "size": len(body), "encoding": "base64", "content": base64.StdEncoding.EncodeToString([]byte(body))}
	}
	objects["git/trees/"+tree+"?recursive=1"] = map[string]any{"sha": tree, "tree": entries, "truncated": false}
	client := &http.Client{Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		key := strings.TrimPrefix(req.URL.RequestURI(), "/repos/team/sample/")
		obj, ok := objects[key]
		if key == "branches/main" {
			sha := head
			if *move {
				sha = strings.Repeat("f", 40)
			}
			obj = map[string]any{"name": "main", "protected": true, "commit": map[string]any{"sha": sha, "commit": map[string]any{"tree": map[string]string{"sha": tree}}}}
			ok = true
		}
		if !ok || req.Method != "GET" {
			return nil, ErrDeskBlocked
		}
		b, _ := json.Marshal(obj)
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(b))}, nil
	})}
	// Avoid the bootstrap poll racing the controlled head-drift fixture.
	toggle := func(on bool) {
		require.NoError(t, s.db.Model(&model.GitOpsSource{}).Where("id = ?", 1).Update("enabled", on).Error)
	}
	toggle(false)
	s.source = gitops.New(s.db, func() *http.Client { return client })
	toggle(true)
	t.Cleanup(s.source.Close)
}

func TestDeskPromoteAndRecheckApprovedTree(t *testing.T) {
	s, d, _ := newDesk(t)
	ctx := t.Context()
	a, _ := deskText("velocity.toml", "bind='qa'\nshow-max-players = 50")
	b, _ := deskText("velocity.toml", "bind='qa'\nshow-max-players = 51")
	test := model.ReleaseOperation{InstanceID: 2, OwnerID: 7, State: "verified", InstanceName: "test-velocity", Environment: "test", Kind: "test", Receipt: strings.Repeat("e", 64), Commit: strings.Repeat("c", 40)}
	body, _ := json.Marshal(deskPlan{Role: model.InstanceRoleProxy, Files: []deskFile{{"velocity.toml", a, b}}})
	test.Plan = string(body)
	test.Digest = operationDigest(&test)
	require.NoError(t, s.db.Create(&test).Error)
	moved := false
	d.values["velocity.toml"], _ = deskText("velocity.toml", "bind='live'\nshow-max-players = 25")
	const desired = "bind='live'\nshow-max-players = 51"
	deskRemote(t, s, map[string]string{repoConfig("prod", "prod-velocity", "velocity.toml"): desired}, &moved)
	req := DeskRequest{Kind: "promote", Target: 1, ParentID: test.ID, Reason: "release reviewed change"}
	order, e := s.Request(ctx, 7, req)
	require.NoError(t, e)
	require.Equal(t, desired, order.Files[0].After.Text)
	require.Equal(t, test.ID, order.ParentID)
	action := DeskAction{Digest: order.Digest, Confirmation: order.InstanceName}
	_, e = s.Act(ctx, 8, order.ID, "approve", action)
	require.NoError(t, e)
	moved = true
	_, e = s.Act(ctx, 7, order.ID, "execute", action)
	require.ErrorIs(t, e, gitops.ErrSourceChanged)
	require.Empty(t, d.actions)
	moved = false
	done, e := s.Act(ctx, 7, order.ID, "execute", action)
	require.NoError(t, e)
	require.Equal(t, "verified", done.State)
	require.Equal(t, desired, d.values["velocity.toml"].Text)
	require.Equal(t, []string{"stop", "write", "start", "verify"}, d.actions)
}

func TestDeskBackportDoesNotPublishOrHideDrift(t *testing.T) {
	s, d, in := newDesk(t)
	ctx := t.Context()
	order, e := s.Request(ctx, 7, in)
	require.NoError(t, e)
	a := DeskAction{Digest: order.Digest, Confirmation: order.InstanceName}
	_, e = s.Act(ctx, 8, order.ID, "approve", a)
	require.NoError(t, e)
	_, e = s.Act(ctx, 7, order.ID, "execute", a)
	require.NoError(t, e)
	_, e = s.Backport(ctx, 8, order.ID, 3, 1, a.Digest)
	require.Error(t, e)
	ws, e := s.Backport(ctx, 7, order.ID, 3, 1, a.Digest)
	require.NoError(t, e)
	require.Equal(t, "dirty", ws.State)
	_, e = s.Backport(ctx, 7, order.ID, 3, 1, a.Digest)
	require.Error(t, e)
	summary, e := s.ws.DiffSummary(ctx, 3, 7)
	require.NoError(t, e)
	require.Len(t, summary.Items, 1)
	require.False(t, summary.Items[0].Staged)
	require.Equal(t, in.Content, summary.Items[0].After)
	pending, e := s.Detail(ctx, 7, order.ID)
	require.NoError(t, e)
	require.True(t, pending.NeedsSync)
	moved := false
	deskRemote(t, s, map[string]string{summary.Items[0].Path: in.Content}, &moved)
	done, e := s.Act(ctx, 7, order.ID, "sync", a)
	require.NoError(t, e)
	require.False(t, done.NeedsSync)
	require.Equal(t, []string{"write"}, d.actions)
}

func TestDeskConfigAdditionAndExplicitInverse(t *testing.T) {
	s, d, in := newDesk(t)
	ctx := t.Context()
	body := map[string]string{"plugins/Example/settings.yml": "radius: 2"}
	p := "plugins/Example/settings.yml"
	raw, err := pluginBody(p, body[p], "test", "test-velocity")
	require.NoError(t, err)
	payload, _ := json.Marshal(map[string]string{repoConfig("test", "test-velocity", p): raw})
	c := model.GitOpsWorkspaceCommit{WorkspaceID: 3, AuthorID: 7, Commit: strings.Repeat("a", 40), Tree: strings.Repeat("b", 40), ChangedFiles: string(payload), SnapshotDigest: gitops.ManifestDigest(payload)}
	require.NoError(t, s.db.Create(&c).Error)
	d.values[p] = missingDeskFile(p)
	order, err := s.Request(ctx, 7, DeskRequest{Target: 2, Kind: "test", WorkspaceID: 3, Commit: c.Commit, Reason: "install config"})
	require.NoError(t, err)
	require.True(t, order.Files[0].Before.Missing)
	apply := func(o DeskDetail) {
		done, err := s.Act(ctx, 7, o.ID, "execute", DeskAction{Digest: o.Digest, Confirmation: o.InstanceName})
		require.NoError(t, err)
		require.Equal(t, "verified", done.State)
	}
	apply(order)
	require.False(t, d.values[p].Missing)
	undo := DeskRequest{Target: 2, Kind: "rollback", ParentID: order.ID, Reason: "restore config"}
	rollback, err := s.Request(ctx, 7, undo)
	require.NoError(t, err)
	require.True(t, rollback.Files[0].After.Missing)
	apply(rollback)
	require.True(t, d.values[p].Missing)
	d.values[in.Path] = missingDeskFile(in.Path)
	_, err = s.Live(ctx, 7, 1, in.Path)
	require.Error(t, err)
}

func TestDeskFailedWriteNeverStartsAndRereadDoesNotRepeat(t *testing.T) {
	s, d, in := newDesk(t)
	d.failed = true
	in.Live = false
	ctx := t.Context()
	o, e := s.Request(ctx, 7, in)
	require.NoError(t, e)
	a := DeskAction{Digest: o.Digest, Confirmation: o.InstanceName}
	_, e = s.Act(ctx, 8, o.ID, "approve", a)
	require.NoError(t, e)
	result, e := s.Act(ctx, 7, o.ID, "execute", a)
	require.NoError(t, e)
	require.Equal(t, "failed", result.State)
	_, e = s.Act(ctx, 7, o.ID, "execute", a)
	require.Error(t, e)
	require.Equal(t, []string{"stop", "write"}, d.actions)
}

func TestProductionAdministratorReviewsOwnRelease(t *testing.T) {
	for _, scenario := range []string{"allowed", "ordinary", "revoked", "stale", "second-admin"} {
		t.Run(scenario, func(t *testing.T) {
			desk, node, req := newDesk(t)
			desk.WithDeployment(&Deployment{Role: ProductionPlane})
			admin := scenario != "ordinary"
			desk.SetAdminReview(func(actor uint, ids []uint) bool { return admin && actor == 7 && len(ids) == 1 && ids[0] == 1 })
			desk.allowed = func(actor, id uint, review bool) bool { return id == 1 && (actor == 7 || review && actor == 8) }
			ctx := t.Context()
			order, e := desk.Request(ctx, 7, req)
			require.NoError(t, e)
			detail, e := desk.Detail(ctx, 7, order.ID)
			require.NoError(t, e)
			require.Equal(t, admin, detail.CanSelfReview)
			action := DeskAction{Digest: order.Digest, Confirmation: order.InstanceName}
			_, e = desk.Act(ctx, 7, order.ID, "execute", action)
			require.Error(t, e)
			require.Empty(t, node.actions)
			actor := uint(7)
			if scenario == "second-admin" {
				actor = 8
			}
			if scenario == "stale" {
				action.Digest = strings.Repeat("f", 64)
			}
			reviewed, e := desk.Act(ctx, actor, order.ID, "approve", action)
			if scenario == "ordinary" || scenario == "stale" {
				require.Error(t, e)
				require.Empty(t, node.actions)
				return
			}
			require.NoError(t, e)
			require.Equal(t, actor, reviewed.ReviewerID)
			require.Equal(t, "ready", reviewed.State)
			require.Empty(t, node.actions)
			_, e = desk.Act(ctx, actor, order.ID, "approve", action)
			require.Error(t, e)
			_, e = desk.Act(ctx, 7, order.ID, "execute", DeskAction{Digest: order.Digest})
			require.Error(t, e)
			require.Empty(t, node.actions)
			if scenario == "revoked" {
				admin = false
			}
			done, e := desk.Act(ctx, 7, order.ID, "execute", action)
			if scenario == "revoked" {
				require.Error(t, e)
				require.Empty(t, node.actions)
				return
			}
			require.NoError(t, e)
			require.Equal(t, "pending_restart", done.State)
			require.Equal(t, []string{"write"}, node.actions)
			_, e = desk.Act(ctx, 7, order.ID, "execute", action)
			require.Error(t, e)
			require.Equal(t, []string{"write"}, node.actions)
		})
	}
}
