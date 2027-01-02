package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSameVersionDockerBinding(t *testing.T) {
	for _, bindOnly := range []bool{false, true} {
		t.Run(map[bool]string{true: "binding only", false: "same version"}[bindOnly], func(t *testing.T) { testDockerConfirmation(t, bindOnly) })
	}
}

func testDockerConfirmation(t *testing.T, bindOnly bool) {
	f := newManagedUpgradeFixture(t)
	f.opts.role = "worker"
	f.opts.worker = "survival"
	f.opts.dryRun = true
	p, err := f.run()
	require.NoError(t, err)
	f.opts.expected = p.Fingerprint
	f.opts.dryRun = false
	_, err = f.run()
	require.NoError(t, err)
	require.Equal(t, "v2", f.current["survival"])
	var count atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count.Add(1)
		switch {
		case r.URL.Path == "/_ping":
			w.Header().Set("API-Version", "1.47")
		case strings.HasSuffix(r.URL.Path, "/info"):
			w.Write([]byte(`{"ID":"correct"}`))
		case strings.HasSuffix(r.URL.Path, "/version"):
			w.Write([]byte(`{"ApiVersion":"1.47"}`))
		default:
			w.Write([]byte("[]"))
		}
	}))
	defer srv.Close()
	t.Setenv("DOCKER_HOST", "tcp://"+srv.Listener.Addr().String())
	for _, k := range []string{"DOCKER_TLS_VERIFY", "DOCKER_API_VERSION", "DOCKER_CERT_PATH"} {
		t.Setenv(k, "")
	}
	data := filepath.Join(f.opts.root, "workers", "survival", "data")
	dir := filepath.Join(data, "var", "servers")
	require.NoError(t, os.MkdirAll(dir, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "instances.json"), []byte(`{"instances":[{"uuid":"demo","state":"CRASHED","processType":"docker"}]}`), 0600))
	f.events = nil
	f.opts.bindOnly = bindOnly
	if bindOnly {
		f.opts.source = ""
	}
	file := filepath.Join(dir, ".jm-docker-engine")
	f.opts.expected = ""
	f.opts.dryRun = true
	f.opts.dockerEngineID = "wrong"
	_, err = f.run()
	require.Error(t, err)
	f.opts.dockerEngineID = "correct"
	plan, err := f.run()
	require.NoError(t, err)
	require.Len(t, plan.Components, 1)
	require.False(t, plan.Components[0].Changed)
	require.Len(t, plan.Components[0].DockerEndpoint, 64)
	require.NoFileExists(t, file)
	f.opts.expected = "stale"
	f.opts.dryRun = false
	_, err = f.run()
	require.Error(t, err)
	require.NoFileExists(t, file)
	f.opts.expected = plan.Fingerprint
	_, err = f.run()
	require.NoError(t, err)
	require.FileExists(t, file)
	require.Positive(t, count.Load())
	require.NoError(t, verifyOfflineWorker(t.Context(), data))
	require.Empty(t, f.events)
	f.opts.expected = ""
	f.opts.dockerEngineID = "wrong"
	_, err = f.run()
	require.Error(t, err)
}

func TestDockerBindOnlyFlags(t *testing.T) {
	for _, args := range [][]string{
		{"worker", "--bind-only", "--name", "node"},
		{"worker", "--bind-only", "--docker-engine-id", "example"},
		{"worker", "--bind-only", "--name", "node", "--docker-engine-id", "example", "--version", "v1"},
		{"cp", "--bind-only", "--docker-engine-id", "example"},
	} {
		_, err := parseUpgradeOptions("", "upgrade", args)
		require.Error(t, err)
	}
	opts, err := parseUpgradeOptions("", "upgrade", []string{"worker", "--bind-only", "--name", "node", "--docker-engine-id", "example", "--dry-run"})
	require.NoError(t, err)
	require.True(t, opts.bindOnly)
}
