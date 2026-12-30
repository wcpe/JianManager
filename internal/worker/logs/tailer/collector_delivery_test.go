package tailer

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// 手动驱动扫描和读取。真实文件只用于覆盖追加、指纹变更和归档解码语义，
// 所有断言都检查内存中的结构化事件，测试不依赖轮询频率和系统负载。
type eventSink struct{ rows []Line }

func (s *eventSink) Consume(_ context.Context, batch []Line) error {
	s.rows = append(s.rows, batch...)
	return nil
}

func multilineCollector(t *testing.T, path string) (*Collector, *eventSink) {
	t.Helper()
	sink := &eventSink{}
	reg, err := OpenRegistry(filepath.Join(t.TempDir(), "state"))
	require.NoError(t, err)
	c := NewCollector(CollectorConfig{
		Paths: []string{path}, ReadFromHead: true, IncludeGzip: true,
		Multiline:        mustMultiline(t, MultilineConfig{Pattern: "^\\[", Negate: true}),
		MultilineTimeout: time.Hour,
	}, reg, sink)
	t.Cleanup(c.shutdown)
	return c, sink
}

func TestCollectorGrowingFileKeepsPendingEvent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "latest.log")
	appendTo(t, path, "[a] first\n")
	c, sink := multilineCollector(t, path)
	require.NoError(t, c.scanOnce(t.Context()))
	require.NoError(t, c.readOnce(t.Context()))
	require.Empty(t, sink.rows)
	appendTo(t, path, " frame")
	require.NoError(t, c.readOnce(t.Context()))
	require.NoError(t, c.scanOnce(t.Context()))
	require.Empty(t, sink.rows)
	appendTo(t, path, "-end\n[b] second\n")
	require.NoError(t, c.readOnce(t.Context()))
	require.NoError(t, c.scanOnce(t.Context()))
	require.Len(t, sink.rows, 1)
	require.Equal(t, "[a] first\n frame-end", string(sink.rows[0].Content))
	require.Len(t, c.aggs, 1)
	appendTo(t, path, "[c] third\n")
	require.NoError(t, c.scanOnce(t.Context()))
	require.NoError(t, c.readOnce(t.Context()))
	require.Len(t, sink.rows, 2)
	require.Equal(t, "[b] second", string(sink.rows[1].Content))
	require.Equal(t, path, sink.rows[1].Path)
	require.Len(t, c.aggs, 1)
}

func TestCollectorShutdownPreservesSourceAndOrder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "latest.log")
	appendTo(t, path, "[a] first\n last")
	c, sink := multilineCollector(t, path)
	require.NoError(t, c.scanOnce(t.Context()))
	require.NoError(t, c.readOnce(t.Context()))
	c.shutdown()
	require.Len(t, sink.rows, 1)
	require.Equal(t, "[a] first\n last", string(sink.rows[0].Content))
	require.Equal(t, path, sink.rows[0].Path)
	require.NotEmpty(t, sink.rows[0].Identity.Fingerprint)
	c.shutdown()
	require.Len(t, sink.rows, 1)
}

func TestCollectorGzipEmitsFinalMultilineEventOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.log.gz")
	writeGz(t, path, "[a] one\n[b] two\n frame\n")
	c, sink := multilineCollector(t, filepath.Join(filepath.Dir(path), "*.log"))
	for range 2 {
		require.NoError(t, c.scanOnce(t.Context()))
		require.NoError(t, c.readOnce(t.Context()))
	}
	require.Len(t, sink.rows, 2)
	require.Equal(t, "[a] one", string(sink.rows[0].Content))
	require.Equal(t, "[b] two\n frame", string(sink.rows[1].Content))
	require.Equal(t, path, sink.rows[1].Path)
	require.Equal(t, sink.rows[0].Identity, sink.rows[1].Identity)
	require.Empty(t, c.aggs)
}

func TestCollectorPreservesRecordRangeForSameSecond(t *testing.T) {
	// 同秒事件按原字节位置排序，不能从去掉 CRLF 的文本长度反推。
	first, second, third := "[10:01:02] 第一行\r\n    frame\r\n", "[10:01:02] 2\n", "[10:01:02] 3"
	for _, archive := range []bool{false, true} {
		path := filepath.Join(t.TempDir(), "latest.log")
		c, sink := multilineCollector(t, path)
		if archive {
			writeGz(t, path+".gz", first+second+third)
		} else {
			appendTo(t, path, first[:15])
			require.NoError(t, c.scanOnce(t.Context()))
			require.NoError(t, c.readOnce(t.Context()))
			appendTo(t, path, first[15:]+second+third)
		}
		require.NoError(t, c.scanOnce(t.Context()))
		require.NoError(t, c.readOnce(t.Context()))
		c.shutdown()
		require.Len(t, sink.rows, 3)
		var offset int64
		for i, text := range []string{first, second, third} {
			require.Equal(t, offset, sink.rows[i].RecordStart)
			offset += int64(len(text))
			require.Equal(t, offset, sink.rows[i].RecordEnd)
		}
	}
}
