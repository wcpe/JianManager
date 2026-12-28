package logcapture

import (
	"log/slog"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDerivedLoggersKeepScopesIndependent(t *testing.T) {
	h := New(slog.LevelInfo)
	root := slog.New(h).With("id", 3)
	child := root.WithGroup("node").With("ready", true)
	root.Debug("ignored")
	child.Warn("status", "attempt", 2)
	snapshot := h.Records()
	root.Info("root", "ok", false)
	require.Len(t, snapshot, 1)
	require.Equal(t, map[string]any{"id": int64(3), "node": map[string]any{"ready": true, "attempt": int64(2)}}, Attrs(snapshot[0]))
	require.Equal(t, map[string]any{"id": int64(3), "ok": false}, Attrs(h.Records()[1]))
}
