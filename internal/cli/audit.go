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
	"github.com/arielcr/wp-agent/internal/rules"
	"github.com/arielcr/wp-agent/internal/tools"
)

// auditOptions are the flags of the audit command.
type auditOptions struct {
	config, site   string
	failOn         failOnFlag
	timeout        time.Duration // 0 means the configured one
	noLLM          bool
	strictReadOnly bool
	verbose        bool
}

func newAuditCmd() *cobra.Command {
	opts := auditOptions{failOn: failOnFlag(domain.SeverityCritical)}
	cmd := &cobra.Command{
		Use:   "audit",
		Short: "Check a WordPress site and report what needs attention",
		Long: `Audit connects to a site, runs eight read-only checks and reports what needs
attention. The report goes to standard output and the progress to standard
error.

Exit codes:
  0  no finding at or above --fail-on
  1  at least one finding at or above --fail-on
  2  usage or configuration error
  3  not complete: no connection, or a check failed and nothing reached --fail-on`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if cmd.Flags().Changed("timeout") && opts.timeout <= 0 {
				return usageError(errors.New("--timeout must be greater than 0, such as 90s or 10m"))
			}
			return runAudit(cmd.Context(), opts, wire, cmd.OutOrStdout(), cmd.ErrOrStderr())
		},
	}
	f := cmd.Flags()
	f.StringVar(&opts.site, "site", "", "site to audit; not needed when the configuration has only one")
	f.StringVar(&opts.config, "config", "", "configuration file (default ~/.config/wp-agent/config.yaml)")
	f.BoolVar(&opts.noLLM, "no-llm", false, "only run the checks, without a model or an API key")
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
	if !opts.noLLM {
		return usageError(errors.New("the investigation with a model is not available yet, use --no-llm"))
	}
	cfg, err := config.Load(opts.config)
	if err != nil {
		return usageError(err)
	}
	site, err := cfg.Site(opts.site)
	if err != nil {
		return usageError(err)
	}
	conn, set, err := wire(site, opts.strictReadOnly)
	if err != nil {
		return usageError(err)
	}
	limits := agent.Limits(cfg.Limits)
	if opts.timeout > 0 {
		limits.Timeout = opts.timeout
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
		Limits:        limits,
		Logger:        log,
		OnTool:        func(e agent.ToolEvent) { progress(render.Check(e, color)) },
	}).Audit(ctx)
	progress(render.Baseline(report, color) + "\n")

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
func newLogger(w io.Writer, verbose bool) *slog.Logger {
	if !verbose {
		return slog.New(slog.DiscardHandler)
	}
	return slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{Level: slog.LevelDebug}))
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
