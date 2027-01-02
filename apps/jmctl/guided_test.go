//go:build (linux || windows) && amd64

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestGuidedCLIIsExplicit(t *testing.T) {
	for _, args := range [][]string{{"--web-bind", "127.0.0.1"}, {"--guided", "--web-bind", "0.0.0.0"}, {"--guided", "--web-allow", "0.0.0.0/0"}, {"--guided", "--web-alias", "192.0.2.9"}, {"--guided", "--web-bind", "192.0.2.8"}, {"cp", "--guided"}, {"--guided", "--grpc-tls"}, {"--guided", "--grpc-bind", "0.0.0.0"}, {"--guided", "--mirror-repo", "example/sample"}, {"--guided", "--mirror-dir", ".", "--mirror-repo", "example/.."}} {
		_, err := parseInstallCLIArgs(args)
		require.Error(t, err, "%v", args)
	}
	a, err := parseInstallCLIArgs([]string{"--guided", "--apply"})
	require.NoError(t, err)
	require.Equal(t, "127.0.0.1", a.options.GRPCBind)
	require.Equal(t, "127.0.0.1/32", a.options.Guided.Allow)
	require.False(t, a.tls.Enabled)
	old, err := parseInstallCLIArgs(nil)
	require.NoError(t, err)
	require.Nil(t, old.options.Guided)
}
func TestGuidedRejectsWrongLogsBeforePublish(t *testing.T) {
	a, err := parseInstallCLIArgs([]string{"--guided"})
	require.NoError(t, err)
	req := installTestRequest(t)
	req.Options = a.options
	f := filepath.Join(t.TempDir(), "fixture")
	require.NoError(t, os.WriteFile(f, []byte("different release"), 0600))
	req.Options.Guided.LogPackage = f
	_, err = InstallFromSource(req)
	require.ErrorContains(t, err, "摘要")
	require.NoDirExists(t, req.Destination)
}
func TestPrivateGuidedTokenValidation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits")
	}
	f := filepath.Join(t.TempDir(), "handoff")
	require.NoError(t, os.WriteFile(f, []byte("fixture"), 0600))
	require.NoError(t, os.Chmod(f, 0644))
	_, err := privateInput(f, 100)
	require.Error(t, err)
	require.NoError(t, os.Chmod(f, 0600))
	require.NoError(t, os.Symlink(f, f+".lnk"))
	_, err = privateInput(f+".lnk", 100)
	require.Error(t, err)
	_, err = privateInput(f, 3)
	require.Error(t, err)
}
func TestGuidedApprovedArchive(t *testing.T) {
	archive := os.Getenv("JM_TEST_VL_PACKAGE")
	if archive == "" {
		t.Skip("set JM_TEST_VL_PACKAGE to an approved local archive")
	}
	a, err := parseInstallCLIArgs([]string{"--guided", "--log-package", archive})
	require.NoError(t, err)
	req := installTestRequest(t)
	req.Options = a.options
	p, c, stage := stageInterruptedInstall(t, req)
	publishInstallPrefix(t, p, c, stage, 2)
	manifest := readInstalledFile(t, jmctlManifestPath(p.Root))
	require.NotContains(t, string(manifest), "PRIVATE KEY")
	require.NotContains(t, string(manifest), c.settings.bootstrap.Password)
	_, err = InstallFromSource(req)
	require.NoError(t, err)
	files, err := filepath.Glob(filepath.Join(p.Root, ".install-init-*"))
	require.NoError(t, err)
	require.Empty(t, files)
	m, err := loadJmctlManifest(p.Root)
	require.NoError(t, err)
	node, err := selectManifestComponent(p.Root, m, "worker", req.WorkerName)
	require.NoError(t, err)
	var cfg installWorkerConfig
	require.NoError(t, readInstallConfig(p.Root, node.Component, &cfg))
	require.NoError(t, validateInstallWorkerBinding(node.Component, cfg))
	_, err = localWebToken(node, cfg)
	require.Error(t, err)
	path := filepath.Join(p.Root, "cp", "data", "etc", "local-enroll.json")
	for _, ttl := range []int64{-1, 60} {
		data, _ := json.Marshal(map[string]any{"token": "jmet_fixture", "id": 1, "deadline": time.Now().Unix() + ttl})
		require.NoError(t, os.WriteFile(path, data, 0600))
		_, err = localWebToken(node, cfg)
		if ttl < 0 {
			require.Error(t, err)
		} else {
			require.NoError(t, err)
		}
	}
	cfg.ControlPlane = "127.0.0.1:11111"
	_, err = localWebToken(node, cfg)
	require.Error(t, err)
	_, err = InstallFromSource(req)
	require.NoError(t, err)
}

func TestGuidedFreshWizardSkipsHostDiscovery(t *testing.T) {
	root := filepath.Join(t.TempDir(), "empty install")
	ui, out, calls := scriptedTUI([]string{root, "", "", "", "fixture.tar.gz", "", "", "m"})
	ui.embedded = true
	ui.fresh = true
	ui.discover = func(names []string) jmctlDiscoveryResult {
		require.Equal(t, []string{root}, names)
		return jmctlDiscoveryResult{}
	}
	require.Equal(t, root, ui.install(nil, nil))
	require.Len(t, *calls, 1)
	require.Contains(t, (*calls)[0], "--guided")
	require.Contains(t, (*calls)[0], "--no-autostart")
	require.Contains(t, (*calls)[0], "--apply")
	require.NotContains(t, out.String(), "所有网卡")
}
