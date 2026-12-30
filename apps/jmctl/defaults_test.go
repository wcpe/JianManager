package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDefaultPlatformDirectory(t *testing.T) {
	home := t.TempDir()
	local := filepath.Join(home, "Local Data")
	xdg := filepath.Join(home, "用户数据")
	for _, tc := range []struct{ platform, localAppData, data, want string }{
		{"windows", local, xdg, filepath.Join(local, "JianManager")},
		{"windows", "", "", filepath.Join(home, "AppData", "Local", "JianManager")},
		{"linux", "", xdg, filepath.Join(xdg, "jianmanager")},
		{"linux", "", "relative", filepath.Join(home, ".local", "share", "jianmanager")},
	} {
		dir, err := userInstallRoot(tc.platform, home, tc.localAppData, tc.data)
		require.NoError(t, err)
		require.Equal(t, tc.want, dir)
	}
	_, err := userInstallRoot("linux", "", "", "relative")
	require.ErrorIs(t, err, errUsage)
	t.Setenv("LOCALAPPDATA", local)
	t.Setenv("XDG_DATA_HOME", xdg)
	want := filepath.Join(xdg, "jianmanager")
	if runtime.GOOS == "windows" {
		want = filepath.Join(local, "JianManager")
	}
	opts, err := parseInstallCLIArgs(nil)
	require.NoError(t, err)
	require.Equal(t, want, opts.destination)
	require.False(t, opts.apply)
	require.Contains(t, jmctlCandidateRoots(), want)
	custom := filepath.Join(home, "指定安装目录")
	opts, err = parseInstallCLIArgs([]string{"cp", "--dir", custom, "--grpc-bind", "127.0.0.1"})
	require.NoError(t, err)
	require.Equal(t, custom, opts.destination)
	require.Equal(t, "127.0.0.1", opts.options.GRPCBind)
	require.NoDirExists(t, custom)
	for _, args := range [][]string{{"--dir", ""}, {"worker", "--grpc-bind", "127.0.0.1"}, {"--grpc-bind", "bad"}, {"--scope", "invalid"}} {
		_, err = parseInstallCLIArgs(args)
		require.Error(t, err)
	}
	require.NoDirExists(t, want)
}

func TestInstallReferenceMixedVersions(t *testing.T) {
	m := &jmctlManifest{Components: []jmctlManifestComponent{
		{Role: "jmctl", Version: "v1"},
		{Role: "control-plane", Version: "v2"},
		{Role: "worker", NodeName: "lobby", Version: "v3"},
	}}
	for _, test := range []struct {
		mode          InstallMode
		name, version string
	}{
		{InstallAll, "", "v2"}, {InstallCP, "", "v2"}, {InstallWorker, "lobby", "v3"}, {InstallWorker, "other", "v2"},
	} {
		ref, found := installReference(m, installCLIArgs{mode: test.mode, worker: test.name})
		require.True(t, found)
		require.Equal(t, test.version, ref.Version)
	}
}

func TestDeploymentBatchSelection(t *testing.T) {
	root := t.TempDir()
	m := &jmctlManifest{Components: []jmctlManifestComponent{
		{Role: "worker", NodeName: "b", Managed: true, DataPath: "workers/b/data"},
		{Role: "jmctl", Managed: true},
		{Role: "worker", NodeName: "a", Managed: true, DataPath: "workers/a/data"},
		{Role: "worker", NodeName: "disabled", InstallPhase: "detached"},
		{Role: "control-plane", Managed: true, DataPath: "cp/data"},
	}}
	for _, action := range []string{"start", "restart", "stop"} {
		items, err := orderedServices(root, m, action)
		require.NoError(t, err)
		require.Len(t, items, 3)
		first := 1
		cp := 0
		if action == "stop" {
			first = 0
			cp = 2
		}
		require.Equal(t, "control-plane", items[cp].Role)
		require.Equal(t, "a", items[first].Node)
		require.Equal(t, "b", items[first+1].Node)
		items[0].State = "计划执行"
		items[2].State = "等待中断确认"
		require.ErrorIs(t, applyServiceChanges(context.Background(), items, action), errRefused)
	}
}

func TestDeploymentCommandRefusesAmbiguousArguments(t *testing.T) {
	for _, args := range [][]string{{"--name", "lobby"}, {"--yes", "--preview"}, {"--yes", "--unknown"}, {"--dir", "a", "--dir", "b"}} {
		if err := runFleetCommand("restart", args); !errors.Is(err, errUsage) {
			t.Fatal(err)
		}
	}
	if runtime.GOOS == "linux" && os.Geteuid() != 0 {
		require.Equal(t, "user", defaultServiceScope())
	} else {
		require.Equal(t, "system", defaultServiceScope())
	}
}
