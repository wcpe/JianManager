// Package logcapture 为单个被测对象收集结构化日志，不接管进程级默认输出。
package logcapture

import (
	"context"
	"log/slog"
	"sync"
)

// Handler 的派生记录器共享一个收集器，已经绑定的属性和分组仍按绑定时的层级归属。
type Handler struct {
	sink   *collector
	attrs  []slog.Attr
	groups []string
}
type collector struct {
	sync.Mutex
	level   slog.Level
	records []slog.Record
}

// New 创建独立收集器。
func New(level slog.Level) *Handler                                 { return &Handler{sink: &collector{level: level}} }
func (h *Handler) Enabled(_ context.Context, level slog.Level) bool { return level >= h.sink.level }

func (h *Handler) scoped(attrs []slog.Attr) []slog.Attr {
	if len(attrs) == 0 {
		return nil
	}
	for i := len(h.groups) - 1; i >= 0; i-- {
		attrs = []slog.Attr{slog.GroupAttrs(h.groups[i], attrs...)}
	}
	return attrs
}

func (h *Handler) WithAttrs(attrs []slog.Attr) slog.Handler {
	child := *h
	child.attrs = append(h.attrs[:len(h.attrs):len(h.attrs)], h.scoped(attrs)...)
	return &child
}
func (h *Handler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	child := *h
	child.groups = append(h.groups[:len(h.groups):len(h.groups)], name)
	return &child
}

func (h *Handler) Handle(_ context.Context, r slog.Record) error {
	row := slog.NewRecord(r.Time, r.Level, r.Message, r.PC)
	row.AddAttrs(h.attrs...)
	attrs := make([]slog.Attr, 0, r.NumAttrs())
	r.Attrs(func(a slog.Attr) bool { attrs = append(attrs, a); return true })
	row.AddAttrs(h.scoped(attrs)...)
	h.sink.Lock()
	h.sink.records = append(h.sink.records, row)
	h.sink.Unlock()
	return nil
}

// Records 返回不与后续写入共享切片的快照。
func (h *Handler) Records() []slog.Record {
	h.sink.Lock()
	defer h.sink.Unlock()
	rows := make([]slog.Record, len(h.sink.records))
	for i, r := range h.sink.records {
		rows[i] = r.Clone()
	}
	return rows
}

// Attrs 展开同名分组，保留字段类型，便于精确核对字段集合。
func Attrs(record slog.Record) map[string]any {
	out := make(map[string]any)
	var add func(map[string]any, slog.Attr)
	add = func(dst map[string]any, a slog.Attr) {
		a.Value = a.Value.Resolve()
		if a.Equal(slog.Attr{}) {
			return
		}
		if a.Value.Kind() != slog.KindGroup {
			dst[a.Key] = a.Value.Any()
			return
		}
		nested := dst
		if a.Key != "" {
			nested, _ = dst[a.Key].(map[string]any)
			if nested == nil {
				nested = make(map[string]any)
			}
		}
		for _, sub := range a.Value.Group() {
			add(nested, sub)
		}
		if a.Key != "" && len(nested) > 0 {
			dst[a.Key] = nested
		}
	}
	record.Attrs(func(a slog.Attr) bool { add(out, a); return true })
	return out
}
