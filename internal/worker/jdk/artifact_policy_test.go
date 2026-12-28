package jdk

import (
	"context"
	"net/http"
	"net/http/httptrace"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/platform/httpclient"
	"github.com/wcpe/JianManager/internal/testutil/artifacttest"
)

func TestArtifactPolicyChecksMetadataAndArchive(t *testing.T) {
	m := NewManager(t.TempDir(), nil)
	var hits atomic.Int32
	artifacttest.New(t, m, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte("[{\"download_url\":\"https://127.0.0.1/archive\"}]"))
	}))
	installDir := filepath.Join(t.TempDir(), "jdk")
	_, err := m.InstallWithProgress(t.Context(), "Zulu", 21, "", "x64", installDir, artifacttest.URL, nil)
	require.ErrorIs(t, err, httpclient.ErrBlockedTarget)
	require.Equal(t, int32(1), hits.Load())
	require.NoDirExists(t, installDir)
	p, err := httpclient.NewArtifactPolicy([]string{"jdk.example"})
	require.NoError(t, err)
	m.SetArtifactPolicy(p)
	_, err = m.InstallWithProgress(t.Context(), "Zulu", 21, "", "x64", installDir, artifacttest.URL, nil)
	require.ErrorIs(t, err, httpclient.ErrBlockedTarget)
	require.Equal(t, int32(1), hits.Load())
}

// 在传输层开始取得连接时取消，确认安装任务的上下文覆盖元数据请求。
func TestInstallCancelsMetadataLookup(t *testing.T) {
	for _, tc := range []struct{ vendor, version string }{
		{"Zulu", ""},
		{"Liberica", ""},
		{"Temurin", "21.0.1"},
	} {
		t.Run(tc.vendor, func(t *testing.T) {
			t.Setenv("JIANMANAGER_JDK_FOOJAY_BASE", artifacttest.URL)
			m := NewManager(t.TempDir(), nil)
			artifacttest.New(t, m, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusServiceUnavailable)
			}))
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
				GetConn: func(string) { cancel() },
			})
			dir := filepath.Join(t.TempDir(), "jdk")
			_, err := m.InstallWithProgress(ctx, tc.vendor, 21, tc.version, "x64", dir, artifacttest.URL, nil)
			require.ErrorIs(t, err, context.Canceled)
			require.False(t, isNetworkError(err))
			require.NoDirExists(t, dir)
		})
	}
}

func TestCanceledInstallPreservesExistingDirectory(t *testing.T) {
	m := NewManager(t.TempDir(), nil)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	dir := t.TempDir()
	marker := filepath.Join(dir, "partial")
	require.NoError(t, os.WriteFile(marker, []byte("unfinished"), 0o600))
	_, err := m.InstallWithProgress(ctx, "Temurin", 21, "", "x64", dir, artifacttest.URL, nil)
	require.ErrorIs(t, err, context.Canceled)
	require.FileExists(t, marker)
}
