package gitops

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/topology"
)

func lockedTopologyFixture(t *testing.T) (*ManifestService, context.Context, ManifestCreateRequest, TopologyLockRequest) {
	t.Helper()
	files := topologyFixtureFiles()
	s, ctx, in := topologyReleaseFixture(t, files)
	m, err := topology.ParseYAML([]byte(files[topologyPath]))
	require.NoError(t, err)
	for _, srv := range m.Spec.Servers {
		require.NoError(t, s.db.Model(&model.Instance{}).Where("role = ?", srv.Kind).Update("name", srv.InstanceRef).Error)
	}
	return s, ctx, in, TopologyLockRequest{SourceCommit: in.SourceCommit, Environment: in.Environment, TargetIDs: slices.Clone(in.TargetIDs), ExpectedRevision: in.ExpectedRevision}
}

func TestTopologyLockSurvivesHeartbeatAndRejectsDrift(t *testing.T) {
	s, ctx, in, req := lockedTopologyFixture(t)
	lock, err := s.CreateTopologyLock(ctx, req)
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(lock, topologyLockPrefix))
	slices.Reverse(req.TargetIDs)
	again, err := s.CreateTopologyLock(ctx, req)
	require.NoError(t, err)
	require.Equal(t, lock, again)
	in.ArtifactLockID = lock
	created, err := s.Create(ctx, 7, in)
	require.NoError(t, err)
	id := created.Manifest.ID
	target := s.db.Model(&model.Instance{}).Where("id = ?", req.TargetIDs[0])
	require.NoError(t, target.Updates(map[string]any{"work_dir_bytes": 1234, "updated_at": time.Now().Add(time.Minute)}).Error)
	verified, err := s.Verify(ctx, 7, id)
	require.NoError(t, err)
	require.Equal(t, ManifestStateVerified, verified.State, verified.Reasons)
	_, err = s.LoadTopology(ctx, 7, id)
	require.NoError(t, err)
	var snap model.ReleaseManifestTargetSnapshot
	require.NoError(t, s.db.Where("manifest_id = ? AND target_id = ?", id, req.TargetIDs[0]).First(&snap).Error)
	var inst model.Instance
	require.NoError(t, s.db.First(&inst, req.TargetIDs[0]).Error)
	require.True(t, TargetMatches(lock, inst, snap))
	for _, change := range []func(*model.Instance){
		func(i *model.Instance) { i.NodeID++ }, func(i *model.Instance) { i.ServerPort++ },
		func(i *model.Instance) { i.LifecycleRevision++ }, func(i *model.Instance) { i.Name += "x" },
		func(i *model.Instance) { i.WorkDir += "x" }, func(i *model.Instance) { i.StartCommand += "x" },
		func(i *model.Instance) { i.Status = model.InstanceStatusStopped },
	} {
		copy := inst
		change(&copy)
		require.False(t, TargetMatches(lock, copy, snap))
	}
	require.NoError(t, target.Update("server_port", inst.ServerPort+1).Error)
	verified, err = s.Verify(ctx, 7, id)
	require.NoError(t, err)
	require.Equal(t, ManifestStateInvalid, verified.State)
}

func TestTopologyLockRejectsUnboundTargetsAndMissingAuthority(t *testing.T) {
	s, ctx, in, req := lockedTopologyFixture(t)
	_, err := s.CreateTopologyLock(t.Context(), req)
	require.ErrorIs(t, err, ErrTargetUnsupported)
	bad := req
	bad.TargetIDs = []uint{req.TargetIDs[0], req.TargetIDs[0]}
	_, err = s.CreateTopologyLock(ctx, bad)
	require.ErrorIs(t, err, ErrTargetUnsupported)
	bad = req
	bad.ExpectedRevision++
	_, err = s.CreateTopologyLock(ctx, bad)
	require.ErrorIs(t, err, ErrInputChanged)
	bad = req
	bad.TargetIDs = bad.TargetIDs[:1]
	_, err = s.CreateTopologyLock(ctx, bad)
	require.Error(t, err)
	in.ArtifactLockID, err = s.CreateTopologyLock(ctx, req)
	require.NoError(t, err)
	require.NoError(t, s.db.Model(&model.Instance{}).Where("id = ?", req.TargetIDs[0]).Update("name", "unrelated").Error)
	_, err = s.Create(ctx, 7, in)
	require.ErrorIs(t, err, ErrTargetUnsupported)
}
