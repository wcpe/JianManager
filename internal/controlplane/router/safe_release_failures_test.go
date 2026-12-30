package router

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

func TestSafeReleaseRefusesUntrustedInputs(t *testing.T) {
	f, node := mockSafeRelease(t)
	post := func(path string, body any) int {
		return makeRequest(f.r, http.MethodPost, safeRoute+path, body, "").Code
	}
	require.Equal(t, 400, post("/preview", map[string]any{"serverId": "untrusted"}))
	require.Equal(t, 400, post("/preview", service.SafeReleaseInput{Namespace: "test", Operation: "kill", InstanceID: f.input.InstanceID}))
	require.Equal(t, 400, post("", map[string]any{"bad": "field"}))
	require.Equal(t, 400, post("/1/cancel", map[string]any{}))
	require.Equal(t, 409, post("/1/pause", map[string]any{"version": 2}))
	require.Equal(t, 400, makeRequest(f.r, http.MethodGet, safeRoute+"/invalid", nil, "").Code)
	require.Equal(t, 404, makeRequest(f.r, http.MethodGet, safeRoute+"/10", nil, "").Code)
	wrong := f.input
	wrong.Namespace = "external"
	require.Equal(t, 403, post("/preview", wrong))
	wrong = f.input
	wrong.InstanceID = 0
	require.Equal(t, 400, post("/preview", wrong))
	wrong.InstanceID = 700
	require.Equal(t, 409, post("/preview", wrong))
	require.Equal(t, 409, post("", map[string]any{"instanceId": f.input.InstanceID, "namespace": "test", "operation": "stop", "planDigest": "stale", "reason": "测试"}))
	node.mu.Lock()
	node.serving.Fresh = false
	node.mu.Unlock()
	require.Equal(t, 409, post("/preview", f.input))
	require.Zero(t, f.worker.stops)
}

func TestSafeReleaseTimeoutNoStopAndOriginalLeaseReclaimed(t *testing.T) {
	f, node := mockSafeRelease(t)
	id := f.submit(t)
	node.mu.Lock()
	node.serving.Reservations = 1
	node.mu.Unlock()
	ctx, cancel := context.WithTimeout(t.Context(), 800*time.Millisecond)
	defer cancel()
	require.Error(t, f.approve(t, ctx, id))
	op := f.get(t, id)
	require.Equal(t, "paused", op.State)
	require.Equal(t, "INTERRUPTED", op.LastError)
	require.Zero(t, f.worker.stops)
	var slot model.TestZoneLease
	require.NoError(t, f.db.First(&slot).Error)
	require.Empty(t, slot.InFlight)
	node.mu.Lock()
	node.serving.OperationID = uuid.NewString()
	node.mu.Unlock()
	require.Error(t, f.continueOrder(t, id, "cancel"))
	require.Equal(t, "paused", f.get(t, id).State)
	require.Zero(t, f.worker.stops)
}

func TestSafeReleaseAuthorityAndSingleFlight(t *testing.T) {
	t.Run("审批后的配置指纹变化", func(t *testing.T) {
		f, _ := mockSafeRelease(t)
		id := f.submit(t)
		require.NoError(t, f.db.Model(&model.Instance{}).Where("id = ?", f.input.InstanceID).Update("name", "other").Error)
		require.Error(t, f.approve(t, t.Context(), id))
		require.Zero(t, f.worker.stops)
	})
	t.Run("复核人已停权", func(t *testing.T) {
		f, _ := mockSafeRelease(t)
		id := f.submit(t)
		require.NoError(t, f.db.Model(&model.User{}).Where("id = ?", 102).Update("status", model.UserStatusDisabled).Error)
		require.Error(t, f.approve(t, t.Context(), id))
		require.Zero(t, f.worker.stops)
	})
	t.Run("同一实例已有暂停单", func(t *testing.T) {
		f, _ := mockSafeRelease(t)
		id := f.submit(t)
		require.NoError(t, f.db.Create(&model.SafeRelease{ID: id + 10, Actor: 101, InstanceID: f.input.InstanceID, ActiveInstanceID: &f.input.InstanceID, OperationID: uuid.NewString(), State: "paused", Version: 1}).Error)
		require.Error(t, f.approve(t, t.Context(), id))
		require.Zero(t, f.worker.stops)
	})
}

func TestSafeReleaseDroppedStopReplyReadsReceipt(t *testing.T) {
	f, _ := mockSafeRelease(t)
	f.exercise(t, true)
	var row model.SafeRelease
	require.NoError(t, f.db.First(&row).Error)
	// 退出凭据已就绪而控制面在持久化终态前退出，复核不得再次派发停止。
	require.NoError(t, f.db.Model(&row).Updates(map[string]any{"phase": "stopping", "state": "running"}).Error)
	require.NoError(t, f.db.Model(&model.Instance{}).Where("id = ?", f.input.InstanceID).Update("status", "STOPPING").Error)
	require.NoError(t, f.release.RecoverInterrupted())
	require.Error(t, f.continueOrder(t, row.ID, "cancel"))
	require.NoError(t, f.continueOrder(t, row.ID, "retry"))
	require.Equal(t, "stopped", f.get(t, row.ID).State)
	require.Equal(t, 1, f.worker.stops)
	require.Equal(t, 409, makeRequest(f.r, http.MethodPost, fmt.Sprintf("%s/%d/retry", safeRoute, row.ID), map[string]any{"version": row.Version, "reason": "重复"}, "").Code)
}
