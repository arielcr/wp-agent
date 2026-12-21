package audit

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/agent"
	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/render"
	"github.com/arielcr/wp-agent/internal/rules"
	"github.com/arielcr/wp-agent/internal/tools"
	"github.com/arielcr/wp-agent/internal/wpcli"
)

// A secret that is cut in the middle must be masked too. These tests move one
// along a text, in steps shorter than the secret, so that every length the code
// cuts at falls inside it at some point.
const (
	cutSecret = "Zq7Xv9Kw3Bt5Nm2Hj8Rd4Lp6" //nolint:gosec // Made up.
	secretURL = "mysql://root:" + cutSecret + "@db/wp"
)

// crossing calls check with texts in which cutSecret crosses the character at
// limit, whatever the code puts in front of the text or leaves for an ellipsis.
func crossing(limit int, check func(text string)) {
	for pad := limit - len(secretURL) - 40; pad < limit; pad += 7 {
		check(strings.Repeat("x", max(pad, 0)) + " " + secretURL + strings.Repeat(" more", 20))
	}
}

// leaked returns the first part of cutSecret in text that is longer than three
// characters, or "".
func leaked(text string) string {
	for i := range len(cutSecret) - 3 {
		if part := cutSecret[i : i+4]; strings.Contains(text, part) {
			return part
		}
	}
	return ""
}

func TestCutSecretsDontReachTheReport(t *testing.T) {
	for _, limit := range []int{200, 300, 1000} {
		t.Run(fmt.Sprint(limit), func(t *testing.T) {
			crossing(limit, func(msg string) {
				fatal := domain.LogGroup{Level: domain.LogLevelFatal, Message: msg, Count: 1, LastSeen: testNow}
				report := New(Config{
					Baseline: []agent.Tool{&fakeTool{name: "read_error_log", result: agent.Result{Facts: domain.Facts{
						ErrorLog: &domain.ErrorLogFacts{Groups: []domain.LogGroup{fatal}},
						CodeLoad: &domain.CodeLoadFacts{FatalError: msg},
					}}}},
					Rules: rules.All(clock),
					Now:   clock,
				}).Audit(t.Context())

				require.Len(t, report.Findings, 2)
				require.Empty(t, leaked(fmt.Sprintf("%+v", report)), msg)
			})
		})
	}
}

// oneOutput answers every command with the same output, except those with a
// fixture that the tool needs first.
type oneOutput struct {
	fixtureRunner
	command string
	out     tools.Output
}

func (r oneOutput) Run(ctx context.Context, c tools.Command) (tools.Output, error) {
	if strings.Contains(strings.Join(c.Argv, " "), r.command) {
		return r.out, nil
	}
	return r.fixtureRunner.Run(ctx, c)
}

// headerProber answers with one header.
type headerProber struct{ value string }

func (p headerProber) Get(_ context.Context, path string) (tools.Response, error) {
	return tools.Response{URL: "http://localhost:8080" + path, Status: 200, Header: http.Header{"X-Cache": {p.value}}}, nil
}

// TestCutSecretsDontLeaveATool runs real tools through the recorder. It looks
// at everything they give: content, summary, error, facts and progress line.
func TestCutSecretsDontLeaveATool(t *testing.T) {
	const stamp = "[20-Dec-2026 09:00:00 UTC] "
	tests := []struct {
		name, tool, command string
		limit               int
		output              func(text string) tools.Output
		wantErr             bool
	}{
		{"error excerpt", "check_core_updates", "core check-update", 300, func(s string) tools.Output {
			return tools.Output{ExitCode: 1, Stderr: "Error: " + s}
		}, true},
		{"progress line", "check_core_updates", "core check-update", 100, func(s string) tools.Output {
			return tools.Output{ExitCode: 1, Stderr: "Error: " + s}
		}, true},
		{"fatal error", "check_core_updates", "core check-update", 300, func(s string) tools.Output {
			return tools.Output{ExitCode: 1, Stderr: "PHP Fatal error:  " + s}
		}, true},
		{"crash of the site's code", "list_plugins", "--no-color plugin list", 300, func(s string) tools.Output {
			return tools.Output{ExitCode: 1, Stderr: "PHP Fatal error:  " + s}
		}, false},
		{"output that is not JSON", "check_core_updates", "core check-update", 200, func(s string) tools.Output {
			return tools.Output{Stdout: s}
		}, true},
		{"output that is not a version", "site_info", "core version", 200, func(s string) tools.Output {
			return tools.Output{Stdout: s}
		}, true},
		{"log line in the content", "read_error_log", " tail -c ", 300, func(s string) tools.Output {
			return tools.Output{Stdout: stamp + "PHP Warning:  " + s + "\n"}
		}, false},
		{"log line in the facts", "read_error_log", " tail -c ", 1000, func(s string) tools.Output {
			return tools.Output{Stdout: stamp + "PHP Warning:  " + s + "\n"}
		}, false},
		{"log that can't be read", "read_error_log", " tail -c ", 300, func(s string) tools.Output {
			return tools.Output{ExitCode: 1, Stderr: "tail: " + s}
		}, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			crossing(tc.limit, func(text string) {
				runner := oneOutput{
					fixtureRunner: fixtureRunner{t: t, dir: filepath.Join("..", "tools", "testdata", "wpcli-3.0")},
					command:       tc.command, out: tc.output(text),
				}
				checkToolDoesntLeak(t, tc.tool, tc.wantErr, runner, okProber{})
			})
		})
	}
	t.Run("header value", func(t *testing.T) {
		crossing(1000, func(text string) {
			checkToolDoesntLeak(t, "http_check", false, nil, headerProber{text})
		})
	})
}

func checkToolDoesntLeak(t *testing.T, name string, wantErr bool, runner tools.Runner, prober tools.Prober) {
	t.Helper()
	set := tools.New(tools.Env{Runner: runner, Prober: prober, WP: wpcli.Builder{Path: "/var/www/html"}})
	rec := newRecorder()
	for _, tool := range set.Baseline() {
		if tool.Name() != name {
			continue
		}
		res, err := rec.wrap(tool).Execute(t.Context(), nil)
		require.Equal(t, wantErr, err != nil, "%v", err)

		progress := render.Check(agent.ToolEvent{Name: name, Summary: res.Summary, Err: err}, false)
		seen := fmt.Sprintf("%s\n%s\n%v\n%s\n%+v", res.Content, res.Summary, err, progress, rec.facts.Missing)
		require.Empty(t, leaked(seen), seen)
		if log := rec.facts.ErrorLog; log != nil {
			require.Empty(t, leaked(log.Groups[0].Message), "the facts still had the part of the secret before the cut")
		}
		if page := rec.facts.HomePage; page != nil {
			require.Empty(t, leaked(page.Header.Get("X-Cache")), "the facts still had the part of the secret before the cut")
		}
		return
	}
	assert.Fail(t, "no such tool", name)
}
