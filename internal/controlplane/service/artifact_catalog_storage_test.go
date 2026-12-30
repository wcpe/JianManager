package service

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/blobstore"
	"github.com/wcpe/JianManager/internal/controlplane/model"
)

func TestCatalogVerifyArtifactBlobLocal(t *testing.T) {
	assets, catalog := newCatalogTest(t)
	ctx := context.Background()
	a := catalogJAR(t, assets, model.AssetTypeCore, "original")
	require.NoError(t, catalog.VerifyArtifactBlob(ctx, *a))

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	require.ErrorIs(t, catalog.VerifyArtifactBlob(canceled, *a), context.Canceled)
	wrongSize := *a
	wrongSize.Size++
	require.ErrorIs(t, catalog.VerifyArtifactBlob(ctx, wrongSize), ErrChecksumMismatch)
	archived := *a
	archived.StorageState = model.AssetStorageArchived
	require.ErrorIs(t, catalog.VerifyArtifactBlob(ctx, archived), ErrCatalogAssetUnavailable)
	wrongType := *a
	wrongType.Type = model.AssetTypeServerProbe
	require.ErrorIs(t, catalog.VerifyArtifactBlob(ctx, wrongType), ErrCatalogAssetUnavailable)

	path := assets.AbsPath(a)
	require.NoError(t, os.WriteFile(path, bytes.Repeat([]byte{'!'}, int(a.Size)), 0o600))
	require.ErrorIs(t, catalog.VerifyArtifactBlob(ctx, *a), ErrChecksumMismatch)
	require.NoError(t, os.Remove(path))
	require.ErrorIs(t, catalog.VerifyArtifactBlob(ctx, *a), ErrCatalogAssetUnavailable)
}

func TestCatalogVerifyArtifactBlobBoundChannel(t *testing.T) {
	h := newMigrationHarness(t)
	catalog := NewArtifactCatalogService(h.assets)
	ctx := context.Background()
	a := catalogJAR(t, h.assets, model.AssetTypePlugin, "original")
	payload, err := os.ReadFile(h.assets.AbsPath(a))
	require.NoError(t, err)
	// 本地保留完好的同名副本，原绑定渠道的内容损坏或缺失时也不能回退读取。
	key := objectKey(a.RelPath)
	var reads atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/"+key {
			t.Errorf("意外的制品请求：%s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		switch reads.Add(1) {
		case 1:
			_, _ = w.Write(payload)
		case 2:
			_, _ = w.Write(bytes.Repeat([]byte{'!'}, len(payload)))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	ch := h.createS3Channel(t, "original", srv.URL)
	a.StorageBackend, a.StorageChannelID, a.StorageState = model.AssetBackendS3, ch.ID, model.AssetStorageExternal
	require.NoError(t, catalog.VerifyArtifactBlob(ctx, *a))
	require.EqualValues(t, 1, reads.Load())
	unbound := *a
	unbound.StorageChannelID = 0
	require.ErrorIs(t, catalog.VerifyArtifactBlob(ctx, unbound), ErrCatalogAssetUnavailable)
	require.ErrorIs(t, catalog.VerifyArtifactBlob(ctx, *a), ErrChecksumMismatch)
	require.ErrorIs(t, catalog.VerifyArtifactBlob(ctx, *a), ErrCatalogAssetUnavailable)
	a.StorageState = model.AssetStorageLost
	require.ErrorIs(t, catalog.VerifyArtifactBlob(ctx, *a), ErrCatalogAssetUnavailable)
	require.EqualValues(t, 3, reads.Load())
}

func TestCatalogRepairMissingNotDamaged(t *testing.T) {
	assets, catalog := newCatalogTest(t)
	ctx := context.Background()
	a := catalogJAR(t, assets, model.AssetTypeCore, "original")
	entry, _, err := catalog.Register(ctx, catalogRequest(a, "1"), 1)
	require.NoError(t, err)
	path := assets.AbsPath(a)
	original, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NoError(t, os.Remove(path))
	require.NoError(t, catalog.CheckLocalAssets(ctx))
	p := IngestParams{Type: a.Type, Filename: "other-name.zip"}
	repaired, err := assets.Ingest(bytes.NewReader(original), p)
	require.NoError(t, err)
	require.Equal(t, a.ID, repaired.ID)
	got, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, original, got)
	detail, err := catalog.Detail(ctx, a.ID)
	require.NoError(t, err)
	require.Equal(t, *entry.ID, *detail.Versions[0].ID)
	require.Equal(t, "registered", detail.Versions[0].State)
	bad := bytes.Repeat([]byte{'!'}, len(original))
	require.NoError(t, os.WriteFile(path, bad, 0o600))
	_, err = assets.Ingest(bytes.NewReader(original), p)
	require.ErrorIs(t, err, ErrChecksumMismatch)
	got, err = os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, bad, got)
}

func TestCatalogRegisterAndReadExistingExternal(t *testing.T) {
	h := newIngestChannelHarness(t)
	require.NoError(t, h.db.AutoMigrate(&model.InstanceBinaryBinding{}, &model.ArtifactCatalogVersion{}))
	_, srv := newCountingFakeS3(t)
	ch := h.activateS3Channel(t, srv.URL)
	store, err := h.channels.StoreFor(ch)
	require.NoError(t, err)
	catalog := NewArtifactCatalogService(h.assets)
	ctx := context.Background()
	for _, kind := range []model.AssetType{model.AssetTypeCore, model.AssetTypePlugin} {
		a := catalogJAR(t, h.assets, kind, string(kind))
		path := h.assets.AbsPath(a)
		want, err := os.ReadFile(path)
		require.NoError(t, err)
		require.NoError(t, store.PutFile(ctx, a.RelPath, path, a.Size))
		require.NoError(t, os.Remove(path))
		a.StorageBackend, a.StorageChannelID, a.StorageState = model.AssetBackendS3, ch.ID, model.AssetStorageExternal
		require.NoError(t, h.db.Save(a).Error)
		entry, _, err := catalog.Register(ctx, catalogRequest(a, "2"), 1)
		require.NoError(t, err)
		require.Equal(t, "registered", entry.State)
		require.ErrorIs(t, h.assets.Delete(a.ID), ErrAssetInUse)
		if kind == model.AssetTypePlugin {
			items, err := (&PluginService{asset: h.assets}).loadBatchAssets([]uint{a.ID})
			require.NoError(t, err)
			require.Equal(t, want, items[0].content)
		}
	}
}

func TestCatalogExplicitStorage(t *testing.T) {
	h := newMigrationHarness(t)
	fake, srv := newFailableFakeS3(t)
	ch := h.createS3Channel(t, "catalog", srv.URL)
	p := IngestParams{Type: model.AssetTypePlugin, Filename: "plugin.jar", StorageChannelID: ch.ID}
	a, err := h.assets.Ingest(strings.NewReader("original"), p)
	require.NoError(t, err)
	require.Equal(t, ch.ID, a.StorageChannelID)
	require.NoFileExists(t, h.assets.AbsPath(a))
	fake.mu.Lock()
	key := objectKey(a.RelPath)
	delete(fake.objects, key)
	fake.mu.Unlock()
	p.StorageChannelID = 0
	again, err := h.assets.Ingest(strings.NewReader("original"), p)
	require.NoError(t, err)
	require.Equal(t, a.ID, again.ID)
	require.Equal(t, ch.ID, again.StorageChannelID)
	fake.mu.Lock()
	got := string(fake.objects[key])
	fake.objects[key] = []byte("damaged!")
	fake.mu.Unlock()
	require.Equal(t, "original", got)
	_, err = h.assets.Ingest(strings.NewReader("original"), p)
	require.ErrorIs(t, err, ErrChecksumMismatch)
	fake.mu.Lock()
	got = string(fake.objects[key])
	fake.mu.Unlock()
	require.Equal(t, "damaged!", got)
	p.StorageChannelID = ch.ID
	srv.Close()
	_, err = h.assets.Ingest(strings.NewReader("offline"), p)
	require.ErrorIs(t, err, ErrCatalogAssetUnavailable)
	var count int64
	require.NoError(t, h.db.Model(&model.Asset{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
	client := h.ingestClientFile(t, "legacy", []byte("client"))
	require.Equal(t, model.AssetBackendLocal, client.StorageBackend)
}

func TestCatalogMigrationRejectsDamagedDestination(t *testing.T) {
	h := newMigrationHarness(t)
	a := catalogJAR(t, h.assets, model.AssetTypeCore, "intact")
	// 模拟对象服务返回成功，但实际保存的是等长错误内容。
	var written atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPut:
			_, _ = io.Copy(io.Discard, r.Body)
			written.Store(true)
		case http.MethodGet:
			if written.Load() {
				_, _ = io.WriteString(w, strings.Repeat("!", int(a.Size)))
				return
			}
			w.WriteHeader(http.StatusNotFound)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	ch := h.createS3Channel(t, "damaged", srv.URL)
	store, err := h.channels.StoreFor(ch)
	require.NoError(t, err)
	err = h.migration.migrateOne(context.Background(), a, ch, store)
	require.ErrorIs(t, err, ErrChecksumMismatch)
	require.FileExists(t, h.assets.AbsPath(a))
	require.Equal(t, model.AssetBackendLocal, h.reloadAsset(t, a.ID).StorageBackend)
}

func TestCatalogLostReuploadRepairsRecordedChannel(t *testing.T) {
	h := newMigrationHarness(t)
	require.NoError(t, h.db.AutoMigrate(&model.InstanceBinaryBinding{}, &model.ArtifactCatalogVersion{}))
	fake, srv := newFailableFakeS3(t)
	ch := h.createS3Channel(t, "catalog-lost", srv.URL)
	payload := []byte("catalog-lost-content")
	p := IngestParams{Type: model.AssetTypePlugin, Filename: "plugin.jar", StorageChannelID: ch.ID}
	a, err := h.assets.Ingest(bytes.NewReader(payload), p)
	require.NoError(t, err)
	catalog := NewArtifactCatalogService(h.assets)
	_, _, err = catalog.Register(context.Background(), catalogRequest(a, "v-lost"), 1)
	require.NoError(t, err)
	store, err := h.channels.StoreFor(ch)
	require.NoError(t, err)
	require.NoError(t, store.Delete(context.Background(), a.RelPath))
	require.NoError(t, h.db.Model(&model.Asset{}).Where("id = ?", a.ID).Update("storage_state", model.AssetStorageLost).Error)

	repaired, err := h.assets.Ingest(bytes.NewReader(payload), IngestParams{Type: model.AssetTypePlugin, Filename: "replacement.jar"})
	require.NoError(t, err)
	require.Equal(t, a.ID, repaired.ID)
	require.Equal(t, model.AssetStorageExternal, repaired.StorageState)
	got, err := store.Open(context.Background(), a.RelPath)
	require.NoError(t, err)
	body, err := io.ReadAll(got)
	require.NoError(t, got.Close())
	require.Equal(t, payload, body)
	fake.mu.Lock()
	_, present := fake.objects[objectKey(a.RelPath)]
	fake.mu.Unlock()
	require.True(t, present, "lost 资产自愈后对象应恢复")
}

func TestCatalogLostReuploadRejectsDamagedObject(t *testing.T) {
	h := newMigrationHarness(t)
	fake, srv := newFailableFakeS3(t)
	ch := h.createS3Channel(t, "catalog-lost-damaged", srv.URL)
	payload := []byte("catalog-lost-content")
	p := IngestParams{Type: model.AssetTypePlugin, Filename: "plugin.jar", StorageChannelID: ch.ID}
	a, err := h.assets.Ingest(bytes.NewReader(payload), p)
	require.NoError(t, err)
	fake.mu.Lock()
	fake.objects[objectKey(a.RelPath)] = []byte("damaged-content")
	fake.mu.Unlock()
	require.NoError(t, h.db.Model(&model.Asset{}).Where("id = ?", a.ID).Update("storage_state", model.AssetStorageLost).Error)

	_, err = h.assets.Ingest(bytes.NewReader(payload), IngestParams{Type: model.AssetTypePlugin, Filename: "replacement.jar"})
	require.ErrorIs(t, err, ErrChecksumMismatch)
	var got model.Asset
	require.NoError(t, h.db.First(&got, a.ID).Error)
	require.Equal(t, model.AssetStorageLost, got.StorageState)
	fake.mu.Lock()
	require.Equal(t, []byte("damaged-content"), fake.objects[objectKey(a.RelPath)])
	fake.mu.Unlock()
}

func TestCatalogDBFailureRemovesOnlyNewUpload(t *testing.T) {
	for _, tc := range []struct {
		name string
		s3   bool
	}{
		{name: "local"},
		{name: "s3", s3: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload := []byte("catalog-db-failure-" + tc.name)
			var assets *AssetService
			var rel string
			var fake *failableFakeS3
			var ch *model.ArtifactStorageChannel
			if tc.s3 {
				h := newMigrationHarness(t)
				var srv *httptest.Server
				fake, srv = newFailableFakeS3(t)
				ch = h.createS3Channel(t, "catalog-db-failure", srv.URL)
				assets = h.assets
				assets.db.Exec(`CREATE TRIGGER fail_catalog_asset_insert BEFORE INSERT ON assets WHEN NEW.type IN ('core', 'plugin') BEGIN SELECT RAISE(FAIL, 'forced catalog insert failure'); END`)
				_, err := assets.Ingest(bytes.NewReader(payload), IngestParams{Type: model.AssetTypeCore, Filename: "core.jar", StorageChannelID: ch.ID})
				require.Error(t, err)
				rel = casRelPath(model.AssetTypeCore, sha256hex(payload), "core.jar")
				fake.mu.Lock()
				_, present := fake.objects[objectKey(rel)]
				fake.mu.Unlock()
				require.False(t, present, "数据库写失败后不得残留新上传对象")
				return
			}

			assets, _ = newCatalogTest(t)
			require.NoError(t, assets.db.Exec(`CREATE TRIGGER fail_catalog_asset_insert BEFORE INSERT ON assets WHEN NEW.type IN ('core', 'plugin') BEGIN SELECT RAISE(FAIL, 'forced catalog insert failure'); END`).Error)
			_, err := assets.Ingest(bytes.NewReader(payload), IngestParams{Type: model.AssetTypeCore, Filename: "core.jar"})
			require.Error(t, err)
			rel = casRelPath(model.AssetTypeCore, sha256hex(payload), "core.jar")
			require.NoFileExists(t, assets.root.Abs(rel))
		})
	}
}

func runCatalogReconcileForTest(t *testing.T, svc *ArtifactReconcileService, channelID uint) *model.ArtifactReconcileRun {
	t.Helper()
	run, err := svc.TriggerScoped(channelID, model.ArtifactReconcileTriggerManual, model.ArtifactScopeCatalog)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		got, gerr := svc.GetRun(run.ID)
		return gerr == nil && got.Status != model.ArtifactReconcileRunning
	}, 5*time.Second, 10*time.Millisecond)
	got, err := svc.GetRun(run.ID)
	require.NoError(t, err)
	return got
}

func TestCatalogMissingPersistsAcrossRestartAndRecovers(t *testing.T) {
	h := newMigrationHarness(t)
	require.NoError(t, h.db.AutoMigrate(&model.InstanceBinaryBinding{}, &model.ArtifactCatalogVersion{}, &model.ArtifactReconcileRun{}, &model.ArtifactReconcileDiff{}))
	_, srv := newFailableFakeS3(t)
	ch := h.createS3Channel(t, "catalog-reconcile", srv.URL)
	payload := []byte("catalog-reconcile-content")
	a, err := h.assets.Ingest(bytes.NewReader(payload), IngestParams{Type: model.AssetTypeCore, Filename: "core.jar", StorageChannelID: ch.ID})
	require.NoError(t, err)
	catalog := NewArtifactCatalogService(h.assets)
	_, _, err = catalog.Register(context.Background(), catalogRequest(a, "v1"), 1)
	require.NoError(t, err)
	store, err := h.channels.StoreFor(ch)
	require.NoError(t, err)
	require.NoError(t, store.Delete(context.Background(), a.RelPath))

	reconcile := NewArtifactReconcileService(h.db, h.channels)
	reconcileStore := newFakeReconcileStore()
	reconcile.SetStoreFactory(func(*model.ArtifactStorageChannel) (blobstore.Store, error) { return reconcileStore, nil })
	run := runCatalogReconcileForTest(t, reconcile, ch.ID)
	require.Equal(t, 1, run.MissingCount)
	page, err := catalog.List(context.Background(), CatalogFilter{})
	require.NoError(t, err)
	require.Equal(t, "unavailable", page.Items[0].State)

	restartedAssets := NewAssetService(h.db, h.root)
	restartedAssets.SetStorageChannels(h.channels)
	restartedCatalog := NewArtifactCatalogService(restartedAssets)
	page, err = restartedCatalog.List(context.Background(), CatalogFilter{})
	require.NoError(t, err)
	require.Equal(t, "unavailable", page.Items[0].State, "重启后仍应依据最近成功目录对账显示 unavailable")

	path := filepath.Join(t.TempDir(), "core.jar")
	require.NoError(t, os.WriteFile(path, payload, 0o600))
	require.NoError(t, store.PutFile(context.Background(), a.RelPath, path, int64(len(payload))))
	reconcileStore.put(a.RelPath, a.Size)
	run = runCatalogReconcileForTest(t, reconcile, ch.ID)
	require.Zero(t, run.MissingCount)
	page, err = restartedCatalog.List(context.Background(), CatalogFilter{})
	require.NoError(t, err)
	require.Equal(t, "registered", page.Items[0].State, "对象恢复并完成下一轮成功对账后应恢复 registered")
}
