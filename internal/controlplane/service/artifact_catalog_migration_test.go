package service

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/blobstore"
	"github.com/wcpe/JianManager/internal/controlplane/model"
)

func catalogChannelHarness(t *testing.T) (*migrationHarness, *ArtifactCatalogService, *model.ArtifactStorageChannel) {
	t.Helper()
	h := newMigrationHarness(t)
	require.NoError(t, h.db.AutoMigrate(&model.ArtifactCatalogVersion{}, &model.InstanceBinaryBinding{}, &model.ArtifactReconcileRun{}, &model.ArtifactReconcileDiff{}))
	local, err := h.channels.Active()
	require.NoError(t, err)
	require.True(t, local.Builtin)
	return h, NewArtifactCatalogService(h.assets), local
}

func TestCatalogScopedMigrationAndReconcile(t *testing.T) {
	h, _, local := catalogChannelHarness(t)
	_, srv := newFailableFakeS3(t)
	remote := h.createS3Channel(t, "catalog", srv.URL)
	a := catalogJAR(t, h.assets, model.AssetTypePlugin, "migrate")
	other := catalogJAR(t, h.assets, model.AssetTypeServerProbe, "probe")
	client := h.ingestClientFile(t, "client", []byte("unrelated"))
	for _, target := range []*model.ArtifactStorageChannel{remote, local} {
		id, err := h.migration.StartScoped(target.ID, 1, model.ArtifactScopeCatalog)
		require.NoError(t, err)
		require.Equal(t, model.TaskStateSucceeded, h.waitTerminal(t, id).State)
		require.Equal(t, 1, h.registryOf(t, id).Migrated)
		require.True(t, assetAtChannel(ptrAsset(h.reloadAsset(t, a.ID)), target))
		require.FileExists(t, h.assets.AbsPath(other))
		require.FileExists(t, h.assets.AbsPath(client))
	}
	require.NoError(t, os.Remove(h.assets.AbsPath(a)))
	orphan := filepath.Join(h.root.ArtifactsDir(), "core", "aa", strings.Repeat("a", 64)+".jar")
	require.NoError(t, os.MkdirAll(filepath.Dir(orphan), 0o755))
	require.NoError(t, os.WriteFile(orphan, []byte("orphan"), 0o600))
	assertCatalogReport(t, h, local, 1, 1, 1)
	require.FileExists(t, orphan)
	require.Equal(t, model.AssetStorageHot, h.reloadAsset(t, a.ID).StorageState)
}

func ptrAsset(a model.Asset) *model.Asset { return &a }

func assertCatalogReport(t *testing.T, h *migrationHarness, channel *model.ArtifactStorageChannel, index, missing, orphan int) {
	t.Helper()
	svc := NewArtifactReconcileService(h.db, h.channels)
	svc.pageSize = 1
	run, err := svc.TriggerScoped(channel.ID, model.ArtifactReconcileTriggerManual, model.ArtifactScopeCatalog)
	require.NoError(t, err)
	var result *model.ArtifactReconcileRun
	require.Eventually(t, func() bool {
		result, err = svc.GetRun(run.ID)
		return err == nil && result.Status != model.ArtifactReconcileRunning
	}, 10*time.Second, 20*time.Millisecond)
	require.Equal(t, model.ArtifactReconcileSucceeded, result.Status)
	require.Equal(t, model.ArtifactScopeCatalog, result.Scope)
	require.Equal(t, index, result.IndexCount)
	require.Equal(t, missing, result.MissingCount)
	require.Equal(t, orphan, result.OrphanCount)
	require.Equal(t, index-missing, result.MatchedCount)
	_, err = svc.ResolveMissing(run.ID)
	require.ErrorIs(t, err, ErrReconcileReadOnly)
	_, err = svc.CleanupOrphans(run.ID)
	require.ErrorIs(t, err, ErrReconcileReadOnly)
}

// 这里只允许本机独立夹具，且只在本次随机前缀内写入合成样本。
func TestCatalogRustFS(t *testing.T) {
	if os.Getenv("JM_CATALOG_ISOLATED_RUSTFS") != "1" {
		t.Skip("需要独立回环 RustFS 空桶夹具")
	}
	endpoint, bucket := os.Getenv("JM_TEST_ENDPOINT"), os.Getenv("JM_TEST_BUCKET")
	host, _, err := net.SplitHostPort(endpoint)
	require.NoError(t, err)
	require.True(t, net.ParseIP(host) != nil && net.ParseIP(host).IsLoopback() && strings.HasPrefix(bucket, "jm-p8-test-"))
	h, catalog, local := catalogChannelHarness(t)
	useSSL := false
	remote, err := h.channels.Create(SaveArtifactStorageParams{Name: "isolated", Type: "s3", Endpoint: endpoint, Bucket: bucket, Prefix: fmt.Sprintf("catalog-%d", time.Now().UnixNano()), Region: "us-east-1", AccessKey: os.Getenv("AWS_ACCESS_KEY_ID"), SecretKey: os.Getenv("AWS_SECRET_ACCESS_KEY"), UseSSL: &useSSL})
	require.NoError(t, err)
	store, err := h.channels.StoreFor(remote)
	require.NoError(t, err)
	nodes, nodeID, cache := catalogTunnel(t, h.db, false)
	ctx, cancel := context.WithTimeout(context.Background(), 75*time.Second)
	defer cancel()
	var all []*model.Asset
	for _, ch := range []*model.ArtifactStorageChannel{local, remote} {
		for _, kind := range []model.AssetType{model.AssetTypeCore, model.AssetTypePlugin} {
			var content bytes.Buffer
			jar := zip.NewWriter(&content)
			f, err := jar.Create("META-INF/MANIFEST.MF")
			require.NoError(t, err)
			_, err = fmt.Fprintf(f, "Manifest-Version: 1.0\r\nImplementation-Version: %s-%d\r\n\r\n", kind, ch.ID)
			require.NoError(t, err)
			require.NoError(t, jar.Close())
			p := IngestParams{Type: kind, Filename: "sample.jar", StorageChannelID: ch.ID, ExpectedSHA256: strings.Repeat("0", 64)}
			_, err = h.assets.Ingest(bytes.NewReader(content.Bytes()), p)
			require.ErrorIs(t, err, ErrChecksumMismatch)
			p.ExpectedSHA256 = sha256hex(content.Bytes())
			a, err := h.assets.Ingest(bytes.NewReader(content.Bytes()), p)
			require.NoError(t, err)
			require.True(t, assetAtChannel(a, ch))
			if !ch.Builtin {
				require.NoFileExists(t, h.assets.AbsPath(a))
			}
			entry, fresh, err := catalog.Register(ctx, catalogRequest(a, fmt.Sprint(ch.ID)), 1)
			require.NoError(t, err)
			require.True(t, fresh)
			require.Equal(t, "registered", entry.State)
			require.ErrorIs(t, h.assets.Delete(a.ID), ErrAssetInUse)
			receipt, err := catalog.Distribute(ctx, nodes, *entry.ID, nodeID)
			require.NoError(t, err)
			require.Equal(t, p.ExpectedSHA256, receipt.SHA256)
			path := filepath.Join(t.TempDir(), "node.jar")
			hit, err := cache.GetTo(a.SHA256, path)
			require.NoError(t, err)
			require.True(t, hit)
			got, err := os.ReadFile(path)
			require.NoError(t, err)
			require.Equal(t, content.Bytes(), got)
			all = append(all, a)
			t.Logf("%s %s：入库、读回、登记、摘要拒绝、反向隧道与节点缓存校验通过", kind, ch.Type)
		}
	}
	require.NoError(t, h.db.Create(&model.InstanceBinaryBinding{InstanceID: 84, CurrentAssetID: all[0].ID, PreviousAssetID: all[2].ID}).Error)
	assertCatalogReport(t, h, remote, 2, 0, 0)
	// 在目标已写入、索引尚未切换时中断；保留目标副本与源，重建服务后复用目标。
	for _, target := range []*model.ArtifactStorageChannel{remote, local} {
		current := h.reloadAsset(t, all[0].ID)
		source, err := h.channels.StoreForAsset(&current)
		require.NoError(t, err)
		require.NoError(t, h.db.Exec(fmt.Sprintf(`CREATE TRIGGER stop_switch BEFORE UPDATE OF storage_backend ON assets WHEN OLD.id = %d BEGIN SELECT RAISE(FAIL,'interrupted'); END`, current.ID)).Error)
		id, err := h.migration.StartScoped(target.ID, 1, model.ArtifactScopeCatalog)
		require.NoError(t, err)
		require.Equal(t, model.TaskStateFailed, h.waitTerminal(t, id).State)
		reg := h.registryOf(t, id)
		require.Equal(t, 1, reg.Failed)
		require.Positive(t, reg.Migrated)
		require.Equal(t, current.StorageBackend, h.reloadAsset(t, current.ID).StorageBackend)
		require.NoError(t, copyCheckedBlob(ctx, source, &current, io.Discard))
		dest, err := h.channels.StoreFor(target)
		require.NoError(t, err)
		require.NoError(t, copyCheckedBlob(ctx, dest, &current, io.Discard))
		require.NoError(t, h.db.Exec("DROP TRIGGER stop_switch").Error)
		h.migration = NewArtifactMigrationService(h.db, h.root, h.channels, h.tasks)
		require.NoError(t, h.migration.RecoverOrphans())
		next, err := h.migration.StartScoped(target.ID, 1, model.ArtifactScopeCatalog)
		require.NoError(t, err)
		require.Equal(t, model.TaskStateSucceeded, h.waitTerminal(t, next).State)
		retry := h.registryOf(t, next)
		require.Equal(t, 1, retry.Migrated)
		require.Equal(t, 3, retry.Skipped)
		_, err = source.Stat(ctx, current.RelPath)
		require.ErrorIs(t, err, blobstore.ErrBlobNotFound)
		for _, a := range all {
			got := h.reloadAsset(t, a.ID)
			require.True(t, assetAtChannel(&got, target))
			require.NoError(t, h.assets.readCatalogBlob(ctx, &got, io.Discard))
			detail, err := catalog.Detail(ctx, a.ID)
			require.NoError(t, err)
			require.Len(t, detail.Versions, 1)
			require.Equal(t, a.SHA256, detail.Versions[0].SHA256)
			if a.ID == all[0].ID {
				require.EqualValues(t, 1, detail.References.CurrentBindings)
			}
			if a.ID == all[2].ID {
				require.EqualValues(t, 1, detail.References.RollbackBindings)
			}
		}
		t.Logf("迁移至 %s：强制切换失败保留源、重建服务续跑、引用稳定，已迁 %d 跳过 %d", target.Type, retry.Migrated, retry.Skipped)
		assertCatalogReport(t, h, target, 4, 0, 0)
		if !target.Builtin {
			lost := all[2]
			b, err := store.Open(ctx, lost.RelPath)
			require.NoError(t, err)
			original, err := io.ReadAll(b)
			require.NoError(t, err)
			require.NoError(t, b.Close())
			require.NoError(t, store.Delete(ctx, lost.RelPath))
			key := "var/artifacts/plugin/aa/" + strings.Repeat("a", 64) + ".jar"
			path := filepath.Join(t.TempDir(), "orphan.jar")
			require.NoError(t, os.WriteFile(path, []byte("orphan"), 0o600))
			require.NoError(t, store.PutFile(ctx, key, path, 6))
			assertCatalogReport(t, h, remote, 4, 1, 1)
			_, err = store.Stat(ctx, key)
			require.NoError(t, err)
			require.Equal(t, model.AssetStorageExternal, h.reloadAsset(t, lost.ID).StorageState)
			_, err = store.Stat(ctx, lost.RelPath)
			require.ErrorIs(t, err, blobstore.ErrBlobNotFound)
			other, err := h.assets.Ingest(bytes.NewReader(original), IngestParams{Type: lost.Type})
			require.NoError(t, err)
			require.Equal(t, lost.ID, other.ID)
			require.NoError(t, copyCheckedBlob(ctx, store, other, io.Discard))
			t.Log("真实对象分页对账：缺失与孤立各一，禁止处置、原渠道显式补传通过")
		}
	}
}
