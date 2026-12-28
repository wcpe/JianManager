package jdk

import (
	"net/http"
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
