package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestInspectJmctlBotConfigStates(t *testing.T) {
	dir := t.TempDir()
	config := filepath.Join(dir, "worker.yml")
	status, err := inspectJmctlBotConfig(config, "")
	require.NoError(t, err)
	require.Equal(t, jmctlBotMissing, status.State)
	content := "bot_worker:\n  binary: ./mcbot" + func() string {
		if runtime.GOOS == "windows" {
			return ".exe"
		}
		return ""
	}() + "\n"
	require.NoError(t, os.WriteFile(config, []byte(content), 0o600))
	status, err = inspectJmctlBotConfig(config, "")
	require.NoError(t, err)
	require.Equal(t, jmctlBotMissing, status.State)
}

func TestInspectJmctlBotConfigReadyAndDigestMismatch(t *testing.T) {
	dir := t.TempDir()
	name := "mcbot"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	binary := filepath.Join(dir, name)
	data := []byte("test mcbot binary")
	require.NoError(t, os.WriteFile(binary, data, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "worker.yml"), []byte("bot_worker:\n  binary: "+name+"\n"), 0o600))
	digest := sha256.Sum256(data)
	expected := hex.EncodeToString(digest[:])
	status, err := inspectJmctlBotConfig(filepath.Join(dir, "worker.yml"), expected)
	require.NoError(t, err)
	require.Equal(t, jmctlBotReady, status.State)
	status, err = inspectJmctlBotConfig(filepath.Join(dir, "worker.yml"), strings.Repeat("0", 64))
	require.NoError(t, err)
	require.Equal(t, jmctlBotDigestMismatch, status.State)
}
