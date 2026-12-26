package runtimescan

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func mkdir(t *testing.T, path string) string {
	t.Helper()
	require.NoError(t, os.MkdirAll(path, 0o755))
	return path
}

func fakeJDKDetect(dir string) (Candidate, bool) {
	if !strings.Contains(filepath.Base(dir), "jdk-ok") {
		return Candidate{}, false
	}
	return Candidate{Type: TypeJDK, Vendor: "Temurin", Version: "21.0.4+9", Major: 21, Arch: "x64", Path: dir}, true
}

func TestScanJDKCandidatesFromGlobs(t *testing.T) {
	tmp := t.TempDir()
	ok := mkdir(t, filepath.Join(tmp, "jvm", "jdk-ok"))
	mkdir(t, filepath.Join(tmp, "jvm", "not-a-jdk"))
	scanner := &Scanner{jdkGlobs: []string{filepath.Join(tmp, "jvm", "*")}, detectJDK: fakeJDKDetect}
	got := scanner.Scan([]string{TypeJDK})
	require.Len(t, got, 1)
	require.Equal(t, ok, got[0].Path)
	require.Equal(t, 21, got[0].Major)
}

func TestScanUnknownTypeReturnsEmpty(t *testing.T) {
	scanner := &Scanner{jdkGlobs: []string{filepath.Join(t.TempDir(), "missing", "*")}, detectJDK: fakeJDKDetect}
	require.Empty(t, scanner.Scan([]string{"python"}))
}

func TestScanManagedRootMarksAlreadyRegistered(t *testing.T) {
	tmp := t.TempDir()
	managedRoot := filepath.Join(tmp, "opt", "jdks")
	inside := mkdir(t, filepath.Join(managedRoot, "jdk-ok"))
	outside := mkdir(t, filepath.Join(tmp, "external", "jdk-ok"))
	scanner := &Scanner{
		jdkGlobs:     []string{filepath.Join(managedRoot, "*"), filepath.Join(tmp, "external", "*")},
		managedRoots: []string{managedRoot},
		detectJDK:    fakeJDKDetect,
	}
	got := scanner.Scan([]string{TypeJDK})
	byPath := map[string]Candidate{}
	for _, candidate := range got {
		byPath[candidate.Path] = candidate
	}
	require.True(t, byPath[inside].AlreadyRegistered)
	require.False(t, byPath[outside].AlreadyRegistered)
}
