package service

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	"github.com/wcpe/JianManager/internal/controlplane/model"
)

func pinDesk(t *testing.T, s *ReleaseDesk, role string, key string) string {
	t.Helper()
	require.NoError(t, s.db.AutoMigrate(&model.DeploymentPin{}, &model.ReleaseWave{}, &model.InstanceSnapshot{}, &model.GitOpsManagedFile{}, &model.GitOpsDrift{}))
	path := filepath.Join(t.TempDir(), "identity")
	_, err := PinDeployment(s.db, role, path, key, true)
	require.ErrorIs(t, err, ErrPlaneMismatch, "mixed databases are never promoted")
	foreign := uint(1)
	if role == ProductionPlane {
		foreign = 2
	}
	require.NoError(t, s.db.Delete(&model.Instance{}, foreign).Error)
	install, err := PinDeployment(s.db, role, path, key, true)
	require.NoError(t, err)
	s.WithDeployment(install)
	return path
}

func TestGuideLegacyInstallationNeverImplicitlySelectsProduction(t *testing.T) {
	for _, secure := range []bool{false, true} {
		role, err := PlaneRole("", false, secure)
		require.NoError(t, err)
		require.Equal(t, DevelopmentPlane, role)
		require.False(t, (&Deployment{Role: role}).permits("prod"))
	}
	_, err := PlaneRole("unknown", false, true)
	require.ErrorIs(t, err, ErrPlaneMismatch)
	s, _, _ := newDesk(t)
	filename := pinDesk(t, s, DevelopmentPlane, "")
	for start := 0; start < 2; start++ {
		d, err := PinDeployment(s.db, DevelopmentPlane, filename, "", start == 1)
		require.NoError(t, err)
		require.Equal(t, s.plane.PublicKey, d.PublicKey)
	}
}

func TestGuidePinRejectsReadableIdentityOnUnix(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows uses directory ACLs")
	}
	s, _, _ := newDesk(t)
	file := pinDesk(t, s, DevelopmentPlane, "")
	require.NoError(t, os.Chmod(file, 0o644))
	_, err := PinDeployment(s.db, DevelopmentPlane, file, "", true)
	require.ErrorIs(t, err, ErrPlaneMismatch)
}

func TestGuideIndependentPanels(t *testing.T) {
	t.Run("separate", func(t *testing.T) { exercisePromotion(t, false) })
	t.Run("platform-admin", func(t *testing.T) { exercisePromotion(t, true) })
}
func exercisePromotion(t *testing.T, self bool) {
	_, err := PlaneRole(ProductionPlane, true, true)
	require.Error(t, err)
	_, err = PlaneRole(ProductionPlane, false, false)
	require.Error(t, err)
	dev, _, _ := newDesk(t)
	path := pinDesk(t, dev, DevelopmentPlane, "")
	_, err = PinDeployment(dev.db, ProductionPlane, path, "", true)
	require.ErrorIs(t, err, ErrPlaneMismatch)
	_, err = PinDeployment(dev.db, DevelopmentPlane, path+"-other", "", true)
	require.ErrorIs(t, err, ErrPlaneMismatch)
	again, err := PinDeployment(dev.db, DevelopmentPlane, path, "", true)
	require.NoError(t, err)
	require.Equal(t, dev.plane.PublicKey, again.PublicKey)
	prod, worker, _ := newDesk(t)
	pinDesk(t, prod, ProductionPlane, dev.plane.PublicKey)
	ctx := t.Context()
	a, _ := deskText("velocity.toml", "bind='qa'\nshow-max-players = 40")
	b, _ := deskText("velocity.toml", "bind='qa'\nshow-max-players = 51")
	body, _ := json.Marshal(deskPlan{Role: model.InstanceRoleProxy, Files: []deskFile{{"velocity.toml", a, b}}})
	verified := time.Now().UTC().Truncate(time.Second)
	row := model.ReleaseOperation{VerifiedAt: &verified, InstanceID: 2, OwnerID: 7, State: "verified", InstanceName: "test-velocity", Environment: "test", Kind: "test", Receipt: strings.Repeat("e", 64), Commit: strings.Repeat("c", 40), Plan: string(body)}
	row.Digest = operationDigest(&row)
	require.NoError(t, dev.db.Create(&row).Error)
	_, err = dev.ExportProof(ctx, 8, row.ID)
	require.Error(t, err)
	proof, err := dev.ExportProof(ctx, 7, row.ID)
	require.NoError(t, err)
	raw, _ := json.Marshal(proof)
	require.NotContains(t, string(raw), "show-max-players")
	target, _, err := prod.target(7, 1, false)
	require.NoError(t, err)
	_, err = prod.plane.verify(&proof, target, time.Now().Add(8*24*time.Hour))
	require.Error(t, err)
	req := DeskRequest{Target: 1, Kind: "promote", Reason: "reviewed release", ParentID: row.ID}
	_, err = prod.Request(ctx, 7, req)
	require.ErrorIs(t, err, ErrTestProof)
	req.ParentID = 0
	req.Proof = &proof
	proof.Claims.Commit = strings.Repeat("1", 40)
	_, err = prod.Request(ctx, 7, req)
	require.ErrorIs(t, err, ErrTestProof)
	proof.Claims.Commit = row.Commit
	// A valid test receipt still cannot skip independent staging verification.
	_, err = prod.Request(ctx, 7, req)
	require.ErrorIs(t, err, ErrTestProof)
	var stage model.Instance
	require.NoError(t, dev.db.First(&stage, 2).Error)
	stage.ID, stage.Name, stage.UUID, stage.ServerPort = 3, "staging-velocity", "staging-proxy", 25566
	stage.Tags = `["environment:staging","namespace:staging","platform:velocity"]`
	require.NoError(t, dev.db.Create(&stage).Error)
	changed := false
	deskRemote(t, dev, map[string]string{repoConfig("staging", "staging-velocity", "velocity.toml"): "show-max-players = 51"}, &changed)
	reviewer := uint(8)
	admin := self
	if self {
		reviewer = 7
		for _, desk := range []*ReleaseDesk{dev, prod} {
			desk.SetAdminReview(func(actor uint, ids []uint) bool { return actor == 7 && admin })
			grants := desk.allowed
			desk.allowed = func(actor, id uint, review bool) bool {
				return grants(actor, id, review) || actor == 7 && review && grants(actor, id, false)
			}
		}
	}
	previousGrants := dev.allowed
	dev.allowed = func(actor, id uint, review bool) bool {
		if id == stage.ID {
			return previousGrants(actor, 2, review)
		}
		return previousGrants(actor, id, review)
	}
	stageRequest := req
	stageRequest.Target = stage.ID
	staged, err := dev.Request(ctx, 7, stageRequest)
	require.NoError(t, err)
	require.Equal(t, "review", staged.State)
	confirmation := DeskAction{Digest: staged.Digest, Confirmation: staged.InstanceName}
	_, err = dev.Act(ctx, 7, staged.ID, "execute", confirmation)
	require.Error(t, err)
	_, err = dev.Act(ctx, reviewer, staged.ID, "approve", confirmation)
	require.NoError(t, err)
	staged, err = dev.Act(ctx, 7, staged.ID, "execute", confirmation)
	require.NoError(t, err)
	require.Equal(t, "verified", staged.State)
	if self {
		admin = false
		_, err = dev.ExportProof(ctx, 7, staged.ID)
		require.ErrorIs(t, err, ErrTestProof)
		admin = true
	}
	accepted, err := dev.ExportProof(ctx, 7, staged.ID)
	require.NoError(t, err)
	require.Equal(t, "staging", accepted.Claims.Stage)
	_, err = prod.plane.verify(&accepted, target, time.Now().Add(8*24*time.Hour))
	require.ErrorIs(t, err, ErrTestProof)
	req.Proof = &accepted
	moved := false
	worker.values["velocity.toml"], _ = deskText("velocity.toml", "bind='live'\nshow-max-players = 25")
	deskRemote(t, prod, map[string]string{repoConfig("prod", "prod-velocity", "velocity.toml"): "bind='live'\nshow-max-players = 51"}, &moved)
	order, err := prod.Request(ctx, 7, req)
	require.NoError(t, err)
	action := DeskAction{Digest: order.Digest, Confirmation: order.InstanceName}
	if !self {
		_, err = prod.Act(ctx, 7, order.ID, "approve", action)
		require.Error(t, err)
	}
	_, err = prod.Act(ctx, reviewer, order.ID, "approve", action)
	require.NoError(t, err)
	_, err = prod.Act(ctx, 7, order.ID, "execute", DeskAction{Digest: order.Digest})
	require.Error(t, err)
	require.Empty(t, worker.actions)
	done, err := prod.Act(ctx, 7, order.ID, "execute", action)
	require.NoError(t, err)
	require.Equal(t, "verified", done.State)
}

func TestGuideFirstDraft(t *testing.T) {
	s, d, _ := newDesk(t)
	pinDesk(t, s, DevelopmentPlane, "")
	ctx := t.Context()
	require.NoError(t, s.db.Model(&model.Instance{}).Where("id=?", 2).Updates(map[string]any{"work_dir": "sample-work", "tags": "[]", "status": model.InstanceStatusStopped}).Error)
	b := GuideBinding{NodeID: 1, Name: "test-velocity", Environment: "prod", Platform: "velocity"}
	_, err := s.BindGuide(ctx, 7, 2, b)
	require.Error(t, err)
	b.Environment = "test"
	progress, err := s.BindGuide(ctx, 7, 2, b)
	require.NoError(t, err)
	require.True(t, progress.Configured)
	require.Empty(t, progress.SnapshotID)
	_, err = s.BindGuide(ctx, 7, 2, b)
	require.Error(t, err)
	in := GuideSeed{WorkspaceID: 3, Revision: 1, NodeID: 1, Paths: []string{"velocity.toml"}}
	_, err = s.GuideDraft(ctx, 7, 2, in)
	require.Error(t, err)
	require.NoError(t, s.db.Create(&model.InstanceSnapshot{InstanceID: 2, State: model.SnapshotStateCompleted}).Error)
	v, err := s.GuideDraft(ctx, 7, 2, in)
	require.NoError(t, err)
	require.Len(t, v.Paths, 2)
	in.Digest = v.Digest
	original := d.values["velocity.toml"]
	d.values["velocity.toml"], _ = deskText("velocity.toml", "show-max-players = 20")
	_, err = s.GuideDraft(ctx, 7, 2, in)
	require.ErrorIs(t, err, gitops.ErrInputChanged)
	d.values["velocity.toml"] = original
	_, err = s.GuideDraft(ctx, 7, 2, in)
	require.NoError(t, err)
	rows, err := s.ws.Files(ctx, 3, 7, "")
	require.NoError(t, err)
	require.Len(t, rows, 2)
	for _, r := range rows {
		require.NotContains(t, r.Content, "sample-work")
		if strings.HasSuffix(r.Path, "instance.yaml") {
			require.Contains(t, r.Content, "runtimeBinding:")
		}
	}
	require.Empty(t, d.actions)
}

type waveNodes map[uint]*deskFixture

func (n waveNodes) Inspect(c context.Context, i *model.Instance) (string, error) {
	return n[i.NodeID].Inspect(c, i)
}
func (n waveNodes) Read(c context.Context, i *model.Instance, p string) (deskValue, error) {
	return n[i.NodeID].Read(c, i, p)
}
func (n waveNodes) Prepare(c context.Context, i *model.Instance, f deskFile) error {
	return n[i.NodeID].Prepare(c, i, f)
}
func (n waveNodes) Write(c context.Context, i *model.Instance, f deskFile) error {
	return n[i.NodeID].Write(c, i, f)
}
func (n waveNodes) Stop(c context.Context, i *model.Instance, p string) error {
	return n[i.NodeID].Stop(c, i, p)
}
func (n waveNodes) Start(c context.Context, i *model.Instance) error { return n[i.NodeID].Start(c, i) }
func (n waveNodes) Verify(c context.Context, i *model.Instance, p string, f []deskFile) (string, error) {
	return n[i.NodeID].Verify(c, i, p, f)
}

func sampleWave(t *testing.T) (*ReleaseDesk, waveNodes, WaveRequest) {
	t.Helper()
	s, _, _ := newDesk(t)
	pinDesk(t, s, DevelopmentPlane, "")
	nodes := waveNodes{}
	s.node = nodes
	s.allowed = func(actor, target uint, review bool) bool { return actor == 7 && !review && target >= 2 && target <= 4 }
	const p = "plugins/Example/settings.yml"
	for j, name := range []string{"test-velocity", "test-east", "test-west"} {
		id := uint(j + 2)
		if j > 0 {
			var i model.Instance
			require.NoError(t, s.db.First(&i, 2).Error)
			i.ID = id
			i.NodeID = id - 1
			i.Name = name
			i.UUID = name
			i.ServerPort += j
			require.NoError(t, s.db.Create(&i).Error)
		}
		nodes[id-1] = &deskFixture{generation: deskDigest(id), values: map[string]deskValue{p: missingDeskFile(p)}}
	}
	raw, e := pluginBody(p, "radius: 2", "test", "test-velocity")
	require.NoError(t, e)
	body, _ := json.Marshal(map[string]string{repoConfig("test", "test-velocity", p): raw})
	c := model.GitOpsWorkspaceCommit{WorkspaceID: 3, AuthorID: 7, Commit: strings.Repeat("a", 40), Tree: strings.Repeat("b", 40), ChangedFiles: string(body), SnapshotDigest: gitops.ManifestDigest(body)}
	require.NoError(t, s.db.Create(&c).Error)
	return s, nodes, WaveRequest{Targets: []uint{2, 3, 4}, Size: 2, Kind: "test", Reason: "test configuration", WorkspaceID: 3, Commit: c.Commit}
}

func TestGuideWaveOrderAndRecovery(t *testing.T) {
	s, nodes, req := sampleWave(t)
	ctx := t.Context()
	v, e := s.PrepareWave(ctx, 7, req)
	require.NoError(t, e)
	require.Equal(t, "test-velocity", v.Confirmation)
	_, e = s.Act(ctx, 7, v.Orders[0].ID, "execute", DeskAction{Digest: v.Orders[0].Digest, Confirmation: v.Confirmation})
	require.Error(t, e)
	_, e = s.WaveAct(ctx, 7, v.ID, "next", WaveAction{Digest: v.Digest, Confirmation: "test-west"})
	require.Error(t, e)
	require.Empty(t, nodes[1].actions)
	step := func(action string) {
		t.Helper()
		v, e = s.WaveAct(ctx, 7, v.ID, action, WaveAction{Digest: v.Digest, Position: v.Position, Confirmation: v.Confirmation})
		require.NoError(t, e)
	}
	step("pause")
	require.Equal(t, "paused", v.State)
	step("next")
	require.Equal(t, 1, v.Position)
	_, e = s.ExportProof(ctx, 7, v.Orders[0].ID)
	require.ErrorIs(t, e, ErrTestProof)
	require.Empty(t, nodes[2].actions)
	_, e = s.Request(ctx, 7, DeskRequest{Target: 2, Kind: "rollback", Reason: "skip plan", ParentID: v.Orders[0].ID})
	require.Error(t, e)
	require.Equal(t, "test-east,test-west", v.Confirmation)
	step("next")
	require.Equal(t, "verified", v.State)
	_, e = s.ExportProof(ctx, 7, v.Orders[0].ID)
	require.NoError(t, e)
	old := v.ID
	v, e = s.PrepareWave(ctx, 7, WaveRequest{Size: 2, Kind: "rollback", ParentID: old, Reason: "restore test"})
	require.NoError(t, e)
	require.Equal(t, "test-west", v.Confirmation)
	step("next")
	require.Equal(t, "test-east,test-velocity", v.Confirmation)
	step("next")
	require.Equal(t, "verified", v.State)
	parent, e := s.Wave(ctx, 7, old)
	require.NoError(t, e)
	require.Equal(t, "reverted", parent.State)
	for _, d := range nodes {
		require.True(t, d.values["plugins/Example/settings.yml"].Missing)
	}
}

func TestGuideWaveStopsOnFailure(t *testing.T) {
	s, nodes, r := sampleWave(t)
	ctx := t.Context()
	v, err := s.PrepareWave(ctx, 7, r)
	require.NoError(t, err)
	nodes[2].failed = true
	for j := 0; j < 2; j++ {
		v, err = s.WaveAct(ctx, 7, v.ID, "next", WaveAction{Digest: v.Digest, Position: v.Position, Confirmation: v.Confirmation})
		require.NoError(t, err)
	}
	require.Equal(t, "blocked", v.State)
	require.Empty(t, nodes[3].actions)
	inverse, err := s.PrepareWave(ctx, 7, WaveRequest{Kind: "rollback", ParentID: v.ID, Size: 1, Reason: "restore partial release"})
	require.NoError(t, err)
	require.Len(t, inverse.Orders, 2)
	require.Equal(t, uint(3), inverse.Orders[0].InstanceID)
}

func TestGuideRecoverVerifiedChildWithoutRepeating(t *testing.T) {
	s, nodes, req := sampleWave(t)
	ctx := t.Context()
	v, e := s.PrepareWave(ctx, 7, req)
	require.NoError(t, e)
	v, e = s.WaveAct(ctx, 7, v.ID, "next", WaveAction{Digest: v.Digest, Position: 0, Confirmation: v.Confirmation})
	require.NoError(t, e)
	require.NoError(t, s.db.Model(&model.ReleaseWave{}).Where("id=?", v.ID).Updates(map[string]any{"state": "running", "position": 0}).Error)
	require.NoError(t, s.Recover())
	restored, e := s.Wave(ctx, 7, v.ID)
	require.NoError(t, e)
	require.Equal(t, "blocked", restored.State)
	require.Equal(t, 1, restored.Position)
	require.Equal(t, "test-east,test-west", restored.Confirmation)
	require.Empty(t, nodes[2].actions)
}
func TestGuideFreshSampleAcrossTimeZones(t *testing.T) {
	s, _, _ := newDesk(t)
	pinDesk(t, s, DevelopmentPlane, "")
	var src model.GitOpsSource
	require.NoError(t, s.db.First(&src, 1).Error)
	hash := strings.Repeat("c", 64)
	file := model.GitOpsManagedFile{InstanceID: 2, Path: "velocity.toml", Environment: "test", SourceID: src.ID, BindingRevision: src.Revision, SourceCommit: src.Commit, SourceTree: src.Tree, ExpectedHash: hash}
	require.NoError(t, s.db.Create(&file).Error)
	now := time.Now().UTC()
	row := model.GitOpsDrift{InstanceID: 2, Environment: "test", Path: file.Path, SourceRevision: src.Commit, SourceType: "managed_git", ExpectedHash: hash, ActualHash: hash, State: "checked", SampledAt: &now}
	require.NoError(t, s.db.Create(&row).Error)
	p, e := s.Progress(t.Context(), 7, 2)
	require.NoError(t, e)
	require.Equal(t, 1, p.Checked)
	require.NoError(t, s.db.Model(&row).Update("sampled_at", now.Add(-20*time.Minute)).Error)
	p, e = s.Progress(t.Context(), 7, 2)
	require.NoError(t, e)
	require.Zero(t, p.Checked)
}

func TestGuideApprovedFileSelectsOnlyCurrentTarget(t *testing.T) {
	const p = "plugins/Example/settings.yml"
	const raw = `apiVersion: jianmanager.io/v1alpha1
kind: PluginConfig
mode: file
targets: [prod/east, prod/west]
instances:
  prod/east:
    values:
      radius: 3
  prod/west:
    values:
      radius: 5
`
	west, e := deskDeclaration(p, raw, "prod/west", true)
	require.NoError(t, e)
	require.Equal(t, "radius: 5\n", west.Text)
	_, e = deskDeclaration(p, raw, "prod/west", false)
	require.Error(t, e)
	_, e = deskDeclaration(p, raw, "prod/south", true)
	require.Error(t, e)
}

func TestGuideProductionProtectsUnassignedImports(t *testing.T) {
	db, id := newTerminalTestDB(t, "http://example.invalid:9000")
	require.NoError(t, db.Model(&model.Instance{}).Where("id=?", id).Updates(map[string]any{"tags": "[]", "name": "lobby", "status": model.InstanceStatusStopped}).Error)
	d := &Deployment{Role: ProductionPlane, SecureWorker: true}
	svc := NewInstanceService(db, nil, nil)
	svc.SetDeployment(d)
	require.ErrorIs(t, svc.Start(id), ErrProductionConfirmation)
	tr := NewTerminalService(db, strings.Repeat("k", 32), "")
	tr.SetDeployment(d)
	token, e := tr.IssueToken(id, "write", "example.invalid", true)
	require.NoError(t, e)
	require.Equal(t, "read", token.Permission)
	batch := NewInstanceBatchService(db, nil)
	batch.SetInstanceService(svc)
	current, e := svc.GetByID(id)
	require.NoError(t, e)
	require.ErrorIs(t, batch.delegateBatchOne(InstanceBatchRequest{Action: InstanceBatchStart}, current), ErrProductionConfirmation)
	require.True(t, d.protects(&model.Instance{Name: "test-demo"}))
	require.False(t, d.accepts(&model.Instance{Name: "sample", Tags: `["env:test"]`}))
	for _, create := range []func(CreateInstanceRequest) (*model.Instance, error){svc.Create, svc.CreateManual} {
		_, err := create(CreateInstanceRequest{Name: "test-demo"})
		require.ErrorIs(t, err, ErrStartCommandRequired)
	}
	var count int64
	require.NoError(t, db.Model(&model.Instance{}).Where("name=?", "test-demo").Count(&count).Error)
	require.Zero(t, count)
}

func TestGuideRollbackCannotRenewExpiredProof(t *testing.T) {
	s, d, _ := newDesk(t)
	pinDesk(t, s, DevelopmentPlane, "")
	ctx := t.Context()
	a := d.values["velocity.toml"]
	b, e := deskText("velocity.toml", "show-max-players = 59")
	require.NoError(t, e)
	body, _ := json.Marshal(deskPlan{Role: model.InstanceRoleProxy, Files: []deskFile{{"velocity.toml", a, b}}})
	expired := time.Now().UTC().Add(-8 * 24 * time.Hour)
	row := model.ReleaseOperation{VerifiedAt: &expired, InstanceID: 2, OwnerID: 7, Environment: "test", Kind: "test", InstanceName: "test-velocity", Commit: strings.Repeat("d", 40), State: "verified", Receipt: strings.Repeat("e", 64), Plan: string(body)}
	row.Digest = operationDigest(&row)
	require.NoError(t, s.db.Create(&row).Error)
	d.values["velocity.toml"] = b
	o, e := s.Request(ctx, 7, DeskRequest{Target: 2, ParentID: row.ID, Kind: "rollback", Reason: "restore original"})
	require.NoError(t, e)
	done, e := s.Act(ctx, 7, o.ID, "execute", DeskAction{Digest: o.Digest, Confirmation: o.InstanceName})
	require.NoError(t, e)
	require.Equal(t, "verified", done.State)
	_, e = s.ExportProof(ctx, 7, row.ID)
	require.ErrorIs(t, e, ErrTestProof)
}

func TestGuideEmergencyReconciliationAfterCrash(t *testing.T) {
	for _, written := range []bool{true, false} {
		s, d, req := newDesk(t)
		ctx := t.Context()
		o, e := s.Request(ctx, 7, req)
		require.NoError(t, e)
		require.NoError(t, s.db.Model(&model.ReleaseOperation{}).Where("id=?", o.ID).Update("state", "running").Error)
		if written {
			d.values[req.Path] = o.Files[0].After
		}
		require.NoError(t, s.Recover())
		restored, e := s.Detail(ctx, 7, o.ID)
		require.NoError(t, e)
		require.True(t, restored.NeedsSync)
		require.Equal(t, "failed", restored.State)
		moved := false
		expected := d.values[req.Path]
		deskRemote(t, s, map[string]string{repoConfig("prod", "prod-velocity", req.Path): expected.Text}, &moved)
		d.values[req.Path], _ = deskText(req.Path, "show-max-players = 90")
		_, e = s.Act(ctx, 7, o.ID, "sync", DeskAction{Digest: o.Digest})
		require.ErrorIs(t, e, gitops.ErrInputChanged)
		d.values[req.Path] = expected
		done, e := s.Act(ctx, 7, o.ID, "sync", DeskAction{Digest: o.Digest})
		require.NoError(t, e)
		require.False(t, done.NeedsSync)
		require.Empty(t, d.actions)
	}
}

func TestGuideAbsolutePathValuesAreNotPortable(t *testing.T) {
	for _, v := range []string{t.TempDir(), string('/') + "custom-volume" + string('/') + "state", string([]byte{92, 92}) + "files" + string([]byte{92}) + "share"} {
		require.True(t, privateGuideText.MatchString("location: '"+v+"'"))
	}
	require.False(t, privateGuideText.MatchString("location: config/relative.yml"))
}
