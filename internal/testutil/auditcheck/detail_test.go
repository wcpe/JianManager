package auditcheck

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDetailDecodesTypedFields(t *testing.T) {
	fields := Detail(t, `{"count": 3, "nested": {"ok": true}, "none":null}`, "none", "nested", "count")
	require.Equal(t, float64(3), fields["count"])
	require.Equal(t, map[string]any{"ok": true}, fields["nested"])
	require.Nil(t, fields["none"])
}
