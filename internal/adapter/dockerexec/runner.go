// Package dockerexec runs commands in a Docker container with "docker exec".
// It serves the demo site and local development.
package dockerexec

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/arielcr/wp-agent/internal/adapter/process"
	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/tools"
)

const (
	defaultTimeout   = 30 * time.Second
	defaultMaxOutput = 8 << 20
	// graceTime is how much longer the local side waits than the remote
	// "timeout" utility, so the remote one stops the command first.
	graceTime = 5 * time.Second
)

// Runner runs commands in one container. There is no shell: docker receives
// an argument list.
type Runner struct {
	container string
	// binary is the docker executable. Tests replace it.
	binary    string
	graceTime time.Duration
	// hasTimeout is set by Open when the container has the timeout utility.
	hasTimeout bool
}

// New returns a Runner for the named container.
func New(container string) *Runner {
	return &Runner{container: container, binary: "docker", graceTime: graceTime}
}

// Open checks, once, whether the container has the timeout utility. Without
// it, commands are stopped only from the local side. It fails with
// connection_lost when Docker or the container isn't reachable.
func (r *Runner) Open(ctx context.Context) error {
	if err := r.validate(); err != nil {
		return err
	}
	out, err := r.exec(ctx, []string{"timeout", "5", "true"}, 10*time.Second, 64<<10)
	if err != nil {
		return err
	}
	// 126 and 127 mean the utility isn't there, which is fine.
	r.hasTimeout = out.ExitCode == 0
	return nil
}

// Run runs the command in the container. Run before Open works, without the
// remote timeout.
func (r *Runner) Run(ctx context.Context, c tools.Command) (tools.Output, error) {
	if err := r.validate(); err != nil {
		return tools.Output{}, err
	}
	if c.Timeout == 0 {
		c.Timeout = defaultTimeout
	}
	if c.MaxOutput == 0 {
		c.MaxOutput = defaultMaxOutput
	}
	argv := c.Argv
	if r.hasTimeout {
		argv = process.WithTimeout(argv, c.Timeout)
	}
	out, err := r.exec(ctx, argv, c.Timeout+r.graceTime, c.MaxOutput)
	if err != nil {
		return tools.Output{}, err
	}
	// Docker reports a program it can't start with 126 or 127. Report it as the
	// shell would: 127, command not found.
	if (out.ExitCode == 126 || out.ExitCode == 127) && strings.Contains(out.Stderr, "executable file not found") {
		out.ExitCode = 127
	}
	return out, nil
}

// Close does nothing: there is no connection to release.
func (r *Runner) Close() error { return nil }

// validate stops a name that docker would read as a flag.
func (r *Runner) validate() error {
	if r.container == "" || strings.HasPrefix(r.container, "-") {
		return &domain.ToolError{
			Kind:    domain.KindFailed,
			Message: fmt.Sprintf("The container name %q is not valid. Set container in the site's configuration to the name shown by \"docker ps\".", r.container),
		}
	}
	return nil
}

// exec runs "docker exec <container> argv...".
func (r *Runner) exec(ctx context.Context, argv []string, deadline time.Duration, maxOutput int64) (tools.Output, error) {
	args := append([]string{"exec", r.container}, argv...)
	out, err := process.Run(ctx, r.binary, args, deadline, maxOutput)
	if err != nil {
		return tools.Output{}, err
	}
	if out.ExitCode != 0 && isDaemonError(out.Stderr) {
		return tools.Output{}, &domain.ToolError{
			Kind:    domain.KindConnectionLost,
			Message: fmt.Sprintf("Docker could not reach the container %q. Check that Docker is running and the container is running.", r.container),
			Err:     errors.New(firstLine(out.Stderr)),
		}
	}
	return out, nil
}

func isDaemonError(stderr string) bool {
	return strings.Contains(stderr, "Error response from daemon") ||
		strings.Contains(stderr, "Cannot connect to the Docker daemon")
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return line
}
