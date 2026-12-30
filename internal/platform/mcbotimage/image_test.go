package mcbotimage

import (
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMcbotBuildIdentity(t *testing.T) {
	valid := debug.BuildInfo{
		Path:     "github.com/wcpe/mcbot/cmd/mcbot",
		Main:     debug.Module{Path: "github.com/wcpe/mcbot"},
		Settings: []debug.BuildSetting{{Key: "GOOS", Value: runtime.GOOS}, {Key: "GOARCH", Value: runtime.GOARCH}},
	}
	require.NoError(t, validateBuild(&valid))
	other := valid
	other.Main.Path = "example.org/other"
	require.ErrorContains(t, validateBuild(&other), "mcbot")
	other = valid
	other.Path = "github.com/wcpe/mcbot/cmd/other"
	require.ErrorContains(t, validateBuild(&other), "mcbot")
	for i := range valid.Settings {
		old := valid.Settings[i].Value
		valid.Settings[i].Value = "other"
		require.ErrorIs(t, validateBuild(&valid), ErrPlatform)
		valid.Settings[i].Value = old
	}
	valid.Settings = nil
	require.ErrorIs(t, validateBuild(&valid), ErrPlatform)
}

func TestRejectInvalidImage(t *testing.T) {
	name := "mcbot"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	path := filepath.Join(t.TempDir(), name)
	require.Error(t, Validate(path))
	require.NoError(t, os.WriteFile(path, nil, 0700))
	require.Error(t, Validate(path))
	require.NoError(t, os.WriteFile(path, []byte("invalid"), 0700))
	_, err := Digest(path)
	require.Error(t, err)
	other, err := os.Executable()
	require.NoError(t, err)
	require.Error(t, Validate(other))
	if runtime.GOOS != "windows" {
		link := path + "-link"
		require.NoError(t, os.Symlink(other, link))
		require.Error(t, Validate(link))
	}
}
