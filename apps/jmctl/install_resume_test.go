package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestInstallResumeLegacyFirstManifestRelativeMaterial(t *testing.T) {
	original := localPanelFixture(t)
	dir := filepath.Dir(original.CertFile)
	req := installTestRequest(t)
	req.Mode = InstallWorker
	req.Options.TLS = TLSInstallOptions{ControlPlane: "panel.example.test:9100", Enabled: true, ServerName: "example.com", CAFile: "./cp.crt"}
	if bot := os.Getenv("JM_TEST_MCBOT_BINARY"); bot != "" {
		bot, err := filepath.Abs(bot)
		require.NoError(t, err)
		sum, _, err := sha256File(bot)
		require.NoError(t, err)
		name := installBinaryName("mcbot")
		require.NoError(t, stageInstallBinary(bot, filepath.Join(dir, name), sum))
		req.Options.MCBot = "./" + name
	}
	t.Chdir(dir)
	p, err := PlanLocalInstall(req)
	require.NoError(t, err)
	c, err := p.prepare()
	require.NoError(t, err)
	legacy := *p
	legacy.Request.Options = req.Options
	sum, err := c.fingerprint(&legacy)
	require.NoError(t, err)
	prefix := initialInstallPrefix(sum)
	require.NoError(t, os.Mkdir(p.Root, 0750))
	file := filepath.Join(p.Root, prefix+"123")
	require.NoError(t, os.WriteFile(file, []byte("{"), 0600))
	other := req
	other.Options.WSPort = 17771
	_, err = PlanLocalInstall(other)
	require.ErrorContains(t, err, "非空")
	for _, suffix := range []string{"invalid", "124"} {
		extra := filepath.Join(p.Root, prefix+suffix)
		if suffix == "invalid" {
			require.NoError(t, os.WriteFile(extra, nil, 0600))
		} else {
			require.NoError(t, os.Mkdir(extra, 0700))
		}
		_, err = PlanLocalInstall(req)
		require.ErrorContains(t, err, "非空")
		require.NoError(t, os.Remove(extra))
	}
	_, err = InstallFromSource(req)
	require.NoError(t, err)
	require.Equal(t, "{", string(readInstalledFile(t, file)))
	require.FileExists(t, jmctlManifestPath(p.Root))
}

func TestInstallResumeLegacyRelativeMaterial(t *testing.T) {
	original := localPanelFixture(t)
	t.Chdir(filepath.Dir(original.CertFile))
	req := installTestRequest(t)
	req.Mode = InstallWorker
	req.Options.TLS = TLSInstallOptions{ControlPlane: "panel.example.test:9100", Enabled: true, ServerName: "example.com", CAFile: "./cp.crt"}
	p, c, _ := stageInterruptedInstall(t, req)
	// 早期清单只保存原始参数的指纹，文件系统上的实际绑定仍使用绝对路径。
	legacy := *p
	legacy.Request.Options = req.Options
	sum, err := c.fingerprint(&legacy)
	require.NoError(t, err)
	p.snapshot.PendingInstall.Input = nil
	p.snapshot.PendingInstall.Plan = sum
	require.NoError(t, writeJmctlManifest(p.Root, p.snapshot))
	changed := req
	changed.Options.WSPort = 17771
	_, err = InstallFromSource(changed)
	require.Error(t, err)
	_, err = InstallFromSource(req)
	require.NoError(t, err)
	m, err := loadJmctlManifest(p.Root)
	require.NoError(t, err)
	require.Nil(t, m.PendingInstall)
	require.NotEmpty(t, m.Components[1].TLSMaterialFingerprint)
}

func TestInstallResumeRefusesAmbiguousPanelRoot(t *testing.T) {
	for _, mode := range []InstallMode{InstallAll, InstallCP} {
		req := installTestRequest(t)
		req.Mode = mode
		req.Destination += "#fragment"
		_, err := PlanLocalInstall(req)
		require.Error(t, err)
		require.NoDirExists(t, req.Destination)
	}
}

func TestInstallResumeMenuReplaysPendingPlan(t *testing.T) {
	for _, mode := range []InstallMode{InstallAll, InstallWorker, InstallCP} {
		t.Run(string(mode), func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("LOCALAPPDATA", home)
			t.Setenv("XDG_DATA_HOME", home)
			req := installTestRequest(t)
			req.Options.Scope = defaultServiceScope()
			if mode == InstallWorker {
				req.Mode = InstallCP
				_, err := InstallFromSource(req)
				require.NoError(t, err)
			} else {
				req.Options.HTTPPort = 17777
			}
			req.Mode = mode
			if mode == InstallCP {
				req.WorkerName = "default"
			} else {
				req.Options.WSPort = 19990
			}
			req.Options.NoAutostart = true
			lease, err := acquireDeploymentLease(req.Destination, "install")
			require.NoError(t, err)
			req.lease = lease
			require.Empty(t, indexedDeploymentRoots())
			p, c, stage := stageInterruptedInstall(t, req)
			publishInstallPrefix(t, p, c, stage, 1)
			lease.release()
			t.Chdir(t.TempDir())
			require.Contains(t, indexedDeploymentRoots(), req.Destination)
			candidate, err := selectJmctlCandidate(discoverJmctlDeployments(jmctlCandidateRoots()), req.Destination)
			require.NoError(t, err)
			ui, out, _ := scriptedTUI([]string{"1", "", "f", "0"}, candidate)
			var resumed int
			ui.run = func(action string, args []string) error {
				if action == "status" {
					return nil
				}
				require.Equal(t, "install", action)
				require.NotContains(t, args, "--apply")
				resumed++
				return runJmctlInstall(args)
			}
			ui.manage(candidate)
			require.Equal(t, 1, resumed, out.String())
			m, err := loadJmctlManifest(req.Destination)
			require.NoError(t, err)
			require.Nil(t, m.PendingInstall, out.String())
			require.Len(t, m.Components, len(p.snapshot.Components))
			require.Equal(t, p.snapshot.LastOperation.ID, m.LastOperation.ID)
			require.ErrorIs(t, runJmctlInstall([]string{"all", "--dir", req.Destination, "--source", req.Source, "--resume-id", m.LastOperation.ID}), errRefused)
		})
	}
}

func TestInstallResumePinsMixedSourceBeforeDownload(t *testing.T) {
	req := installTestRequest(t)
	req.Mode, req.SourceType = InstallCP, "online"
	_, err := InstallFromSource(req)
	require.NoError(t, err)
	req.Mode, req.SourceType = InstallAll, "local"
	p, _, _ := stageInterruptedInstall(t, req)
	var count atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		count.Add(1)
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()
	_, err = InstallFromRelease(context.Background(), OnlineInstallRequest{BaseURL: server.URL, Version: "1.2.3", Destination: p.Root, Mode: InstallAll, WorkerName: req.WorkerName, Client: server.Client()})
	require.Zero(t, count.Load())
	require.ErrorIs(t, err, errContinue)
	for _, extra := range [][]string{nil, {"--online"}} {
		args := append([]string{"all", "--dir", p.Root, "--name", req.WorkerName, "--base-url", server.URL}, extra...)
		require.ErrorIs(t, runJmctlInstall(args), errContinue)
	}
	require.Zero(t, count.Load())
	require.NoError(t, runJmctlInstall([]string{"all", "--dir", p.Root, "--name", req.WorkerName, "--source", req.Source}))
}
