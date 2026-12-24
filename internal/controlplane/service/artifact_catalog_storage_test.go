package service

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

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
