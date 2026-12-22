package cli

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"time"

	"github.com/arielcr/wp-agent/internal/agent"
	"github.com/arielcr/wp-agent/internal/audit"
	"github.com/arielcr/wp-agent/internal/config"
	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/render"
	"github.com/arielcr/wp-agent/internal/tools"
)

// sessionOptions are what audit and ask both need to set up a run.
type sessionOptions struct {
	config, site   string
	timeout        time.Duration // 0 means the configured one
	model          string        // "" means the configured one
	maxIterations  int           // 0 means the configured one
	strictReadOnly bool
	verbose        bool
	// useModel is false for a run without a model: no notes, no credentials.
	useModel bool
	// credentialsHint is what the error for missing credentials adds: how to
	// run without them, when the command can.
	credentialsHint string
}

// session is a run of audit or ask between its setup and its report: the site,
// its tools and open connection, the model and the run's limits.
type session struct {
	site   config.Site
	conn   connection
	set    *tools.Set
	model  agent.Model // nil when the run has no model
	notes  string
	limits agent.Limits
	log    *slog.Logger
	stderr io.Writer
	// color is whether progress lines may use color.
	color bool
}

// newSession loads the configuration, picks the site, checks the model and its
// notes, builds the tools and opens the connection, in that order: nothing
// connects before the usage is right. Every error it returns is an
// *exitError. When it returns a session, the caller closes it.
func newSession(ctx context.Context, opts sessionOptions, wire wireFunc, stderr io.Writer) (*session, error) {
	cfg, err := config.Load(opts.config)
	if err != nil {
		return nil, usageError(err)
	}
	site, err := cfg.Site(opts.site)
	if err != nil {
		return nil, usageError(err)
	}
	s := &session{site: site, stderr: stderr, color: useColor(stderr)}
	// The model and its notes are checked before anything connects.
	if opts.useModel {
		if s.notes, err = site.ReadNotes(); err != nil {
			return nil, usageError(err)
		}
		if opts.model != "" {
			cfg.Model.Name = opts.model
		}
		if s.model, err = newModel(cfg.Model, opts.credentialsHint); err != nil {
			return nil, usageError(err)
		}
	}
	if s.conn, s.set, err = wire(site, opts.strictReadOnly); err != nil {
		return nil, usageError(err)
	}
	s.limits = agent.Limits(cfg.Limits)
	if opts.timeout > 0 {
		s.limits.Timeout = opts.timeout
	}
	if opts.maxIterations > 0 {
		s.limits.MaxIterations = opts.maxIterations
	}
	s.log = newLogger(stderr, opts.verbose)

	s.log.Debug("connecting", "site", site.Name, "transport", site.Transport)
	if err := open(ctx, s.conn, s.log); err != nil {
		// Close works on a connection that never opened.
		s.close()
		return nil, incompleteError(err)
	}
	return s, nil
}

// close closes the connection and prints why when that fails. It doesn't need
// ctx, so it works after an interruption.
func (s *session) close() {
	if err := s.conn.Close(); err != nil {
		printError(s.stderr, err)
	}
}

// auditConfig is the part of audit.Config that comes from the session. The
// command adds its own callbacks.
func (s *session) auditConfig() audit.Config {
	return audit.Config{
		Site:          domain.SiteRef{Name: s.site.Name, URL: s.site.URL},
		Baseline:      s.set.Baseline(),
		Investigation: s.set.Investigation(),
		Rules:         frozenRules(time.Now),
		Model:         s.model,
		Notes:         s.notes,
		Limits:        s.limits,
		Logger:        s.log,
	}
}

// progress writes one line of progress to standard error.
func (s *session) progress(line string) { _, _ = fmt.Fprintln(s.stderr, line) }

// writeReport writes the report to standard output. Every error it returns is
// an *exitError.
func writeReport(stdout io.Writer, report domain.Report) error {
	if err := render.Text(stdout, report, useColor(stdout)); err != nil {
		return incompleteError(err)
	}
	return nil
}
