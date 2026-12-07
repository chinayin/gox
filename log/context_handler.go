package log

import (
	"context"
	"log/slog"
)

// WrapContextHandler 为 slog.Handler 叠加 context 字段提取能力。
// 当 extract 为 nil 时直接返回原 handler，避免任何额外包装开销。
func WrapContextHandler(next slog.Handler, extract func(ctx context.Context) []slog.Attr) slog.Handler {
	if extract == nil || next == nil {
		return next
	}
	return &contextHandler{
		next:    next,
		extract: extract,
	}
}

type contextHandler struct {
	next    slog.Handler
	extract func(ctx context.Context) []slog.Attr
}

func (h *contextHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.next.Enabled(ctx, level)
}

func (h *contextHandler) Handle(ctx context.Context, r slog.Record) error {
	attrs := h.extract(ctx)
	if len(attrs) == 0 {
		return h.next.Handle(ctx, r)
	}
	cloned := r.Clone()
	cloned.AddAttrs(attrs...)
	return h.next.Handle(ctx, cloned)
}

func (h *contextHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &contextHandler{
		next:    h.next.WithAttrs(attrs),
		extract: h.extract,
	}
}

func (h *contextHandler) WithGroup(name string) slog.Handler {
	return &contextHandler{
		next:    h.next.WithGroup(name),
		extract: h.extract,
	}
}
