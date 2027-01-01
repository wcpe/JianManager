package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
)

// 导入、安装和发现测试都只接触临时账户数据目录，不读取或污染操作者的索引。
func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "jmctl-test-home-")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(home)
	for _, key := range []string{"LOCALAPPDATA", "XDG_DATA_HOME"} {
		if err := os.Setenv(key, home); err != nil {
			panic(err)
		}
	}
	// 安装、发现和续办测试会运行完整 CLI。临时数据目录无法隔离用户注册表或登录配置。
	// 平台测试使用独立注册表键或临时 HOME 直接验证持久化，安装测试单独注入回调。
	persistInstallRoot = func(string) error { return nil }
	m.Run()
}

func TestDiscoveryInstalledFilesFromAnotherDirectory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("LOCALAPPDATA", home)
	t.Setenv("XDG_DATA_HOME", home)
	t.Setenv("JIANMANAGER_INSTALL_ROOT", "")
	t.Setenv("JIANMANAGER_DATA_DIR", "")
	t.Chdir(t.TempDir())
	req := installTestRequest(t)
	require.NoError(t, runJmctlInstall([]string{"worker", "--dir", req.Destination, "--source", req.Source, "--name", "lobby"}))
	t.Chdir(t.TempDir())
	defaultRoot, err := defaultInstallRoot()
	require.NoError(t, err)
	require.NoDirExists(t, defaultRoot)
	for range 3 {
		candidate, err := selectJmctlCandidate(discoverJmctlDeployments(jmctlCandidateRoots()), req.Destination)
		require.NoError(t, err)
		require.True(t, candidate.CanManage())
		require.Equal(t, deploymentID(req.Destination), candidate.Deployment)
		dir, err := (emergencySelection{}).serversDir()
		require.NoError(t, err)
		require.Equal(t, filepath.Join(req.Destination, "workers", "lobby", "data", "var", "servers"), dir)
	}
}

func TestDiscoveryIndexOnlyPublishedAfterImport(t *testing.T) {
	home := t.TempDir()
	t.Setenv("LOCALAPPDATA", home)
	t.Setenv("XDG_DATA_HOME", home)
	root, req := legacyFixture(t, InstallCP)
	plan, err := planLegacyImport(root, req.Destination, req.Source, false)
	require.NoError(t, err)
	require.Empty(t, indexedDeploymentRoots())
	entries, err := os.ReadDir(home)
	require.NoError(t, err)
	require.Empty(t, entries)
	require.NoError(t, plan.execute())
	require.Equal(t, []string{req.Destination}, indexedDeploymentRoots())
}

func TestDiscoveryIndexScopeAndStaleEntries(t *testing.T) {
	home := t.TempDir()
	t.Setenv("LOCALAPPDATA", home)
	t.Setenv("XDG_DATA_HOME", home)
	t.Setenv("JIANMANAGER_INSTALL_ROOT", "")
	t.Setenv("JIANMANAGER_DATA_DIR", "")
	t.Chdir(t.TempDir())
	install := func(scope string) string {
		t.Helper()
		req := installTestRequest(t)
		req.Options.Scope = scope
		_, err := InstallFromSource(req)
		require.NoError(t, err)
		require.NoError(t, writeDeploymentIndex(req.Destination))
		require.NoError(t, writeDeploymentIndex(req.Destination))
		return req.Destination
	}
	first := install("system")
	otherScope := "system"
	if runtime.GOOS == "linux" {
		otherScope = "user"
	}
	second := install(otherScope)
	require.ElementsMatch(t, []string{first, second}, indexedDeploymentRoots())
	_, err := (emergencySelection{}).serversDir()
	require.ErrorContains(t, err, "多个部署")
	dir, err := deploymentIndexDir("system")
	require.NoError(t, err)
	file := filepath.Join(dir, (deploymentIndexEntry{Root: first}).filename())
	before := readInstalledFile(t, file)
	var record deploymentIndexEntry
	require.NoError(t, json.Unmarshal(before, &record))
	require.Equal(t, "system", record.Scope)
	require.Equal(t, deploymentIndexOwner(), record.Owner)
	require.NoError(t, os.Remove(jmctlManifestPath(first)))
	// 旧测试目录即使仍残留配置也不再据索引自动发现。只读操作不清理索引。
	require.Equal(t, []string{second}, indexedDeploymentRoots())
	require.Equal(t, before, readInstalledFile(t, file))
	servers, err := (emergencySelection{}).serversDir()
	require.NoError(t, err)
	require.Equal(t, filepath.Join(second, "workers", "lobby", "data", "var", "servers"), servers)
}

func TestDiscoveryRejectsMismatchedIndexAndRevalidatesManifest(t *testing.T) {
	home := t.TempDir()
	t.Setenv("LOCALAPPDATA", home)
	t.Setenv("XDG_DATA_HOME", home)
	req := installTestRequest(t)
	req.Options.Scope = "system"
	_, err := InstallFromSource(req)
	require.NoError(t, err)
	root := req.Destination
	require.NoError(t, writeDeploymentIndex(root))
	dir, err := deploymentIndexDir("system")
	require.NoError(t, err)
	file := filepath.Join(dir, (deploymentIndexEntry{Root: root}).filename())
	original := readInstalledFile(t, file)
	for _, mutate := range []func(*deploymentIndexEntry){
		func(e *deploymentIndexEntry) { e.Owner = "other-account" },
		func(e *deploymentIndexEntry) { e.ID = "other-deployment" },
		func(e *deploymentIndexEntry) { e.Scope = "user" },
		func(e *deploymentIndexEntry) { e.Root = t.TempDir() },
	} {
		var e deploymentIndexEntry
		require.NoError(t, json.Unmarshal(original, &e))
		mutate(&e)
		data, err := json.Marshal(e)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(file, data, 0600))
		require.Empty(t, indexedDeploymentRoots())
	}
	require.NoError(t, os.WriteFile(file, original, 0600))
	require.Equal(t, []string{root}, indexedDeploymentRoots())
	m, err := loadJmctlManifest(root)
	require.NoError(t, err)
	m.DeploymentID = "replacement"
	require.NoError(t, writeJmctlManifest(root, m))
	require.Empty(t, indexedDeploymentRoots())
	require.Equal(t, original, readInstalledFile(t, file))
}
