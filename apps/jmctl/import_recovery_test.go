package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// 让最后一次成功的原子移动保留在磁盘，模拟进程未能继续执行下一步。
func interruptedImport(t *testing.T, at string) (string, InstallRequest) {
	t.Helper()
	root, req := legacyFixture(t, InstallAll)
	p, err := planLegacyImport(root, req.Destination, req.Source, false)
	require.NoError(t, err)
	stop := errors.New("interrupted")
	old := publishLegacyPart
	defer func() { publishLegacyPart = old }()
	publishLegacyPart = func(from, to string, replace bool) error {
		if err := old(from, to, replace); err != nil {
			return err
		}
		if filepath.Base(to) == at {
			return stop
		}
		return nil
	}
	require.ErrorIs(t, p.execute(), stop)
	require.NoFileExists(t, jmctlManifestPath(req.Destination))
	return root, req
}

func TestImportRecoveryPublishesOnlyMissingParts(t *testing.T) {
	for _, at := range []string{legacyMarker, "legacy-backup", "cp", "workers", "services"} {
		t.Run(at, func(t *testing.T) {
			root, req := interruptedImport(t, at)
			_, err := planLegacyImport(root, req.Destination+"-other", req.Source, false)
			require.Error(t, err)
			_, err = planLegacyImport(root, req.Destination, req.Source, true)
			require.Error(t, err)
			p, err := planLegacyImport(root, req.Destination, req.Source, false)
			require.NoError(t, err)
			require.NoFileExists(t, jmctlManifestPath(req.Destination))
			require.NoError(t, p.execute())
			m, err := loadJmctlManifest(req.Destination)
			require.NoError(t, err)
			require.Equal(t, root, m.ImportedFrom)
			require.Equal(t, "complete", m.LastOperation.Phase)
			require.Equal(t, "db", string(readInstalledFile(t, filepath.Join(req.Destination, "cp", "data", "jianmanager.db"))))
			require.FileExists(t, filepath.Join(req.Destination, "workers", "lobby", "data", "etc", "node-identity.json"))
			for _, c := range m.Components[1:] {
				require.FileExists(t, filepath.Join(req.Destination, "services", c.ServiceName+".json"))
			}
			_, err = planLegacyImport(root, req.Destination, req.Source, false)
			require.Error(t, err)
		})
	}
}

func TestImportRecoveryRejectsUnownedOrChangedFiles(t *testing.T) {
	for _, tc := range []struct {
		name, path string
		source     bool
	}{
		{"original data", "cp/db/legacy.db", true},
		{"marker", "worker/" + legacyMarker, true},
		{"published data", "cp/data/jianmanager.db", false},
		{"unexpected destination", "other/file", false},
		{"duplicate destination", "workers/lobby/new", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, req := interruptedImport(t, "cp")
			base := req.Destination
			if tc.source {
				base = root
			}
			legacyWrite(t, base, tc.path, "foreign")
			err := runImport([]string{"--dir", root, "--destination", req.Destination, "--source", req.Source, "--yes"})
			require.Error(t, err)
			require.Equal(t, "foreign", string(readInstalledFile(t, filepath.Join(base, tc.path))))
			require.NoFileExists(t, jmctlManifestPath(req.Destination))
		})
	}
}

func TestImportRecoveryRefusesUnownedDestination(t *testing.T) {
	root, req := legacyFixture(t, InstallCP)
	legacyWrite(t, req.Destination, "other", "foreign")
	legacyWrite(t, root, legacyMarker, req.Destination+"\n"+deploymentID(req.Destination)+"\n")
	_, err := planLegacyImport(root, req.Destination, req.Source, false)
	require.Error(t, err)
	require.NoFileExists(t, jmctlManifestPath(req.Destination))
	_, err = os.Stat(filepath.Join(req.Destination, "other"))
	require.NoError(t, err)
}

func TestImportRecoveryPartialMarker(t *testing.T) {
	for _, cut := range []string{"empty", "partial", "complete", "foreign"} {
		t.Run(cut, func(t *testing.T) {
			root, req := interruptedImport(t, legacyMarker)
			r, err := readPendingImport(root, req.Destination, false)
			require.NoError(t, err)
			require.NotNil(t, r)
			temp := r.partialMarker(filepath.Join(root, "worker"))
			data := r.marker()
			switch cut {
			case "empty":
				data = ""
			case "partial":
				data = data[:len(data)/2]
			case "foreign":
				data = "other operation"
			}
			require.NoError(t, os.WriteFile(temp, []byte(data), 0600))
			p, err := planLegacyImport(root, req.Destination, req.Source, false)
			if cut == "foreign" {
				require.Error(t, err)
				require.Equal(t, data, string(readInstalledFile(t, temp)))
				return
			}
			require.NoError(t, err)
			require.NoError(t, p.execute())
			require.NoFileExists(t, temp)
			require.Equal(t, r.marker(), string(readInstalledFile(t, filepath.Join(root, "worker", legacyMarker))))
		})
	}
}

func TestImportRecoveryDuringStaging(t *testing.T) {
	root, req := legacyFixture(t, InstallCP)
	p, err := planLegacyImport(root, req.Destination, req.Source, false)
	require.NoError(t, err)
	install, err := PlanLocalInstall(p.request)
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(req.Destination, 0700))
	private := filepath.Join(req.Destination, importPendingDir)
	require.NoError(t, p.beginImport(private, install))
	legacyWrite(t, private, "ready/cp/unfinished", "preserve")
	retry, err := planLegacyImport(root, req.Destination, req.Source, false)
	require.NoError(t, err)
	require.NoError(t, retry.execute())
	require.FileExists(t, jmctlManifestPath(req.Destination))
	require.NoFileExists(t, filepath.Join(req.Destination, "cp", "unfinished"))
	files, err := filepath.Glob(filepath.Join(req.Destination, ".jmctl-import-unfinished-*", "unfinished-*", "cp", "unfinished"))
	require.NoError(t, err)
	require.Len(t, files, 1)
	require.Equal(t, "preserve", string(readInstalledFile(t, files[0])))
}

func TestImportRecoveryBeforeInitialJournal(t *testing.T) {
	root, req := legacyFixture(t, InstallCP)
	private := filepath.Join(req.Destination, importPendingDir)
	require.NoError(t, os.MkdirAll(req.Destination, 0700))
	require.NoError(t, makeInstallPrivateDir(private))
	legacyWrite(t, private, ".jmctl-state-123", "unfinished")
	p, err := planLegacyImport(root, req.Destination, req.Source, false)
	require.NoError(t, err)
	require.NoError(t, p.execute())
	require.FileExists(t, jmctlManifestPath(req.Destination))
	orphans, err := filepath.Glob(filepath.Join(req.Destination, ".jmctl-import-unfinished-*", ".jmctl-state-123"))
	require.NoError(t, err)
	require.Len(t, orphans, 1)
}

func TestImportPanelRejectsDSNDelimiters(t *testing.T) {
	root, req := legacyFixture(t, InstallCP)
	for _, d := range []string{"#panel", "?mode=ro"} {
		_, err := planLegacyImport(root, req.Destination+d, req.Source, false)
		require.Error(t, err)
	}
}
