package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"

	"github.com/arielcr/wp-agent/internal/domain"
)

// Execute runs a tool and turns a panic into an ordinary tool error, for which
// Panicked is true.
//
// The panic value can hold site data, such as a password from a log line, so
// it is never shown: the debug log gets its type and the stack, and the error
// the model and the report see says only that the tool has a bug.
func Execute(ctx context.Context, log *slog.Logger, t Tool, params json.RawMessage) (res Result, err error) {
	defer func() {
		v := recover()
		if v == nil {
			return
		}
		if log == nil {
			log = slog.New(slog.DiscardHandler)
		}
		log.Debug("tool panicked", "tool", t.Name(), "panic_type", fmt.Sprintf("%T", v), "stack", string(debug.Stack()))
		res = Result{}
		err = &panicError{err: &domain.ToolError{
			Kind:    domain.KindFailed,
			Message: fmt.Sprintf("internal error in tool %q, please report it as a bug", t.Name()),
		}}
	}()
	return t.Execute(ctx, params)
}

// Panicked reports whether err, or an error in its chain, is the error Execute
// returns for a tool that panicked.
func Panicked(err error) bool {
	var p *panicError
	return errors.As(err, &p)
}

// panicError is the error of a tool that panicked. It reads like the tool
// error it wraps, which carries the kind.
type panicError struct{ err *domain.ToolError }

func (e *panicError) Error() string { return e.err.Error() }

func (e *panicError) Unwrap() error { return e.err }
