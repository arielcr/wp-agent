package cli

import (
	"context"
	"log/slog"

	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/sanitize"
)

// sanitizingHandler is a slog.Handler that sanitizes the message and every
// text attribute, errors included, before the handler it wraps sees them.
type sanitizingHandler struct{ next slog.Handler }

// Enabled implements slog.Handler.
func (h sanitizingHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.next.Enabled(ctx, level)
}

// Handle implements slog.Handler.
func (h sanitizingHandler) Handle(ctx context.Context, r slog.Record) error {
	clean := slog.NewRecord(r.Time, r.Level, sanitize.Text(r.Message), r.PC)
	r.Attrs(func(a slog.Attr) bool {
		clean.AddAttrs(sanitizeAttr(a))
		return true
	})
	return h.next.Handle(ctx, clean)
}

// WithAttrs implements slog.Handler.
func (h sanitizingHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	clean := make([]slog.Attr, len(attrs))
	for i, a := range attrs {
		clean[i] = sanitizeAttr(a)
	}
	return sanitizingHandler{h.next.WithAttrs(clean)}
}

// WithGroup implements slog.Handler.
func (h sanitizingHandler) WithGroup(name string) slog.Handler {
	return sanitizingHandler{h.next.WithGroup(name)}
}

// sanitizeAttr sanitizes a text, an error or a group. Numbers, times and
// durations stay as they are. A lost connection keeps user@host readable, as
// everywhere else: the host comes from the configuration, and the user has to
// check it.
func sanitizeAttr(a slog.Attr) slog.Attr {
	v := a.Value.Resolve()
	switch v.Kind() {
	case slog.KindString:
		return slog.String(a.Key, sanitize.Text(v.String()))
	case slog.KindGroup:
		group := v.Group()
		clean := make([]any, len(group))
		for i, g := range group {
			clean[i] = sanitizeAttr(g)
		}
		return slog.Group(a.Key, clean...)
	case slog.KindAny:
		if err, ok := v.Any().(error); ok && domain.KindOf(err) == domain.KindConnectionLost {
			return slog.String(a.Key, sanitize.KeepHosts(err.Error()))
		} else if ok {
			return slog.String(a.Key, sanitize.Text(err.Error()))
		}
	}
	return slog.Attr{Key: a.Key, Value: v}
}
