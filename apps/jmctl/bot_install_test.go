package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	worker "github.com/wcpe/JianManager/internal/worker"
)

func TestMcbotInstallRejectsInvalidImagesBeforePublish(t *testing.T) {
	for _, name := range []string{"text", "another-go-program"} {
		t.Run(name, func(t *testing.T) {
			req := installTestRequest(t)
			req.Options.MCBot = filepath.Join(req.Source, installBinaryName("mcbot"))
			if name == "text" {
				require.NoError(t, os.WriteFile(req.Options.MCBot, []byte("not a binary"), 0700))
			} else {
				path, err := os.Executable()
				require.NoError(t, err)
				req.Options.MCBot = path
			}
			_, err := InstallFromSource(req)
			require.ErrorContains(t, err, "mcbot")
			require.NoFileExists(t, jmctlManifestPath(req.Destination))
		})
	}
}

func TestMcbotImportRejectsInvalidImageInPreview(t *testing.T) {
	root, req := legacyFixture(t, InstallWorker)
	require.NoError(t, os.WriteFile(legacyBotPath(t, root), []byte("original bot"), 0700))
	_, err := planLegacyImport(root, req.Destination, req.Source, false)
	require.ErrorContains(t, err, "mcbot")
	require.NoDirExists(t, req.Destination)
	require.NoFileExists(t, filepath.Join(root, legacyMarker))
}

func legacyBotPath(t *testing.T, root string) string {
	t.Helper()
	name := installBinaryName("mcbot")
	path := filepath.Join(root, "worker.yml")
	config := string(readInstalledFile(t, path)) + "bot_worker:\n  binary: bin/" + name + "\n"
	legacyWrite(t, root, "worker.yml", config)
	require.NoError(t, os.MkdirAll(filepath.Join(root, "bin"), 0700))
	return filepath.Join(root, "bin", name)
}

// 生产编译的 mcbot 用于验证两个入口都会保留原程序、受管路径及可执行权限。
func TestMcbotRealImageInstallImport(t *testing.T) {
	src := os.Getenv("JM_TEST_MCBOT_BINARY")
	if src == "" {
		t.Skip("未指定本地 mcbot")
	}
	expected, _, err := sha256File(src)
	require.NoError(t, err)
	verify := func(root string) {
		dir := filepath.Join(root, "workers", "lobby")
		w, err := worker.Load(filepath.Join(dir, "worker.yml"))
		require.NoError(t, err)
		require.Equal(t, filepath.Join(dir, "bin", installBinaryName("mcbot")), w.BotWorker.Binary)
		require.NoError(t, verifyExistingBinary(w.BotWorker.Binary, expected))
		status, err := inspectJmctlBotConfig(filepath.Join(dir, "worker.yml"), expected)
		require.NoError(t, err)
		require.Equal(t, jmctlBotUnknown, status.State)
	}
	req := installTestRequest(t)
	req.Options.MCBot = src
	_, err = InstallFromSource(req)
	require.NoError(t, err)
	verify(req.Destination)
	root, req := legacyFixture(t, InstallWorker)
	require.NoError(t, copyLegacyFile(src, legacyBotPath(t, root), nil))
	p, err := planLegacyImport(root, req.Destination, req.Source, false)
	require.NoError(t, err)
	require.NoError(t, p.execute())
	verify(req.Destination)
}
