package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestImportDockerMountOverlap(t *testing.T) {
	for _, mode := range []string{"standard", "alternate", "ancestor", "child", "no-index", "separate"} {
		t.Run(mode, func(t *testing.T) {
			root, req := legacyFixture(t, InstallWorker)
			dir := filepath.Join(root, "node-data", "var", "servers")
			work := filepath.Join(dir, "lobby")
			legacyWrite(t, root, "node-data/var/servers/instances.json", `{"instances":[{"uuid":"demo","processType":"docker","state":"STOPPED"}]}`)
			src, dest := work, "/data"
			if mode == "alternate" {
				dest = "/world"
			}
			if mode == "ancestor" {
				src = filepath.Join(root, "node-data")
			}
			if mode == "child" {
				src = filepath.Join(work, "world")
			}
			if mode == "separate" {
				src = t.TempDir()
			}
			engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "HEAD" && r.Method != "GET" {
					t.Error("unexpected write")
					http.Error(w, "unavailable", 400)
					return
				}
				switch {
				case r.URL.Path == "/_ping":
					w.Header().Set("API-Version", "1.47")
				case strings.HasSuffix(r.URL.Path, "/version"):
					w.Write([]byte(`{"ApiVersion":"1.47"}`))
				case strings.HasSuffix(r.URL.Path, "/info"):
					w.Write([]byte(`{"ID":"original"}`))
				case strings.HasSuffix(r.URL.Path, "/containers/json"):
					json.NewEncoder(w).Encode([]any{map[string]any{"Id": "active", "Names": []string{"/manual"}, "State": "running", "Mounts": []any{map[string]any{"Type": "bind", "Source": src, "Destination": dest, "RW": true}}}})
				default:
					http.Error(w, "missing", 404)
				}
			}))
			defer engine.Close()
			t.Setenv("DOCKER_HOST", "tcp://"+engine.Listener.Addr().String())
			for _, k := range []string{"DOCKER_API_VERSION", "DOCKER_CERT_PATH", "DOCKER_TLS_VERIFY"} {
				t.Setenv(k, "")
			}
			engineID := "original"
			if mode == "no-index" {
				require.NoError(t, os.Remove(filepath.Join(dir, "instances.json")))
				engineID = ""
			}
			plan, err := planLegacyImportWithEngine(root, req.Destination, req.Source, false, engineID)
			require.NoError(t, err)
			preview := plan.offline()
			applied := plan.execute()
			_, man := os.Stat(jmctlManifestPath(req.Destination))
			_, world := os.Stat(filepath.Join(req.Destination, plan.Parts[0].relativeData(), "var", "servers", "lobby", "world", "level.dat"))
			allowed := mode == "separate"
			require.Equal(t, allowed, preview == nil)
			require.Equal(t, allowed, applied == nil)
			require.Equal(t, allowed, man == nil)
			require.Equal(t, allowed, world == nil)
			require.FileExists(t, filepath.Join(work, "world", "level.dat"))
		})
	}
}
