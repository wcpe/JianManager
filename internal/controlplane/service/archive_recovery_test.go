package service

import (
	"encoding/json"
	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"testing"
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
