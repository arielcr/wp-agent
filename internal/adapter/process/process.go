// Package process runs one local program with a deadline and an output limit.
// The Docker and SSH runners share it.
package process

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/tools"
)

// outputLimitError is the *domain.ToolError of a command that printed too
// much. It also matches domain.ErrOutputLimit, without changing its message.
type outputLimitError struct{ *domain.ToolError }

func (e *outputLimitError) Unwrap() []error { return []error{e.ToolError, domain.ErrOutputLimit} }

// waitDelay is how long Run waits for the output pipes after the program
// ended or was killed. A grandchild that inherited a pipe would otherwise
// block Run until it exits.
const waitDelay = time.Second

// Run runs name with args, never through a shell and with no stdin. env is the
// program's whole environment: nil gives it none, never this process's. A
// non-zero exit code is not an error: it comes back in the Output.
//
// The program is stopped when deadline passes, which is a *domain.ToolError of
// kind timeout, and when stdout or stderr passes maxOutput bytes, which is
// kind failed. Stopping the local program doesn't stop a command running on
// the other side of a connection, which is why the runners also run it under
// the remote "timeout" utility. When ctx ends, the error wraps ctx.Err(): as a
// timeout if it was a deadline, and as is if it was cancelled.
//
// The program stays in wp-agent's process group, so a Ctrl-C at the terminal
// reaches it too, and it dies with wp-agent.
func Run(ctx context.Context, name string, args, env []string, deadline time.Duration, maxOutput int64) (tools.Output, error) {
	return run(ctx, name, args, env, deadline, maxOutput, false)
}

// RunDetached is Run for a program that must not be cut off halfway, such as
// a plugin update: it runs in a process group of its own, so a Ctrl-C at the
// terminal reaches only wp-agent, and it isn't stopped when wp-agent is. Only
// the end of ctx or the deadline stops it, so give it a ctx that Ctrl-C
// doesn't end. On Windows, the group keeps out Ctrl+C but not Ctrl+Break.
func RunDetached(ctx context.Context, name string, args, env []string, deadline time.Duration, maxOutput int64) (tools.Output, error) {
	return run(ctx, name, args, env, deadline, maxOutput, true)
}

func run(ctx context.Context, name string, args, env []string, deadline time.Duration, maxOutput int64, detached bool) (tools.Output, error) {
	runCtx, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()

	var exceeded atomic.Bool
	stdout := &limitWriter{max: maxOutput, exceeded: &exceeded, stop: cancel}
	stderr := &limitWriter{max: maxOutput, exceeded: &exceeded, stop: cancel}

	cmd := exec.CommandContext(runCtx, name, args...) //nolint:gosec // The caller passes a fixed program and an argument list: no shell is involved.
	cmd.Stdout, cmd.Stderr = stdout, stderr
	// A nil Env would pass on this process's environment.
	cmd.Env = append([]string{}, env...)
	cmd.WaitDelay = waitDelay
	if detached {
		OwnGroup(cmd)
	}

	err := cmd.Run()

	// A clean exit means a kill at the deadline never took effect, so the
	// context cases apply only when the run failed.
	switch {
	case exceeded.Load():
		return tools.Output{}, &outputLimitError{&domain.ToolError{
			Kind:    domain.KindFailed,
			Message: fmt.Sprintf("The command's output was larger than the limit of %d bytes, so it was stopped.", maxOutput),
		}}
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

// OwnGroup makes cmd start in a process group of its own, out of the
// terminal's Ctrl-C and of a signal to wp-agent's group, such as the hangup of
// a closed terminal. The children it starts keep that group, as ssh's
// ProxyCommand does. When cmd's context ends before cmd exits, the whole group
// is killed, so no such child is left behind. cmd must come from
// exec.CommandContext and not have started.
func OwnGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = ownGroup()
	cmd.Cancel = func() error { return killGroup(cmd.Process) }
}

// secretPrefixes start the names of the variables that hold wp-agent's own
// settings and the model's credentials.
var secretPrefixes = []string{"ANTHROPIC_", "WP_AGENT_"}

// Environ returns the environment of this process for a program that connects
// to the site, without wp-agent's secrets: every variable whose name starts
// with ANTHROPIC_ or WP_AGENT_, and the variables named in hide, such as those
// that hold the site's HTTP credentials. A SendEnv in the user's ssh
// configuration would otherwise send them to the audited host. On Windows,
// names are compared without case, as Windows itself does.
func Environ(hide []string) []string {
	return environ(os.Environ(), hide, runtime.GOOS == "windows")
}

// environ is Environ for the variables vars, "NAME=value" each. With
// foldCase, names that differ only in case are the same.
func environ(vars, hide []string, foldCase bool) []string {
	norm := func(s string) string { return s }
	if foldCase {
		norm = strings.ToUpper
	}
	var out []string
	for _, kv := range vars {
		name, _, _ := strings.Cut(kv, "=")
		name = norm(name)
		secret := slices.ContainsFunc(hide, func(h string) bool { return norm(h) == name }) ||
			slices.ContainsFunc(secretPrefixes, func(p string) bool { return strings.HasPrefix(name, p) })
		if !secret {
			out = append(out, kv)
		}
	}
	return out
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
