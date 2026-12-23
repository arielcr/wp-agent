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
	failOn failOnFlag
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
			return runAsk(cmd.Context(), opts, args[0], wire, cmd.OutOrStdout(), cmd.ErrOrStderr())
		},
	}
	f := cmd.Flags()
	f.StringVar(&opts.site, "site", "", "site to ask about (default: WP_AGENT_SITE); not needed when the configuration has only one")
	f.StringVar(&opts.config, "config", "", configFlagHelp)
	f.StringVar(&opts.model, "model", "", "Claude model that answers, such as claude-opus-5-5 (default: WP_AGENT_MODEL, then model.name in the configuration)")
	f.IntVar(&opts.maxIterations, "max-iterations", 0, "most model turns, at least 2 (default: WP_AGENT_MAX_ITERATIONS, then limits.max_iterations in the configuration)")
	f.Var(&opts.failOn, "fail-on", "accepted and ignored, so a command line can be shared with audit: ask's exit code depends only on whether there is an answer")
	f.BoolVar(&opts.strictReadOnly, "strict-read-only", false, "don't refresh update data and don't load plugins or the theme")
	f.DurationVar(&opts.timeout, "timeout", 0, "time limit, counted from when the connection is open, such as 90s or 10m (default: WP_AGENT_TIMEOUT, then limits.timeout in the configuration)")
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

// runAsk answers one question about one site. Every error it returns is an
// *exitError.
func runAsk(ctx context.Context, opts askOptions, question string, wire wireFunc, stdout, stderr io.Writer) error {
	// Cleaned first, as the run cleans it: a question of characters that
	// cleaning removes, such as zero-width spaces, is empty.
	if strings.TrimSpace(sanitize.Text(question)) == "" {
		return usageError(errors.New("the question is empty: write what you want to know about the site"))
	}
	if n := utf8.RuneCountInString(question); n > maxQuestionChars {
		return usageError(fmt.Errorf("the question has %d characters, over the limit of %d: shorten it", n, maxQuestionChars))
	}
	s, err := newSession(ctx, opts.sessionOptions(), wire, stderr)
	if err != nil {
		return err
	}
	defer s.close()

	cfg := s.auditConfig()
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
		strictReadOnly: o.strictReadOnly, verbose: o.verbose, useModel: true,
	}
}
