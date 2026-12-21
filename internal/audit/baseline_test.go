package audit

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/rules"
	"github.com/arielcr/wp-agent/internal/tools"
	"github.com/arielcr/wp-agent/internal/wpcli"
)

// fixtureRunner answers the baseline's commands with output captured from the
// demo site, and with a short error log.
type fixtureRunner struct {
	t   *testing.T
	dir string
}

// fixtureFiles maps a part of a command line to its fixture. The first match
// wins, so the more specific ones come first.
var fixtureFiles = []struct{ command, file string }{
	{"core version", "core_version.txt"},
	{"cli info", "cli_info.json"},
	{"config list", "config_list.json"},
	{"theme list --status=active", "theme_list_active.json"},
	{"theme list", "theme_list.json"},
	{"core check-update", "core_check_update.json"},
	{"plugin list", "plugin_list.json"},
	{"db size", "db_size.json"},
	{"--transients", "option_list_transients.json"},
	{"option list", "option_list.json"},
	{"cron event list", "cron_event_list.json"},
}

func (f fixtureRunner) Run(_ context.Context, c tools.Command) (tools.Output, error) {
	line := strings.Join(c.Argv, " ")
	const entry = "[20-Dec-2026 09:00:00 UTC] PHP Warning:  Undefined variable $x in /srv/acme/index.php on line 1\n"
	switch {
	case strings.Contains(line, " wc -c "):
		return tools.Output{Stdout: "97 " + c.Argv[len(c.Argv)-1] + "\n"}, nil
	case strings.Contains(line, " tail -c "):
		return tools.Output{Stdout: entry}, nil
	}
	for _, fx := range fixtureFiles {
		if strings.Contains(line, fx.command) {
			b, err := os.ReadFile(filepath.Join(f.dir, fx.file))
			require.NoError(f.t, err)
			return tools.Output{Stdout: string(b)}, nil
		}
	}
	f.t.Errorf("unexpected command: %s", line)
	return tools.Output{ExitCode: 1}, nil
}

type okProber struct{}

func (okProber) Get(_ context.Context, path string) (tools.Response, error) {
	return tools.Response{URL: "http://localhost:8080" + path, Status: 200, Header: http.Header{}}, nil
}

// TestBaselineCoversEveryRule runs the real baseline: a new rule whose facts
// no baseline tool gathers would never be evaluated by an audit.
func TestBaselineCoversEveryRule(t *testing.T) {
	tests := []struct {
		version string
		skipped []domain.Skipped
	}{
		{"3.0", []domain.Skipped{}},
		{"2.12", []domain.Skipped{}},
		{"2.10", []domain.Skipped{{RuleID: "blocked-update", Missing: []domain.MissingFact{
			{Kind: domain.FactPluginBlocks, Reason: "WP-CLI version too old"},
			{Kind: domain.FactThemeBlocks, Reason: "WP-CLI version too old"},
		}}}},
	}
	for _, tc := range tests {
		t.Run(tc.version, func(t *testing.T) {
			set := tools.New(tools.Env{
				Runner: fixtureRunner{t: t, dir: filepath.Join("..", "tools", "testdata", "wpcli-"+tc.version)},
				Prober: okProber{},
				WP:     wpcli.Builder{Path: "/var/www/html"},
			})

			report := New(Config{Baseline: set.Baseline(), Rules: rules.All(clock), Now: clock}).Audit(t.Context())

			assert.Equal(t, tc.skipped, report.NotEvaluated)
			assert.NotEmpty(t, report.Findings)
			assert.Equal(t, 8, report.Checks)
		})
	}
}

// bannerRunner is a fixtureRunner on a host that prints text on every login.
type bannerRunner struct{ fixtureRunner }

func (r bannerRunner) Run(ctx context.Context, c tools.Command) (tools.Output, error) {
	out, err := r.fixtureRunner.Run(ctx, c)
	out.Stdout = "Welcome to acme hosting\n\n" + out.Stdout
	return out, err
}

// TestBaselineWithALoginBanner checks that a banner in front of every
// command's output, which the SSH runner drops before it gets here, changes
// nothing either. Not with WP-CLI 2.10: it prints nothing when core is up to
// date, and a banner in front of nothing is no evidence of that.
func TestBaselineWithALoginBanner(t *testing.T) {
	audit := func(runner tools.Runner) domain.Report {
		set := tools.New(tools.Env{Runner: runner, Prober: okProber{}, WP: wpcli.Builder{Path: "/var/www/html"}})
		return New(Config{Baseline: set.Baseline(), Rules: rules.All(clock), Now: clock}).Audit(t.Context())
	}
	for _, version := range []string{"3.0", "2.12"} {
		t.Run(version, func(t *testing.T) {
			plain := fixtureRunner{t: t, dir: filepath.Join("..", "tools", "testdata", "wpcli-"+version)}

			want, got := audit(plain), audit(bannerRunner{plain})

			assert.Equal(t, want.NotEvaluated, got.NotEvaluated)
			assert.Equal(t, want.Findings, got.Findings)
		})
	}
}
