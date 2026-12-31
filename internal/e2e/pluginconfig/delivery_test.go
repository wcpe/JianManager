// Package pluginconfig exercises the actual GitOps services, SQLite migrations,
// gRPC transport and worker filesystem without a live game or GitHub account.
package pluginconfig

import (
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"

	"github.com/wcpe/JianManager/internal/controlplane/config"
	"github.com/wcpe/JianManager/internal/controlplane/database"
	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
	"github.com/wcpe/JianManager/internal/platform/dataroot"
	worker "github.com/wcpe/JianManager/internal/worker/grpc"
	"github.com/wcpe/JianManager/internal/worker/process"
	"github.com/wcpe/JianManager/proto/workerpb"
)

type testRepo struct {
	commit, tree string
	files        map[string]string
}

func (r *testRepo) RoundTrip(req *http.Request) (*http.Response, error) {
	prefix := "/repos/team/settings/"
	if req.Method != "GET" || !strings.HasPrefix(req.URL.Path, prefix) {
		return nil, fmt.Errorf("unexpected remote operation")
	}
	entries := []map[string]any{}
	route := strings.TrimPrefix(req.URL.Path, prefix)
	var body any
	for p, v := range r.files {
		sha := fmt.Sprintf("%x", sha1.Sum(fmt.Appendf(nil, "blob %d\x00%s", len(v), v)))
		if route == "git/blobs/"+sha {
			body = map[string]any{"sha": sha, "size": len(v), "encoding": "base64", "content": base64.StdEncoding.EncodeToString([]byte(v))}
		}
		entries = append(entries, map[string]any{"sha": sha, "type": "blob", "mode": "100644", "path": p, "size": len(v)})
	}
	tree := map[string]string{"sha": r.tree}
	switch route {
	case "branches/main":
		body = map[string]any{"name": "main", "commit": map[string]any{"sha": r.commit, "commit": map[string]any{"tree": tree}}}
	case "git/commits/" + r.commit:
		body = map[string]any{"sha": r.commit, "tree": tree, "parents": []any{}, "committer": map[string]string{"date": "2026-01-01T00:00:00Z"}}
	case "git/trees/" + r.tree:
		body = map[string]any{"sha": r.tree, "truncated": false, "tree": entries}
	}
	if body == nil {
		return nil, fmt.Errorf("unknown test route %s", route)
	}
	data, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(string(data)))}, nil
}

func TestPluginGitDeliveryAndRevert(t *testing.T) {
	ctx := t.Context()
	root, err := dataroot.Init(t.TempDir())
	require.NoError(t, err)
	db, err := database.New(config.DatabaseConfig{Driver: "sqlite", DSN: filepath.Join(t.TempDir(), "demo.db")})
	require.NoError(t, err)
	sql, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sql.Close() })
	require.NoError(t, db.AutoMigrate(&model.Node{}, &model.Instance{}, &model.GitOpsObservation{}, &model.GitOpsSource{}, &model.GitOpsWorkspace{}, &model.GitOpsWorkspaceFile{},
		&model.GitOpsManagedFile{}, &model.GitOpsImportEntry{}, &model.GitOpsImportBatch{}, &model.GitOpsImportConflict{}, &model.GitOpsSourceMapping{}, &model.GitOpsDrift{},
		&model.ReleaseArtifactLock{}, &model.ReleaseManifest{}, &model.ReleaseManifestItem{}, &model.ReleaseManifestTargetSnapshot{}, &model.ReleaseManifestVerification{},
		&model.DeliveryBatch{}, &model.DeliveryTarget{}, &model.DeliveryStep{}, &model.DeliveryEvent{}))
	node := model.Node{UUID: uuid.NewString(), Name: "node", Status: model.NodeStatusOnline}
	require.NoError(t, db.Create(&node).Error)
	work := filepath.Join(root.ServersDir(), "demo")
	inst := model.Instance{UUID: uuid.NewString(), Name: "lake", Tags: `["environment:alpha","namespace:alpha"]`, Role: model.InstanceRoleBackend, NodeID: node.ID,
		ServerPort: 25565, Type: model.InstanceTypeMinecraftJava, Status: model.InstanceStatusRunning, ProcessType: model.ProcessTypeDirect, WorkDir: work}
	require.NoError(t, db.Create(&inst).Error)
	configPath := filepath.Join(work, "plugins", "Example", "config.yml")
	require.NoError(t, os.MkdirAll(filepath.Dir(configPath), 0700))
	write := func(v int, local string) {
		require.NoError(t, os.WriteFile(configPath, fmt.Appendf(nil, "cooldown: %d\nprivate: '%s'\n", v, local), 0600))
	}
	read := func() string { b, err := os.ReadFile(configPath); require.NoError(t, err); return string(b) }
	write(2, "keep me")
	srv := worker.NewServer(process.NewManager(root.Base()), node.UUID, nil, nil, root)
	lis := bufconn.Listen(1024 * 1024)
	rpc := grpc.NewServer()
	workerpb.RegisterWorkerServiceServer(rpc, srv)
	go func() { _ = rpc.Serve(lis) }()
	conn, err := grpc.NewClient("passthrough:///plugins", grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return lis.Dial() }))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close(); rpc.Stop(); _ = lis.Close() })
	client := workerpb.NewWorkerServiceClient(conn)
	made, err := client.CreateInstance(ctx, &workerpb.CreateInstanceRequest{InstanceUuid: inst.UUID, Name: inst.Name, WorkDir: inst.WorkDir, StartCommand: "noop", ProcessType: "direct"})
	require.NoError(t, err)
	require.True(t, made.Success, made.Error)
	pool := cpgrpc.NewClientPool()
	pool.SetWorkerClientForTest(node.UUID, client)
	repo := &testRepo{files: map[string]string{"environments/alpha/instances/lake/instance.yaml": fmt.Sprintf(`apiVersion: jianmanager.io/v1alpha1
kind: MinecraftInstance
metadata: {id: lake, namespace: alpha, environment: alpha, role: backend}
spec:
  type: arena
  runtimePath: %q
  serverPort: 25565
  beacon: {namespace: alpha, serverId: lake}
  sync: {filesRoot: files, allowedPaths: [server.properties, 'config/**']}
`, work)}}
	t.Setenv("JM_GITOPS_TOKEN_READER", "local-fixture")
	source := gitops.New(db, func() *http.Client { return &http.Client{Transport: repo} })
	t.Cleanup(source.Close)
	src := model.GitOpsSource{ID: 1, State: "ready", GitOpsBinding: model.GitOpsBinding{Enabled: true, Revision: 1, Owner: "team", Repo: "settings", Branch: "main", PollSeconds: 300, TokenEnv: "JM_GITOPS_TOKEN_READER"}}
	require.NoError(t, db.Create(&src).Error)
	workspace := gitops.NewWorkspaceService(db).WithRemote(source)
	imports := gitops.NewImportDriftService(db, workspace, pool).WithGitReader(source)
	manifests := gitops.NewManifestService(db, source, workspace)
	delivery := service.NewDeliveryService(db, nil, nil)
	delivery.SetDevMode(true)
	delivery.SetDriftSampler(imports.SampleDrift)
	delivery.SetContentResolver(manifests.ResolveContent)
	delivery.SetPluginExecutor(func(ctx context.Context, actor uint, mid, digest string, id uint) (gitops.PluginReceipt, error) {
		return manifests.DeliverPlugins(ctx, pool, actor, mid, digest, id)
	})
	delivery.SetFileAdapter(service.NewFileServiceDeliveryAdapter(service.NewFileService(db, pool)))
	scope := func(id uint) bool { return id == inst.ID }
	ctx = gitops.WithImportInstanceAccess(gitops.WithManifestTargetAccess(ctx, scope), scope)
	ids := []uint{inst.ID}
	const actor = 7
	for i, v := range []int{12, 7, 12} {
		// A new commit restores the first desired projection while keeping new
		// local values. A stale manifest must never be usable for rollback.
		repo.commit = strings.Repeat(strconv.Itoa(i+1), 40)
		repo.tree = strings.Repeat(strconv.Itoa(i+4), 40)
		repo.files["plugin-config/Example/config.yml"] = fmt.Sprintf(`apiVersion: jianmanager.io/v1alpha1
kind: PluginConfig
targets: [alpha/lake]
mode: fields
fields: [/cooldown]
global:
  values: {cooldown: 1}
environments:
  alpha:
    values: {cooldown: 5}
types:
  arena:
    values: {cooldown: 9}
instances:
  alpha/lake:
    values: {cooldown: %d}
`, v)
		require.NoError(t, db.Model(&src).Updates(map[string]any{"commit_sha": repo.commit, "tree_sha": repo.tree}).Error)
		in := gitops.ImportPreviewRequest{SourceType: gitops.ImportSourcePluginGit, SourceID: 1, Revision: repo.commit, Environment: "alpha", InstanceID: inst.ID}
		preview, err := imports.PreviewImport(ctx, actor, in)
		require.NoError(t, err)
		require.Len(t, preview.Entries, 1)
		e := preview.Entries[0]
		require.Equal(t, "instance", e.Plugin.Origins["/cooldown"])
		_, err = imports.Confirm(ctx, actor, preview.ID, preview.Revision, []gitops.ImportSelection{{EntryID: e.ID, Selected: true}})
		require.NoError(t, err)
		_, err = imports.AdoptManagedFile(ctx, actor, inst.ID, preview.ID, e.ID, repo.commit)
		require.NoError(t, err)
		input := gitops.ManifestCreateRequest{SourceCommit: repo.commit, Environment: "alpha", TargetIDs: ids, ExpectedRevision: src.Revision}
		_, err = manifests.Create(ctx, actor, input)
		require.Error(t, err, "base release must exclude plugins")
		input.ConfigScope = "plugins"
		created, err := manifests.Create(ctx, actor, input)
		require.NoError(t, err)
		m := created.Manifest
		verified, err := manifests.Verify(ctx, actor, m.ID)
		require.NoError(t, err)
		require.Equal(t, gitops.ManifestStateVerified, verified.State, verified.Reasons)
		mid := fmt.Sprint(m.ID)
		job := service.DeliveryInput{ManifestID: mid, TargetIDs: ids, Mode: "auto", IdempotencyKey: "plugins-" + mid}
		if i == 0 {
			approval := job
			approval.Mode = "approval"
			approval.IdempotencyKey += "-review"
			pending, _, err := delivery.Create(approval, actor)
			require.NoError(t, err)
			require.Equal(t, model.DeliveryBatchAwaitingApproval, pending.State)
			require.Error(t, delivery.Execute(pending.ID))
			write(8, "external")
			_, err = manifests.DeliverPlugins(ctx, pool, actor, mid, m.Digest, inst.ID)
			require.Error(t, err)
			require.Contains(t, read(), "cooldown: 8")
			write(2, "keep me")
		}
		local := fmt.Sprintf("local-%d", i)
		if i > 0 {
			write([]int{12, 7}[i-1], local)
		} else {
			write(2, local)
		}
		batch, reused, err := delivery.Create(job, actor)
		require.NoError(t, err)
		require.False(t, reused)
		require.NoError(t, delivery.Execute(batch.ID))
		targets, _, err := delivery.Targets(batch.ID, "", 1, 10)
		require.NoError(t, err)
		require.Len(t, targets, 1)
		require.Equal(t, model.DeliveryTargetStateReadbackOK, targets[0].State, targets[0].LastError)
		again, reused, err := delivery.Create(job, actor)
		require.NoError(t, err)
		require.True(t, reused)
		require.Equal(t, batch.ID, again.ID)
		require.Equal(t, fmt.Sprintf("cooldown: %d\nprivate: '%s'\n", v, local), read())
		drift, _, err := imports.ListDrift(ctx, actor, inst.ID, "", "alpha", "")
		require.NoError(t, err)
		require.Len(t, drift, 1)
		require.Equal(t, gitops.DriftStateChecked, drift[0].State)
	}
}
