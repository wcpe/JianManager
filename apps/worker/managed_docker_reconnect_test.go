//go:build windows || linux

package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	containertypes "github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/mount"
	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/localipc"
	"github.com/wcpe/JianManager/internal/worker/process"
)

func TestManagedWorkerIPCBlocksLegacyDockerDuringReconnect(t *testing.T) {
	// 新一代尚未拿到面板实例表，旧版本容器只有平台标签和实际挂载。
	dir := t.TempDir()
	work := filepath.Join(dir, "game")
	require.NoError(t, os.Mkdir(work, 0700))
	var running atomic.Bool
	running.Store(true)
	engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/_ping" {
			w.Header().Set("API-Version", "1.47")
			return
		}
		if r.Method != http.MethodGet || !strings.HasSuffix(r.URL.Path, "/containers/json") {
			t.Errorf("不应尝试处置旧容器: %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		list := []containertypes.Summary{}
		if running.Load() {
			list = append(list, containertypes.Summary{
				ID: "old", Names: []string{"/jianmanager-server-a"}, State: "running",
				Labels: map[string]string{"com.jianmanager.managed": "true", "com.jianmanager.instance": "server-a"},
				Mounts: []containertypes.MountPoint{{Type: mount.TypeBind, Source: work, Destination: "/data"}},
			})
		}
		_ = json.NewEncoder(w).Encode(list)
	}))
	defer engine.Close()
	t.Setenv("DOCKER_HOST", "tcp://"+engine.Listener.Addr().String())
	t.Setenv("DOCKER_TLS_VERIFY", "")
	t.Setenv("DOCKER_CERT_PATH", "")
	t.Setenv("DOCKER_API_VERSION", "1.47")

	f := newStopFixture(t)
	f.manager = process.NewManager(dir)
	f.tunnelOnline = nil
	id := localipc.Identity{DeploymentID: localipc.DeploymentIDForRoot(dir), Role: localipc.RoleWorker, NodeID: "lobby", Generation: f.generation}
	server, _, err := localipc.Start(t.Context(), dir, dir, id.Role, id.NodeID, id.Generation, f.Handle)
	require.NoError(t, err)
	defer server.Close()
	call := func(action string, payload, out any) error {
		_, err := localipc.Call(t.Context(), dir, id, os.Getpid(), action, payload, out)
		return err
	}
	var state struct{ Ready, Reconnecting bool }
	require.NoError(t, call("status", nil, &state))
	require.True(t, state.Reconnecting)
	require.False(t, state.Ready)
	var preview workerStopPreview
	require.NoError(t, call("preview_stop", nil, &preview))
	require.Contains(t, strings.Join(preview.Blocked, " "), "server-a")
	req := workerStopPreparePayload{OperationID: "stop", Fingerprint: preview.Fingerprint, AcceptImpact: true}
	require.True(t, localipc.IsCode(call("prepare_stop", req, nil), localipc.ErrorUnavailable))
	require.False(t, f.paused.Load())
	require.Zero(t, f.stopped.Load())

	// 人工清理后可以重新预览，但在提交前容器再现必须阻止旧请求。
	running.Store(false)
	require.NoError(t, call("preview_stop", nil, &preview))
	require.Empty(t, preview.Blocked)
	req.Fingerprint = preview.Fingerprint
	var prep struct{ Ticket string }
	require.NoError(t, call("prepare_stop", req, &prep))
	running.Store(true)
	err = call("commit_stop", workerStopActionPayload{OperationID: req.OperationID, Ticket: prep.Ticket}, nil)
	require.True(t, localipc.IsCode(err, localipc.ErrorUnavailable))
	require.False(t, f.paused.Load())
	require.Zero(t, f.stopped.Load())
}
