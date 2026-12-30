package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/version"
)

type releaseTransport func(*http.Request) (*http.Response, error)

func (rt releaseTransport) RoundTrip(r *http.Request) (*http.Response, error) { return rt(r) }

func TestLatestReleaseTagRejectsInvalidMetadata(t *testing.T) {
	for _, tc := range []struct {
		body string
		want string
	}{
		{`{"tag_name":"v1.2.3","url":"https://example.org/untrusted"}`, "v1.2.3"},
		{`{"tag_name":"v1.2.3","draft":true}`, ""},
		{`{"tag_name":"v1.2.3","prerelease":true}`, ""},
		{`{"tag_name":"v1.2.3"} {}`, ""},
		{`{"tag_name":"1.2.3"}`, ""},
		{`{"tag_name":"v1.2.3/other"}`, ""},
		{`{"tag_name":"v1.2.3-rc1"}`, ""},
		{`{}`, ""},
		{`{"tag_name":"v1.2.3"}` + strings.Repeat(" ", maxReleaseManifestSize), ""},
	} {
		client := &http.Client{Transport: releaseTransport(func(r *http.Request) (*http.Response, error) {
			require.Equal(t, latestReleaseAPI, r.URL.String())
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
		})}
		tag, err := latestReleaseTag(t.Context(), client)
		require.Equal(t, tc.want, tag)
		if tc.want == "" {
			require.Error(t, err)
		} else {
			require.NoError(t, err)
		}
	}
}

func TestLatestReleaseTagRefusesRedirects(t *testing.T) {
	hits := 0
	client := &http.Client{Transport: releaseTransport(func(r *http.Request) (*http.Response, error) {
		hits++
		headers := make(http.Header)
		headers.Set("Location", "https://api.github.com/another/repo?sig=temporary")
		return &http.Response{StatusCode: http.StatusFound, Header: headers, Body: http.NoBody}, nil
	})}
	_, err := latestReleaseTag(t.Context(), client)
	require.Error(t, err)
	require.NotContains(t, err.Error(), "temporary")
	require.Equal(t, 1, hits)
}

func TestFetchReleaseLocksTagAndSkipsBinaryDownloadsOnCheck(t *testing.T) {
	m := releaseFixture(true, "2.4.6")
	base, pinned, err := resolveReleaseSource("", "v2.4.6", "")
	require.NoError(t, err)
	for _, check := range []bool{true, false} {
		dir := t.TempDir()
		var files []string
		client := &http.Client{Transport: releaseTransport(func(r *http.Request) (*http.Response, error) {
			name, ok := strings.CutPrefix(r.URL.String(), DefaultReleaseBaseURL+"/download/v2.4.6/")
			require.True(t, ok)
			files = append(files, name)
			var data string
			if name == "manifest.json" {
				encoded, err := json.Marshal(m)
				require.NoError(t, err)
				data = string(encoded)
			} else {
				for _, entry := range m.Artifacts {
					if name == entry.File {
						data = entry.Role
					}
				}
			}
			require.NotEmpty(t, data)
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(data))}, nil
		})}
		got, err := fetchRelease(t.Context(), client, base, pinned, dir, InstallWorker, check)
		require.NoError(t, err)
		require.Equal(t, m, got)
		want := []string{"manifest.json"}
		if !check {
			want = append(want, m.Artifacts[0].File, m.Artifacts[2].File)
		}
		require.Equal(t, want, files)
		require.NoFileExists(t, filepath.Join(dir, m.Artifacts[1].File))
	}
}

func prepareLocalRelease(t *testing.T, version string, binaries bool) string {
	t.Helper()
	dir := t.TempDir()
	m := releaseFixture(false, version)
	data, err := json.Marshal(m)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "manifest.json"), data, 0o600))
	if binaries {
		for _, a := range m.Artifacts {
			require.NoError(t, os.WriteFile(filepath.Join(dir, a.File), []byte(a.Role), 0o755))
		}
	}
	return dir
}

func TestPrepareUpgradeSourceLocalPinsVersionAndDigest(t *testing.T) {
	source := prepareLocalRelease(t, "1.2.3", true)
	dir, cleanup, err := prepareUpgradeSource(t.Context(), source, "v1.2.3", InstallAll)
	require.NoError(t, err)
	require.Equal(t, source, dir)
	cleanup()
	require.DirExists(t, source)
	_, _, err = prepareUpgradeSource(t.Context(), source, "1.2.4", InstallAll)
	require.ErrorContains(t, err, "版本不匹配")
	require.NoError(t, os.WriteFile(filepath.Join(source, installBinaryName("worker")), []byte("alter!"), 0o755))
	_, _, err = prepareUpgradeSource(t.Context(), source, "", InstallWorker)
	require.ErrorContains(t, err, "摘要")
	_, cleanup, err = prepareUpgradeSource(t.Context(), source, "", InstallCP)
	require.NoError(t, err)
	cleanup()
	_, _, err = prepareUpgradeSource(t.Context(), "", "latest", InstallAll)
	require.Error(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, _, err = prepareUpgradeSource(ctx, "", "", InstallAll)
	require.ErrorIs(t, err, context.Canceled)
}

func TestUpgradeSourceFullUsesOnlyEmbeddedFiles(t *testing.T) {
	previous := embeddedSource
	t.Cleanup(func() { embeddedSource = previous })
	payload := offlineFixture(t, "")
	embeddedSource = &payload
	_, _, err := prepareUpgradeSource(t.Context(), t.TempDir(), "", InstallCP)
	require.ErrorIs(t, err, errUsage)
	input, err := openUpgradeSource(t.Context(), "", "", InstallCP, true)
	require.NoError(t, err)
	defer input.cleanup()
	require.Equal(t, version.Version, input.manifest.Version)
	require.NoFileExists(t, filepath.Join(input.dir, installBinaryName("control-plane")))
	dir, cleanup, err := prepareUpgradeSource(t.Context(), "", version.Version, InstallCP)
	require.NoError(t, err)
	require.FileExists(t, filepath.Join(dir, installBinaryName("control-plane")))
	require.NoFileExists(t, filepath.Join(dir, installBinaryName("worker")))
	cleanup()
	require.NoDirExists(t, dir)
	payload = "bad zip"
	_, _, err = prepareUpgradeSource(t.Context(), "", "", InstallAll)
	require.ErrorContains(t, err, "zip")
}

func TestCompareReleaseVersions(t *testing.T) {
	for _, tc := range []struct {
		current, target string
		order           int
		known           bool
	}{
		{"1.2.3", "v1.2.3", 0, true},
		{"v1.2.10", "1.2.9", 1, true},
		{"1.2.3", "1.10.0", -1, true},
		{"2.0.0", "1.99.99", 1, true},
		{"0.0.0-dev", "1.0.0", 0, false},
		{"1.2.3", "other", 0, false},
	} {
		order, known := compareReleaseVersions(tc.current, tc.target)
		require.Equal(t, tc.order, order)
		require.Equal(t, tc.known, known)
	}
}

func TestCheckUpdateReportsManagedVersionsWithoutBinaries(t *testing.T) {
	root := t.TempDir()
	_, err := InstallFromSource(InstallRequest{Source: prepareLocalRelease(t, "1.2.3", true), Destination: root, Mode: InstallAll})
	require.NoError(t, err)
	before, err := os.ReadFile(jmctlManifestPath(root))
	require.NoError(t, err)
	source := prepareLocalRelease(t, "1.10.0", false)
	args := []string{"--dir", root, "--source", source}
	require.ErrorIs(t, runCheckUpdate(append(args, "unexpected")), errUsage)
	require.Error(t, runCheckUpdate(append(args, "--version", "1.2.3")))
	require.NoError(t, runCheckUpdate(args))
	out, err := os.CreateTemp(t.TempDir(), "output")
	require.NoError(t, err)
	defer out.Close()
	previous := os.Stdout
	defer func() { os.Stdout = previous }()
	os.Stdout = out
	require.NoError(t, runCheckUpdate(append(args, "--json")))
	os.Stdout = previous
	_, err = out.Seek(0, io.SeekStart)
	require.NoError(t, err)
	var result checkUpdateResult
	require.NoError(t, json.NewDecoder(out).Decode(&result))
	require.Equal(t, "check-update", result.Operation)
	require.Equal(t, "local", result.SourceType)
	require.Equal(t, source, result.Source)
	require.Equal(t, "1.2.3", result.CurrentVersion)
	require.Equal(t, "1.10.0", result.TargetVersion)
	require.True(t, result.UpdateAvailable)
	require.Len(t, result.Components, 3)
	after, err := os.ReadFile(jmctlManifestPath(root))
	require.NoError(t, err)
	require.Equal(t, before, after)
}
