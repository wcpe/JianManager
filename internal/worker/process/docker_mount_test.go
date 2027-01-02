package process

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDockerMountPreflight(t *testing.T) {
	for _, which := range []string{"standard", "custom", "parent", "other"} {
		t.Run(which, func(t *testing.T) {
			data := t.TempDir()
			dir := filepath.Join(data, "var", "servers")
			require.NoError(t, os.MkdirAll(dir, 0700))
			work := filepath.Join(dir, "world")
			m := NewManager(dir)
			dest := "/data"
			src := work
			if which == "custom" {
				dest = "/world"
			}
			if which == "parent" {
				src = data
			}
			if which == "other" {
				src = t.TempDir()
			}
			fakePreflightDocker(t, func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.HasSuffix(r.URL.Path, "/version"):
					w.Write([]byte(`{"ApiVersion":"1.47"}`))
				case strings.HasSuffix(r.URL.Path, "/info"):
					w.Write([]byte(`{"ID":"test-engine"}`))
				case strings.HasSuffix(r.URL.Path, "/containers/json"):
					json.NewEncoder(w).Encode([]any{map[string]any{"Id": "active", "Names": []string{"/manually-managed"}, "State": "running", "Mounts": []any{map[string]string{"Type": "bind", "Source": src, "Destination": dest}}}})
				default:
					http.Error(w, "missing", 404)
				}
			})
			seedDockerBinding(t, m, newFakeDockerClient())
			require.NoError(t, os.MkdirAll(work, 0700))
			require.NoError(t, os.WriteFile(filepath.Join(dir, "instances.json"), []byte(`{"instances":[{"uuid":"demo","processType":"docker","state":"STOPPED"}]}`), 0600))
			_, imp := VerifyDockerImport(t.Context(), dir, filepath.Join(t.TempDir(), "servers"), "")
			off := VerifyOfflineDocker(t.Context(), dir)
			online := EvaluateStopPreflight(m.SnapshotStop(t.Context()))
			deletion := m.VerifyDockerWorkDir(t.Context(), "demo", work)
			allowed := which == "other"
			require.Equal(t, allowed, deletion == nil)
			require.Equal(t, allowed, online.Allowed)
			require.Equal(t, allowed, off == nil)
			require.Equal(t, allowed, imp == nil)
		})
	}
}
