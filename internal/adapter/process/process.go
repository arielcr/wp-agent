// Package process runs one local program with a deadline and an output limit.
// The Docker and SSH runners share it.
package process

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/tools"
)

// waitDelay is how long Run waits for the output pipes after the program
// ended or was killed. A grandchild that inherited a pipe would otherwise
// block Run until it exits.
const waitDelay = time.Second

// Run runs name with args, never through a shell and with no stdin. A
// non-zero exit code is not an error: it comes back in the Output.
//
// The program is stopped when deadline passes, which is a *domain.ToolError of
// kind timeout, and when stdout or stderr passes maxOutput bytes, which is
// kind failed. Stopping the local program doesn't stop a command running on
// the other side of a connection, which is why the runners also run it under
// the remote "timeout" utility. When ctx ends, the error wraps ctx.Err(), as a timeout if it
// was a deadline and as is if it was cancelled.
func Run(ctx context.Context, name string, args []string, deadline time.Duration, maxOutput int64) (tools.Output, error) {
	runCtx, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()

	var exceeded atomic.Bool
	stdout := &limitWriter{max: maxOutput, exceeded: &exceeded, stop: cancel}
	stderr := &limitWriter{max: maxOutput, exceeded: &exceeded, stop: cancel}

	cmd := exec.CommandContext(runCtx, name, args...) //nolint:gosec // The caller passes a fixed program and an argument list: no shell is involved.
	cmd.Stdout, cmd.Stderr = stdout, stderr
	cmd.WaitDelay = waitDelay

	err := cmd.Run()

	// A clean exit means a kill at the deadline never took effect, so the
	// context cases apply only when the run failed.
	switch {
	case exceeded.Load():
		return tools.Output{}, &domain.ToolError{
			Kind:    domain.KindFailed,
			Message: fmt.Sprintf("The command's output was larger than the limit of %d bytes, so it was stopped.", maxOutput),
		}
	case err != nil && ctx.Err() != nil:
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return tools.Output{}, &domain.ToolError{Kind: domain.KindTimeout, Message: "The command was stopped because the audit ran out of time.", Err: ctx.Err()}
		}
		return tools.Output{}, fmt.Errorf("running %s: %w", name, ctx.Err())
	case err != nil && runCtx.Err() != nil:
		return tools.Output{}, &domain.ToolError{
			Kind:    domain.KindTimeout,
			Message: fmt.Sprintf("The command did not finish within %s and was stopped.", deadline),
		}
	}

	out := tools.Output{Stdout: stdout.buf.String(), Stderr: stderr.buf.String()}
	var exit *exec.ExitError
	switch {
	case err == nil, errors.Is(err, exec.ErrWaitDelay):
		// A grandchild holding the pipes open after a clean exit is not a failure.
		return out, nil
	case errors.As(err, &exit):
		out.ExitCode = exit.ExitCode()
		return out, nil
	case errors.Is(err, exec.ErrNotFound):
		return tools.Output{}, &domain.ToolError{
			Kind:    domain.KindFailed,
			Message: fmt.Sprintf("The program %q was not found. Install it or check that it is on your PATH.", name),
			Err:     err,
		}
	}
	return tools.Output{}, fmt.Errorf("running %s: %w", name, err)
}

// WithTimeout returns argv prefixed with the "timeout" utility, so the remote
// command stops by itself when the local client can't stop it. The time is
// rounded up to whole seconds, with a minimum of 1.
func WithTimeout(argv []string, d time.Duration) []string {
	secs := max(int64((d+time.Second-1)/time.Second), 1)
	return append([]string{"timeout", strconv.FormatInt(secs, 10)}, argv...)
}

// limitWriter keeps at most max bytes and discards the rest, so memory stays
// bounded while the program is being stopped. Each stream has its own writer
// and only one goroutine writes to it.
type limitWriter struct {
	buf      bytes.Buffer
	max      int64
	exceeded *atomic.Bool
	stop     context.CancelFunc
}

func (w *limitWriter) Write(p []byte) (int, error) {
	room := w.max - int64(w.buf.Len())
	if int64(len(p)) > room {
		w.exceeded.Store(true)
		w.stop()
		w.buf.Write(p[:max(room, 0)])
		return len(p), nil // Claim it all, or the copy would stop with a short write.
	}
	return w.buf.Write(p)
}
