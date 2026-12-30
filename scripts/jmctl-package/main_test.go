package main

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestManifestMatchesPublishedFiles(t *testing.T) {
	dist := t.TempDir()
	for _, suffix := range []string{"linux-amd64", "windows-amd64.exe"} {
		for _, role := range []string{"jmctl", "control-plane", "worker"} {
			name := role + "-" + suffix
			require.NoError(t, os.WriteFile(filepath.Join(dist, name), []byte(name), 0o644))
		}
	}
	require.NoError(t, generate(dist, "1.2.3", "manifest", "amd64"))
	data, err := os.ReadFile(filepath.Join(dist, "manifest.json"))
	require.NoError(t, err)
	var public manifest
	require.NoError(t, json.Unmarshal(data, &public))
	require.Equal(t, 1, public.FormatVersion)
	require.Equal(t, "1.2.3", public.Version)
	require.Empty(t, public.OS)
	require.Len(t, public.Artifacts, 6)
	for _, entry := range public.Artifacts {
		require.Equal(t, public.Version, entry.Version)
		require.Equal(t, int64(len(entry.File)), entry.Size)
		require.Equal(t, fmt.Sprintf("%x", sha256.Sum256([]byte(entry.File))), entry.SHA256)
	}
	for _, platform := range []string{"linux", "windows"} {
		t.Run(platform, func(t *testing.T) {
			local := manifest{Version: public.Version, FormatVersion: 1, OS: platform, Arch: "amd64"}
			ext := ""
			if platform == "windows" {
				ext = ".exe"
			}
			for _, entry := range public.Artifacts {
				if entry.OS == platform {
					entry.File = entry.Role + ext
					local.Artifacts = append(local.Artifacts, entry)
				}
			}
			require.Len(t, local.Artifacts, 3)
			verifyArchive(t, dist, local, ext)
		})
	}
}

func verifyArchive(t *testing.T, dist string, local manifest, ext string) {
	t.Helper()
	files := map[string]string{}
	prefix := "jmctl-full-" + local.OS + "-amd64/"
	read := func(name string, r io.Reader, mode os.FileMode) {
		require.True(t, strings.HasPrefix(name, prefix))
		short := strings.TrimPrefix(name, prefix)
		data, err := io.ReadAll(r)
		require.NoError(t, err)
		if !strings.Contains(short, ".") {
			require.Equal(t, os.FileMode(0o755), mode.Perm())
		}
		files[short] = string(data)
	}
	if local.OS == "windows" {
		dst := filepath.Join(t.TempDir(), "package.zip")
		require.NoError(t, writeArchive(dst, dist, local, ext))
		z, err := zip.OpenReader(dst)
		require.NoError(t, err)
		defer z.Close()
		for _, entry := range z.File {
			r, err := entry.Open()
			require.NoError(t, err)
			read(entry.Name, r, entry.Mode())
			require.NoError(t, r.Close())
		}
	} else {
		dst := filepath.Join(t.TempDir(), "package.tar.gz")
		require.NoError(t, writeArchive(dst, dist, local, ext))
		f, err := os.Open(dst)
		require.NoError(t, err)
		defer f.Close()
		gz, err := gzip.NewReader(f)
		require.NoError(t, err)
		defer gz.Close()
		r := tar.NewReader(gz)
		for {
			hdr, err := r.Next()
			if err == io.EOF {
				break
			}
			require.NoError(t, err)
			read(hdr.Name, r, hdr.FileInfo().Mode())
		}
	}
	require.Len(t, files, 6)
	var actual manifest
	require.NoError(t, json.Unmarshal([]byte(files["manifest.json"]), &actual))
	require.Equal(t, local, actual)
	for _, entry := range local.Artifacts {
		require.Equal(t, entry.Role+"-"+local.OS+"-amd64"+ext, files[entry.File])
		require.Contains(t, files["checksums.txt"], entry.SHA256+"  "+entry.File+"\n")
	}
	require.Contains(t, files["checksums.txt"], fmt.Sprintf("%x  manifest.json\n", sha256.Sum256([]byte(files["manifest.json"]))))
}

func TestIncompleteReleaseIsRejected(t *testing.T) {
	dist := t.TempDir()
	require.Error(t, generate(dist, "1.2.3", "manifest", "amd64"))
	require.Error(t, generate(dist, "1.2.3", "all", "amd64/../../other"))
	require.Error(t, generate(dist, "1.2.3", "other", "amd64"))
	require.NoFileExists(t, filepath.Join(dist, "manifest.json"))
}

// 用独立模块验证 -overlay 的相对路径、空格和构建标签，无需在单测中构建整个产品。
func TestGenerateFullBinary(t *testing.T) {
	if runtime.GOARCH != "amd64" || (runtime.GOOS != "windows" && runtime.GOOS != "linux") {
		t.Skip("只发行 windows/amd64 和 linux/amd64")
	}
	t.Chdir(t.TempDir())
	t.Setenv("GOWORK", "off")
	require.NoError(t, os.WriteFile("go.mod", []byte("module example.org/fixture\ngo 1.26.2\n"), 0o644))
	require.NoError(t, os.MkdirAll("apps/jmctl", 0o755))
	require.NoError(t, os.WriteFile("apps/jmctl/main.go", []byte(`//go:build jmctl_full

package main
import (
    _ "embed"
    "fmt"
)
//go:embed offline.zip
var bundle string
func main() { fmt.Print(bundle[:2]) }
`), 0o644))
	const dist = "release files"
	require.NoError(t, os.Mkdir(dist, 0o755))
	target := runtime.GOOS + "-amd64"
	if runtime.GOOS == "windows" {
		target += ".exe"
	}
	for _, role := range []string{"jmctl", "worker", "control-plane"} {
		require.NoError(t, os.WriteFile(filepath.Join(dist, role+"-"+target), []byte(role), 0o644))
	}
	require.NoError(t, generate(dist, "1.2.3", runtime.GOOS, "amd64"))
	output, err := exec.Command(filepath.Join(dist, "jmctl-full-"+target)).Output()
	require.NoError(t, err)
	require.Equal(t, "PK", string(output))
	require.NoFileExists(t, "apps/jmctl/offline.zip")
}
