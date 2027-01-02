package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
	workerprocess "github.com/wcpe/JianManager/internal/worker/process"
)

func TestImportDockerRelocatesOnlyVerifiedBinding(t *testing.T) {
	var replaced, active atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "HEAD" && r.Method != "GET" {
			t.Error("unexpected write")
		}
		switch {
		case r.URL.Path == "/_ping":
			w.Header().Set("API-Version", "1.47")
		case strings.HasSuffix(r.URL.Path, "/version"):
			_, _ = w.Write([]byte("{\"ApiVersion\":\"1.47\",\"Version\":\"demo\"}"))
		case strings.HasSuffix(r.URL.Path, "/containers/json"):
			if active.Load() {
				_, _ = w.Write([]byte(`[{"Id":"live","Names":["/jianmanager-demo"],"State":"running","Labels":{"com.jianmanager.instance":"demo"}}]`))
			} else {
				_, _ = w.Write([]byte("[]"))
			}
		case strings.HasSuffix(r.URL.Path, "/info"):
			if replaced.Load() {
				_, _ = w.Write([]byte(`{"ID":"node-B"}`))
				return
			}
			_, _ = w.Write([]byte("{\"ID\":\"node-A\"}"))
		default:
			http.Error(w, "unexpected", 400)
		}
	}))
	defer srv.Close()
	for _, k := range []string{"DOCKER_CERT_PATH", "DOCKER_TLS_VERIFY", "DOCKER_API_VERSION"} {
		t.Setenv(k, "")
	}
	t.Setenv("DOCKER_HOST", "tcp://"+srv.Listener.Addr().String())
	root, req := legacyFixture(t, InstallWorker)
	const rel = "node-data/var/servers"
	legacyWrite(t, root, rel+"/instances.json", "{\"instances\":[{\"uuid\":\"demo\",\"state\":\"STOPPED\",\"processType\":\"docker\"}]}")
	src := filepath.Join(root, rel)
	args := []string{"--dir", root, "--destination", req.Destination, "--source", req.Source, "--dry-run", "--json"}
	require.Error(t, runImport(args))
	require.Error(t, runImport(append(args, "--docker-engine-id", "node-B")))
	require.NoError(t, runImport(append(args, "--docker-engine-id", "node-A")))
	require.NoFileExists(t, filepath.Join(src, workerprocess.DockerBindingFile))
	require.NoDirExists(t, req.Destination)
	require.Error(t, verifyOfflineWorker(t.Context(), filepath.Join(root, "node-data")))
	confirm := workerprocess.UpgradeEngineCheck{LegacyID: "node-A"}
	proof, err := workerprocess.CheckUpgradeBinding(t.Context(), src, confirm)
	require.NoError(t, err)
	_, err = workerprocess.CheckUpgradeBinding(t.Context(), src, workerprocess.UpgradeEngineCheck{Expected: proof, Commit: true})
	require.NoError(t, err)
	require.NoError(t, workerprocess.CheckDockerUpgrade(t.Context(), src))
	plan, err := planLegacyImport(root, req.Destination, req.Source, false)
	require.NoError(t, err)
	active.Store(true)
	require.Error(t, plan.offline())
	active.Store(false)
	replaced.Store(true)
	require.Error(t, plan.execute())
	require.NoDirExists(t, req.Destination)
	replaced.Store(false)
	old := publishLegacyPart
	t.Cleanup(func() { publishLegacyPart = old })
	stop := errors.New("interrupted")
	publishLegacyPart = func(from, to string, replace bool) error {
		if filepath.Base(to) == "workers" {
			return stop
		}
		return old(from, to, replace)
	}
	require.ErrorIs(t, plan.execute(), stop)
	publishLegacyPart = old
	plan, err = planLegacyImport(root, req.Destination, req.Source, false)
	require.NoError(t, err)
	replaced.Store(true)
	require.Error(t, plan.execute())
	require.NoFileExists(t, jmctlManifestPath(req.Destination))
	replaced.Store(false)
	require.NoError(t, plan.execute())
	dst := filepath.Join(req.Destination, plan.Parts[0].relativeData(), "var", "servers")
	tokenPath := func(loc string) []byte {
		buf, err := os.ReadFile(filepath.Join(loc, workerprocess.DockerBindingFile))
		require.NoError(t, err)
		return buf
	}
	require.NotEqual(t, tokenPath(src), tokenPath(dst))
	require.Equal(t, []byte(proof), tokenPath(src))
	require.Equal(t, tokenPath(src), tokenPath(filepath.Join(plan.Backup, rel)))
	require.NoError(t, workerprocess.CheckDockerUpgrade(t.Context(), dst))
	require.NoError(t, verifyOfflineWorker(t.Context(), filepath.Join(req.Destination, plan.Parts[0].relativeData())))
	_, err = workerprocess.CheckUpgradeBinding(t.Context(), dst, confirm)
	require.NoError(t, err)
	replaced.Store(true)
	require.Error(t, workerprocess.CheckDockerUpgrade(t.Context(), dst))
	require.Error(t, workerprocess.VerifyOfflineDocker(t.Context(), dst))
	replaced.Store(false)

	root, req = legacyFixture(t, InstallWorker)
	legacyWrite(t, root, rel+"/instances.json", `{"instances":[{"uuid":"demo","state":"STOPPED","processType":"docker"}]}`)
	plan, err = planLegacyImportWithEngine(root, req.Destination, req.Source, false, "node-A")
	require.NoError(t, err)
	require.NoError(t, plan.execute())
	require.NoFileExists(t, filepath.Join(root, rel, workerprocess.DockerBindingFile))
	require.NoFileExists(t, filepath.Join(plan.Backup, rel, workerprocess.DockerBindingFile))
	require.NoError(t, workerprocess.CheckDockerUpgrade(t.Context(), filepath.Join(req.Destination, plan.Parts[0].relativeData(), "var", "servers")))
}

func TestImportNormalizesHistoricalIndexOnlyOnTarget(t *testing.T) {
	for _, extra := range []string{"", `,{"uuid":"other","state":"STOPPED","processType":"direct","custom":12}`} {
		root, req := legacyFixture(t, InstallWorker)
		const rel = "node-data/var/servers/instances.json"
		original := `{"metadata":"kept","instances":[{"state":"STOPPED"},{"state":"CRASHED"}` + extra + `]}`
		legacyWrite(t, root, rel, original)
		plan, err := planLegacyImport(root, req.Destination, req.Source, false)
		require.NoError(t, err)
		require.NoError(t, plan.execute())
		data := filepath.Join(req.Destination, plan.Parts[0].relativeData())
		dir := filepath.Join(data, "var", "servers")
		raw := readInstalledFile(t, filepath.Join(dir, workerprocess.InstanceIndexFilename))
		idx, err := workerprocess.DecodeInstanceIndex(raw, false)
		require.NoError(t, err)
		require.Contains(t, string(raw), "kept")
		if extra == "" {
			require.Empty(t, idx.Instances)
		} else {
			require.Len(t, idx.Instances, 1)
			require.Contains(t, string(raw), `"custom":12`)
		}
		require.Equal(t, original, string(readInstalledFile(t, filepath.Join(root, rel))))
		require.Equal(t, original, string(readInstalledFile(t, filepath.Join(plan.Backup, rel))))
		require.NoError(t, workerprocess.CheckDockerUpgrade(t.Context(), dir))
		require.NoError(t, verifyOfflineWorker(t.Context(), data))
	}
}
