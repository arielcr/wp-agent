package tools

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/format"
	"github.com/arielcr/wp-agent/internal/sanitize"
	"github.com/arielcr/wp-agent/internal/wpcli"
)

const (
	defaultTimeout   = 30 * time.Second
	defaultMaxOutput = 8 << 20
	// maxExcerpt limits how much of a command's output an error repeats, in
	// characters.
	maxExcerpt = 300
)

// withDefaults gives a command the default timeout and output limit when it
// sets none.
func withDefaults(c Command) Command {
	if c.Timeout == 0 {
		c.Timeout = defaultTimeout
	}
	if c.MaxOutput == 0 {
		c.MaxOutput = defaultMaxOutput
	}
	return c
}

// runRaw runs a command through the Runner. Errors from the Runner itself, such
// as a lost connection or an ended context, are returned unchanged. A non-zero
// exit code is not an error here.
func (s *Set) runRaw(ctx context.Context, c Command) (Output, error) {
	out, err := s.env.Runner.Run(ctx, c)
	if err != nil {
		return Output{}, err
	}
	return out, nil
}

// run executes a WP-CLI command and turns a failure into a *domain.ToolError.
// Errors from the Runner itself are returned unchanged.
//
// A zero exit code is success, whatever the output says. Otherwise a PHP
// fatal error in the output wins over the exit code, because WP-CLI catches
// the error and exits with 1.
func (s *Set) run(ctx context.Context, c Command) (Output, error) {
	c = withDefaults(c) // the messages name its timeout
	out, err := s.runRaw(ctx, c)
	if err != nil {
		return Output{}, err
	}
	if out.ExitCode == 0 {
		return out, nil
	}
	return Output{}, s.exitError(c, out)
}

// runProgram executes any other program, such as wc or tail. Only the exit
// codes that say the program did not get to run normally are errors: a timeout,
// a kill by the host, a program that is not found. They name the program.
// Any other exit code, zero or not, comes back in Output, because what it
// means depends on the program: the caller reads Stderr.
func (s *Set) runProgram(ctx context.Context, c Command) (Output, error) {
	c = withDefaults(c)
	out, err := s.runRaw(ctx, c)
	if err != nil {
		return Output{}, err
	}
	name := programName(c.Argv)
	notFound := fmt.Sprintf("The %s command was not found on the host.", name)
	if special := specialExit(c, out, name+" command", notFound); special != nil {
		return Output{}, special
	}
	return out, nil
}

// programName returns the program a command line runs, looking past env and its
// NAME=value arguments. It is "" for an empty command line.
func programName(argv []string) string {
	rest := argv
	if len(rest) > 0 && path.Base(rest[0]) == "env" {
		rest = rest[1:]
		for len(rest) > 0 && strings.Contains(rest[0], "=") {
			rest = rest[1:]
		}
	}
	if len(rest) == 0 {
		return ""
	}
	return path.Base(rest[0])
}

// siteFatalError is the site_fatal error of a command that ended in a PHP
// fatal error. It wraps the *domain.ToolError that explains it, so
// domain.KindOf still gives site_fatal, and keeps the PHP message.
type siteFatalError struct {
	err *domain.ToolError
	// PHP is the PHP error message, without the log timestamp.
	PHP string
}

func (e *siteFatalError) Error() string { return e.err.Error() }

func (e *siteFatalError) Unwrap() error { return e.err }

// specialExit explains the exit codes that mean a command was stopped, or never
// started, whatever the program: a timeout (124, 143), a kill by the host (137),
// a program that is not found (127) and a command that ended abruptly (255).
// label names the command in the messages and notFound is the message for 127.
// It returns nil for any other exit code.
func specialExit(c Command, out Output, label, notFound string) *domain.ToolError {
	fail := func(kind domain.ErrorKind, format string, args ...any) *domain.ToolError {
		return &domain.ToolError{Kind: kind, Message: fmt.Sprintf(format, args...)}
	}
	switch out.ExitCode {
	case 124, 143:
		return fail(domain.KindTimeout, "The %s did not finish within %s and was stopped.", label, c.Timeout)
	case 137:
		return fail(domain.KindKilledByHost,
			"The host killed the %s, probably because of hosting limits such as memory or process limits.", label)
	case 127:
		return fail(domain.KindFailed, "%s", notFound)
	case 255:
		return fail(domain.KindKilledByHost,
			"The %s ended abruptly, which is usually the host killing it because of hosting limits.", label)
	}
	return nil
}

// endsRun reports whether err ends the run: a lost connection or a cancelled
// context. A tool with more commands to run, or a retry to make, stops there.
// Other failures are about one command only.
func endsRun(ctx context.Context, err error) bool {
	return ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) ||
		domain.KindOf(err) == domain.KindConnectionLost
}

// noWordPressError is how every WP-CLI command fails when the configured path
// holds no WordPress. It says the same whatever the command was, so withStep
// leaves it as it is, and a wrong path reads as one problem in the report.
type noWordPressError struct{ err *domain.ToolError }

func (e *noWordPressError) Error() string { return e.err.Error() }

func (e *noWordPressError) Unwrap() error { return e.err }

// withStep adds to err what the tool was doing, such as "read the table
// prefix". An error about the whole site, such as no WordPress at the
// configured path, stays as it is.
func withStep(step string, err error) error {
	var nowp *noWordPressError
	if errors.As(err, &nowp) {
		return err
	}
	return fmt.Errorf("%s: %w", step, err)
}

// exitError explains a non-zero exit code. Its messages tell the user what to
// do next. They are not sanitized: a wrapper does that.
func (s *Set) exitError(c Command, out Output) error {
	fail := func(kind domain.ErrorKind, format string, args ...any) *domain.ToolError {
		return &domain.ToolError{Kind: kind, Message: fmt.Sprintf(format, args...)}
	}

	if msg, ok := wpcli.FatalError(out.Stdout + "\n" + out.Stderr); ok {
		msg = sanitize.Cut(format.Clause(msg), maxExcerpt)
		return &siteFatalError{
			err: fail(domain.KindSiteFatal, "The site hit a PHP fatal error: %s. Plugin or theme code may be broken.", msg),
			PHP: msg,
		}
	}
	wpNotFound := "The wp command was not found on the host. Set wp_path in the site's configuration to the absolute path of WP-CLI."
	if bin := s.env.WP.Bin; bin != "" && bin != "wp" {
		wpNotFound = fmt.Sprintf("WP-CLI was not found at %s, the wp_path in the site's configuration. Check that path on the host.", bin)
	}
	if special := specialExit(c, out, "command", wpNotFound); special != nil {
		return special
	}
	stderr := out.Stderr
	switch {
	// Without wp-config.php, "wp config list" says so instead.
	case strings.Contains(stderr, "This does not seem to be a WordPress installation"),
		strings.Contains(stderr, "'wp-config.php' not found"):
		return &noWordPressError{fail(domain.KindFailed,
			"WP-CLI found no WordPress installation at %s. Check the path in the site's configuration.", s.env.WP.Path)}
	case strings.Contains(stderr, "running this as root"):
		// Docker has no user setting in the configuration: the container's
		// own user runs the commands.
		return fail(domain.KindFailed,
			"WP-CLI refuses to run as root, and wp-agent never passes --allow-root. "+
				"Over SSH, connect as the user that owns the site's files. With Docker, run the container as that user.")
	}
	if line := format.FirstLine(stderr); line != "" {
		return fail(domain.KindFailed, "wp exited with code %d: %s", out.ExitCode, sanitize.Cut(line, maxExcerpt))
	}
	return fail(domain.KindFailed, "wp exited with code %d and printed no error.", out.ExitCode)
}
