package main

import (
	"log/slog"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/testutil/logcapture"
	"github.com/wcpe/JianManager/internal/worker/logs/vlsup"
)

// 关闭标签时，显式覆盖也不能伪装成生效值。核对实际结构字段，避免依赖文本格式。
func TestLogStreamFieldsState(t *testing.T) {
	for _, tc := range []struct {
		name             string
		disabled         bool
		override, fields string
	}{
		{"默认启用", false, "", vlsup.DefaultStreamFields},
		{"显式覆盖", false, " log_source_id ", "log_source_id"},
		{"显式关闭", true, "log_source_id", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := logcapture.New(slog.LevelInfo)
			logStreamFieldsState(slog.New(h), tc.disabled, tc.override)
			records := h.Records()
			require.Len(t, records, 1)
			require.Equal(t, slog.LevelInfo, records[0].Level)
			attrs := logcapture.Attrs(records[0])
			require.Equal(t, tc.fields, attrs["stream_fields"])
			require.Equal(t, !tc.disabled, attrs["enabled"])
			require.Equal(t, false, attrs["backfill"])
			require.NotEmpty(t, attrs["hint"])
		})
	}
}
