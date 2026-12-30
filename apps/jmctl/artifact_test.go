package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestLoadArtifactManifestAndVerify(t *testing.T) {
	source := t.TempDir()
	payload := []byte("test jmctl artifact")
	if err := os.WriteFile(filepath.Join(source, "jmctl.exe"), payload, 0o755); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(payload)
	manifest := ArtifactManifest{FormatVersion: 1, Version: "v1", Artifacts: []ArtifactEntry{{Role: "jmctl", Version: "v1", OS: runtime.GOOS, Arch: runtime.GOARCH, File: "jmctl.exe", SHA256: hex.EncodeToString(sum[:]), Size: int64(len(payload))}}}
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "manifest.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}

	loaded, err := LoadArtifactManifest(source)
	if err != nil {
		t.Fatal(err)
	}
	entry, err := loaded.SelectArtifact("jmctl", runtime.GOOS, runtime.GOARCH)
	if err != nil {
		t.Fatal(err)
	}
	path, err := VerifyArtifact(source, entry)
	if err != nil {
		t.Fatal(err)
	}
	if path != filepath.Join(source, "jmctl.exe") {
		t.Fatalf("path=%s", path)
	}
}

func TestLoadArtifactManifestRejectsTraversalAndBadDigest(t *testing.T) {
	source := t.TempDir()
	manifest := ArtifactManifest{FormatVersion: 1, Version: "v1", Artifacts: []ArtifactEntry{{Role: "jmctl", File: "../outside", SHA256: "not-a-digest"}}}
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "manifest.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadArtifactManifest(source); err == nil {
		t.Fatal("expected unsafe manifest rejection")
	}
}

func TestExecuteLocalInstallWritesManagedManifest(t *testing.T) {
	source := t.TempDir()
	files := map[string][]byte{"jmctl.exe": []byte("jmctl"), "control-plane.exe": []byte("cp"), "worker.exe": []byte("worker")}
	entries := make([]ArtifactEntry, 0, len(files))
	for name, payload := range files {
		if err := os.WriteFile(filepath.Join(source, name), payload, 0o755); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(payload)
		role := "jmctl"
		if name == "control-plane.exe" {
			role = "control-plane"
		}
		if name == "worker.exe" {
			role = "worker"
		}
		entries = append(entries, ArtifactEntry{Role: role, Version: "v1", OS: runtime.GOOS, Arch: runtime.GOARCH, File: name, SHA256: hex.EncodeToString(sum[:]), Size: int64(len(payload))})
	}
	data, err := json.Marshal(ArtifactManifest{FormatVersion: 1, Version: "v1", Artifacts: entries})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "manifest.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(t.TempDir(), "jm")
	result, err := InstallFromSource(InstallRequest{Source: source, Destination: root, Mode: InstallAll, WorkerName: "default"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Manifest != filepath.Join(root, "install.json") {
		t.Fatalf("manifest=%s", result.Manifest)
	}
	for _, path := range []string{filepath.Join(root, installBinaryName("jmctl")), filepath.Join(root, "cp", "versions", "v1", installBinaryName("control-plane")), filepath.Join(root, "workers", "default", "versions", "v1", installBinaryName("worker"))} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("missing %s: %v", path, err)
		}
	}
	if _, err := loadJmctlManifest(root); err != nil {
		t.Fatal(err)
	}
	if _, err := InstallFromSource(InstallRequest{Source: source, Destination: root, Mode: InstallAll, WorkerName: "default"}); err != nil {
		t.Fatalf("同版安装应复核原文件后续办: %v", err)
	}
}

func TestInstallRejectsUnsafeNamesAndManifestPaths(t *testing.T) {
	for _, name := range []string{"../outside", "a/b", "lobby.", "nul", "CON", "com1", "lpt9", "prn", "-edge", "end-", "a b"} {
		if validWorkerName(name) {
			t.Errorf("accepted unsafe worker %q", name)
		}
	}
	for _, version := range []string{"../outside", "dir/v1", "a\\b", "v1:stream", "v1.", "nul", "com1.js", ".", ".."} {
		if validInstallVersion(version) {
			t.Errorf("accepted version %q", version)
		}
	}
	if !validInstallVersion("1.2.3-dev+gabcdef") {
		t.Fatal("development release must be accepted")
	}
	source := t.TempDir()
	for _, file := range []string{"a/../b", "./b", "../b", "a\\\\b", "/tmp/b", "C:/b", "manifest.json", "dir/COM1.txt", "a:b"} {
		sum := sha256.Sum256(nil)
		data, err := json.Marshal(ArtifactManifest{FormatVersion: 1, Version: "v1", Artifacts: []ArtifactEntry{{Role: "jmctl", Version: "v1", File: file, SHA256: hex.EncodeToString(sum[:])}}})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(source, "manifest.json"), data, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadArtifactManifest(source); err == nil {
			t.Errorf("accepted %q", file)
		}
	}
}

func TestInstallRejectsSourceAndRootLinks(t *testing.T) {
	source := t.TempDir()
	outside := t.TempDir()
	payload := []byte("tool")
	if err := os.WriteFile(filepath.Join(outside, "binary"), payload, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(source, "link")); err != nil {
		t.Skipf("目录符号链接不可用: %v", err)
	}
	sum := sha256.Sum256(payload)
	if _, err := VerifyArtifact(source, ArtifactEntry{File: "link/binary", SHA256: hex.EncodeToString(sum[:])}); err == nil {
		t.Fatal("accepted linked artifact")
	}
	if err := rejectInstallLinks(filepath.Join(source, "link", "missing", "install.json")); err == nil {
		t.Fatal("accepted linked install root")
	}
}
