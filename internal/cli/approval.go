package cli

import (
	"context"
	"errors"
	"io"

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

// auditApprovalNotice is what audit says once when --approval asks for more
// than read-only.
func auditApprovalNotice(a domain.Approval) string {
	return "--approval " + a.String() + " changes nothing in audit: audit never offers a tool that changes the site. Use ask for a change."
}

// confirmer returns the Confirmer of an ask with --approval confirm: one that
// asks on the terminal, or one that denies every call when the run can't ask.
// The question goes to stderr, because stdout holds the report.
func confirmer(interactive bool, stdin io.Reader, stderr io.Writer, site domain.SiteRef, where string) agent.Confirmer {
	if !interactive {
		return refuser{}
	}
	return terminal.New(stdin, stderr, site, where)
}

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

// nonInteractiveNotice is what ask says once, at the start, when
// --approval confirm can't ask anything.
const nonInteractiveNotice = "Every change the model asks for will be denied: cannot ask for approval in a non-interactive run " +
	"(--non-interactive, or standard input is not a terminal)."

// errNonInteractive is why a run that can't ask denies every change.
var errNonInteractive = errors.New("cannot ask for approval in a non-interactive run")

// refuser is the Confirmer of a run that can't ask: it denies every call.
type refuser struct{}

// Confirm implements agent.Confirmer.
func (refuser) Confirm(context.Context, agent.Action) (bool, error) { return false, errNonInteractive }
