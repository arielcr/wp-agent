package cli

import (
	"context"
	"errors"
	"io"
	"sync"

	"github.com/arielcr/wp-agent/internal/adapter/terminal"
	"github.com/arielcr/wp-agent/internal/agent"
	"github.com/arielcr/wp-agent/internal/domain"
)

// The help of --approval. Only the flag sets the approval mode: the config
// refuses it in a file and in WP_AGENT_APPROVAL, so nothing but the user's own
// command line can let the model change a site without asking.
const (
	askApprovalHelp = "what the model may do with tools that change the site: read-only offers none, confirm asks you before each call, " +
		"auto runs them without asking. Only this flag sets it, never a config file or an environment variable"
	auditApprovalHelp = "accepted so a command line can be shared with ask, and ignored: audit never offers a tool that changes the site"
)

// approvalFlag is the value of --approval. Its zero value is read-only.
type approvalFlag domain.Approval

// String implements pflag.Value.
func (f *approvalFlag) String() string { return domain.Approval(*f).String() }

// Set implements pflag.Value.
func (f *approvalFlag) Set(s string) error {
	for _, a := range []domain.Approval{domain.ApprovalReadOnly, domain.ApprovalConfirm, domain.ApprovalAuto} {
		if s == a.String() {
			*f = approvalFlag(a)
			return nil
		}
	}
	return errors.New("want read-only, confirm or auto")
}

// Type implements pflag.Value. Help shows it as the kind of value.
func (*approvalFlag) Type() string { return "mode" }

// auditApprovalNotice is what audit says once when --approval asks for more
// than read-only.
func auditApprovalNotice(a domain.Approval) string {
	return "--approval " + a.String() + " changes nothing in audit: audit never offers a tool that changes the site. Use ask for a change."
}

// confirmer returns the Confirmer of an ask with --approval confirm: one that
// asks on the terminal, or one that denies every call, with the reason, when
// the run can't ask. Asking needs both standard input, for the answer, and
// standard error, for the question, to be terminals: stdout holds the report.
func confirmer(interactive, stderrTerminal bool, stdin io.Reader, stderr io.Writer, site domain.SiteRef, where string) agent.Confirmer {
	if err := cantAsk(interactive, stderrTerminal); err != nil {
		return refuser{err}
	}
	return terminal.New(stdin, stderr, site, where)
}

// cantAsk says why a run with --approval confirm can't ask, or is nil when it
// can.
func cantAsk(interactive, stderrTerminal bool) error {
	switch {
	case !interactive:
		return errNonInteractive
	case !stderrTerminal:
		return errQuestionHidden
	}
	return nil
}

// Why a run can't ask, and what ask says once, at the start, when it can't.
var (
	errNonInteractive = errors.New("cannot ask for approval in a non-interactive run")
	errQuestionHidden = errors.New("can't show the question: standard error isn't a terminal")
)

const (
	nonInteractiveNotice = "Every change the model asks for will be denied: cannot ask for approval in a non-interactive run " +
		"(--non-interactive, or standard input is not a terminal)."
	hiddenQuestionNotice = "Every change the model asks for will be denied: can't show the question: standard error isn't a terminal."
	// autoNotice is what ask says once, at the start, with --approval auto.
	autoNotice = "--approval auto: tools that change the site will run without asking you. The report lists every change."
	// interruptNotice is what an ask that offers changes says at the first
	// Ctrl-C: a plugin update that started runs to its end, up to 5 minutes
	// and its runner's grace, then its checks, up to a minute, so the run can
	// take minutes to stop, and a second Ctrl-C ends the program.
	interruptNotice = "Interrupted: finishing the current step. If a plugin update is running, it finishes first, " +
		"with its checks, which can take a few minutes. Press Ctrl-C again to quit without the report."
)

// syncWriter serializes writes to w: the notice of an interruption can come
// at any time, while the run writes its progress.
type syncWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (s *syncWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p)
}

// approvalNotice is the line ask writes at the start for the approval mode,
// or "" when it needs none.
func approvalNotice(a domain.Approval, interactive, stderrTerminal bool) string {
	switch a {
	case domain.ApprovalAuto:
		return autoNotice
	case domain.ApprovalConfirm:
		switch err := cantAsk(interactive, stderrTerminal); {
		case errors.Is(err, errNonInteractive):
			return nonInteractiveNotice
		case errors.Is(err, errQuestionHidden):
			return hiddenQuestionNotice
		}
	}
	return ""
}

// refuser is the Confirmer of a run that can't ask: it denies every call with
// err as the reason.
type refuser struct{ err error }

// Confirm implements agent.Confirmer.
func (r refuser) Confirm(context.Context, agent.Action) (bool, error) { return false, r.err }
