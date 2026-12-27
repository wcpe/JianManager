package service

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/wcpe/JianManager/internal/controlplane/database"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/platform/dataroot"
)

func openCatalogDB(t *testing.T, dir string) (*gorm.DB, func()) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(dir, "catalog.db")+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)"), &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	raw, err := db.DB()
	require.NoError(t, err)
	closeDB := func() { require.NoError(t, raw.Close()) }
	t.Cleanup(closeDB)
	return db, closeDB
}

func newCatalogTest(t *testing.T) (*AssetService, *ArtifactCatalogService) {
	t.Helper()
	dir := t.TempDir()
	root, err := dataroot.Init(dir)
	require.NoError(t, err)
	db, _ := openCatalogDB(t, dir)
	require.NoError(t, db.AutoMigrate(&model.Asset{}, &model.InstanceBinaryBinding{}, &model.ArtifactCatalogVersion{}))
	assets := NewAssetService(db, root)
	return assets, NewArtifactCatalogService(assets)
}

func catalogJAR(t *testing.T, assets *AssetService, kind model.AssetType, marker string) *model.Asset {
	t.Helper()
	var b bytes.Buffer
	jar := zip.NewWriter(&b)
	file, err := jar.Create("META-INF/MANIFEST.MF")
	require.NoError(t, err)
	_, err = fmt.Fprintf(file, "Manifest-Version: 1.0\r\nImplementation-Version: %s\r\n\r\n", marker)
	require.NoError(t, err)
	require.NoError(t, jar.Close())
	a, err := assets.Ingest(&b, IngestParams{Type: kind, Name: "same", Version: "legacy", Filename: "same.jar"})
	require.NoError(t, err)
	return a
}

func catalogRequest(asset *model.Asset, version string) CatalogRegister {
	return CatalogRegister{AssetID: asset.ID, Type: asset.Type, PackageKey: "game.core", SourceKey: "local_1", Version: version, SHA256: asset.SHA256}
}

func TestArtifactCatalogIdentityAndBindings(t *testing.T) {
	ctx := context.Background()
	assets, catalog := newCatalogTest(t)
	a := catalogJAR(t, assets, model.AssetTypeCore, "a")
	b := catalogJAR(t, assets, model.AssetTypeCore, "b")
	plugin := catalogJAR(t, assets, model.AssetTypePlugin, "a")
	catalogJAR(t, assets, model.AssetTypeServerProbe, "other")
	req := catalogRequest(a, "Beta")
	req.SHA256 = strings.ToUpper(req.SHA256)
	first, fresh, err := catalog.Register(ctx, req, 9)
	require.NoError(t, err)
	require.True(t, fresh)
	require.NotNil(t, first.ID)
	require.Equal(t, a.SHA256, first.SHA256)
	second, fresh, err := catalog.Register(ctx, req, 10)
	require.NoError(t, err)
	require.False(t, fresh)
	require.Equal(t, *first.ID, *second.ID)
	var original model.ArtifactCatalogVersion
	require.NoError(t, assets.db.First(&original, *first.ID).Error)
	require.EqualValues(t, 9, original.CreatedBy)
	require.Equal(t, "manual", original.Registration)
	_, _, err = catalog.Register(ctx, catalogRequest(b, "Beta"), 9)
	require.ErrorIs(t, err, ErrCatalogVersionConflict)
	for _, version := range []string{"beta", "001", "1", "2 +rc1", strings.Repeat("X", 128)} {
		_, fresh, err := catalog.Register(ctx, catalogRequest(a, version), 9)
		require.NoError(t, err)
		require.True(t, fresh, version)
	}
	_, fresh, err = catalog.Register(ctx, catalogRequest(plugin, "Beta"), 9)
	require.NoError(t, err)
	require.True(t, fresh)
	other := catalogRequest(b, "Beta")
	other.SourceKey = "vendor-b"
	_, fresh, err = catalog.Register(ctx, other, 9)
	require.NoError(t, err)
	require.True(t, fresh)
	var used *AssetInUseError
	require.ErrorAs(t, assets.Delete(a.ID), &used)
	require.Equal(t, "CATALOG_VERSION", used.Reason)
	require.EqualValues(t, 6, used.Count)
	require.FileExists(t, assets.AbsPath(a))
	require.NoError(t, assets.db.Create(&[]model.InstanceBinaryBinding{{InstanceID: 31, CurrentAssetID: a.ID, PreviousAssetID: b.ID}, {InstanceID: 32, CurrentAssetID: plugin.ID, PreviousAssetID: a.ID}}).Error)
	require.NoError(t, assets.db.Model(a).Update("ref_count", 5).Error)
	detail, err := catalog.Detail(ctx, a.ID)
	require.NoError(t, err)
	require.Len(t, detail.Versions, 6)
	require.EqualValues(t, 5, detail.References.LegacyRefCount)
	require.EqualValues(t, 1, detail.References.CurrentBindings)
	require.EqualValues(t, 1, detail.References.RollbackBindings)
	require.EqualValues(t, 6, detail.References.CatalogVersions)
	page, err := catalog.List(ctx, CatalogFilter{Keyword: "LOCAL_1", Type: "core", PageSize: 2, Page: 2, State: "registered"})
	require.NoError(t, err)
	require.EqualValues(t, 6, page.Total)
	require.Equal(t, detail.Versions[2:4], page.Items)
	for _, keyword := range []string{"game.core", "same", "core", "Beta", "vendor-b", "plugin"} {
		page, err = catalog.List(ctx, CatalogFilter{Keyword: keyword})
		require.NoError(t, err)
		require.NotEmpty(t, page.Items, keyword)
	}
	page, err = catalog.List(ctx, CatalogFilter{Keyword: "%"})
	require.NoError(t, err)
	require.Empty(t, page.Items)
}

func TestArtifactCatalogInvalidAndDamaged(t *testing.T) {
	ctx := context.Background()
	assets, catalog := newCatalogTest(t)
	a := catalogJAR(t, assets, model.AssetTypePlugin, "a")
	for _, change := range []func(*CatalogRegister){
		func(r *CatalogRegister) { r.AssetID = 0 }, func(r *CatalogRegister) { r.PackageKey = ".name" }, func(r *CatalogRegister) { r.SourceKey = "bad key" }, func(r *CatalogRegister) { r.SourceKey = strings.Repeat("z", 65) }, func(r *CatalogRegister) { r.Type = "server-probe" }, func(r *CatalogRegister) { r.SHA256 = strings.Repeat("z", 64) }, func(r *CatalogRegister) { r.PackageKey = "UPPER" },
	} {
		req := catalogRequest(a, "v1")
		change(&req)
		_, _, err := catalog.Register(ctx, req, 1)
		require.ErrorIs(t, err, ErrInvalidCatalogRequest)
	}
	for _, version := range []string{"", " 前", "a ", " a", "a\x7f", "\n", "版本", strings.Repeat("1", 129)} {
		_, _, err := catalog.Register(ctx, catalogRequest(a, version), 1)
		require.ErrorIs(t, err, ErrInvalidCatalogRequest)
	}
	for _, update := range []map[string]any{{"storage_backend": "s3"}, {"storage_state": "lost"}, {"storage_state": "archived"}, {"size": 0}, {"rel_path": ""}} {
		require.NoError(t, assets.db.Model(&model.Asset{}).Where("id = ?", a.ID).Updates(update).Error)
		_, _, err := catalog.Register(ctx, catalogRequest(a, "1"), 1)
		require.ErrorIs(t, err, ErrCatalogAssetUnavailable)
		require.NoError(t, assets.db.Save(a).Error)
	}
	path := assets.AbsPath(a)
	original, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, bytes.Repeat([]byte{'x'}, len(original)), 0o600))
	_, _, err = catalog.Register(ctx, catalogRequest(a, "1"), 1)
	require.ErrorIs(t, err, ErrChecksumMismatch)
	page, err := catalog.List(ctx, CatalogFilter{State: "unavailable"})
	require.NoError(t, err)
	require.EqualValues(t, 1, page.Total)
	require.NoError(t, os.Remove(path))
	_, _, err = catalog.Register(ctx, catalogRequest(a, "1"), 1)
	require.ErrorIs(t, err, ErrCatalogAssetUnavailable)
	require.NoError(t, os.WriteFile(path, original, 0o600))
	_, fresh, err := catalog.Register(ctx, catalogRequest(a, "1"), 1)
	require.NoError(t, err)
	require.True(t, fresh)
	page, err = catalog.List(ctx, CatalogFilter{State: "registered"})
	require.NoError(t, err)
	require.EqualValues(t, 1, page.Total)
}

func TestArtifactCatalogConcurrentRegistrationAndDelete(t *testing.T) {
	ctx := context.Background()
	assets, catalog := newCatalogTest(t)
	a := catalogJAR(t, assets, model.AssetTypeCore, "a")
	b := catalogJAR(t, assets, model.AssetTypeCore, "b")
	type result struct {
		entry   *CatalogEntry
		created bool
		err     error
	}
	for _, mixed := range []bool{false, true} {
		const n = 12
		out := make(chan result, n)
		start := make(chan struct{})
		for i := 0; i < n; i++ {
			asset := a
			if mixed && i%2 == 0 {
				asset = b
			}
			go func() {
				<-start
				entry, fresh, err := catalog.Register(ctx, catalogRequest(asset, fmt.Sprint(mixed)), 1)
				out <- result{entry, fresh, err}
			}()
		}
		close(start)
		var id uint
		var created, conflicts int
		for range n {
			got := <-out
			if got.err == ErrCatalogVersionConflict {
				conflicts++
				continue
			}
			require.NoError(t, got.err)
			if got.created {
				created++
			}
			if id == 0 {
				id = *got.entry.ID
			}
			require.Equal(t, id, *got.entry.ID)
		}
		require.Equal(t, 1, created)
		if mixed {
			require.Equal(t, n/2, conflicts)
		} else {
			require.Zero(t, conflicts)
		}
	}
	for i := range 12 {
		asset := catalogJAR(t, assets, model.AssetTypePlugin, fmt.Sprint(i))
		var delErr, regErr error
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); _, _, regErr = catalog.Register(ctx, catalogRequest(asset, fmt.Sprint(i)), 1) }()
		go func() { defer wg.Done(); delErr = NewAssetService(assets.db, assets.root).Delete(asset.ID) }()
		wg.Wait()
		var versions int64
		require.NoError(t, assets.db.Model(&model.ArtifactCatalogVersion{}).Where("asset_id = ?", asset.ID).Count(&versions).Error)
		if delErr == nil {
			require.Error(t, regErr)
			require.Zero(t, versions)
			require.NoFileExists(t, assets.AbsPath(asset))
		} else {
			require.NoError(t, regErr)
			require.ErrorIs(t, delErr, ErrAssetInUse)
			require.EqualValues(t, 1, versions)
			require.FileExists(t, assets.AbsPath(asset))
		}
	}
}

type blockingCatalogWriter struct {
	started chan struct{}
	release <-chan struct{}
	once    sync.Once
}

func (w *blockingCatalogWriter) Write(p []byte) (int, error) {
	w.once.Do(func() { close(w.started) })
	<-w.release
	return len(p), nil
}

func TestArtifactCatalogDeleteWaitsForActiveRead(t *testing.T) {
	assets, _ := newCatalogTest(t)
	a := catalogJAR(t, assets, model.AssetTypeCore, "active-read")

	started := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseRead := func() { releaseOnce.Do(func() { close(release) }) }
	defer releaseRead()

	readDone := make(chan error, 1)
	go func() {
		readDone <- assets.readCatalogBlob(context.Background(), a, &blockingCatalogWriter{
			started: started,
			release: release,
		})
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("目录制品读取未进入阻塞点")
	}

	deleteDone := make(chan error, 1)
	go func() { deleteDone <- NewAssetService(assets.db, assets.root).Delete(a.ID) }()
	select {
	case err := <-deleteDone:
		t.Fatalf("活动读取期间删除不应完成: %v", err)
	case <-time.After(100 * time.Millisecond):
	}

	releaseRead()
	require.NoError(t, <-readDone)
	require.NoError(t, <-deleteDone)
	require.NoFileExists(t, assets.AbsPath(a))
}

func TestArtifactCatalogThreeStarts(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		t.Run(fmt.Sprintf("legacy=%t", legacy), func(t *testing.T) {
			ctx := context.Background()
			dir := t.TempDir()
			root, err := dataroot.Init(dir)
			require.NoError(t, err)
			var core, plugin *model.Asset
			if legacy {
				db, stop := openCatalogDB(t, dir)
				require.NoError(t, db.AutoMigrate(&model.Asset{}, &model.Node{}, &model.Instance{}, &model.InstanceBinaryBinding{}, &model.ArtifactStorageChannel{}, &model.ClientChannel{}, &model.ArtifactPackage{}, &model.ArtifactSource{}, &model.ArtifactVersion{}))
				assets := NewAssetService(db, root)
				core = catalogJAR(t, assets, model.AssetTypeCore, "live")
				plugin = catalogJAR(t, assets, model.AssetTypePlugin, "lost")
				require.NoError(t, os.Remove(assets.AbsPath(plugin)))
				for _, fixture := range []any{
					&model.ArtifactStorageChannel{ID: 51, Type: "local", Name: "local", Builtin: true, Active: true},
					&model.ClientChannel{ID: 52, ChannelID: "client", CurrentVersion: 42},
					&model.ArtifactPackage{ID: 53, Key: "serverprobe", AssetType: model.AssetTypeServerProbe, DefaultVersionID: 55},
					&model.ArtifactSource{ID: 54, PackageID: 53, Name: "local", Provider: "local-upload"},
					&model.ArtifactVersion{ID: 55, PackageID: 53, SourceID: 54, Version: "v1"},
					&model.Node{ID: 56, Name: "worker", ProbeVersionID: 55},
					&model.Instance{ID: 57, NodeID: 56, Name: "demo", ProbeVersionID: 55},
					&model.InstanceBinaryBinding{ID: 58, InstanceID: 57, CurrentAssetID: core.ID, PreviousAssetID: plugin.ID},
				} {
					require.NoError(t, db.Create(fixture).Error)
				}
				stop()
			}
			var versionID uint
			for round := 1; round <= 3; round++ {
				db, stop := openCatalogDB(t, dir)
				require.NoError(t, database.AutoMigrate(db))
				require.True(t, db.Migrator().HasIndex(&model.ArtifactCatalogVersion{}, "idx_catalog_identity"))
				assets := NewAssetService(db, root)
				catalog := NewArtifactCatalogService(assets)
				require.NoError(t, catalog.CheckLocalAssets(ctx))
				page, err := catalog.List(ctx, CatalogFilter{})
				require.NoError(t, err)
				if !legacy {
					require.Zero(t, page.Total)
					t.Logf("第 %d 启，空库目录项 %d", round, page.Total)
					stop()
					continue
				}
				require.EqualValues(t, 2, page.Total)
				require.Equal(t, plugin.ID, page.Items[0].AssetID)
				require.Nil(t, page.Items[0].ID)
				require.Equal(t, "unavailable", page.Items[0].State)
				require.Equal(t, "legacy", page.Items[0].Version)
				require.Equal(t, core.ID, page.Items[1].AssetID)
				if round == 1 {
					require.Equal(t, "pending", page.Items[1].State)
				} else {
					require.Equal(t, "registered", page.Items[1].State)
				}
				entry, fresh, err := catalog.Register(ctx, catalogRequest(core, "v1"), 9)
				require.NoError(t, err)
				require.Equal(t, round == 1, fresh)
				if round == 1 {
					versionID = *entry.ID
				}
				require.Equal(t, versionID, *entry.ID)
				for _, expected := range []any{
					&model.ArtifactStorageChannel{ID: 51, Active: true, Builtin: true}, &model.ClientChannel{ID: 52, CurrentVersion: 42},
					&model.ArtifactPackage{ID: 53, DefaultVersionID: 55}, &model.ArtifactSource{ID: 54, PackageID: 53}, &model.ArtifactVersion{ID: 55, SourceID: 54},
					&model.Node{ID: 56, ProbeVersionID: 55}, &model.Instance{ID: 57, NodeID: 56, ProbeVersionID: 55},
					&model.InstanceBinaryBinding{ID: 58, InstanceID: 57, CurrentAssetID: core.ID, PreviousAssetID: plugin.ID},
				} {
					var n int64
					require.NoError(t, db.Model(expected).Where(expected).Count(&n).Error)
					require.EqualValues(t, 1, n, "%T", expected)
				}
				t.Logf("第 %d 启，渠道/客户端/探针包/来源/版本/节点/实例/绑定 51..58，当前 %d 回滚 %d，目录版本 %d 新增 %t", round, core.ID, plugin.ID, versionID, fresh)
				stop()
			}
		})
	}
}
