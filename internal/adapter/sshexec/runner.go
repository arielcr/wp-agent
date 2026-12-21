package sshexec

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
	"unicode"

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
	// maxStderrLine limits how much of ssh's message an error repeats.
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
// included, so the check covers the suffix too.
const exitSuffix = "; exit $?"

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
}

// New returns a Runner for host: an alias from ~/.ssh/config, or user@host.
func New(host string) *Runner {
	return &Runner{host: host, binary: "ssh", goos: runtime.GOOS, graceTime: graceTime, openTimeout: openTimeout}
}

// Open starts the master connection, checks that commands survive the host's
// login shell and detects the timeout utility. If any step fails nothing is
// left behind: no master, no directory.
func (r *Runner) Open(ctx context.Context) (err error) {
	if err := r.validate(); err != nil {
		return err
	}
	if r.opened {
		return &domain.ToolError{Kind: domain.KindFailed, Message: "The SSH connection is already open."}
	}
	defer func() {
		if err != nil {
			_ = r.shutdown()
		}
	}()

	if r.multiplexed() {
		if err := r.startMaster(ctx); err != nil {
			return err
		}
	}
	if err := r.checkQuoting(ctx); err != nil {
		return err
	}
	out, err := r.exec(ctx, []string{"timeout", "5", "true"}, r.openTimeout, maxProbeOutput)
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
	if c.Timeout == 0 {
		c.Timeout = defaultTimeout
	}
	if c.MaxOutput == 0 {
		c.MaxOutput = defaultMaxOutput
	}
	argv := c.Argv
	if r.hasTimeout && len(argv) > 0 {
		argv = process.WithTimeout(argv, c.Timeout)
	}
	return r.exec(ctx, argv, c.Timeout+r.graceTime, c.MaxOutput)
}

// Close ends the master connection and removes its directory. It is safe to
// call twice, and without Open. It fails only if the directory can't be
// removed.
func (r *Runner) Close() error {
	r.opened = false
	return r.shutdown()
}

// validate stops a host that ssh would read as an option or that can't be a
// name.
func (r *Runner) validate() error {
	bad := r.host == "" || strings.HasPrefix(r.host, "-") ||
		strings.ContainsFunc(r.host, func(c rune) bool { return unicode.IsSpace(c) || unicode.IsControl(c) })
	if bad {
		return &domain.ToolError{
			Kind:    domain.KindFailed,
			Message: fmt.Sprintf("The SSH host %q is not valid. Set ssh.host in the site's configuration to an alias from ~/.ssh/config or to user@host.", r.host),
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
		args = append(args, "-o", "ControlMaster=no", "-o", "ControlPath="+r.controlPath())
	}
	return append(args, "--", r.host, line)
}

// startMaster creates the private directory and starts the master connection
// in the background. Its output goes to a file in that directory: a pipe would
// stay open as long as the background master lives, and waiting for it would
// hang.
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
	args = append(args, "-o", "ControlPersist=60", "-o", "ControlPath="+r.controlPath(), "--", r.host)

	runCtx, cancel := context.WithTimeout(ctx, r.openTimeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, r.binary, args...) //nolint:gosec // A fixed program with an argument list: no shell is involved.
	cmd.Stdout, cmd.Stderr = logFile, logFile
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
		return connectError(r.host, lastLine(string(msg)), true)
	}
	return fmt.Errorf("starting the SSH connection: %w", err)
}

// makeSocketDir creates a private directory with a short path. The system's
// temporary directory is used unless it would make the socket path too long,
// which happens on macOS.
func makeSocketDir() (string, error) {
	base := os.TempDir()
	if len(base) > maxSocketDir-len("/w-1234567890") {
		base = "/tmp"
	}
	// MkdirTemp creates the directory with mode 0700.
	return os.MkdirTemp(base, "w-")
}

// checkQuoting sends a command with every character that matters through the
// host's login shell and checks that it arrives unchanged. Login shells such
// as fish and csh read quotes differently. Without this check, wp-agent would
// run a different command than the one it was given. The output may start
// with something the account prints on login.
func (r *Runner) checkQuoting(ctx context.Context) error {
	out, err := r.exec(ctx, []string{"printf", "%s", quoteProbe}, r.openTimeout, maxProbeOutput)
	if err != nil {
		return err
	}
	if out.ExitCode == 0 && strings.HasSuffix(out.Stdout, quoteProbe) {
		return nil
	}
	return &domain.ToolError{
		Kind: domain.KindFailed,
		Message: fmt.Sprintf("The login shell of the account on %q is not POSIX-compatible (fish and csh are not), so quoting would not survive it. "+
			"wp-agent won't run commands through it. Connect as an account whose login shell is sh, bash or zsh.", r.host),
	}
}

// exec runs argv on the host, quoted for a POSIX shell. Exit code 255 is
// resolved here: it is either ssh failing or the remote command ending so.
func (r *Runner) exec(ctx context.Context, argv []string, deadline time.Duration, maxOutput int64) (tools.Output, error) {
	line, err := quote(argv)
	if err != nil {
		return tools.Output{}, &domain.ToolError{Kind: domain.KindFailed, Message: "The command can't be sent to the host.", Err: err}
	}
	out, err := process.Run(ctx, r.binary, r.commandArgs(line+exitSuffix), deadline, maxOutput)
	if err != nil {
		return tools.Output{}, err
	}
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

// sshMessages start the stderr of an ssh client that could not talk to the
// host. ssh prints its own errors first, so a program's error that merely
// mentions them doesn't count.
var sshMessages = []string{
	"ssh: connect to host",
	"ssh: Could not resolve hostname",
	"ssh: Connection",
	"Host key verification failed",
	"Connection closed by",
	"Connection reset by",
	"Connection timed out",
	"Connection refused",
	"client_loop:",
	"packet_write_wait:",
	"kex_exchange_identification:",
	"Timeout, server",
}

// deniedMessage is ssh's own "user@host: Permission denied (publickey)."
var deniedMessage = regexp.MustCompile(`^[^\s@]+@[^\s:]+: Permission denied`)

// connectionLost tells whether a command that ended with 255 lost its
// connection. With a master, "ssh -O check" decides: it works only while the
// master is alive. Without one, only ssh's own messages count. It is wrong to
// say "lost" by mistake, because that ends the run. detail is ssh's last
// message.
func (r *Runner) connectionLost(ctx context.Context, out tools.Output) (lost bool, detail string, err error) {
	detail = lastLine(out.Stderr)
	if !r.multiplexed() || r.dir == "" {
		msg := strings.TrimSpace(out.Stderr)
		for _, prefix := range sshMessages {
			if strings.HasPrefix(msg, prefix) {
				return true, detail, nil
			}
		}
		return deniedMessage.MatchString(msg), detail, nil
	}
	check, err := process.Run(ctx, r.binary, r.controlArgs("check"), checkTimeout, maxProbeOutput)
	if err != nil {
		return false, "", err
	}
	if check.ExitCode == 0 {
		return false, detail, nil
	}
	if detail == "" {
		detail = lastLine(check.Stderr)
	}
	return true, detail, nil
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
	_, _ = process.Run(ctx, r.binary, r.controlArgs("exit"), closeTimeout, maxProbeOutput)
	if err := os.RemoveAll(r.dir); err != nil {
		return fmt.Errorf("removing the SSH control directory: %w", err)
	}
	r.dir = ""
	return nil
}

// connectError builds the error for a connection that could not be made or was
// lost, with a hint for the common causes. detail is ssh's last message.
func connectError(host, detail string, opening bool) *domain.ToolError {
	hint := fmt.Sprintf("Try \"ssh %s\" by hand to see what is wrong.", host)
	switch {
	case strings.Contains(detail, "Permission denied"):
		hint = "Load the key into ssh-agent (ssh-add), because wp-agent never prompts for a password or passphrase."
	case strings.Contains(detail, "Host key verification failed"):
		hint = fmt.Sprintf("Connect once with \"ssh %s\" to accept the host key.", host)
	case strings.Contains(detail, "Could not resolve hostname"):
		hint = "Check ssh.host in the configuration, or the alias in ~/.ssh/config."
	}
	msg := fmt.Sprintf("The SSH connection to %q was lost.", host)
	if opening {
		msg = fmt.Sprintf("Could not connect to %q over SSH.", host)
	}
	te := &domain.ToolError{Kind: domain.KindConnectionLost, Message: msg + " " + hint}
	if detail != "" {
		te.Err = fmt.Errorf("ssh said %q", detail)
	}
	return te
}

// lastLine returns the last non-empty line of s, cut to maxStderrLine runes.
func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	line := strings.TrimSpace(lines[len(lines)-1])
	if r := []rune(line); len(r) > maxStderrLine {
		return string(r[:maxStderrLine]) + "..."
	}
	return line
}
