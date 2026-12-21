package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"runtime/debug"

	"github.com/arielcr/wp-agent/internal/domain"
)

// Execute runs a tool and turns a panic into an ordinary tool error.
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
			log = slog.New(slog.NewTextHandler(io.Discard, nil))
		}
		log.Debug("tool panicked", "tool", t.Name(), "panic_type", fmt.Sprintf("%T", v), "stack", string(debug.Stack()))
		res = Result{}
		err = &domain.ToolError{
			Kind:    domain.KindFailed,
			Message: fmt.Sprintf("internal error in tool %q, please report it as a bug", t.Name()),
		}
	}()
	return t.Execute(ctx, params)
}
