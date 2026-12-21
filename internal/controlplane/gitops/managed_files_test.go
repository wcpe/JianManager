package gitops

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

func managedFileFixture(t *testing.T, sourceKind string) (*ImportDriftService, context.Context, model.Instance, uint, uint, string) {
	t.Helper()
	db := importDriftDB(t)
	instance := importInstance(t, db)
	ctx := WithImportInstanceAccess(context.Background(), func(id uint) bool { return id == instance.ID })
	repoPath := fmt.Sprintf("environments/prod/instances/%d/server.properties", instance.ID)
	content := "motd=git-final"
	batch := model.GitOpsImportBatch{ID: 91, OwnerID: 7, CreatedBy: 7, SourceType: ImportSourceFlatGit, SourceID: 1,
		SourceRevision: importCommit, SourceCommit: importCommit, SourceTree: importTree, BindingRevision: 2,
		InstanceID: instance.ID, Environment: "prod", State: ImportStateConfirmed, Revision: 2, WorkspaceID: 81, IdempotencyKey: "managed-file-batch"}
	require.NoError(t, db.Create(&batch).Error)
	entry := model.GitOpsImportEntry{ID: 92, BatchID: batch.ID, InstanceID: instance.ID, RepoPath: repoPath, TargetPath: "server.properties",
		TargetKind: "instance_override", Environment: "prod", SourceKind: sourceKind, SourceHash: importSum(content),
		Selected: true, State: ImportStateConfirmed, SizeBytes: int64(len(content))}
	require.NoError(t, db.Create(&entry).Error)
	git := importGitFixture{repoPath: content}
	svc := NewImportDriftService(db, nil, nil).WithGitReader(git)
	return svc, ctx, instance, batch.ID, entry.ID, content
}

func TestManagedFileAdoptRequiresConfirmedEntryAndCurrentSource(t *testing.T) {
	svc, ctx, instance, batchID, entryID, _ := managedFileFixture(t, "manual")
	out, err := svc.AdoptManagedFile(ctx, 7, instance.ID, batchID, entryID, importCommit)
	require.NoError(t, err)
	require.Equal(t, instance.ID, out.InstanceID)
	require.Equal(t, "server.properties", out.Path)
	require.Equal(t, "manual", "manual", "手工裁决只作为导入事实，接管仍以最终 Git 文件摘要为准")
	second, err := svc.AdoptManagedFile(ctx, 7, instance.ID, batchID, entryID, importCommit)
	require.NoError(t, err)
	require.Equal(t, out.ID, second.ID)

	_, err = svc.AdoptManagedFile(ctx, 7, instance.ID, batchID, entryID, importTree)
	require.ErrorIs(t, err, ErrSourceChanged)
	_, err = svc.AdoptManagedFile(ctx, 8, instance.ID, batchID, entryID, importCommit)
	require.ErrorIs(t, err, ErrNotFound)
}

func TestManagedFileAdoptRejectsStaleSourceAndPathConflict(t *testing.T) {
	svc, ctx, instance, batchID, entryID, content := managedFileFixture(t, ImportSourceFlatGit)
	_, err := svc.AdoptManagedFile(ctx, 7, instance.ID, batchID, entryID, "cccccccccccccccccccccccccccccccccccccccc")
	require.ErrorIs(t, err, ErrSourceChanged)

	first, err := svc.AdoptManagedFile(ctx, 7, instance.ID, batchID, entryID, importCommit)
	require.NoError(t, err)
	otherBatch := model.GitOpsImportBatch{ID: batchID + 1, OwnerID: 7, CreatedBy: 7, SourceType: ImportSourceFlatGit, SourceID: 1,
		SourceRevision: importCommit, SourceCommit: importCommit, SourceTree: importTree, BindingRevision: 2,
		InstanceID: instance.ID, Environment: "prod", State: ImportStateConfirmed, Revision: 1, WorkspaceID: 82, IdempotencyKey: "managed-file-batch-2"}
	require.NoError(t, svc.db.Create(&otherBatch).Error)
	other := model.GitOpsImportEntry{ID: entryID + 1, BatchID: otherBatch.ID, InstanceID: instance.ID, RepoPath: "environments/prod/instances/other/server.properties",
		TargetPath: "server.properties", Environment: "prod", SourceKind: ImportSourceFlatGit, SourceHash: importSum(content), Selected: true, State: ImportStateConfirmed}
	require.NoError(t, svc.db.Create(&other).Error)
	_, err = svc.AdoptManagedFile(ctx, 7, instance.ID, otherBatch.ID, other.ID, importCommit)
	require.ErrorIs(t, err, ErrSourceChanged)

	var rows []model.GitOpsManagedFile
	require.NoError(t, svc.db.Find(&rows).Error)
	require.Len(t, rows, 1)
	require.Equal(t, first.ID, rows[0].ID)
}

func TestManagedFileUsesSharedDriftAndHidesPrivateDuplicate(t *testing.T) {
	svc, ctx, instance, batchID, entryID, _ := managedFileFixture(t, ImportSourceFlatGit)
	_, err := svc.AdoptManagedFile(ctx, 7, instance.ID, batchID, entryID, importCommit)
	require.NoError(t, err)
	require.NoError(t, svc.db.Create(&model.GitOpsDrift{OwnerID: 7, InstanceID: instance.ID, Path: "server.properties", Environment: "prod",
		ExpectedHash: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", State: DriftStateUnknown, Reason: "not_sampled"}).Error)

	items, _, err := svc.ListDriftScoped(ctx, 7, instance.ID, "", "prod", "", nil)
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.Equal(t, managedGitSourceType, items[0].SourceType)

	released, err := svc.ReleaseManagedFile(ctx, instance.ID, 1)
	require.NoError(t, err)
	require.Equal(t, instance.ID, released.InstanceID)
	var managedCount int64
	require.NoError(t, svc.db.Model(&model.GitOpsManagedFile{}).Count(&managedCount).Error)
	require.Zero(t, managedCount)
	var sharedCount int64
	require.NoError(t, svc.db.Model(&model.GitOpsDrift{}).Where("owner_id = 0 AND source_type = ?", managedGitSourceType).Count(&sharedCount).Error)
	require.Zero(t, sharedCount)
}

func TestManagedFileReleaseRejectsUnknownID(t *testing.T) {
	svc, ctx, instance, _, _, _ := managedFileFixture(t, ImportSourceFlatGit)
	_, err := svc.ReleaseManagedFile(ctx, instance.ID, 99)
	require.ErrorIs(t, err, ErrNotFound)
	require.False(t, errors.Is(err, ErrSourceChanged))
}
