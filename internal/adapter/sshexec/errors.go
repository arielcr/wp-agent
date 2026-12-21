package sshexec

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/arielcr/wp-agent/internal/adapter/process"
	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/sanitize"
	"github.com/arielcr/wp-agent/internal/tools"
)

// startMessages start the stderr of an ssh client that could not reach the
// host. It prints them before anything else, so a program's error that merely
// mentions them doesn't count.
var startMessages = []string{
	"ssh: connect to host",
	"ssh: Could not resolve hostname",
	"ssh: Connection",
	"Host key verification failed",
	"Connection closed by",
	"Connection reset by",
	"Connection timed out",
	"kex_exchange_identification:",
}

var (
	// deniedMessage is ssh's own "user@host: Permission denied (publickey)."
	deniedMessage = regexp.MustCompile(`^[^\s@]+@[^\s:]+: Permission denied`)
	// endMessage is what ssh prints when a connection drops during a command.
	// It comes last in stderr, after whatever the program printed.
	endMessage = regexp.MustCompile(`^(Connection to \S+ closed|client_loop:|packet_write_wait:|Timeout, server)`)
)

// looksLikeSSHFailure reads stderr of a command that ended with 255 and tells
// whether ssh itself printed the failure. It is used without a master, where
// "ssh -O check" can't decide.
func looksLikeSSHFailure(stderr string) bool {
	msg := strings.TrimSpace(stderr)
	for _, prefix := range startMessages {
		if strings.HasPrefix(msg, prefix) {
			return true
		}
	}
	return deniedMessage.MatchString(msg) || endMessage.MatchString(lastLine(msg))
}

// connectionLost tells whether a command that ended with 255 lost its
// connection. With a master, "ssh -O check" decides. Commands never open a
// connection of their own (see commandArgs), so a dead master means the
// command didn't run, or was cut off. Without a master, only ssh's own
// messages count. It is wrong to say "lost" by mistake, because that ends the
// run. detail is ssh's last message.
func (r *Runner) connectionLost(ctx context.Context, out tools.Output) (lost bool, detail string, err error) {
	detail = shownLine(out.Stderr)
	if !r.multiplexed() {
		return looksLikeSSHFailure(out.Stderr), detail, nil
	}
	check, err := process.Run(ctx, r.binary, r.controlArgs("check"), r.environ(), checkTimeout, maxProbeOutput)
	if err != nil {
		return false, "", err
	}
	if check.ExitCode == 0 {
		return false, detail, nil
	}
	if detail == "" {
		detail = shownLine(check.Stderr)
	}
	return true, detail, nil
}

// connectError builds the error for a connection that could not be made or was
// lost, with a hint for the common causes. detail is ssh's last message.
func connectError(host, detail string, opening bool) *domain.ToolError {
	hint := fmt.Sprintf("Try \"ssh %s\" by hand to see what is wrong.", host)
	switch {
	case strings.Contains(detail, "Bad configuration option"):
		hint = "wp-agent needs OpenSSH 7.6 or later. Update ssh, or remove the option from your configuration."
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

// lastLine returns the last non-empty line of s.
func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// shownLine is the last line of s the way an error shows it: masked and cut. It
// can come from the host. user@host stays readable although it looks like an
// email address, because it is what the user has to check.
func shownLine(s string) string {
	return sanitize.CutKeepHosts(lastLine(s), maxStderrLine)
}
