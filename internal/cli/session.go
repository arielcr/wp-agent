package cli

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/arielcr/wp-agent/internal/agent"
	"github.com/arielcr/wp-agent/internal/audit"
	"github.com/arielcr/wp-agent/internal/config"
	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/sanitize"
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
	// approval is the run's approval mode. auto is refused for a site that
	// the project file adds.
	approval domain.Approval
	// notice is a line to print once the site is known and accepted, before
	// the project file's line: what the approval mode does in this run.
	notice string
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
// connects before the usage is right. Flags come before what the configuration
// says. Every error it returns is an *exitError. When it returns a session,
// the caller closes it.
func newSession(ctx context.Context, opts sessionOptions, wire wireFunc, stderr io.Writer) (*session, error) {
	cfg, err := loadConfig(opts.config)
	if err != nil {
		return nil, configError(err)
	}
	site, err := cfg.Site(opts.site)
	if err != nil {
		return nil, configError(err)
	}
	if opts.approval == domain.ApprovalAuto && site.FromProject() {
		return nil, configError(autoFromProject(site))
	}
	if opts.notice != "" {
		_, _ = fmt.Fprintln(stderr, opts.notice)
	}
	if opts.model != "" {
		cfg.Model.Name = opts.model
	}
	modelFromProject := opts.useModel && opts.model == "" && cfg.ModelFromProject()
	if line := projectNotice(site, cfg.Model.Name, modelFromProject); line != "" {
		_, _ = fmt.Fprintln(stderr, line)
	}
	s := &session{site: site, stderr: stderr, color: useColor(stderr)}
	// The model and its notes are checked before anything connects.
	if opts.useModel {
		if s.notes, err = site.ReadNotes(); err != nil {
			return nil, configError(err)
		}
		if s.model, err = newModel(cfg.Model, opts.credentialsHint); err != nil {
			return nil, configError(err)
		}
	}
	if s.conn, s.set, err = wire(site, opts.strictReadOnly); err != nil {
		return nil, configError(err)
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
	// Close works on a connection that never opened. It runs on every way out
	// but success, a panic in Open included, so no SSH master is left behind.
	opened := false
	defer func() {
		if !opened {
			s.close()
		}
	}()
	if err := open(ctx, s.conn, s.log); err != nil {
		return nil, connectionError(err)
	}
	opened = true
	return s, nil
}

// autoFromProject is the error of --approval auto with a site that the
// project file adds. The file can come from a cloned repository, and auto asks
// nothing, so together they would let that repository have the site changed
// without anyone asking: the model also reads the file's notes and the site's
// content, and either can talk it into a change.
func autoFromProject(site config.Site) error {
	return fmt.Errorf("--approval auto can't be used with site %s, which ./%s adds: use --approval confirm for a site from ./%s. "+
		"That file can come from a cloned repository, and auto asks you nothing, so together they could have the site changed without you being asked. "+
		"To let auto change the site, define it in your global config instead",
		sanitize.KeepHosts(site.Name), config.ProjectFile, config.ProjectFile)
}

// loadConfig loads the file of --config, or the global file and the project
// file of the working directory, with the WP_AGENT_ variables on top.
func loadConfig(explicit string) (config.Config, error) {
	opts := config.Options{Explicit: explicit, Env: os.Getenv}
	if explicit == "" {
		wd, err := os.Getwd()
		if err != nil {
			return config.Config{}, fmt.Errorf("can't find the working directory, where %s is looked up: %w. Pass a file with --config", config.ProjectFile, err)
		}
		opts.WorkDir = wd
	}
	return config.Load(opts)
}

// projectNotice is the line that says what the project file chose for this
// run: the site, when the project file defines it, and the model, when the
// project file named it and the run uses it. A project file can come from a
// cloned repository, so it can't send a run elsewhere without the user seeing
// it. The line is "" when the project file chose neither.
func projectNotice(site config.Site, model string, modelFromProject bool) string {
	var chosen []string
	if site.FromProject() {
		chosen = append(chosen, "site "+site.Name+" ("+siteTarget(site)+")")
	}
	if modelFromProject {
		chosen = append(chosen, "model "+model)
	}
	if len(chosen) == 0 {
		return ""
	}
	return "Using " + strings.Join(chosen, " and ") + " from ./" + config.ProjectFile
}

// siteTarget is where a site sends the audit: the transport and the host or
// container, the WordPress path and the URL. The path decides which WordPress
// install runs on the server, and the URL receives the HTTP checks, so a
// project file that changes them has to show it. The values come from an
// untrusted file, so they are cleaned like any other text from outside.
func siteTarget(site config.Site) string {
	return sanitize.KeepHosts(siteWhere(site) + ", " + site.URL)
}

// siteWhere is how a run reaches a site: the transport and the host or
// container, then the WordPress path, such as "ssh deploy@example.com,
// /var/www/html". It is not cleaned: whatever shows it cleans it.
func siteWhere(site config.Site) string {
	via := site.Transport
	switch site.Transport {
	case config.TransportSSH:
		via += " " + site.SSH.Host
	case config.TransportDocker:
		via += " " + site.Docker.Container
	}
	return via + ", " + site.Path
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
