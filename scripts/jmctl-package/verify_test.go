package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/platform/logasset"
)

func TestSelectNewestBuildUsesTimestamp(t *testing.T) {
	root := t.TempDir()
	for _, d := range []string{"0.26.0-dev+gffee.pack20261211121212", "0.26.0-dev+ga123.pack20261212121212", ".build-interrupted", "unrelated"} {
		require.NoError(t, os.Mkdir(filepath.Join(root, d), 0700))
	}
	got, e := latestPack(root)
	require.NoError(t, e)
	require.Equal(t, "0.26.0-dev+ga123.pack20261212121212", filepath.Base(got))
}
func TestArchiveRejectsComponentAndLogChanges(t *testing.T) {
	for _, platform := range []string{"linux", "windows"} {
		t.Run(platform, func(t *testing.T) {
			d := t.TempDir()
			ext := executableSuffix(platform)
			m := manifest{FormatVersion: 1, Version: "1.2.3", OS: platform, Arch: "amd64"}
			for _, role := range []string{"jmctl", "control-plane", "worker"} {
				raw := []byte(role)
				require.NoError(t, os.WriteFile(filepath.Join(d, role+"-"+platform+"-amd64"+ext), raw, 0600))
				m.Artifacts = append(m.Artifacts, artifact{Role: role, Version: m.Version, OS: platform, Arch: m.Arch, File: role + ext, SHA256: byteDigest(raw), Size: int64(len(raw))})
			}
			f := filepath.Join(d, "input.zip")
			require.NoError(t, writeArchive(f, d, m, ext))
			data, e := os.ReadFile(f)
			require.NoError(t, e)
			logs := []byte("\x1f\x8b\x08test")
			if platform == "windows" {
				logs = []byte("PK\x03\x04test")
			}
			pkg, _ := logasset.Approved(platform, m.Arch)
			pkg.PackageSHA256 = fmt.Sprintf("%x", sha256.Sum256(logs))
			r := installer{OS: platform, Arch: m.Arch, Components: append(m.Artifacts, artifact{Role: "victoria-logs", Version: logasset.Tag, File: pkg.FileName, OS: platform, Arch: m.Arch, Size: int64(len(logs)), SHA256: pkg.PackageSHA256})}
			binary := append(append([]byte("application"), data...), logs...)
			require.NoError(t, verifyArchiveContents(binary, m.Version, r, pkg))
			require.Error(t, verifyArchiveContents(data, m.Version, r, pkg))
			require.Error(t, verifyArchiveContents(binary, "different", r, pkg))
			r.Components[0].SHA256 = byteDigest([]byte("incorrect"))
			require.Error(t, verifyArchiveContents(binary, m.Version, r, pkg))
		})
	}
}

func TestVerifyRejectsUntrustedPath(t *testing.T) {
	d := t.TempDir()
	release := portableRelease{Format: 1, Product: "JianManager", Version: "0.1.0-dev+gabc.pack20260101000100", Installers: []installer{{OS: "linux", Arch: "amd64", File: "../test"}}}
	raw, e := json.Marshal(release)
	require.NoError(t, e)
	require.NoError(t, os.WriteFile(filepath.Join(d, "release.json"), raw, 0600))
	require.Error(t, verifyPortable(d, ""))
}

func TestCleanPreservesRuntimeAndPortable(t *testing.T) {
	t.Chdir(t.TempDir())
	keep := []string{"data/keep", "dist/portable/v/keep", "bin/unrelated", "dist/unknown", "other/install.json"}
	remove := []string{"apps/control-plane-web/dist/index.html", "apps/ui-museum/dist/index.html", "dist/worker-linux-amd64", "bin/jmctl.exe"}
	for _, f := range append(keep, remove...) {
		require.NoError(t, os.MkdirAll(filepath.Dir(f), 0700))
		require.NoError(t, os.WriteFile(f, []byte("fixture"), 0600))
	}
	dst, err := collectGenerated(generatedPaths())
	require.NoError(t, err)
	require.NotEmpty(t, dst)
	for _, f := range keep {
		require.FileExists(t, f)
	}
	for _, f := range remove {
		require.NoFileExists(t, f)
		require.FileExists(t, filepath.Join(dst, f))
	}
	require.NoError(t, cleanGenerated())
	require.NoError(t, os.MkdirAll("apps/ui-museum/dist/data", 0700))
	require.Error(t, cleanGenerated())
	require.DirExists(t, "apps/ui-museum/dist/data")
}
