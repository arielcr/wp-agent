package sshexec

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/arielcr/wp-agent/internal/adapter/process"
	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/tools"
)

const (
	// graceTime is how much longer the local side waits than the remote
	// "timeout" utility, so the remote one stops the command first.
	graceTime = 5 * time.Second
	// openTimeout bounds the master connection and each check made by Open.
	openTimeout = 15 * time.Second
	// checkTimeout bounds "ssh -O check", which only talks to the local master.
	checkTimeout = 5 * time.Second
	// closeTimeout bounds Close. It uses a context of its own, so it works
	// after the run was cancelled.
	closeTimeout = 5 * time.Second
	// maxSocketDir is the longest directory path we accept for the control
	// socket. Unix socket paths are limited to about 104 bytes, and ssh
	// appends a random suffix of 17 while it binds.
	maxSocketDir = 80 - len("/s")
	// maxStderrLine limits how much of ssh's message an error repeats, in
	// characters.
	maxStderrLine = 300
	// maxProbeOutput bounds the output of Open's own commands.
	maxProbeOutput = 64 << 10
)

// exitSuffix ends every command string. A login shell given a single command
// replaces itself with it, so a command that dies by a signal makes ssh exit
// with 255, which looks like a lost connection. With a second command the
// shell stays the parent and reports 128 plus the signal: 137 for a kill, 143
// for a timeout. It is a fixed string with no input in it, so it doesn't
// weaken the quoting. Every command goes through exec, Open's quoting check
// included, so the check covers the suffix and the marker too.
const exitSuffix = "; exit $?"

// markerPrefix starts every marker. The rest is random, so no text that an
// account prints on login can contain it.
const markerPrefix = "wp-agent-"

// quoteProbe has every character that matters to a POSIX shell: quotes of both
// kinds, backslashes (one right before the closing quote), $, backticks, ;, a
// newline and spaces. Open sends it through the host's login shell.
const quoteProbe = "q'\"\\\\ \\' $HOME $(id) `id`; * ? | & < > ! # ~\n  two  spaces\\"

// Runner runs commands on a host with the system ssh program, over one master
// connection that Open starts and Close ends. Every command is built from an
// argument list and quoted for a POSIX shell in quote.
//
// Open and Close must not run at the same time as Run.
type Runner struct {
	host string
	// secretEnv names environment variables that ssh must not get.
	secretEnv []string
	// binary is the ssh executable. Tests replace it.
	binary string
	// goos is the operating system. Tests replace it: Windows OpenSSH has no
	// multiplexing, so there is one connection per call.
	goos        string
	graceTime   time.Duration
	openTimeout time.Duration

	// opened is set by Open once the quoting check passed.
	opened bool
	// dir is the private directory of the control socket, empty without one.
	dir string
	// hasTimeout is set by Open when the host has the timeout utility.
	hasTimeout bool
	// marker starts the output of every command on both streams. Open picks
	// it, at random, for each connection.
	marker string
	// markers is the command string that prints the marker on both streams.
	markers string
}

// New returns a Runner for host: an alias from ~/.ssh/config, or user@host.
// secretEnv names environment variables that ssh must not get, such as those
// that hold the site's HTTP credentials: a SendEnv in the user's configuration
// would send them to the host. wp-agent's own variables are always left out:
// see process.Environ.
func New(host string, secretEnv []string) *Runner {
	return &Runner{host: host, secretEnv: secretEnv, binary: "ssh", goos: runtime.GOOS, graceTime: graceTime, openTimeout: openTimeout}
}

// environ is the environment of every ssh call.
func (r *Runner) environ() []string { return process.Environ(r.secretEnv) }

// Open starts the master connection, checks that commands survive the host's
// login shell and detects the timeout utility. If any step fails, or panics,
// nothing is left behind: no master, no directory.
func (r *Runner) Open(ctx context.Context) error {
	if err := r.validate(); err != nil {
		return err
	}
	if r.opened {
		return &domain.ToolError{Kind: domain.KindFailed, Message: "The SSH connection is already open."}
	}
	defer func() {
		if !r.opened {
			_ = r.shutdown()
		}
	}()

	if err := r.newMarker(); err != nil {
		return err
	}
	if r.multiplexed() {
		if err := r.startMaster(ctx); err != nil {
			return err
		}
	}
	if err := r.checkQuoting(ctx); err != nil {
		return err
	}
	out, err := r.exec(ctx, []string{"timeout", "5", "true"}, r.openTimeout, maxProbeOutput, false)
	if err != nil {
		return err
	}
	// Anything else means the utility isn't there, which is fine.
	r.hasTimeout = out.ExitCode == 0
	r.opened = true
	return nil
}

// Run runs the command on the host. Exit codes come back as they are, except
// that a lost connection is an error of kind connection_lost.
func (r *Runner) Run(ctx context.Context, c tools.Command) (tools.Output, error) {
	if !r.opened {
		return tools.Output{}, &domain.ToolError{Kind: domain.KindFailed, Message: "The SSH connection is not open: Open must succeed before Run."}
	}
	argv := c.Argv
	if r.hasTimeout && len(argv) > 0 {
		argv = process.WithTimeout(argv, c.Timeout)
	}
	return r.exec(ctx, argv, c.Timeout+r.graceTime, c.MaxOutput, c.Detached)
}

// HasTimeout reports whether the host has the timeout utility. Without it, a
// command that runs too long is stopped only on this side. It is known once
// Open succeeded.
func (r *Runner) HasTimeout() bool { return r.hasTimeout }

// Close ends the master connection and removes its directory. It is safe to
// call twice, and without Open. It fails only if the directory can't be
// removed.
func (r *Runner) Close() error {
	r.opened = false
	return r.shutdown()
}

// validate refuses a host that ssh could take for an option or expand into a
// local shell. The configuration checks the same rule, but the runner stays
// safe by itself.
func (r *Runner) validate() error {
	if !domain.ValidSSHHost(r.host) {
		return &domain.ToolError{
			Kind: domain.KindFailed,
			Message: fmt.Sprintf("The SSH host %q is not valid. Use a plain host name, user@host, or an alias from ~/.ssh/config: "+
				"names with other characters need an alias there. Set ssh.host in the site's configuration.", r.host),
		}
	}
	return nil
}

func (r *Runner) multiplexed() bool { return r.goos != "windows" }

// options are the options of every ssh call. They live here, in one place.
func (r *Runner) options() []string {
	return []string{
		"-o", "BatchMode=yes",
		"-o", "ConnectTimeout=10",
		// The audited host gets no access to the user's agent or ports,
		// whatever their configuration says.
		"-o", "ForwardAgent=no",
		"-o", "ClearAllForwardings=yes",
		// A RemoteCommand in the user's configuration would replace ours.
		"-o", "RemoteCommand=none",
		"-o", "LogLevel=ERROR",
		"-o", "ServerAliveInterval=15",
		"-o", "ServerAliveCountMax=2",
	}
}

func (r *Runner) controlPath() string { return filepath.Join(r.dir, "s") }

// controlArgs are the ssh arguments of an "ssh -O" request to the master.
func (r *Runner) controlArgs(op string) []string {
	args := []string{"-O", op}
	args = append(args, r.options()...)
	return append(args, "-o", "ControlPath="+r.controlPath(), "--", r.host)
}

// commandArgs are the ssh arguments to run line on the host.
func (r *Runner) commandArgs(line string) []string {
	args := append([]string{"-T"}, r.options()...)
	if r.multiplexed() {
		// A command must never open a connection of its own. ControlMaster=no
		// alone falls back to a direct connection when the master is gone,
		// and then a command's own exit 255 could not be told from a lost
		// connection. With ProxyCommand=false that fallback fails, so a
		// command runs through the live master or not at all.
		args = append(args, "-o", "ControlMaster=no", "-o", "ControlPath="+r.controlPath(), "-o", "ProxyCommand=false")
	}
	return append(args, "--", r.host, line)
}

// startMaster creates the private directory and starts the master connection
// in the background. Its output goes to a file in that directory: a pipe would
// stay open as long as the background master lives, and waiting for it would
// hang.
//
// The master starts in a process group of its own. ssh starts a ProxyCommand,
// or the ssh of a ProxyJump, before it goes to the background, and that child
// keeps the group of the ssh started here. In wp-agent's group, the terminal's
// Ctrl-C, or the hangup of a closed terminal, would kill the proxy, and with
// it the master and a plugin update that runs through it. Close ends the
// master with "ssh -O exit", and a run that ends while the master connects
// kills its group.
func (r *Runner) startMaster(ctx context.Context) error {
	dir, err := makeSocketDir()
	if err != nil {
		return &domain.ToolError{Kind: domain.KindFailed, Message: "Could not create a private directory for the SSH connection.", Err: err}
	}
	r.dir = dir

	logFile, err := os.Create(filepath.Join(dir, "log")) //nolint:gosec // The path is in the directory just created.
	if err != nil {
		return &domain.ToolError{Kind: domain.KindFailed, Message: "Could not create a log file for the SSH connection.", Err: err}
	}
	defer logFile.Close() //nolint:errcheck // Read-only use afterwards goes through the path.

	args := []string{"-M", "-N", "-f", "-T"}
	args = append(args, r.options()...)
	args = append(args, "-o", "ControlPersist=900", "-o", "ControlPath="+r.controlPath(), "--", r.host)

	runCtx, cancel := context.WithTimeout(ctx, r.openTimeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, r.binary, args...) //nolint:gosec // A fixed program with an argument list: no shell is involved.
	cmd.Stdout, cmd.Stderr = logFile, logFile
	cmd.Env = r.environ()
	process.OwnGroup(cmd)
	err = cmd.Run()
	if err == nil {
		return nil
	}

	var exit *exec.ExitError
	switch {
	case ctx.Err() != nil:
		return fmt.Errorf("starting the SSH connection: %w", ctx.Err())
	case runCtx.Err() != nil:
		return &domain.ToolError{
			Kind:    domain.KindConnectionLost,
			Message: fmt.Sprintf("The SSH connection to %q was not ready after %s. Try \"ssh %s\" by hand to see what it waits for.", r.host, r.openTimeout, r.host),
		}
	case errors.Is(err, exec.ErrNotFound):
		return &domain.ToolError{
			Kind:    domain.KindFailed,
			Message: fmt.Sprintf("The program %q was not found. Install it or check that it is on your PATH.", r.binary),
			Err:     err,
		}
	case errors.As(err, &exit):
		msg, _ := os.ReadFile(filepath.Join(dir, "log")) //nolint:gosec // The path is in the directory just created.
		return connectError(r.host, shownLine(string(msg)), true)
	}
	return fmt.Errorf("starting the SSH connection: %w", err)
}

// makeSocketDir creates a private directory with a short path. The system's
// temporary directory is used unless it is too long for a socket path (macOS
// temp paths are already long) or has characters that ssh would read in
// ControlPath: it expands % and splits on spaces.
func makeSocketDir() (string, error) {
	base := os.TempDir()
	if len(base) > maxSocketDir-len("/w-1234567890") || !domain.OnlyASCII(base, "/._+-") {
		base = "/tmp"
	}
	// MkdirTemp creates the directory with mode 0700.
	return os.MkdirTemp(base, "w-")
}

// checkQuoting sends a command with every character that matters through the
// host's login shell and checks that it arrives unchanged. Login shells such
// as fish and csh read quotes differently. Without this check, wp-agent would
// run a different command than the one it was given. exec drops what the
// account prints on login, unless the marker never came.
func (r *Runner) checkQuoting(ctx context.Context) error {
	out, err := r.exec(ctx, []string{"printf", "%s", quoteProbe}, r.openTimeout, maxProbeOutput, false)
	if err != nil {
		return err
	}
	if out.ExitCode == 0 && strings.HasSuffix(out.Stdout, quoteProbe) {
		return nil
	}
	msg := fmt.Sprintf("The login shell of the account on %q is not POSIX-compatible (fish and csh are not), or the account has no shell access. "+
		"Either way quoting would not survive it, so wp-agent won't run commands through it. "+
		"Connect as an account whose login shell is sh, bash or zsh. The check ended with exit code %d", r.host, out.ExitCode)
	te := &domain.ToolError{Kind: domain.KindFailed, Message: msg + "."}
	if line := shownLine(out.Stdout + "\n" + out.Stderr); line != "" {
		te.Message = msg + ", and the host's last line was"
		te.Err = errors.New(line)
	}
	return te
}

// newMarker picks the marker of a connection and the command that prints it.
func (r *Runner) newMarker() error {
	marker := markerPrefix + rand.Text()
	printMarker, err := quote([]string{"printf", `%s\n`, marker})
	if err != nil {
		return &domain.ToolError{Kind: domain.KindFailed, Message: "The marker of the SSH connection can't be quoted.", Err: err}
	}
	r.marker, r.markers = marker, printMarker+"; "+printMarker+" >&2; "
	return nil
}

// exec runs argv on the host, quoted for a POSIX shell. Exit code 255 is
// resolved here: it is either ssh failing or the remote command ending so. A
// detached command's ssh runs out of the terminal's Ctrl-C: see
// process.RunDetached.
//
// What an account prints on login, on either stream, comes before the
// command's own output. So the command first prints the connection's marker
// on both streams, and each stream is read from after it. A stream without the
// marker is kept as it is: the command never started, so all of it comes from
// ssh or the login, and the user needs it. The limit leaves room for the
// marker, so that the command still gets maxOutput bytes.
func (r *Runner) exec(ctx context.Context, argv []string, deadline time.Duration, maxOutput int64, detached bool) (tools.Output, error) {
	line, err := quote(argv)
	if err != nil {
		return tools.Output{}, &domain.ToolError{Kind: domain.KindFailed, Message: "The command can't be sent to the host.", Err: err}
	}
	room := int64(len(r.marker) + 1)
	run := process.Run
	if detached {
		run = process.RunDetached
	}
	out, err := run(ctx, r.binary, r.commandArgs(r.markers+line+exitSuffix), r.environ(), deadline, maxOutput+room)
	if err != nil {
		return tools.Output{}, err
	}
	out.Stdout, out.Stderr = afterMarker(out.Stdout, r.marker), afterMarker(out.Stderr, r.marker)
	if out.ExitCode != 255 {
		return out, nil
	}
	lost, detail, err := r.connectionLost(ctx, out)
	switch {
	case err != nil:
		return tools.Output{}, err
	case lost:
		return tools.Output{}, connectError(r.host, detail, false)
	}
	return out, nil
}

// afterMarker returns what s holds after the marker's line, or all of s when
// the marker isn't there.
func afterMarker(s, marker string) string {
	if _, after, ok := strings.Cut(s, marker+"\n"); ok {
		return after
	}
	return s
}

// shutdown ends the master and removes the directory. It uses a context of
// its own, so it works after the run was cancelled.
func (r *Runner) shutdown() error {
	if r.dir == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), closeTimeout)
	defer cancel()
	// A master that is gone or never started is fine: only the directory counts.
	_, _ = process.Run(ctx, r.binary, r.controlArgs("exit"), r.environ(), closeTimeout, maxProbeOutput)
	if err := os.RemoveAll(r.dir); err != nil {
		return fmt.Errorf("removing the SSH control directory: %w", err)
	}
	r.dir = ""
	return nil
}
