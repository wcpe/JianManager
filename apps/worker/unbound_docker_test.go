package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/worker/process"
)

func TestUnboundDockerBlocksOnlineStop(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, process.InstanceIndexFilename), []byte(`{"instances":[{"uuid":"demo","state":"RUNNING","processType":"docker"}]}`), 0600))
	for _, daemon := range []string{"original", "replacement"} {
		engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
				w.Write([]byte(`{"ID":"` + daemon + `"}`))
			case strings.HasSuffix(r.URL.Path, "/containers/json"):
				if daemon == "original" {
					w.Write([]byte(`[{"Id":"active","Names":["/jianmanager-demo"],"State":"running","Labels":{"com.jianmanager.managed":"true","com.jianmanager.instance":"demo"}}]`))
				} else {
					w.Write([]byte("[]"))
				}
			default:
				http.Error(w, "not found", 404)
			}
		}))
		defer engine.Close()
		t.Setenv("DOCKER_HOST", "tcp://"+engine.Listener.Addr().String())
		for _, k := range []string{"DOCKER_TLS_VERIFY", "DOCKER_API_VERSION", "DOCKER_CERT_PATH"} {
			t.Setenv(k, "")
		}
		m := process.NewManager(dir)
		h := newWorkerLocalManagementHandler(m, 1)
		h.nodeUUID = "test"
		h.setStopping = func(bool) bool { return true }
		stopped := false
		h.shutdown = func() { stopped = true }
		h.extra = func(context.Context) ([]process.StopTargetEvidence, []process.StopTaskEvidence, bool) {
			return nil, nil, true
		}
		preview := h.previewStop(t.Context())
		_, prep := h.prepare(t.Context(), workerStopPreparePayload{OperationID: "review", Fingerprint: preview.Fingerprint})
		if h.prepared != nil {
			h.release()
		}
		require.Error(t, process.VerifyOfflineDocker(t.Context(), dir))
		require.NotEmpty(t, preview.Blocked)
		require.Error(t, prep)
		require.False(t, stopped)
	}
}
