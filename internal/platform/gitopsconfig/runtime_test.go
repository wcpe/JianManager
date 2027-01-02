package gitopsconfig

import (
	"github.com/stretchr/testify/require"
	"strings"
	"testing"
)

func TestBackendChange(t *testing.T) {
	for _, equal := range []bool{false, true} {
		const a = "max-players=20\n"
		const b = a + "motd=\n"
		_, ok := BackendChange(a, b, equal)
		require.False(t, ok)
		_, ok = BackendChange(b, a, equal)
		require.False(t, ok)
	}
	const original = "max-players=20\nmotd=Sample\nview-distance=8\n"
	for _, tc := range []struct {
		name, body string
		ok         bool
	}{
		{"both", "# rewritten\nview-distance=8\nmotd=Updated\nmax-players=21\n", true},
		{"announcement", strings.ReplaceAll(original, "Sample", "New text"), true},
		{"players", strings.ReplaceAll(original, "20", "21"), true},
		{"old", original, false},
		{"unknown", strings.ReplaceAll(original, "8", "9"), false},
		{"missing-key", "max-players=30\nmotd=Sample\n", false},
		{"duplicate", original + "max-players=21\n", false},
		{"escaped", strings.ReplaceAll(original, "Sample", "a\\tb"), false},
		{"continuation", strings.ReplaceAll(original, "Sample", "a\\\nb"), false},
		{"oversized", strings.ReplaceAll(original, "20", "4294967316"), false},
		{"malformed", strings.ReplaceAll(original, "20", "20.1"), false},
		{"zero", strings.ReplaceAll(original, "20", "0"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v, ok := BackendChange(original, tc.body, false)
			require.Equal(t, tc.ok, ok)
			if ok {
				require.Len(t, v.Semantic, 64)
				require.Len(t, v.MOTD, 64)
			}
		})
	}
	a, ok := BackendChange(original, "# server\nview-distance=8\nmotd=Sample\nmax-players=20\n", true)
	require.True(t, ok)
	require.Equal(t, int32(20), a.Max)
	require.Equal(t, PlainMOTD("Sample"), a.MOTD)
}
