package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"regexp"
	"time"

	"github.com/spf13/cobra"

	"github.com/arielcr/wp-agent/internal/agent"
	"github.com/arielcr/wp-agent/internal/audit"
	"github.com/arielcr/wp-agent/internal/config"
	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/render"
	"github.com/arielcr/wp-agent/internal/rules"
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
}

// minIterations is the fewest model turns --max-iterations allows: one to
// investigate, and one to submit the report.
const minIterations = 2

// modelName is what --model accepts: a model ID, such as claude-opus-5-5.
var modelName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]*$`)

// checkModelFlags checks the flags that audit and ask share: changed says
// which of them the user gave.
func checkModelFlags(changed func(string) bool, timeout time.Duration, maxIterations int, model string) error {
	switch {
	case changed("timeout") && timeout <= 0:
		return usageError(errors.New("--timeout must be greater than 0, such as 90s or 10m"))
	case changed("max-iterations") && maxIterations < minIterations:
		return usageError(errors.New("--max-iterations must be at least 2, so the model has a turn to submit its report"))
	case changed("model") && !modelName.MatchString(model):
		return usageError(errors.New("--model must name a model, such as claude-opus-5-5"))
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
report goes to standard output and the progress to standard error.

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
	f.StringVar(&opts.site, "site", "", "site to audit; not needed when the configuration has only one")
	f.StringVar(&opts.config, "config", "", "configuration file (default ~/.config/wp-agent/config.yaml)")
	f.BoolVar(&opts.noLLM, "no-llm", false, "only run the checks, without a model or an API key")
	f.StringVar(&opts.model, "model", "", "Claude model that investigates, such as claude-opus-5-5 (default: model.name in the configuration)")
	f.IntVar(&opts.maxIterations, "max-iterations", 0, "most model turns in the investigation, at least 2 (default: limits.max_iterations in the configuration)")
	f.Var(&opts.failOn, "fail-on", "lowest severity that makes the exit code 1: info, warning, critical or none")
	f.BoolVar(&opts.strictReadOnly, "strict-read-only", false, "don't refresh update data and don't load plugins or the theme")
	f.DurationVar(&opts.timeout, "timeout", 0, "time limit, counted from when the connection is open, such as 90s or 10m (default: limits.timeout in the configuration)")
	f.BoolVar(&opts.verbose, "verbose", false, "log what happens to standard error")
	return cmd
}

// wireFunc is wire's type. Tests give runAudit one that makes fakes.
type wireFunc func(site config.Site, strictReadOnly bool) (connection, *tools.Set, error)

// runAudit audits one site. Every error it returns is an *exitError.
func runAudit(ctx context.Context, opts auditOptions, wire wireFunc, stdout, stderr io.Writer) error {
	cfg, err := config.Load(opts.config)
	if err != nil {
		return usageError(err)
	}
	site, err := cfg.Site(opts.site)
	if err != nil {
		return usageError(err)
	}
	// The model and its notes are checked before anything connects.
	var model agent.Model
	var notes string
	if !opts.noLLM {
		if notes, err = site.ReadNotes(); err != nil {
			return usageError(err)
		}
		if opts.model != "" {
			cfg.Model.Name = opts.model
		}
		if model, err = newModel(cfg.Model, "To audit without a model, add --no-llm"); err != nil {
			return usageError(err)
		}
	}
	conn, set, err := wire(site, opts.strictReadOnly)
	if err != nil {
		return usageError(err)
	}
	limits := agent.Limits(cfg.Limits)
	if opts.timeout > 0 {
		limits.Timeout = opts.timeout
	}
	if opts.maxIterations > 0 {
		limits.MaxIterations = opts.maxIterations
	}
	log := newLogger(stderr, opts.verbose)

	// Close works on a connection that never opened, and doesn't need ctx.
	defer func() {
		if err := conn.Close(); err != nil {
			printError(stderr, err)
		}
	}()
	log.Debug("connecting", "site", site.Name, "transport", site.Transport)
	if err := open(ctx, conn, log); err != nil {
		return incompleteError(err)
	}

	color := useColor(stderr)
	progress := func(line string) { _, _ = fmt.Fprintln(stderr, line) }
	report := audit.New(audit.Config{
		Site:          domain.SiteRef{Name: site.Name, URL: site.URL},
		Baseline:      set.Baseline(),
		Investigation: set.Investigation(),
		Rules:         rules.All(time.Now),
		Model:         model,
		Notes:         notes,
		Limits:        limits,
		Logger:        log,
		OnTool: func(e agent.ToolEvent) {
			if e.Iteration == 0 {
				progress(render.Check(e, color))
			} else {
				progress(render.Call(e, color))
			}
		},
		OnBaseline:    func(r domain.Report) { progress(render.Baseline(r, color)) },
		OnInvestigate: func() { progress(render.Investigating(color)) },
	}).Audit(ctx)
	progress("")

	if err := render.Text(stdout, report, useColor(stdout)); err != nil {
		return incompleteError(err)
	}
	if code := exitCode(report, domain.Severity(opts.failOn)); code != exitOK {
		return &exitError{code: code}
	}
	return nil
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
