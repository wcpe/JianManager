package grpc

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/worker/process"
	"github.com/wcpe/JianManager/proto/workerpb"
)

func TestRemoveDockerProtectsMountedWorld(t *testing.T) {
	const id = "22222222-2222-2222-2222-222222222222"
	for _, state := range []string{"registered", "unregistered", "renamed"} {
		t.Run(state, func(t *testing.T) {
			_, root, work := newRemoveTestServer(t)
			srv := NewServer(process.NewManager(root.ServersDir()), "test-node", nil, nil, root)
			rel, err := filepath.Rel(filepath.Dir(filepath.Dir(root.ServersDir())), work)
			require.NoError(t, err)
			require.Equal(t, work, root.Abs(rel))
			require.True(t, filepath.IsLocal(rel))
			require.FileExists(t, filepath.Join(work, "world", "level.dat"))
			dir := root.ServersDir()
			name := "/jianmanager-" + id
			if state == "renamed" {
				name = "/renamed"
			}
			var calls atomic.Int64
			engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Method != "HEAD" && r.Method != "GET" {
					t.Error("unexpected write")
					http.Error(w, "denied", 400)
					return
				}
				switch {
				case r.URL.Path == "/_ping":
					w.Header().Set("API-Version", "1.47")
				case strings.HasSuffix(r.URL.Path, "/version"):
					w.Write([]byte(`{"ApiVersion":"1.47"}`))
				case strings.HasSuffix(r.URL.Path, "/info"):
					w.Write([]byte(`{"ID":"confirmed"}`))
				case strings.HasSuffix(r.URL.Path, "/containers/json"):
					json.NewEncoder(w).Encode([]any{map[string]any{"Id": "still-live", "Names": []string{name}, "State": "running", "Labels": map[string]string{"com.jianmanager.instance": id, "com.jianmanager.managed": "true"}, "Mounts": []any{map[string]string{"Source": work, "Destination": "/data", "Type": "bind"}}}})
				default:
					http.Error(w, "missing", 404)
				}
			}))
			defer engine.Close()
			t.Setenv("DOCKER_HOST", "tcp://"+engine.Listener.Addr().String())
			for _, k := range []string{"DOCKER_TLS_VERIFY", "DOCKER_API_VERSION", "DOCKER_CERT_PATH"} {
				t.Setenv(k, "")
			}
			require.NoError(t, os.WriteFile(filepath.Join(dir, "instances.json"), []byte(`{"instances":[{"uuid":"`+id+`","state":"RUNNING","processType":"docker"}]}`), 0600))
			proof, err := process.CheckUpgradeBinding(t.Context(), dir, process.UpgradeEngineCheck{LegacyID: "confirmed"})
			require.NoError(t, err)
			_, err = process.CheckUpgradeBinding(t.Context(), dir, process.UpgradeEngineCheck{Expected: proof, Commit: true})
			require.NoError(t, err)
			if state != "unregistered" {
				require.NoError(t, srv.manager.Create(id, "test", "noop", "", work, nil, false, process.ProcessTypeDocker, "", "", 0, 0))
			}
			offline := process.VerifyOfflineDocker(t.Context(), dir)
			calls.Store(0)
			resp, err := srv.RemoveInstance(t.Context(), &workerpb.RemoveInstanceRequest{InstanceUuid: id, WorkDir: rel})
			require.NoError(t, err)
			require.Error(t, offline)
			require.False(t, resp.Success)
			require.FileExists(t, filepath.Join(work, "world", "level.dat"))
			require.Positive(t, calls.Load())
		})
	}
}
