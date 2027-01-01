package router

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

// 只提供已落盘清单的读回接口。未预期的写入会令测试失败。
type safeDisk struct {
	service.DeliveryFileAdapter
	data []byte
}

func (d *safeDisk) CheckPath(context.Context, uint, string) (service.PathAccess, error) {
	return service.PathAccess{Exists: true, Writable: true}, nil
}
func (d *safeDisk) HashFile(context.Context, uint, string) (string, error) {
	return gitops.ManifestDigest(d.data), nil
}
func (d *safeDisk) Activate(context.Context, uint, string) error { return nil }
func (d *safeDisk) ActivationReceipt() string                    { return "disk_written_pending_restart" }

func (f *safeReleaseFixture) prepareDelivery(t *testing.T) *safeDisk {
	t.Helper()
	body := []byte("motd=sample")
	hash := gitops.ManifestDigest(body)
	disk := &safeDisk{data: body}
	actor, target := uint(101), f.input.InstanceID
	commit, tree := strings.Repeat("a", 40), strings.Repeat("b", 40)
	path := "server.properties"
	require.NoError(t, f.db.Create(&model.GitOpsSource{ID: 1, GitOpsBinding: model.GitOpsBinding{Enabled: true, Revision: 2}, State: "ready", Commit: commit, Tree: tree}).Error)
	require.NoError(t, f.db.Create(&model.GitOpsManagedFile{InstanceID: target, Path: path, Environment: f.input.Namespace,
		SourceID: 1, BindingRevision: 2, SourceCommit: commit, SourceTree: tree, ExpectedHash: hash}).Error)
	manifest := model.ReleaseManifest{State: "verified", CreatedBy: actor, Revision: 2, Environment: f.input.Namespace, Digest: gitops.ManifestDigest([]byte("release")), SourceCommit: commit, SourceTree: tree}
	require.NoError(t, f.db.Create(&manifest).Error)
	require.NoError(t, f.db.Create(&model.ReleaseManifestItem{ManifestID: manifest.ID, TargetID: target, Path: path, Kind: "config", Digest: hash, Source: "git", Version: commit}).Error)
	require.NoError(t, f.db.Create(&model.ReleaseManifestTargetSnapshot{ManifestID: manifest.ID, TargetID: target, Online: true, Authorized: true}).Error)
	f.delivery.SetFileAdapter(disk)
	f.delivery.SetDevMode(true)
	f.delivery.SetContentResolver(func(context.Context, string, uint, string) ([]byte, error) { return body, nil })
	batch, _, err := f.delivery.Create(service.DeliveryInput{ManifestID: fmt.Sprint(manifest.ID), TargetIDs: []uint{target}, Mode: "auto", IdempotencyKey: "sample"}, actor)
	require.NoError(t, err)
	require.NoError(t, f.delivery.Execute(batch.ID))
	f.delivery.SetDriftSampler(func(_ context.Context, _, instance uint) (uint, error) {
		now := time.Now()
		return instance, f.db.Create(&model.GitOpsDrift{InstanceID: instance, Environment: f.input.Namespace, SourceRevision: commit, Path: path, SourceType: "managed_git", ExpectedHash: hash, ActualHash: hash, State: "checked", SampledAt: &now}).Error
	})
	f.input.Operation = "activate"
	f.input.BatchID = batch.ID
	return disk
}

func TestSafeReleaseDelivery(t *testing.T) {
	t.Run("已完成读回的配置需新代确认后才能生效", func(t *testing.T) {
		f, _ := mockSafeRelease(t)
		f.prepareDelivery(t)
		id := f.submit(t)
		var target model.DeliveryTarget
		require.NoError(t, f.db.First(&target).Error)
		require.Equal(t, model.DeliveryTargetStateReadbackOK, target.State)
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		require.NoError(t, f.approve(t, ctx, id))
		require.Equal(t, "succeeded", f.get(t, id).State)
		require.NoError(t, f.db.First(&target, target.ID).Error)
		require.Equal(t, model.DeliveryTargetStateActivated, target.State)
		rows, _, err := f.delivery.Targets(target.BatchID, "", 1, 10)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		require.True(t, rows[0].ServingConfirmed)
		var n int64
		require.NoError(t, f.db.Model(&model.DeliveryEvent{}).Where("kind = ? AND target_id = ?", "delivery.serving_confirmed", target.ID).Count(&n).Error)
		require.Equal(t, int64(1), n)
		require.Equal(t, 409, makeRequest(f.r, http.MethodPost, safeRoute+"/preview", f.input, "").Code)
	})
	t.Run("批准前磁盘变更阻断且不停止", func(t *testing.T) {
		f, _ := mockSafeRelease(t)
		disk := f.prepareDelivery(t)
		id := f.submit(t)
		disk.data = []byte("motd=changed")
		require.Error(t, f.approve(t, t.Context(), id))
		require.Zero(t, f.worker.stops)
	})
	t.Run("未授权的清单快照无法重启", func(t *testing.T) {
		f, _ := mockSafeRelease(t)
		f.prepareDelivery(t)
		require.NoError(t, f.db.Model(&model.ReleaseManifestTargetSnapshot{}).Where("target_id = ?", f.input.InstanceID).Update("authorized", false).Error)
		require.Equal(t, 409, makeRequest(f.r, http.MethodPost, safeRoute+"/preview", f.input, "").Code)
	})
	t.Run("运行后无法确认文件时不得开放新进程", func(t *testing.T) {
		f, node := mockSafeRelease(t)
		disk := f.prepareDelivery(t)
		id := f.submit(t)
		prior := f.worker.onStart
		f.worker.onStart = func() { disk.data = []byte("motd=unexpected"); prior() }
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		require.Error(t, f.approve(t, ctx, id))
		require.Equal(t, "paused", f.get(t, id).State)
		node.mu.Lock()
		defer node.mu.Unlock()
		require.True(t, node.serving.Draining)
	})
}
