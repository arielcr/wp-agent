package tools

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/wpcli"
)

const (
	defaultTimeout   = 30 * time.Second
	defaultMaxOutput = 8 << 20
	// maxExcerpt limits how much of a command's stderr an error repeats.
	maxExcerpt = 300
)

// run executes a command through the Runner and turns a failure into a
// *domain.ToolError. Errors from the Runner itself, such as a lost connection
// or an ended context, are returned unchanged.
//
// A zero exit code is success, whatever the output says. Otherwise a PHP
// fatal error in the output wins over the exit code, because WP-CLI catches
// the error and exits with 1.
func (s *Set) run(ctx context.Context, c Command) (Output, error) {
	if c.Timeout == 0 {
		c.Timeout = defaultTimeout
	}
	if c.MaxOutput == 0 {
		c.MaxOutput = defaultMaxOutput
	}
	out, err := s.env.Runner.Run(ctx, c)
	if err != nil {
		return Output{}, err
	}
	if out.ExitCode == 0 {
		return out, nil
	}
	return Output{}, s.exitError(c, out)
}

// The message of a site_fatal error is fatalPrefix, the PHP error and
// fatalSuffix. phpFatalMessage takes the PHP error out again.
const (
	fatalPrefix = "The site hit a PHP fatal error: "
	fatalSuffix = ". Plugin or theme code may be broken."
)

// phpFatalMessage returns the PHP error of a site_fatal error from run, or ""
// for any other error.
func phpFatalMessage(err error) string {
	var te *domain.ToolError
	if !errors.As(err, &te) || te.Kind != domain.KindSiteFatal {
		return ""
	}
	return strings.TrimSuffix(strings.TrimPrefix(te.Message, fatalPrefix), fatalSuffix)
}

// exitError explains a non-zero exit code. Its messages tell the user what to
// do next. They are not sanitized: a wrapper does that.
func (s *Set) exitError(c Command, out Output) *domain.ToolError {
	fail := func(kind domain.ErrorKind, format string, args ...any) *domain.ToolError {
		return &domain.ToolError{Kind: kind, Message: fmt.Sprintf(format, args...)}
	}

	if msg, ok := wpcli.FatalError(out.Stdout + "\n" + out.Stderr); ok {
		return fail(domain.KindSiteFatal, fatalPrefix+"%s"+fatalSuffix, excerpt(strings.TrimSuffix(msg, ".")))
	}
	switch out.ExitCode {
	case 124, 143:
		return fail(domain.KindTimeout, "The command did not finish within %s and was stopped.", c.Timeout)
	case 137:
		return fail(domain.KindKilledByHost,
			"The host killed the command, probably because of hosting limits such as memory or process limits.")
	case 127:
		return fail(domain.KindFailed,
			"The wp command was not found on the host. Set wp_path in the site's configuration to the absolute path of WP-CLI.")
	case 255:
		return fail(domain.KindKilledByHost,
			"The command ended abruptly, which is usually the host killing it because of hosting limits.")
	}
	stderr := out.Stderr
	switch {
	case strings.Contains(stderr, "This does not seem to be a WordPress installation"):
		return fail(domain.KindFailed,
			"WP-CLI found no WordPress installation at %s. Check the path in the site's configuration.", s.env.WP.Path)
	case strings.Contains(stderr, "running this as root"):
		return fail(domain.KindFailed,
			"WP-CLI refuses to run as root. Connect as the user that owns the site's files: wp-agent never passes --allow-root.")
	}
	if line := firstLine(stderr); line != "" {
		return fail(domain.KindFailed, "wp exited with code %d: %s", out.ExitCode, line)
	}
	return fail(domain.KindFailed, "wp exited with code %d and printed no error.", out.ExitCode)
}

// firstLine returns the first non-empty line of s, cut to maxExcerpt characters.
func firstLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			return excerpt(line)
		}
	}
	return ""
}

func excerpt(s string) string {
	if r := []rune(s); len(r) > maxExcerpt {
		return string(r[:maxExcerpt]) + "..."
	}
	return s
}
