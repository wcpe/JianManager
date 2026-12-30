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
)

func (f *safeReleaseFixture) continueOrder(t *testing.T, id uint, command string) error {
	t.Helper()
	op := f.get(t, id)
	url := fmt.Sprintf("%s/%d/%s", safeRoute, id, command)
	bad := makeRequest(f.r, http.MethodPost, url, map[string]any{"version": op.Version + 1, "reason": "旧页面"}, "")
	require.Equal(t, 409, bad.Code)
	out := makeRequest(f.r, http.MethodPost, url, map[string]any{"version": op.Version, "reason": "复核当前状态"}, "")
	next := f.approvalID(t, out)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	return f.approve(t, ctx, next)
}

// 控制面在记录派发意图后退出。只有旧期限已过且节点仍有原进程凭据才允许再次预检。
func TestSafeReleaseInterruptedStop(t *testing.T) {
	for _, command := range []string{"cancel", "retry"} {
		t.Run(command, func(t *testing.T) {
			f, _ := mockSafeRelease(t)
			id := f.submit(t)
			f.worker.players = 1
			require.Error(t, f.approve(t, t.Context(), id))
			before := f.get(t, id)
			require.Equal(t, "drain", before.Phase)
			require.NoError(t, f.db.Model(&model.SafeRelease{}).Where("id = ?", id).Updates(map[string]any{"state": "running", "phase": "stopping", "dispatch_until_ms": time.Now().Add(time.Minute).UnixMilli()}).Error)
			require.NoError(t, f.db.Model(&model.Instance{}).Where("id = ?", f.input.InstanceID).Updates(map[string]any{"status": "STOPPING", "lifecycle_revision": 1}).Error)
			require.NoError(t, f.release.RecoverInterrupted())
			require.Error(t, f.continueOrder(t, id, command))
			require.Equal(t, 0, f.worker.stops)
			require.NoError(t, f.db.Model(&model.SafeRelease{}).Where("id = ?", id).Update("dispatch_until_ms", time.Now().Add(-time.Minute).UnixMilli()).Error)
			f.worker.players = 0
			require.NoError(t, f.continueOrder(t, id, command))
			after := f.get(t, id)
			require.Equal(t, before.OperationID, after.OperationID)
			require.Equal(t, uint64(1), after.Recovered)
			if command == "cancel" {
				require.Zero(t, f.worker.stops)
				require.Equal(t, "cancelled", after.State)
			} else {
				require.Equal(t, 1, f.worker.stops)
				require.Equal(t, "stopped", after.State)
			}
		})
	}
}

func TestSafeReleaseInterruptedStart(t *testing.T) {
	f, _ := mockSafeRelease(t)
	f.exercise(t, true)
	var row model.SafeRelease
	require.NoError(t, f.db.First(&row).Error)
	require.NoError(t, f.db.Model(&row).Updates(map[string]any{"state": "running", "phase": "starting", "dispatch_until_ms": time.Now().Add(-time.Minute).UnixMilli()}).Error)
	require.NoError(t, f.db.Model(&model.Instance{}).Where("id = ?", row.InstanceID).Updates(map[string]any{"status": "STARTING", "lifecycle_revision": 2}).Error)
	require.NoError(t, f.release.RecoverInterrupted())
	require.NoError(t, f.continueOrder(t, row.ID, "retry"))
	after := f.get(t, row.ID)
	require.Equal(t, "succeeded", after.State)
	require.Equal(t, uint64(1), after.Recovered)
	require.Equal(t, 1, f.worker.stops)
}

func TestSafeReleaseMismatchedNewProcessStaysClosed(t *testing.T) {
	f, node := mockSafeRelease(t)
	f.input.Operation = "restart"
	id := f.submit(t)
	f.worker.onStart = func() {
		node.mu.Lock()
		defer node.mu.Unlock()
		node.serving.RunID = uuid.NewString()
	}
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	require.Error(t, f.approve(t, ctx, id))
	after := f.get(t, id)
	require.Equal(t, "paused", after.State)
	require.Equal(t, "starting", after.Phase)
	node.mu.Lock()
	defer node.mu.Unlock()
	require.True(t, node.serving.Draining)
}

func TestSafeReleasePauseAndResume(t *testing.T) {
	f, node := mockSafeRelease(t)
	id := f.submit(t)
	node.mu.Lock()
	node.serving.PendingWrites = 1
	node.mu.Unlock()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- f.approve(t, ctx, id) }()
	require.Eventually(t, func() bool { node.mu.Lock(); defer node.mu.Unlock(); return node.serving.Draining }, 4*time.Second, 10*time.Millisecond)
	current := f.get(t, id)
	out := makeRequest(f.r, http.MethodPost, fmt.Sprintf("%s/%d/pause", safeRoute, id), map[string]any{"version": current.Version}, "")
	require.Equal(t, 202, out.Code)
	require.Error(t, <-done)
	require.Zero(t, f.worker.stops)
	require.Equal(t, "paused", f.get(t, id).State)
	node.mu.Lock()
	node.serving.PendingWrites = 0
	node.mu.Unlock()
	require.NoError(t, f.continueOrder(t, id, "retry"))
	require.Equal(t, 1, f.worker.stops)
}
