package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParseWindowsServiceProgram(t *testing.T) {
	require.Empty(t, parseWindowsServiceProgram("BINARY_PATH_NAME :   "))
	require.Equal(t, `C:\JianManager\cp\control-plane.exe`, parseWindowsServiceProgram(`    BINARY_PATH_NAME   : "C:\JianManager\cp\control-plane.exe" --config x`))
	require.Equal(t, `C:\JianManager\worker.exe`, parseWindowsServiceProgram(`BINARY_PATH_NAME : C:\JianManager\worker.exe --data-dir C:\JianManager\data`))
}

func TestDiscoveryExplicitRootsSkipAllSystemQueries(t *testing.T) {
	oldDiscovery, oldService := discoveryCommand, lifecycleCommand
	t.Cleanup(func() { discoveryCommand, lifecycleCommand = oldDiscovery, oldService })
	discoveryCommand = func(string, ...string) ([]byte, error) {
		t.Fatal("指定目录不应列举全机服务")
		return nil, nil
	}
	lifecycleCommand = nil
	target := overviewTestTarget(t, "worker")
	t.Setenv("JIANMANAGER_INSTALL_ROOT", overviewTestTarget(t, "control-plane").Root)
	result := discoverSelectedDeployments(target.Root, "")
	require.Len(t, result.Candidates, 1)
	require.True(t, result.Candidates[0].CanManage())
	require.Equal(t, target.Root, result.Candidates[0].Root)
	require.Empty(t, discoverSelectedDeployments(target.Root, "wrong-id").Candidates)
}

func TestDiscoveryWindowsQueriesOnlyJianManager(t *testing.T) {
	root := t.TempDir()
	program := filepath.Join(root, "bin", "worker.exe")
	require.NoError(t, os.MkdirAll(filepath.Dir(program), 0700))
	require.NoError(t, os.WriteFile(program, []byte("test"), 0600))
	calls := 0
	result := windowsServiceRoots([]string{"Spooler", "JianManagerWorker", "Unrelated"}, func(name string) (string, error) {
		calls++
		require.Equal(t, "JianManagerWorker", name)
		return fmt.Sprintf("\"%s\" --config test", program), nil
	})
	require.Equal(t, 1, calls)
	require.Equal(t, []jmctlExternalEvidence{{Root: root, Evidence: "scm:JianManagerWorker"}}, result)
}

func TestDiscoveryPrefersInstallRootToNestedConfig(t *testing.T) {
	root := t.TempDir()
	program := filepath.Join(root, "workers", "lobby", "versions", "v1", "worker")
	require.NoError(t, os.MkdirAll(filepath.Dir(program), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(root, "workers", "lobby", "worker.yml"), nil, 0600))
	require.NoError(t, os.WriteFile(jmctlManifestPath(root), nil, 0600))
	got, ok := jmctlRootFromProgram(program)
	require.True(t, ok)
	require.Equal(t, root, got)
}

func TestDiscoverySystemdExecStartDoesNotPublishArguments(t *testing.T) {
	root := filepath.Join(t.TempDir(), "directory with spaces")
	program := filepath.Join(root, "cp", "versions", "v1", "control-plane")
	require.NoError(t, os.MkdirAll(filepath.Dir(program), 0700))
	require.NoError(t, os.WriteFile(jmctlManifestPath(root), nil, 0600))
	old := discoveryCommand
	t.Cleanup(func() { discoveryCommand = old })
	discoveryCommand = func(name string, args ...string) ([]byte, error) {
		require.Equal(t, "systemctl", name)
		if args[0] == "--user" {
			args = args[1:]
		}
		if args[0] == "list-unit-files" {
			return []byte("unrelated.service enabled\njianmanager-test.service enabled\n"), nil
		}
		require.Equal(t, "jianmanager-test", args[1])
		return []byte(fmt.Sprintf("ExecStart={ path=%s ; argv[]=%s --token do-not-print ; }\n", program, program)), nil
	}
	result := jmctlSystemdEvidence()
	require.Equal(t, []jmctlExternalEvidence{
		{Root: root, Evidence: "systemd:jianmanager-test"},
		{Root: root, Evidence: "systemd-user:jianmanager-test"},
	}, result)
	require.Equal(t, result, dedupeExternalEvidence(append(result, result...)))
}

func TestDiscoveryCandidateSelection(t *testing.T) {
	first := overviewTestTarget(t, "worker")
	second := overviewTestTarget(t, "control-plane")
	t.Setenv("JIANMANAGER_INSTALL_ROOT", first.Root)
	require.Contains(t, jmctlCandidateRoots(), first.Root)
	opts := discoverJmctlDeployments([]string{first.Root, second.Root, first.Root})
	require.Len(t, opts.Candidates, 2)
	for _, c := range opts.Candidates {
		require.False(t, c.CanManage(), "重复部署标识不能用于服务查询或操作")
		require.Equal(t, "conflict", c.Kind)
	}
	_, err := selectJmctlCandidate(opts, "")
	require.Error(t, err)
	got, err := selectJmctlCandidate(opts, second.Root)
	require.NoError(t, err)
	require.Equal(t, second.Root, got.Root)
	_, err = selectJmctlCandidate(opts, t.TempDir())
	require.Error(t, err)
}

func TestDiscoveryConflictingServiceNamesNeverConnect(t *testing.T) {
	target := overviewTestTarget(t, "worker")
	m := target.Manifest
	m.Components = append(m.Components, jmctlManifestComponent{
		Role: "control-plane", ServiceName: target.Component.ServiceName, Managed: true, ProgramPath: "cp/control-plane",
	})
	require.NoError(t, writeJmctlManifest(target.Root, m))
	report := collectOverview(overviewOptions{doctor: true}, discoverSelectedDeployments(target.Root, ""))
	require.False(t, *report.Passed)
	require.Len(t, report.Components, 2)
	for _, c := range report.Components {
		require.Equal(t, "conflict", c.ServiceState)
		require.Nil(t, c.Running)
		require.Nil(t, c.Ready)
	}
}

func TestJmctlRootFromProgramUsesManifestOrMarkers(t *testing.T) {
	root := t.TempDir()
	program := filepath.Join(root, "cp", "versions", "v1", "control-plane")
	require.NoError(t, os.MkdirAll(filepath.Dir(program), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "install.json"), []byte(`{"schemaVersion":1}`), 0o600))
	got, ok := jmctlRootFromProgram(program)
	require.True(t, ok)
	require.Equal(t, root, got)
}
