package logcoord

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
)

// 时间戳的时区拼写不同但指向同一时刻，排序不能退化成字符串比较。
func TestSortEventsInPlaceStableOrder(t *testing.T) {
	a := mkEvent("x", "a", "g", 8, "2026-09-20T08:00:00+08:00", "I", "first")
	b := a
	b.EventTimeUTC = "2026-09-20T00:00:00Z"
	b.Message = "later"
	c := mkEvent("z", "a", "g", 9, a.EventTimeUTC, "I", "higher offset")
	d := mkEvent("y", "b", "g", 8, a.EventTimeUTC, "I", "other source")
	e := mkEvent("z", "a", "g", 1, "2026-09-20T00:00:00.000000001Z", "I", "newest")
	bad := mkEvent("x", "a", "g", 8, "invalid", "I", "raw")
	for _, tc := range []struct{ in, want []Event }{
		{nil, nil}, {[]Event{a}, []Event{a}},
		{[]Event{d, a, bad, b, c, e}, []Event{e, c, a, b, d, bad}},
		{[]Event{b, a, e}, []Event{e, b, a}},
	} {
		SortEventsInPlace(tc.in)
		require.Equal(t, tc.want, tc.in)
		SortEventsInPlace(tc.in)
		require.Equal(t, tc.want, tc.in)
	}
}

func BenchmarkSortEventsReverse(b *testing.B) {
	values := make([]Event, DefaultExportRows)
	for i := range values {
		values[i] = mkEvent("x", "a", "g", uint64(i), "2026-09-20T00:00:00Z", "I", "payload")
	}
	b.ReportAllocs()
	for b.Loop() {
		items := slices.Clone(values)
		SortEventsInPlace(items)
		if items[0].RecordStart != uint64(len(values)-1) {
			b.Fatal("事件未按偏移倒序排列")
		}
	}
}
