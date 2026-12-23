package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/arielcr/wp-agent/internal/agent"
	"github.com/arielcr/wp-agent/internal/audit"
	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/render"
	"github.com/arielcr/wp-agent/internal/rules"
	"github.com/arielcr/wp-agent/internal/sanitize"
	"github.com/arielcr/wp-agent/internal/tools"
)

// askOptions are the flags of the ask command.
type askOptions struct {
	config, site   string
	timeout        time.Duration // 0 means the configured one
	model          string        // "" means the configured one
	maxIterations  int           // 0 means the configured one
	strictReadOnly bool
	verbose        bool
	output         outputFlag
	// failOn is accepted so a command line shared with audit works, and ignored.
	failOn   failOnFlag
	approval approvalFlag
}

// askDeps are what ask needs from outside, which tests replace: the tools of
// the site, and the terminal it may ask on.
type askDeps struct {
	wire wireFunc
	// mutating returns the tools of set that can change the site.
	mutating func(set *tools.Set) []agent.Tool
	stdin    io.Reader
	// interactive is whether the run may ask the user: see isInteractive.
	interactive bool
	// stderrTerminal is whether standard error, where the question goes, is a
	// terminal.
	stderrTerminal bool
}

// maxQuestionChars is the longest question ask takes, in characters. The model
// reads it with every turn.
const maxQuestionChars = 4000

func newAskCmd() *cobra.Command {
	opts := askOptions{failOn: failOnFlag(domain.SeverityCritical)}
	cmd := &cobra.Command{
		Use:   "ask [flags] question",
		Short: "Ask a question about a WordPress site",
		Long: `Ask connects to a site and lets a Claude model answer your question by
calling read-only tools of its choice. Fixed rules judge what the tools read,
and the findings that come up are in the report, with the severity the rules
gave them. The model can't change a severity. Rules that none of the model's
calls gave facts for are listed as not evaluated, with the tool that would. The
report goes to standard output, as text or with --output json as JSON, and the
progress to standard error.

With --approval confirm or auto, ask also offers the tools that change the
site: confirm asks you on standard error before each call, and the report lists
every call and what came of it. Only --approval sets this, and
--strict-read-only can't be combined with confirm or auto. auto is refused
for a site that ./.wp-agent.yaml adds: use confirm for it.

Exit codes:
  0  the model answered, whatever the findings (--fail-on is ignored)
  2  usage or configuration error, such as no Claude API credentials
  3  no answer: no connection, or the model ended without one`,
		Example: `  wp-agent ask --site staging "Why is the site slow?"`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkModelFlags(cmd.Flags().Changed, opts.timeout, opts.maxIterations, opts.model); err != nil {
				return err
			}
			deps := askDeps{
				wire: wire, mutating: (*tools.Set).Mutating, stdin: cmd.InOrStdin(),
				interactive: isInteractive(cmd), stderrTerminal: fileIsTerminal(cmd.ErrOrStderr()),
			}
			return runAsk(cmd.Context(), opts, args[0], deps, cmd.OutOrStdout(), cmd.ErrOrStderr())
		},
	}
	f := cmd.Flags()
	f.StringVar(&opts.site, "site", "", "site to ask about (default: WP_AGENT_SITE); not needed when the configuration has only one")
	f.StringVar(&opts.config, "config", "", configFlagHelp)
	f.StringVar(&opts.model, "model", "", "Claude model that answers (default: WP_AGENT_MODEL, then model.name in the configuration)")
	f.IntVar(&opts.maxIterations, "max-iterations", 0, "most model turns, at least 2 (default: WP_AGENT_MAX_ITERATIONS, then limits.max_iterations in the configuration)")
	f.Var(&opts.failOn, "fail-on", "accepted and ignored, so a command line can be shared with audit: ask's exit code depends only on whether there is an answer")
	f.BoolVar(&opts.strictReadOnly, "strict-read-only", false, "don't refresh update data and don't load plugins or the theme")
	f.DurationVar(&opts.timeout, "timeout", 0, "time limit, counted from when the connection is open, including the time you take to answer a confirmation, "+
		"such as 90s or 10m (default: WP_AGENT_TIMEOUT, then limits.timeout in the configuration)")
	f.Var(&opts.approval, "approval", askApprovalHelp)
	f.BoolVar(&opts.verbose, "verbose", false, "log what happens to standard error")
	addOutputFlag(cmd, &opts.output)
	return cmd
}

// frozenRules returns the rules with the clock read once, now. A run evaluates
// them again after every call, and a severity that depends on the date must not
// change between the finding that announces it and the report.
func frozenRules(now func() time.Time) []rules.Rule {
	start := now()
	return rules.All(func() time.Time { return start })
}

// runAsk answers one question about one site. The tools that change the site
// are offered only when --approval allows it, and with confirm each call is
// asked about on the terminal, or denied when the run can't ask. With
// --strict-read-only, --approval must be read-only. Every error it returns is
// an *exitError.
func runAsk(ctx context.Context, opts askOptions, question string, deps askDeps, stdout, stderr io.Writer) error {
	// Cleaned first, as the run cleans it: a question of characters that
	// cleaning removes, such as zero-width spaces, is empty.
	if strings.TrimSpace(sanitize.Text(question)) == "" {
		return usageError(errors.New("the question is empty: write what you want to know about the site"))
	}
	if n := utf8.RuneCountInString(question); n > maxQuestionChars {
		return usageError(fmt.Errorf("the question has %d characters, over the limit of %d: shorten it", n, maxQuestionChars))
	}
	approval := domain.Approval(opts.approval)
	if opts.strictReadOnly && approval != domain.ApprovalReadOnly {
		return usageError(fmt.Errorf("--strict-read-only can't be combined with --approval %s: "+
			"a run that promises not to write can't offer a tool that changes the site. Leave out one of them", approval))
	}
	if approval != domain.ApprovalReadOnly {
		// ctx ends with the first Ctrl-C, after which a plugin update still
		// runs to its end.
		stderr = &syncWriter{w: stderr}
		said := make(chan struct{})
		stop := context.AfterFunc(ctx, func() {
			_, _ = fmt.Fprintln(stderr, interruptNotice)
			close(said)
		})
		defer func() {
			if !stop() {
				<-said // nothing writes after the run
			}
		}()
	}
	session := opts.sessionOptions()
	session.notice = approvalNotice(approval, deps.interactive, deps.stderrTerminal)
	s, err := newSession(ctx, session, deps.wire, stderr)
	if err != nil {
		return err
	}
	defer s.close()

	cfg := s.auditConfig()
	cfg.Approval = approval
	if approval != domain.ApprovalReadOnly {
		cfg.Mutating = deps.mutating(s.set)
	}
	if approval == domain.ApprovalConfirm {
		cfg.Confirmer = confirmer(deps.interactive, deps.stderrTerminal, deps.stdin, stderr, cfg.Site, siteWhere(s.site))
	}
	cfg.OnTool = func(e agent.ToolEvent) { s.progress(render.Call(e, s.color)) }
	asker := audit.New(cfg)
	s.progress(render.Investigating(s.color))
	report := asker.Ask(ctx, question)
	s.progress("")

	if err := writeReport(stdout, report, opts.output); err != nil {
		return err
	}
	if code := askExitCode(report); code != exitOK {
		return &exitError{code: code}
	}
	return nil
}

// sessionOptions returns what the setup of a question needs. It always has a
// model.
func (o askOptions) sessionOptions() sessionOptions {
	return sessionOptions{
		config: o.config, site: o.site, timeout: o.timeout, model: o.model, maxIterations: o.maxIterations,
		strictReadOnly: o.strictReadOnly, verbose: o.verbose, useModel: true, approval: domain.Approval(o.approval),
	}
}
