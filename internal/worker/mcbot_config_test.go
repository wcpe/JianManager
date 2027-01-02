package config

import (
	"github.com/stretchr/testify/require"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMcbotApprovedDigestIsOptIn(t *testing.T) {
	p := filepath.Join(t.TempDir(), "worker.yml")
	cfg, err := Load(p)
	require.NoError(t, err)
	require.Empty(t, cfg.BotWorker.ApprovedSHA256)
	known := strings.Repeat("a", 64)
	require.NoError(t, os.WriteFile(p, []byte("bot_worker:\n  approved_sha256: "+known+"\n"), 0600))
	cfg, err = Load(p)
	require.NoError(t, err)
	require.Equal(t, known, cfg.BotWorker.Normalize().ApprovedSHA256)
}
