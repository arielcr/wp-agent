package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/arielcr/wp-agent/internal/agent"
	"github.com/arielcr/wp-agent/internal/audit"
	"github.com/arielcr/wp-agent/internal/config"
	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/render"
	"github.com/arielcr/wp-agent/internal/tools"
)

// auditOptions are the flags of the audit command.
type auditOptions struct {
	config, site   string
	failOn         failOnFlag
	timeout        time.Duration // 0 means the configured one
	model          string        // "" means the configured one
	maxIterations  int           // 0 means the configured one
	noLLM          bool
	strictReadOnly bool
	verbose        bool
	output         outputFlag
	// approval is accepted so a command line shared with ask works, and
	// ignored: audit never offers a mutating tool.
	approval approvalFlag
}

// checkModelFlags checks the flags that audit and ask share: changed says
// which of them the user gave.
func checkModelFlags(changed func(string) bool, timeout time.Duration, maxIterations int, model string) error {
	switch {
	case changed("timeout") && timeout <= 0:
		return usageError(errors.New("--timeout must be greater than 0, such as 90s or 10m"))
	case changed("max-iterations") && maxIterations < config.MinIterations:
		return usageError(errors.New("--max-iterations must be at least 2, so the model has a turn to submit its report"))
	case changed("model") && !config.ValidModelName(model):
		return usageError(errors.New("--model must name a model, such as claude-sonnet-5-5"))
	}
	return nil
}

func newAuditCmd() *cobra.Command {
	opts := auditOptions{failOn: failOnFlag(domain.SeverityCritical)}
	cmd := &cobra.Command{
		Use:   "audit",
		Short: "Check a WordPress site and report what needs attention",
		Long: `Audit connects to a site, runs eight read-only checks and reports what needs
attention. Then a Claude model investigates the causes of the findings with
read-only tools, unless --no-llm is given. The model's explanations are marked
as its own, and it can't change a finding's severity or the exit code. The
report goes to standard output, as text or with --output json as JSON, and the
progress to standard error.

Exit codes:
  0  no finding at or above --fail-on
  1  at least one finding at or above --fail-on
  2  usage or configuration error, such as no Claude API credentials without --no-llm
  3  not complete: no connection, or a check failed and nothing reached --fail-on`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := checkModelFlags(cmd.Flags().Changed, opts.timeout, opts.maxIterations, opts.model); err != nil {
				return err
			}
			return runAudit(cmd.Context(), opts, wire, cmd.OutOrStdout(), cmd.ErrOrStderr())
		},
	}
	f := cmd.Flags()
	f.StringVar(&opts.site, "site", "", "site to audit (default: WP_AGENT_SITE); not needed when the configuration has only one")
	f.StringVar(&opts.config, "config", "", configFlagHelp)
	f.BoolVar(&opts.noLLM, "no-llm", false, "only run the checks, without a model or an API key")
	f.StringVar(&opts.model, "model", "", "Claude model that investigates (default: WP_AGENT_MODEL, then model.name in the configuration)")
	f.IntVar(&opts.maxIterations, "max-iterations", 0, "most model turns in the investigation, at least 2 (default: WP_AGENT_MAX_ITERATIONS, then limits.max_iterations in the configuration)")
	f.Var(&opts.failOn, "fail-on", "lowest severity that makes the exit code 1: info, warning, critical or none")
	f.BoolVar(&opts.strictReadOnly, "strict-read-only", false, "don't refresh update data and don't load plugins or the theme")
	f.DurationVar(&opts.timeout, "timeout", 0, "time limit, counted from when the connection is open, such as 90s or 10m (default: WP_AGENT_TIMEOUT, then limits.timeout in the configuration)")
	f.Var(&opts.approval, "approval", auditApprovalHelp)
	f.BoolVar(&opts.verbose, "verbose", false, "log what happens to standard error")
	addOutputFlag(cmd, &opts.output)
	return cmd
}

// configFlagHelp is the help of --config, which audit and ask share.
const configFlagHelp = "configuration file, read instead of ~/.config/wp-agent/config.yaml and ./.wp-agent.yaml"

// wireFunc is wire's type. Tests give runAudit one that makes fakes.
type wireFunc func(site config.Site, strictReadOnly bool) (connection, *tools.Set, error)

// runAudit audits one site. It never gives the audit a mutating tool, a
// confirmer or an approval mode, whatever --approval says. Every error it
// returns is an *exitError.
func runAudit(ctx context.Context, opts auditOptions, wire wireFunc, stdout, stderr io.Writer) error {
	if a := domain.Approval(opts.approval); a != domain.ApprovalReadOnly {
		_, _ = fmt.Fprintln(stderr, auditApprovalNotice(a))
	}
	s, err := newSession(ctx, opts.sessionOptions(), wire, stderr)
	if err != nil {
		return err
	}
	defer s.close()

	cfg := s.auditConfig()
	cfg.OnTool = func(e agent.ToolEvent) {
		if e.Iteration == 0 {
			s.progress(render.Check(e, s.color))
		} else {
			s.progress(render.Call(e, s.color))
		}
	}
	cfg.OnBaseline = func(r domain.Report) { s.progress(render.Baseline(r, s.color)) }
	cfg.OnInvestigate = func() { s.progress(render.Investigating(s.color)) }
	report := audit.New(cfg).Audit(ctx)
	s.progress("")

	if err := writeReport(stdout, report, opts.output); err != nil {
		return err
	}
	if code := exitCode(report, domain.Severity(opts.failOn)); code != exitOK {
		return &exitError{code: code}
	}
	return nil
}

// sessionOptions returns what the setup of an audit needs.
func (o auditOptions) sessionOptions() sessionOptions {
	return sessionOptions{
		config: o.config, site: o.site, timeout: o.timeout, model: o.model, maxIterations: o.maxIterations,
		strictReadOnly: o.strictReadOnly, verbose: o.verbose,
		useModel: !o.noLLM, credentialsHint: "To audit without a model, add --no-llm",
	}
}

// open opens the connection and logs what it found out about the host.
func open(ctx context.Context, conn connection, log *slog.Logger) error {
	start := time.Now()
	if err := conn.Open(ctx); err != nil {
		if ctx.Err() != nil {
			return errors.New("interrupted while connecting to the site")
		}
		return err
	}
	log.Debug("connected", "duration", time.Since(start))
	if !conn.HasTimeout() {
		log.Debug("the host has no timeout utility, so a command that runs too long is only stopped on this side")
	}
	return nil
}

// failOnFlag is the value of --fail-on. Zero means none.
type failOnFlag domain.Severity

// String implements pflag.Value.
func (f *failOnFlag) String() string {
	if *f == 0 {
		return "none"
	}
	return domain.Severity(*f).String()
}

// Set implements pflag.Value.
func (f *failOnFlag) Set(s string) error {
	if s == "none" {
		*f = 0
		return nil
	}
	sev, err := domain.ParseSeverity(s)
	if err != nil {
		return errors.New("want info, warning, critical or none")
	}
	*f = failOnFlag(sev)
	return nil
}

// Type implements pflag.Value. Help shows it as the kind of value.
func (*failOnFlag) Type() string { return "severity" }

// newLogger returns the logger of --verbose, or one that discards everything.
// Every text it writes is sanitized: the loop logs the parameters of the
// model's calls as they came, and the model can repeat what it read.
func newLogger(w io.Writer, verbose bool) *slog.Logger {
	if !verbose {
		return slog.New(slog.DiscardHandler)
	}
	return slog.New(sanitizingHandler{slog.NewTextHandler(w, &slog.HandlerOptions{Level: slog.LevelDebug})})
}

// useColor reports whether to write color to w: only to a terminal, and not
// when the user set NO_COLOR (see no-color.org).
func useColor(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok || os.Getenv("NO_COLOR") != "" {
		return false
	}
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}
