package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/arielcr/wp-agent/internal/agent"
	"github.com/arielcr/wp-agent/internal/audit"
	"github.com/arielcr/wp-agent/internal/config"
	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/render"
	"github.com/arielcr/wp-agent/internal/rules"
)

// askOptions are the flags of the ask command.
type askOptions struct {
	config, site   string
	timeout        time.Duration // 0 means the configured one
	model          string        // "" means the configured one
	maxIterations  int           // 0 means the configured one
	strictReadOnly bool
	verbose        bool
}

func newAskCmd() *cobra.Command {
	var opts askOptions
	cmd := &cobra.Command{
		Use:   "ask [flags] question",
		Short: "Ask a question about a WordPress site",
		Long: `Ask connects to a site and lets a Claude model answer your question by
calling read-only tools of its choice. Fixed rules judge what the tools read,
and the findings that come up are in the report, with the severity the rules
gave them. The model can't change a severity. Rules that none of the model's
calls gave facts for are listed as not evaluated, with the tool that would. The
report goes to standard output and the progress to standard error.

Exit codes:
  0  the model answered, whatever the findings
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
	f.StringVar(&opts.site, "site", "", "site to ask about; not needed when the configuration has only one")
	f.StringVar(&opts.config, "config", "", "configuration file (default ~/.config/wp-agent/config.yaml)")
	f.StringVar(&opts.model, "model", "", "Claude model that answers, such as claude-opus-5-5 (default: model.name in the configuration)")
	f.IntVar(&opts.maxIterations, "max-iterations", 0, "most model turns, at least 2 (default: limits.max_iterations in the configuration)")
	f.BoolVar(&opts.strictReadOnly, "strict-read-only", false, "don't refresh update data and don't load plugins or the theme")
	f.DurationVar(&opts.timeout, "timeout", 0, "time limit, counted from when the connection is open, such as 90s or 10m (default: limits.timeout in the configuration)")
	f.BoolVar(&opts.verbose, "verbose", false, "log what happens to standard error")
	return cmd
}

// runAsk answers one question about one site. Every error it returns is an
// *exitError.
func runAsk(ctx context.Context, opts askOptions, question string, wire wireFunc, stdout, stderr io.Writer) error {
	if strings.TrimSpace(question) == "" {
		return usageError(errors.New("the question is empty: write what you want to know about the site"))
	}
	cfg, err := config.Load(opts.config)
	if err != nil {
		return usageError(err)
	}
	site, err := cfg.Site(opts.site)
	if err != nil {
		return usageError(err)
	}
	// The model and its notes are checked before anything connects.
	notes, err := site.ReadNotes()
	if err != nil {
		return usageError(err)
	}
	if opts.model != "" {
		cfg.Model.Name = opts.model
	}
	model, err := newModel(cfg.Model, "")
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
	asker := audit.New(audit.Config{
		Site:          domain.SiteRef{Name: site.Name, URL: site.URL},
		Baseline:      set.Baseline(),
		Investigation: set.Investigation(),
		Rules:         rules.All(time.Now),
		Model:         model,
		Notes:         notes,
		Limits:        limits,
		Logger:        log,
		OnTool:        func(e agent.ToolEvent) { progress(render.Call(e, color)) },
	})
	progress(render.Investigating(color))
	report := asker.Ask(ctx, question)
	progress("")

	if err := render.Text(stdout, report, useColor(stdout)); err != nil {
		return incompleteError(err)
	}
	if code := askExitCode(report); code != exitOK {
		return &exitError{code: code}
	}
	return nil
}
