package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/version"
)

func offlineFixture(t *testing.T, extra string) string {
	t.Helper()
	m := releaseFixture(false, version.Version)
	prefix := "jmctl-full-" + m.OS + "-" + m.Arch + "/"
	var data bytes.Buffer
	z := zip.NewWriter(&data)
	w, err := z.Create(prefix + "manifest.json")
	require.NoError(t, err)
	require.NoError(t, json.NewEncoder(w).Encode(m))
	for _, entry := range m.Artifacts {
		w, err = z.Create(prefix + entry.File)
		require.NoError(t, err)
		_, err = w.Write([]byte(entry.Role))
		require.NoError(t, err)
	}
	if extra != "" {
		_, err = z.Create(prefix + extra)
		require.NoError(t, err)
	}
	require.NoError(t, z.Close())
	return data.String()
}

func TestPrepareEmbeddedSource(t *testing.T) {
	dir, cleanup, err := prepareEmbeddedSource(InstallCP)
	require.NoError(t, err)
	require.Empty(t, dir)
	cleanup()

	old := embeddedSource
	t.Cleanup(func() { embeddedSource = old })
	payload := offlineFixture(t, "")
	embeddedSource = &payload
	dir, cleanup, err = prepareEmbeddedSource(InstallWorker)
	require.NoError(t, err)
	defer cleanup()
	require.NoFileExists(t, filepath.Join(dir, installBinaryName("control-plane")))
	require.FileExists(t, filepath.Join(dir, installBinaryName("worker")))
	require.FileExists(t, filepath.Join(dir, installBinaryName("jmctl")))
	_, err = PlanLocalInstall(InstallRequest{Source: dir, SourceType: "offline", Destination: filepath.Join(t.TempDir(), "root"), Mode: InstallWorker, WorkerName: "default"})
	require.NoError(t, err)
	cleanup()
	require.NoDirExists(t, dir)
}

func TestBrokenEmbeddedSourceCannotSwitchToOnline(t *testing.T) {
	old := embeddedSource
	t.Cleanup(func() { embeddedSource = old })
	for _, data := range []string{"", "bad zip", offlineFixture(t, "../escape"), offlineFixture(t, "manifest.json")} {
		embeddedSource = &data
		require.True(t, hasEmbeddedSource())
		_, _, err := prepareEmbeddedSource(InstallAll)
		require.Error(t, err)
		_, err = InstallFromRelease(t.Context(), OnlineInstallRequest{})
		require.ErrorContains(t, err, "离线包")
	}
}
