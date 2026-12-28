package gitops

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/config"
	"github.com/wcpe/JianManager/internal/controlplane/database"
	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

const (
	importCommit = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	importTree   = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	importPath   = "server.properties"
)

func importDriftDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := database.New(config.DatabaseConfig{Driver: "sqlite", DSN: filepath.Join(t.TempDir(), "import.db")})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
	// 初始化空夹具只需要一次提交。业务写入仍走正式连接池和各自的事务。
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return tx.AutoMigrate(
			&model.ConfigFile{}, &model.ConfigLayerVersion{}, &model.InstanceGroupNode{}, &model.InstanceGroupMember{},
			&model.GitOpsManagedFile{}, &model.GitOpsSource{}, &model.GitOpsWorkspace{}, &model.GitOpsWorkspaceFile{},
			&model.GitOpsWorkspaceCommit{}, &model.GitOpsImportBatch{}, &model.GitOpsImportEntry{},
			&model.GitOpsSourceMapping{}, &model.GitOpsImportConflict{}, &model.GitOpsCollection{},
			&model.GitOpsCollectionTarget{}, &model.GitOpsCollectionSnapshot{}, &model.GitOpsDrift{},
			&model.Node{}, &model.Instance{},
		)
	}))
	require.NoError(t, db.Create(&model.GitOpsSource{ID: 1, GitOpsBinding: model.GitOpsBinding{Revision: 2, Owner: "team", Repo: "config", Branch: "main", Enabled: true}, Commit: importCommit, Tree: importTree}).Error)
	return db
}

func importSum(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }

type importGitFixture map[string]string

func (f importGitFixture) ReadImportFiles(_ context.Context, source model.GitOpsSource, accept func(string) bool) (map[string]string, error) {
	if source.Commit != importCommit || source.Tree != importTree || accept == nil || accept("world/level.dat") {
		return nil, ErrSourceChanged
	}
	result := make(map[string]string)
	for name, text := range f {
		if accept(name) {
			result[name] = text
		}
	}
	return result, nil
}

type importDriftWorker struct {
	workerpb.WorkerServiceClient
	texts map[string]string
}

func (f importDriftWorker) SampleGitOpsConfig(ctx context.Context, in *workerpb.SampleGitOpsConfigRequest, opts ...grpc.CallOption) (*workerpb.SampleGitOpsConfigResponse, error) {
	if in.InstanceUuid != "instance-uuid" {
		return nil, ErrWorkerUnavailable
	}
	w := &samplingWorker{files: f.texts, generation: importSum("generation")}
	return w.SampleGitOpsConfig(ctx, in, opts...)
}

func importLegacy(t *testing.T, db *gorm.DB, content string, scope model.ConfigScopeLevel, ref uint) {
	t.Helper()
	file := model.ConfigFile{ID: 41, Name: importPath, Format: model.ConfigFormatProperties}
	require.NoError(t, db.Create(&file).Error)
	require.NoError(t, db.Create(&model.ConfigLayerVersion{ID: 300, ConfigFileID: file.ID, ScopeLevel: scope,
		ScopeRefID: ref, VersionNo: 1, Content: content, ContentHash: importSum(content)}).Error)
}

func importInstance(t *testing.T, db *gorm.DB) model.Instance {
	t.Helper()
	node := model.Node{UUID: "node-uuid", Name: "node", Host: "127.0.0.1", Status: model.NodeStatusOnline}
	require.NoError(t, db.Create(&node).Error)
	inst := model.Instance{UUID: "instance-uuid", NodeID: node.ID, Name: "server", Type: model.InstanceTypeMinecraftJava, ProcessType: model.ProcessTypeDirect}
	require.NoError(t, db.Create(&inst).Error)
	return inst
}

func importFixture(t *testing.T) (*ImportDriftService, context.Context, ImportPreviewRequest, importGitFixture, map[string]string) {
	t.Helper()
	db := importDriftDB(t)
	inst := importInstance(t, db)
	ctx := WithImportInstanceAccess(context.Background(), func(id uint) bool { return id == inst.ID })
	importLegacy(t, db, "motd=legacy", model.ConfigScopeInstance, inst.ID)
	texts := map[string]string{importPath: "motd=live"}
	pool := cpgrpc.NewClientPool()
	pool.SetWorkerClientForTest("node-uuid", importDriftWorker{texts: texts})
	git := importGitFixture{importPath: "motd=git", "config/extra.yml": "players: 20"}
	workspace := NewWorkspaceService(db).WithRemote(&Service{store: repository{db}})
	svc := NewImportDriftService(db, workspace, pool).WithGitReader(git)
	now := time.Now().UTC()
	id := "67a177ef-f3ac-4f95-89c3-26b0c0224965"
	require.NoError(t, db.Create(&model.GitOpsCollection{ID: id, OwnerID: 7, State: "finished", InstanceIDs: fmt.Sprint(inst.ID),
		AllowlistRevision: svc.Allowlist(ctx, inst.ID).Revision, StartedAt: now, FinishedAt: &now}).Error)
	require.NoError(t, db.Create(&model.GitOpsCollectionTarget{CollectionID: id, InstanceID: inst.ID}).Error)
	require.NoError(t, db.Create(&model.GitOpsCollectionSnapshot{CollectionID: id, InstanceID: inst.ID, Path: importPath,
		Status: DriftStateChecked, Source: "worker", SampledAt: now, SHA256: importSum(texts[importPath]), SizeBytes: int64(len(texts[importPath]))}).Error)
	return svc, ctx, ImportPreviewRequest{SourceType: ImportSourceFlatGit, SourceID: 1, Revision: importCommit,
		Environment: "prod", LegacyVersionIDs: []uint{300}, CollectionID: id, InstanceID: inst.ID}, git, texts
}

func checkImportCount(t *testing.T, db *gorm.DB, want int64, tables ...any) {
	t.Helper()
	for _, table := range tables {
		var got int64
		require.NoError(t, db.Model(table).Count(&got).Error)
		require.Equal(t, want, got, "%T", table)
	}
}

func TestP4ImportPathRejectsUnsafeAndSensitivePaths(t *testing.T) {
	for _, path := range []string{"../server.properties", "/etc/passwd", "world/level.dat", "plugins/token.txt", "server.jar"} {
		require.Error(t, validateImportPath(path), path)
	}
	require.NoError(t, validateImportPath("config/server.properties"))
}

func TestImportUnavailableAndEmptyCannotCreateWorkspace(t *testing.T) {
	db := importDriftDB(t)
	svc := NewImportDriftService(db, nil, nil)
	ctx := context.Background()
	_, err := svc.Preview(ctx, 7, ImportSourceFlatGit, 1, importCommit, "prod")
	require.Error(t, err)
	_, err = svc.WithGitReader(importGitFixture{}).Preview(ctx, 7, ImportSourceFlatGit, 1, importCommit, "prod")
	require.Error(t, err)
	_, err = svc.Preview(ctx, 7, ImportSourceLegacy, 41, "300", "prod")
	require.ErrorIs(t, err, ErrNotFound)
	checkImportCount(t, db, 0, &model.GitOpsImportBatch{}, &model.GitOpsImportEntry{})
	batch := model.GitOpsImportBatch{OwnerID: 7, SourceType: ImportSourceFlatGit, SourceID: 1, SourceRevision: importCommit,
		State: ImportStatePreview, Revision: 1, ErrorCode: "SOURCE_TREE_UNAVAILABLE", IdempotencyKey: "old"}
	require.NoError(t, db.Create(&batch).Error)
	_, err = svc.Confirm(ctx, 7, batch.ID, 1, nil)
	require.Error(t, err)
	checkImportCount(t, db, 0, &model.GitOpsWorkspace{}, &model.GitOpsSourceMapping{})
}

func TestImportLegacyOnlyUsesActualLayerAndDestinationBinding(t *testing.T) {
	db := importDriftDB(t)
	svc := NewImportDriftService(db, nil, nil).WithGitReader(importGitFixture{})
	require.NoError(t, db.Create(&model.InstanceGroupNode{ID: 11, Name: "默认组"}).Error)
	importLegacy(t, db, "motd=legacy", model.ConfigScopeGroup, 11)
	ctx := WithImportGroupAccess(context.Background(), func(id uint) bool { return id == 11 })
	_, err := svc.Preview(context.Background(), 7, ImportSourceLegacy, 41, "300", "prod")
	require.ErrorIs(t, err, ErrNotFound)
	preview, err := svc.Preview(ctx, 7, ImportSourceLegacy, 41, "300", "prod")
	require.NoError(t, err)
	require.Empty(t, preview.TaskID)
	require.Len(t, preview.Entries, 1)
	e := preview.Entries[0]
	require.Equal(t, uint(300), e.LegacyVersionID)
	require.Equal(t, importPath, e.TargetPath)
	require.Equal(t, "environment_baseline", e.TargetKind)
	require.Equal(t, "environments/prod/base/server.properties", e.RepoPath)
	require.Equal(t, importSum("motd=legacy"), e.LegacyHash)
	out, err := svc.Confirm(ctx, 7, preview.ID, preview.Revision, []ImportSelection{{EntryID: e.ID, Selected: true}})
	require.NoError(t, err)
	var ws model.GitOpsWorkspace
	require.NoError(t, db.First(&ws, out.WorkspaceID).Error)
	require.Equal(t, uint(1), ws.SourceID)
	require.Equal(t, importCommit, ws.HeadCommit)
	var mapping model.GitOpsSourceMapping
	require.NoError(t, db.First(&mapping).Error)
	require.Equal(t, "300", mapping.SourceRevision)
	require.Equal(t, ImportSourceLegacy, mapping.SourceType)
	checkImportCount(t, db, 1, &model.ConfigLayerVersion{}, &model.GitOpsWorkspaceFile{})
}

func TestImportThreeSourcesApplyDecisionAndOnlyExplicitSelection(t *testing.T) {
	for _, tc := range []struct{ decision, manual, text, source string }{
		{"git", "", "motd=git", ImportSourceFlatGit}, {"legacy", "", "motd=legacy", "legacy"},
		{"instance", "", "motd=live", "instance"}, {"manual", "motd=merged", "motd=merged", "manual"},
	} {
		t.Run(tc.decision, func(t *testing.T) {
			svc, ctx, in, _, _ := importFixture(t)
			preview, err := svc.PreviewImport(ctx, 7, in)
			require.NoError(t, err)
			require.Len(t, preview.Entries, 2)
			require.Equal(t, "config/extra.yml", preview.Entries[0].TargetPath)
			e := preview.Entries[1]
			require.Equal(t, importPath, e.TargetPath)
			require.Equal(t, "instance_override", e.TargetKind)
			require.Equal(t, fmt.Sprintf("environments/prod/instances/%d/server.properties", in.InstanceID), e.RepoPath)
			require.Equal(t, importSum("motd=git"), e.GitHash)
			require.Equal(t, importSum("motd=legacy"), e.LegacyHash)
			require.Equal(t, importSum("motd=live"), e.InstanceHash)
			require.NotZero(t, e.ConflictID)
			require.False(t, e.Selected)
			selection := []ImportSelection{{EntryID: e.ID, Selected: true}}
			_, err = svc.Confirm(ctx, 7, preview.ID, preview.Revision, selection)
			require.ErrorIs(t, err, ErrConflictUnresolved)
			items, total, err := svc.ListConflicts(ctx, 7, preview.ID, ConflictStateOpen)
			require.NoError(t, err)
			require.EqualValues(t, 1, total)
			require.Len(t, items, 1)
			_, err = svc.ResolveConflict(ctx, 7, e.ConflictID, 1, "manual", `{"password" : "unwanted-value"}`)
			require.ErrorIs(t, err, ErrSensitivePath)
			resolved, err := svc.ResolveConflict(ctx, 7, e.ConflictID, 1, tc.decision, tc.manual)
			require.NoError(t, err)
			require.Equal(t, uint64(2), resolved.Revision)
			require.Equal(t, uint(7), resolved.ResolvedBy)
			_, err = svc.ResolveConflict(ctx, 7, e.ConflictID, 1, "manual", "motd=stale")
			require.ErrorIs(t, err, ErrSourceChanged)
			preview, err = svc.GetPreview(ctx, 7, preview.ID)
			require.NoError(t, err)
			confirmed, err := svc.Confirm(ctx, 7, preview.ID, preview.Revision, selection)
			require.NoError(t, err)
			require.NotZero(t, confirmed.WorkspaceID)
			require.False(t, confirmed.Entries[0].Selected)
			require.True(t, confirmed.Entries[1].Selected)
			require.Equal(t, importSum(tc.text), confirmed.Entries[1].SourceHash)
			files, err := svc.workspace.Files(ctx, confirmed.WorkspaceID, 7, "")
			require.NoError(t, err)
			require.Len(t, files, 1)
			require.Equal(t, tc.text, files[0].Content)
			var mapping model.GitOpsSourceMapping
			require.NoError(t, svc.db.First(&mapping).Error)
			require.Equal(t, tc.source, mapping.SourceType)
			require.Equal(t, importSum(tc.text), mapping.SourceHash)
			require.Equal(t, in.InstanceID, mapping.InstanceID)
			require.NotEmpty(t, mapping.SourceRevision)
			var drift model.GitOpsDrift
			require.NoError(t, svc.db.First(&drift).Error)
			require.Equal(t, mapping.SourceHash, drift.ExpectedHash)
			require.Equal(t, DriftStateUnknown, drift.State)
			data, err := json.Marshal([]any{preview, items, resolved, confirmed})
			require.NoError(t, err)
			require.NotContains(t, string(data), "motd=")
			require.NotContains(t, string(data), "taskId")
			checkImportCount(t, svc.db, 1, &model.GitOpsSourceMapping{}, &model.GitOpsWorkspace{}, &model.GitOpsDrift{})
		})
	}
}

func TestImportRejectsSensitiveAndUnsafeInputsBeforePersistence(t *testing.T) {
	db := importDriftDB(t)
	ctx := context.Background()
	for _, tc := range []struct{ path, text string }{
		{"../file.yml", "a: 1"}, {"x\\file.yml", "a: 1"}, {"world/level.yml", "a: 1"}, {"plugins/token.yml", "a: 1"},
		{"plugins/server.jar", "a"}, {"config/nested/.env.yml", "a"}, {"server.properties", "a=\x00"},
		{importPath, fmt.Sprintf("rcon.%s = real-value", "pass"+"word")}, {"config/demo.json", fmt.Sprintf(`{"%s":"private-value"}`, "api"+"_key")},
		{importPath, "motd=${JM_GITOPS_TOKEN_WRITE}"}, {importPath, strings.Repeat("a", (512<<10)+1)},
	} {
		svc := NewImportDriftService(db, nil, nil).WithGitReader(importGitFixture{tc.path: tc.text})
		_, err := svc.Preview(ctx, 7, ImportSourceFlatGit, 1, importCommit, "prod")
		require.Error(t, err, tc.path)
	}
	checkImportCount(t, db, 0, &model.GitOpsImportBatch{}, &model.GitOpsImportEntry{}, &model.GitOpsImportConflict{})
}

func TestImportExistingDestinationRequiresDecisionAndPreservesBase(t *testing.T) {
	db := importDriftDB(t)
	const dest = "environments/default/types/paper/server.properties"
	git := importGitFixture{importPath: "motd=flat", dest: "motd=previous", "environments/prod/base/other.yml": "keep: true"}
	svc := NewImportDriftService(db, nil, nil).WithGitReader(git)
	ctx := context.Background()
	in := ImportPreviewRequest{SourceType: ImportSourceFlatGit, SourceID: 1, Revision: importCommit, Type: "paper"}
	preview, err := svc.PreviewImport(ctx, 7, in)
	require.NoError(t, err)
	require.Len(t, preview.Entries, 1)
	e := preview.Entries[0]
	require.Equal(t, dest, e.RepoPath)
	require.Equal(t, importPath, e.TargetPath)
	require.Equal(t, "type_baseline", e.TargetKind)
	require.Equal(t, importSum(git[dest]), e.TargetHash)
	require.NotZero(t, e.ConflictID)
	selection := []ImportSelection{{e.ID, true}}
	_, err = svc.Confirm(ctx, 7, preview.ID, 1, selection)
	require.ErrorIs(t, err, ErrConflictUnresolved)
	_, err = svc.ResolveConflict(ctx, 7, e.ConflictID, 1, "instance", "")
	require.ErrorIs(t, err, ErrInvalidRequest)
	_, err = svc.ResolveConflict(ctx, 7, e.ConflictID, 1, "git", "")
	require.NoError(t, err)
	git[dest] = "motd=modified"
	_, err = svc.Confirm(ctx, 7, preview.ID, 2, selection)
	require.ErrorIs(t, err, ErrSourceChanged)
	git[dest] = "motd=previous"
	out, err := svc.Confirm(ctx, 7, preview.ID, 2, selection)
	require.NoError(t, err)
	var file model.GitOpsWorkspaceFile
	require.NoError(t, db.Where("workspace_id = ? AND path = ?", out.WorkspaceID, dest).First(&file).Error)
	require.True(t, file.BaseExists)
	require.Equal(t, git[dest], file.BaseContent)
	require.Equal(t, git[importPath], file.Content)
	var ws model.GitOpsWorkspace
	require.NoError(t, db.First(&ws, out.WorkspaceID).Error)
	require.True(t, ws.BranchPending)
	require.EqualValues(t, 2, ws.SourceRevision)
	require.Equal(t, importCommit, ws.HeadCommit)
	require.Equal(t, importCommit, ws.BaseCommit)
	require.Equal(t, importTree, ws.HeadTree)
	require.Equal(t, importTree, ws.BaseTree)
	for _, invalid := range []string{"../prod", "a/b", `a\b`, ".git", "world", "dev\n"} {
		in.Type = invalid
		_, err = svc.PreviewImport(ctx, 7, in)
		require.Error(t, err, invalid)
	}
}

// 验证生产读取器、分支复核、路径筛选和导入事务的实际接线，只替换 HTTP 传输。
func TestImportProviderChecksRemoteHeadAndReadsOnlyRelevantBlobs(t *testing.T) {
	const (
		dest = "environments/prod/base/server.properties"
		flat = "motd=incoming"
		base = "motd=existing"
	)
	head := "a"
	readCount := make(map[string]int)
	provider, src := remoteFixture(t, func(req *http.Request, route string) *http.Response {
		require.Equal(t, http.MethodGet, req.Method)
		readCount[route]++
		switch route {
		case "branches/release%2Fone":
			return version("release/one", head)
		case "git/commits/" + remoteBase:
			return response(200, remoteObject(remoteBase, remoteTree, remoteRoot))
		case "git/trees/" + remoteTree + "?recursive=1":
			return remoteListing(remoteTree, fixtureEntry(importPath, "100644", flat), fixtureEntry(dest, "100644", base),
				fixtureEntry("environments/test/base/extra.yml", "100644", "other: true"), fixtureEntry("world/config.yml", "100644", "world: true"))
		case "git/blobs/" + fixtureBlobSHA(flat):
			return fixtureBlob(flat)
		case "git/blobs/" + fixtureBlobSHA(base):
			return fixtureBlob(base)
		default:
			t.Fatalf("不能读取其他路径：%s", route)
			return nil
		}
	})
	db := provider.store.db
	require.NoError(t, db.AutoMigrate(&model.GitOpsWorkspace{}, &model.GitOpsWorkspaceFile{}, &model.GitOpsImportBatch{}, &model.GitOpsImportEntry{}, &model.GitOpsSourceMapping{}, &model.GitOpsImportConflict{}))
	ctx := t.Context()
	svc := NewImportDriftService(db, nil, nil).WithGitReader(provider)
	preview, err := svc.Preview(ctx, 7, ImportSourceFlatGit, src.ID, src.Commit, "prod")
	require.NoError(t, err)
	require.Len(t, preview.Entries, 1)
	e := preview.Entries[0]
	require.Equal(t, importSum(base), e.TargetHash)
	_, err = svc.ResolveConflict(ctx, 7, e.ConflictID, 1, "target", "")
	require.NoError(t, err)
	selection := []ImportSelection{{e.ID, true}}
	head = "b"
	_, err = svc.Confirm(ctx, 7, preview.ID, 2, selection)
	require.ErrorIs(t, err, ErrSourceChanged)
	checkImportCount(t, db, 0, &model.GitOpsWorkspace{}, &model.GitOpsSourceMapping{})
	head = "a"
	out, err := svc.Confirm(ctx, 7, preview.ID, 2, selection)
	require.NoError(t, err)
	var file model.GitOpsWorkspaceFile
	require.NoError(t, db.Where("workspace_id = ? AND path = ?", out.WorkspaceID, dest).First(&file).Error)
	require.Equal(t, base, file.Content)
	require.Equal(t, base, file.BaseContent)
	require.True(t, file.BaseExists)
	require.Equal(t, 2, readCount["git/blobs/"+fixtureBlobSHA(base)])
	require.Equal(t, 2, readCount["git/blobs/"+fixtureBlobSHA(flat)])
}

func TestImportRevalidatesSourcesAndPermissions(t *testing.T) {
	svc, ctx, in, git, live := importFixture(t)
	preview, err := svc.PreviewImport(ctx, 7, in)
	require.NoError(t, err)
	entry := preview.Entries[1]
	deny := WithImportInstanceAccess(ctx, func(uint) bool { return false })
	_, err = svc.GetPreview(deny, 7, preview.ID)
	require.ErrorIs(t, err, ErrNotFound)
	_, err = svc.GetPreview(ctx, 8, preview.ID)
	require.ErrorIs(t, err, ErrNotFound)
	_, err = svc.ResolveConflict(deny, 7, entry.ConflictID, 1, "instance", "")
	require.ErrorIs(t, err, ErrNotFound)
	_, _, err = svc.ListConflicts(deny, 7, preview.ID, "")
	require.ErrorIs(t, err, ErrNotFound)
	_, err = svc.ResolveConflict(ctx, 7, entry.ConflictID, 1, "git", "")
	require.NoError(t, err)
	preview, err = svc.GetPreview(ctx, 7, preview.ID)
	require.NoError(t, err)
	confirm := func(ctx context.Context) error {
		_, err := svc.Confirm(ctx, 7, preview.ID, preview.Revision, []ImportSelection{{EntryID: entry.ID, Selected: true}})
		return err
	}
	require.ErrorIs(t, confirm(deny), ErrNotFound)
	git[importPath] = "motd=new"
	require.ErrorIs(t, confirm(ctx), ErrSourceChanged)
	git[importPath] = "motd=git"
	live[importPath] = "motd=edit"
	require.ErrorIs(t, confirm(ctx), ErrSourceChanged)
	live[importPath] = "motd=live"
	require.NoError(t, svc.db.Model(&model.GitOpsSource{}).Where("id = ?", 1).Update("revision", 3).Error)
	require.ErrorIs(t, confirm(ctx), ErrSourceChanged)
	require.NoError(t, svc.db.Model(&model.GitOpsSource{}).Where("id = ?", 1).Update("revision", 2).Error)
	require.NoError(t, svc.db.Create(&model.ConfigLayerVersion{ID: 301, ConfigFileID: 41, ScopeLevel: model.ConfigScopeInstance,
		ScopeRefID: in.InstanceID, VersionNo: 2, Content: "motd=next", ContentHash: importSum("motd=next")}).Error)
	require.ErrorIs(t, confirm(ctx), ErrSourceChanged)
	checkImportCount(t, svc.db, 0, &model.GitOpsWorkspace{}, &model.GitOpsSourceMapping{}, &model.GitOpsDrift{})
}

func TestImportConfirmRollsBackEveryWriteAndRejectsInvalidSelections(t *testing.T) {
	db := importDriftDB(t)
	ctx := context.Background()
	svc := NewImportDriftService(db, nil, nil).WithGitReader(importGitFixture{importPath: "motd=git", "config/a.yml": "a: true"})
	preview, err := svc.Preview(ctx, 7, ImportSourceFlatGit, 1, importCommit, "test")
	require.NoError(t, err)
	a, b := preview.Entries[0].ID, preview.Entries[1].ID
	for _, bad := range [][]ImportSelection{nil, {{a, false}}, {{a, true}, {a, false}}, {{a, true}, {999, false}}, {{0, true}}} {
		_, err := svc.Confirm(ctx, 7, preview.ID, preview.Revision, bad)
		require.ErrorIs(t, err, ErrInvalidRequest)
	}
	require.NoError(t, db.Exec(`CREATE TRIGGER fail_mapping BEFORE INSERT ON gitops_source_mappings WHEN NEW.target_path = 'server.properties' BEGIN SELECT RAISE(ABORT, '拒绝第二条映射'); END`).Error)
	selection := []ImportSelection{{a, true}, {b, true}}
	_, err = svc.Confirm(ctx, 7, preview.ID, preview.Revision, selection)
	require.ErrorContains(t, err, "拒绝第二条映射")
	checkImportCount(t, db, 0, &model.GitOpsWorkspace{}, &model.GitOpsWorkspaceFile{}, &model.GitOpsSourceMapping{})
	reloaded, err := svc.GetPreview(ctx, 7, preview.ID)
	require.NoError(t, err)
	require.Equal(t, preview, reloaded)
	require.NoError(t, db.Exec("DROP TRIGGER fail_mapping").Error)
	_, err = svc.Confirm(ctx, 7, preview.ID, preview.Revision, selection)
	require.NoError(t, err)
	checkImportCount(t, db, 2, &model.GitOpsWorkspaceFile{}, &model.GitOpsSourceMapping{})
}

func TestImportConcurrentPreviewAndConfirmAreIdempotent(t *testing.T) {
	db := importDriftDB(t)
	ctx := context.Background()
	svc := NewImportDriftService(db, nil, nil).WithGitReader(importGitFixture{importPath: "motd=git", "config/a.yml": "a: true"})
	concurrent := func(fn func() (*ImportPreviewResponse, error)) *ImportPreviewResponse {
		t.Helper()
		var wg sync.WaitGroup
		var results [8]*ImportPreviewResponse
		var errs [8]error
		for i := range results {
			wg.Go(func() { results[i], errs[i] = fn() })
		}
		wg.Wait()
		for i, err := range errs {
			require.NoError(t, err)
			require.Equal(t, results[0].ID, results[i].ID)
			require.Equal(t, results[0].WorkspaceID, results[i].WorkspaceID)
		}
		return results[0]
	}
	preview := concurrent(func() (*ImportPreviewResponse, error) {
		return svc.Preview(ctx, 7, ImportSourceFlatGit, 1, importCommit, "test")
	})
	confirmed := concurrent(func() (*ImportPreviewResponse, error) {
		return svc.Confirm(ctx, 7, preview.ID, preview.Revision, []ImportSelection{{preview.Entries[0].ID, true}})
	})
	require.NotZero(t, confirmed.WorkspaceID)
	_, err := svc.Confirm(ctx, 7, preview.ID, preview.Revision, []ImportSelection{{preview.Entries[1].ID, true}})
	require.ErrorIs(t, err, ErrSourceChanged)
	checkImportCount(t, db, 1, &model.GitOpsImportBatch{}, &model.GitOpsWorkspace{}, &model.GitOpsWorkspaceFile{}, &model.GitOpsSourceMapping{})
}

func TestP4DriftUnknownOfflineAndMismatchOnline(t *testing.T) {
	db := importDriftDB(t)
	inst := importInstance(t, db)
	row := &model.GitOpsDrift{OwnerID: 7, InstanceID: inst.ID, Path: importPath, ExpectedHash: importSum("motd=desired"), SourceType: ImportSourceFlatGit, SourceRevision: importCommit}
	require.NoError(t, db.Create(row).Error)
	pool := cpgrpc.NewClientPool()
	svc := NewImportDriftService(db, NewWorkspaceService(db), pool)
	_, err := svc.SampleDrift(context.Background(), 7, inst.ID)
	require.ErrorIs(t, err, ErrWorkerUnavailable)
	var got model.GitOpsDrift
	require.NoError(t, db.First(&got, row.ID).Error)
	require.Equal(t, DriftStateUnknown, got.State)
	pool.SetWorkerClientForTest("node-uuid", importDriftWorker{texts: map[string]string{importPath: "motd=actual"}})
	_, err = svc.SampleDrift(context.Background(), 7, inst.ID)
	require.NoError(t, err)
	require.NoError(t, db.First(&got, row.ID).Error)
	require.Equal(t, DriftStateMismatch, got.State)
	require.Equal(t, importSum("motd=actual"), got.ActualHash)
}
