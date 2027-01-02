package grpc

import (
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

func TestRemovePreservesRegistrationOnRefusal(t *testing.T) {
	for _, mode := range []string{"empty", "denied", "mount", "after-check", "engine-change"} {
		t.Run(mode, func(t *testing.T) {
			srv, root, work := newRemoveTestServer(t)
			srv.manager = process.NewManager(root.ServersDir())
			const id = "22222222-2222-2222-2222-222222222222"
			registerRemoveInstance(t, srv, id, work)
			var reads atomic.Int32
			var retry atomic.Bool
			e := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/_ping" {
					w.Header().Set("API-Version", "1.47")
					return
				}
				requireGET := r.Method == "GET"
				if !requireGET {
					t.Errorf("unexpected engine write")
					http.Error(w, "blocked", 400)
					return
				}
				if strings.HasSuffix(r.URL.Path, "/info") {
					w.Write([]byte(`{"ID":"other"}`))
					return
				}
				if strings.HasSuffix(r.URL.Path, "/containers/json") {
					if retry.Load() {
						_, _ = w.Write([]byte("[]"))
						return
					}
					if mode == "after-check" && reads.Add(1) > 1 {
						http.Error(w, "denied", 403)
						return
					}
					switch mode {
					case "denied":
						http.Error(w, "denied", 403)
					case "mount":
						w.Write([]byte(`[{"Id":"busy","Names":["/unrelated"],"Mounts":[{"Type":"bind","Source":"` + filepath.ToSlash(work) + `","Destination":"/vol"}],"State":"running"}]`))
					default:
						w.Write([]byte("[]"))
					}
					return
				}
				http.Error(w, "missing", 404)
			}))
			defer e.Close()
			t.Setenv("DOCKER_HOST", "tcp://"+e.Listener.Addr().String())
			for _, k := range []string{"DOCKER_API_VERSION", "DOCKER_CERT_PATH", "DOCKER_TLS_VERIFY"} {
				t.Setenv(k, "")
			}
			if mode == "engine-change" {
				require.NoError(t, os.WriteFile(filepath.Join(root.ServersDir(), process.DockerBindingFile), []byte(strings.Repeat("a", 64)), 0600))
			}
			resp, err := srv.RemoveInstance(t.Context(), &workerpb.RemoveInstanceRequest{InstanceUuid: id})
			require.NoError(t, err)
			_, registered := srv.manager.GetInstance(id)
			_, stat := os.Stat(filepath.Join(work, "world", "level.dat"))
			allowed := mode == "empty"
			require.Equal(t, allowed, resp.Success)
			require.Equal(t, !allowed, registered)
			require.Equal(t, !allowed, stat == nil)
			if mode == "denied" || mode == "after-check" || mode == "mount" {
				retry.Store(true)
				resp, err = srv.RemoveInstance(t.Context(), &workerpb.RemoveInstanceRequest{InstanceUuid: id})
				require.NoError(t, err)
				require.True(t, resp.Success)
				_, registered = srv.manager.GetInstance(id)
				require.False(t, registered)
				require.NoDirExists(t, work)
			}
		})
	}
}
