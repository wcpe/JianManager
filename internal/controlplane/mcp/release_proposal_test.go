package mcp

import (
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

func TestReleaseToolQueuesOnlyOwnFrozenSnapshot(t *testing.T) {
	db, deps, p := newTestLeaseTools(t)
	require.NoError(t, db.AutoMigrate(&model.MaintenanceRequest{}, &model.ReleaseOperation{}, &model.GitOpsWorkspace{}, &model.GitOpsWorkspaceCommit{}, &model.GitOpsSource{}, &model.GitOpsObservation{}))
	require.NoError(t, db.Model(&model.Instance{}).Where("id=?", 1).Updates(map[string]any{
		"name": "test-edge", "tags": `["environment:test","namespace:test","platform:velocity"]`,
		"type": model.InstanceTypeMinecraftJava, "role": model.InstanceRoleProxy, "process_type": model.ProcessTypeDaemon,
	}).Error)
	source := gitops.New(db, func() *http.Client { panic("local proposal may not contact GitHub") })
	t.Cleanup(source.Close)
	main := model.GitOpsSource{ID: 1, GitOpsBinding: model.GitOpsBinding{Owner: "team", Repo: "config", Branch: "main", Enabled: true, Revision: 1, PollSeconds: 300}, State: "ready", Commit: strings.Repeat("a", 40), Tree: strings.Repeat("b", 40)}
	require.NoError(t, db.Create(&main).Error)
	ws := model.GitOpsWorkspace{ID: 1, SourceID: 1, SourceRevision: 1, OwnerID: 1, Branch: "topic", HeadCommit: main.Commit, HeadTree: main.Tree, BaseCommit: main.Commit, BaseTree: main.Tree, RootPath: "topic", State: "ready", Revision: 1}
	require.NoError(t, db.Create(&ws).Error)
	changes := `{"environments/test/instances/test-edge/files/velocity.toml":"show-max-players = 60"}`
	require.NoError(t, db.Create(&model.GitOpsWorkspaceCommit{WorkspaceID: 1, AuthorID: 1, Tree: main.Tree, Commit: main.Commit, ChangedFiles: changes, SnapshotDigest: gitops.ManifestDigest([]byte(changes))}).Error)
	deps.DevMode = false
	deps.ReleaseDesk = service.NewReleaseDesk(db, gitops.NewWorkspaceService(db).WithRemote(source), source, deps.Instance, nil, nil, nil, nil, func(actor, target uint, review bool) bool { return actor == 1 && target == 1 && !review })
	args := map[string]any{"id": 1, "workspaceId": 1, "commit": main.Commit, "operation": "test", "requestKey": "release-one"}
	for range 2 {
		result := CallTool(t.Context(), deps, p, "gitops_release_propose", args)
		require.False(t, result.IsError, firstText(result))
		require.Contains(t, firstText(result), "proposed")
		require.NotContains(t, firstText(result), "show-max-players")
	}
	var count int64
	require.NoError(t, db.Model(&model.MaintenanceRequest{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
	args["operation"] = "emergency"
	require.True(t, CallTool(t.Context(), deps, p, "gitops_release_propose", args).IsError)
	require.NoError(t, db.Model(&model.ReleaseOperation{}).Count(&count).Error)
	require.Zero(t, count)
}
