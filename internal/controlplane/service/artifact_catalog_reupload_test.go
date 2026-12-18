package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

func requireCatalogState(t *testing.T, catalog *ArtifactCatalogService, id uint, state string) {
	t.Helper()
	page, err := catalog.List(context.Background(), CatalogFilter{State: state})
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	require.Equal(t, id, page.Items[0].AssetID)
	require.Equal(t, state, page.Items[0].State)
}

func TestArtifactCatalogReuploadRestoresMissingBytesAndReferences(t *testing.T) {
	for _, kind := range []model.AssetType{model.AssetTypeCore, model.AssetTypePlugin} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := context.Background()
			assets, catalog := newCatalogTest(t)
			a := catalogJAR(t, assets, kind, "local")
			path := assets.AbsPath(a)
			data, err := os.ReadFile(path)
			require.NoError(t, err)
			version, _, err := catalog.Register(ctx, catalogRequest(a, "Beta"), 19)
			require.NoError(t, err)
			require.NoError(t, assets.db.Model(a).Update("ref_count", 3).Error)
			require.NoError(t, assets.db.Create(&[]model.InstanceBinaryBinding{{InstanceID: 1, CurrentAssetID: a.ID}, {InstanceID: 2, PreviousAssetID: a.ID}}).Error)
			require.NoError(t, os.Remove(path))
			require.NoError(t, os.Remove(filepath.Dir(path)))
			require.NoError(t, catalog.CheckLocalAssets(ctx))
			requireCatalogState(t, catalog, a.ID, "unavailable")
			params := IngestParams{Type: kind, Filename: "renamed.zip", Name: "new", Version: "new", ExpectedSHA256: strings.Repeat("0", 64)}
			_, err = assets.Ingest(bytes.NewReader(data), params)
			require.ErrorIs(t, err, ErrChecksumMismatch)
			require.NoFileExists(t, path)
			params.ExpectedSHA256 = a.SHA256
			restored, err := assets.Ingest(bytes.NewReader(data), params)
			require.NoError(t, err)
			got, err := os.ReadFile(path)
			require.NoError(t, err)
			require.Equal(t, data, got)
			require.Equal(t, a.ID, restored.ID)
			require.Equal(t, a.RelPath, restored.RelPath)
			require.Equal(t, a.Filename, restored.Filename)
			require.Equal(t, a.Name, restored.Name)
			require.Equal(t, a.Version, restored.Version)
			require.NoFileExists(t, assets.root.Abs(casRelPath(kind, a.SHA256, params.Filename)))
			requireCatalogState(t, catalog, a.ID, "registered")
			detail, err := catalog.Detail(ctx, a.ID)
			require.NoError(t, err)
			require.Equal(t, version.ID, detail.Versions[0].ID)
			require.Equal(t, CatalogReferences{LegacyRefCount: 3, CurrentBindings: 1, RollbackBindings: 1, CatalogVersions: 1}, detail.References)
			var blocked *AssetInUseError
			require.ErrorAs(t, assets.Delete(a.ID), &blocked)
			require.Equal(t, AssetInUseRefCount, blocked.Reason)
			require.NoError(t, assets.db.Model(a).Update("ref_count", 0).Error)
			require.ErrorAs(t, assets.Delete(a.ID), &blocked)
			require.Equal(t, AssetInUseBinaryBinding, blocked.Reason)
			require.NoError(t, assets.db.Where("instance_id IN ?", []int{1, 2}).Delete(&model.InstanceBinaryBinding{}).Error)
			require.ErrorAs(t, assets.Delete(a.ID), &blocked)
			require.Equal(t, AssetInUseCatalogVersion, blocked.Reason)
			require.FileExists(t, path)
		})
	}
}

func TestArtifactCatalogReuploadRejectsDamagedAndAbnormalFiles(t *testing.T) {
	for _, mode := range []string{"same-size", "truncated", "directory", "symlink", "dangling"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			assets, catalog := newCatalogTest(t)
			a := catalogJAR(t, assets, model.AssetTypeCore, "damage")
			path := assets.AbsPath(a)
			data, err := os.ReadFile(path)
			require.NoError(t, err)
			_, _, err = catalog.Register(ctx, catalogRequest(a, "release"), 1)
			require.NoError(t, err)
			require.NoError(t, os.Remove(path))
			broken := bytes.Repeat([]byte{'x'}, len(data))
			switch mode {
			case "truncated":
				broken = broken[:1]
				fallthrough
			case "same-size":
				require.NoError(t, os.WriteFile(path, broken, 0o600))
			case "directory":
				require.NoError(t, os.Mkdir(path, 0o700))
			default:
				if mode == "symlink" {
					require.NoError(t, os.WriteFile(path+".other", data, 0o600))
				}
				if err := os.Symlink(path+".other", path); err != nil {
					t.Skipf("当前文件系统无法创建测试符号链接 %v", err)
				}
			}
			before, err := os.Lstat(path)
			require.NoError(t, err)
			_, _, err = catalog.Register(ctx, catalogRequest(a, "release"), 1)
			require.Error(t, err, "幂等登记也要核对实际字节")
			requireCatalogState(t, catalog, a.ID, "unavailable")
			_, err = assets.Ingest(bytes.NewReader(data), IngestParams{Type: a.Type, Filename: "again.jar"})
			require.Error(t, err)
			after, err := os.Lstat(path)
			require.NoError(t, err)
			require.True(t, os.SameFile(before, after))
			if before.Mode().IsRegular() {
				got, err := os.ReadFile(path)
				require.NoError(t, err)
				require.Equal(t, broken, got)
			}
			require.NoError(t, catalog.CheckLocalAssets(ctx))
			requireCatalogState(t, catalog, a.ID, "unavailable")
			require.NoError(t, os.Remove(path))
			require.NoError(t, os.WriteFile(path, data, 0o600))
			require.NoError(t, catalog.CheckLocalAssets(ctx))
			requireCatalogState(t, catalog, a.ID, "registered")
		})
	}
}

func TestArtifactCatalogCheckAfterDeleteAndReupload(t *testing.T) {
	ctx := context.Background()
	assets, catalog := newCatalogTest(t)
	a := catalogJAR(t, assets, model.AssetTypePlugin, "recheck")
	path := assets.AbsPath(a)
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NoError(t, os.Remove(path))
	requireCatalogState(t, catalog, a.ID, "pending")
	require.NoError(t, catalog.CheckLocalAssets(ctx))
	requireCatalogState(t, catalog, a.ID, "unavailable")
	require.NoError(t, os.WriteFile(path, bytes.Repeat([]byte{'x'}, len(data)), 0o600))
	require.NoError(t, catalog.CheckLocalAssets(ctx))
	requireCatalogState(t, catalog, a.ID, "unavailable")
	require.NoError(t, os.WriteFile(path, data, 0o600))
	_, err = assets.Ingest(bytes.NewReader(data), IngestParams{Type: a.Type, Filename: "another.jar"})
	require.NoError(t, err)
	requireCatalogState(t, catalog, a.ID, "pending")
	require.NoError(t, os.Remove(path))
	require.NoError(t, catalog.CheckLocalAssets(ctx))
	require.NoError(t, assets.Delete(a.ID))
	// 模拟恢复备份后原主键重新出现，已删除的异常标记不得污染恢复后的资产。
	require.NoError(t, os.WriteFile(path, data, 0o600))
	require.NoError(t, assets.db.Create(a).Error)
	requireCatalogState(t, catalog, a.ID, "pending")
}

func TestArtifactCatalogReuploadConcurrent(t *testing.T) {
	assets, catalog := newCatalogTest(t)
	a := catalogJAR(t, assets, model.AssetTypeCore, "concurrent")
	path := assets.AbsPath(a)
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NoError(t, os.Remove(path))
	require.NoError(t, catalog.CheckLocalAssets(context.Background()))
	const n = 12
	start := make(chan struct{})
	results := make(chan error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			restored, err := assets.Ingest(bytes.NewReader(data), IngestParams{Type: a.Type, Filename: fmt.Sprintf("again.%d", i)})
			if err == nil && (restored.ID != a.ID || restored.RelPath != a.RelPath) {
				err = fmt.Errorf("重传改变了原身份 %d %s", restored.ID, restored.RelPath)
			}
			results <- err
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	for err := range results {
		require.NoError(t, err)
	}
	got, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, data, got)
	entries, err := os.ReadDir(filepath.Dir(path))
	require.NoError(t, err)
	require.Len(t, entries, 1)
	requireCatalogState(t, catalog, a.ID, "pending")
}

func TestArtifactCatalogNewIngestDoesNotClobberExistingFile(t *testing.T) {
	assets, _ := newCatalogTest(t)
	data := []byte("incoming")
	params := IngestParams{Type: model.AssetTypePlugin, Filename: "first.jar"}
	path := assets.root.Abs(casRelPath(params.Type, sha256hex(data), params.Filename))
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte("occupant"), 0o600))
	_, err := assets.Ingest(bytes.NewReader(data), params)
	require.ErrorIs(t, err, ErrChecksumMismatch)
	got, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "occupant", string(got))
}

func TestArtifactCatalogReuploadLeavesOtherStorageAlone(t *testing.T) {
	for _, tc := range []struct {
		kind    model.AssetType
		state   model.AssetStorageState
		backend string
	}{
		{model.AssetTypePlugin, model.AssetStorageArchived, model.AssetBackendLocal},
		{model.AssetTypeCore, model.AssetStorageExternal, model.AssetBackendS3},
		{model.AssetTypeServerProbe, model.AssetStorageHot, model.AssetBackendLocal},
	} {
		t.Run(string(tc.kind), func(t *testing.T) {
			assets, _ := newCatalogTest(t)
			a := catalogJAR(t, assets, tc.kind, "legacy")
			data, err := os.ReadFile(assets.AbsPath(a))
			require.NoError(t, err)
			require.NoError(t, os.Remove(assets.AbsPath(a)))
			require.NoError(t, assets.db.Model(a).Updates(map[string]any{"storage_state": tc.state, "storage_backend": tc.backend}).Error)
			reused, err := assets.Ingest(bytes.NewReader(data), IngestParams{Type: tc.kind, Filename: "again.jar"})
			require.NoError(t, err)
			require.Equal(t, a.ID, reused.ID)
			require.Equal(t, tc.state, reused.StorageState)
			require.Equal(t, tc.backend, reused.StorageBackend)
			require.NoFileExists(t, assets.AbsPath(a))
		})
	}
}

func TestArtifactCatalogDeleteAndConcurrentReupload(t *testing.T) {
	assets, catalog := newCatalogTest(t)
	other := NewAssetService(assets.db, assets.root)
	for i := range 12 {
		a := catalogJAR(t, assets, model.AssetTypePlugin, fmt.Sprint(i))
		path := assets.AbsPath(a)
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		require.NoError(t, os.Remove(path))
		start := make(chan struct{})
		var wg sync.WaitGroup
		var delErr, uploadErr error
		var got *model.Asset
		wg.Add(2)
		go func() { defer wg.Done(); <-start; delErr = other.Delete(a.ID) }()
		go func() {
			defer wg.Done()
			<-start
			got, uploadErr = assets.Ingest(bytes.NewReader(data), IngestParams{Type: a.Type, Filename: "same.jar"})
		}()
		close(start)
		wg.Wait()
		require.NoError(t, delErr)
		require.NoError(t, uploadErr)
		if got.ID == a.ID {
			require.NoFileExists(t, path)
			_, err = catalog.Detail(context.Background(), a.ID)
			require.ErrorIs(t, err, ErrAssetNotFound)
		} else {
			actual, err := os.ReadFile(path)
			require.NoError(t, err)
			require.Equal(t, data, actual)
			_, _, err = catalog.Register(context.Background(), catalogRequest(got, fmt.Sprint(i)), 1)
			require.NoError(t, err)
		}
	}
}

func TestArtifactCatalogRegistrationUnrelatedDBError(t *testing.T) {
	assets, catalog := newCatalogTest(t)
	a := catalogJAR(t, assets, model.AssetTypePlugin, "failure")
	req := catalogRequest(a, "release")
	_, _, err := catalog.Register(context.Background(), req, 1)
	require.NoError(t, err)
	other := errors.New("duplicate column name: unavailable")
	require.NoError(t, assets.db.Callback().Create().Before("gorm:create").Register("test:fail_catalog_insert", func(tx *gorm.DB) {
		if tx.Statement.Table == "artifact_catalog_versions" {
			tx.AddError(other)
		}
	}))
	_, _, err = catalog.Register(context.Background(), req, 1)
	require.ErrorIs(t, err, other, "已有同坐标记录不能掩盖非唯一冲突的数据库错误")
}
