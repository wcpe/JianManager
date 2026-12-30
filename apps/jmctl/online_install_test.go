package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func releaseFixture(online bool, version string) ArtifactManifest {
	goos, arch := targetOSArch()
	m := ArtifactManifest{FormatVersion: 1, Version: version}
	if !online {
		m.OS, m.Arch = goos, arch
	}
	for _, role := range []string{"jmctl", "control-plane", "worker"} {
		name := role
		if online {
			name += "-" + goos + "-" + arch
		}
		m.Artifacts = append(m.Artifacts, ArtifactEntry{
			Role: role, Version: version, OS: goos, Arch: arch, File: installBinaryName(name),
			SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(role))), Size: int64(len(role)),
		})
	}
	return m
}

func TestInstallFromReleaseDownloadsAndVerifiesSelectedArtifacts(t *testing.T) {
	for _, mode := range []InstallMode{InstallAll, InstallWorker, InstallCP} {
		t.Run(string(mode), func(t *testing.T) {
			manifest := releaseFixture(true, "1.2.3")
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/manifest.json" {
					_ = json.NewEncoder(w).Encode(manifest)
					return
				}
				for _, entry := range manifest.Artifacts {
					if (mode == InstallCP && entry.Role == "worker") || (mode == InstallWorker && entry.Role == "control-plane") {
						continue
					}
					if r.URL.Path == "/"+entry.File {
						_, _ = w.Write([]byte(entry.Role))
						return
					}
				}
				http.NotFound(w, r)
			}))
			defer server.Close()
			root := filepath.Join(t.TempDir(), "jm")
			result, err := InstallFromRelease(context.Background(), OnlineInstallRequest{
				BaseURL: server.URL, Version: "v1.2.3", Destination: root, Mode: mode, WorkerName: "default", Client: server.Client(),
			})
			require.NoError(t, err)
			require.Equal(t, "1.2.3", result.Version)
			require.FileExists(t, filepath.Join(root, installBinaryName("jmctl")))
			if mode != InstallWorker {
				require.FileExists(t, filepath.Join(root, "cp", "versions", "1.2.3", installBinaryName("control-plane")))
			}
			if mode != InstallCP {
				require.FileExists(t, filepath.Join(root, "workers", "default", "versions", "1.2.3", "bin", installBinaryName("jmctl")))
			}
			installed, err := loadJmctlManifest(root)
			require.NoError(t, err)
			require.Equal(t, "online", installed.LastOperation.SourceType)
		})
	}
}

func TestInstallFromReleaseRejectsBadArtifactsBeforeInstall(t *testing.T) {
	for name, mutate := range map[string]func(*ArtifactManifest){
		"version":  func(m *ArtifactManifest) { *m = releaseFixture(true, "1.2.4") },
		"filename": func(m *ArtifactManifest) { m.Artifacts[0].File = "other" },
		"platform": func(m *ArtifactManifest) { m.Artifacts[0].Arch = "other" },
		"size":     func(m *ArtifactManifest) { m.Artifacts[0].Size-- },
		"digest":   func(m *ArtifactManifest) { m.Artifacts[1].SHA256 = m.Artifacts[0].SHA256 },
	} {
		t.Run(name, func(t *testing.T) {
			m := releaseFixture(true, "1.2.3")
			mutate(&m)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/manifest.json" {
					_ = json.NewEncoder(w).Encode(m)
					return
				}
				for _, entry := range m.Artifacts {
					if r.URL.Path == "/"+entry.File {
						_, _ = w.Write([]byte(entry.Role))
						return
					}
				}
				http.NotFound(w, r)
			}))
			defer server.Close()
			root := filepath.Join(t.TempDir(), "jm")
			_, err := InstallFromRelease(t.Context(), OnlineInstallRequest{BaseURL: server.URL, Version: "1.2.3", Destination: root, Mode: InstallCP})
			require.Error(t, err)
			_, statErr := os.Stat(root)
			require.ErrorIs(t, statErr, os.ErrNotExist)
		})
	}
}

func TestRejectUntrustedReleaseBaseURLs(t *testing.T) {
	for _, raw := range []string{
		"https://example.org", "http://example.org", "https://github.com/other/repo/releases",
		"http://127.0.0.1:1234/dir", "http://u:password@127.0.0.1", "http://localhost:8888/?token=secret",
		"http://127.0.0.1/#abc", "http://127.0.0.1/%2F", "https://github.com:8080/wcpe/JianManager/releases",
	} {
		t.Run(raw, func(t *testing.T) {
			_, err := validateReleaseBaseURL(raw)
			require.Error(t, err)
			require.NotContains(t, err.Error(), "password")
		})
	}
}

func TestResolveReleaseSource(t *testing.T) {
	for _, requested := range []string{"", "1.2.3", "v1.2.3"} {
		base, pinned, err := resolveReleaseSource("", requested, "1.2.3")
		require.NoError(t, err)
		require.Equal(t, "https://github.com/wcpe/JianManager/releases/download/v1.2.3", base.String())
		require.Equal(t, "1.2.3", pinned)
	}
	for _, invalid := range []string{"", "latest", "1.2.3/other", "v2", "1.2.3-dev+gabcdef"} {
		_, _, err := resolveReleaseSource("", invalid, "0.0.0-dev")
		require.Error(t, err)
	}
	_, pinned, err := resolveReleaseSource("http://127.0.0.1:1234", "", "0.0.0-dev")
	require.NoError(t, err)
	require.Empty(t, pinned)
	local, pinned, err := resolveReleaseSource("http://localhost:1234", "", "1.2.3")
	require.NoError(t, err)
	require.Equal(t, "127.0.0.1:1234", local.Host)
	require.Equal(t, "1.2.3", pinned)
	_, _, err = resolveReleaseSource("http://127.0.0.1:1234", "../other", "dev")
	require.Error(t, err)
}

func TestReleaseRedirects(t *testing.T) {
	base, _, err := resolveReleaseSource("", "1.2.3", "dev")
	require.NoError(t, err)
	client, err := releaseClient(base, nil)
	require.NoError(t, err)
	defer client.CloseIdleConnections()
	via := []*http.Request{{URL: base}}
	for _, target := range []string{
		"http://release-assets.githubusercontent.com/path", "https://github.com/other/repo",
		"https://objects.githubusercontent.com.example.org", "https://user@objects.githubusercontent.com",
		"https://objects.githubusercontent.com:9999", "https://127.0.0.1",
	} {
		u, err := url.Parse(target)
		require.NoError(t, err)
		require.Error(t, client.CheckRedirect(&http.Request{URL: u}, via))
	}
	u, err := url.Parse("https://release-assets.githubusercontent.com/path?signature=temporary")
	require.NoError(t, err)
	require.NoError(t, client.CheckRedirect(&http.Request{URL: u}, via))

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/alternate?signature=temporary", http.StatusFound)
	}))
	defer server.Close()
	_, err = InstallFromRelease(t.Context(), OnlineInstallRequest{BaseURL: server.URL, Destination: t.TempDir(), Client: server.Client()})
	require.Error(t, err)
	require.NotContains(t, err.Error(), "temporary")
}
