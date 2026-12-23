//go:build integration

package cli

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/testenv"
)

// The demo site. Other tests share it, so these only read from it.
const (
	demoURL = "http://localhost:8080"
	demoSSH = "127.0.0.1:2222"
	demoCLI = "wp-agent-demo-cli"
	// demoSSHD is the container of the demo's SSH server.
	demoSSHD = "wp-agent-demo-sshd"
)

const demoConfig = `sites:
  docker:
    url: http://localhost:8080
    transport: docker
    docker: {container: wp-agent-demo-cli}
    path: /var/www/html
  ssh:
    url: http://localhost:8080
    transport: ssh
    ssh: {host: wp-agent-demo}
    path: /var/www/html
  ssh-banner:
    url: http://localhost:8080
    transport: ssh
    ssh: {host: wpbanner@wp-agent-demo}
    path: /var/www/html
`

// requireDemo skips the test (or fails it, under WP_AGENT_REQUIRE_DEMO=1) when the demo doesn't answer. It never looks at
// the audit itself: a broken audit must fail, not skip.
func requireDemo(t *testing.T) {
	t.Helper()
	client := http.Client{Timeout: 5 * time.Second}
	res, err := client.Get(demoURL)
	if err != nil {
		testenv.Unavailable(t, "the demo site is not running (%v): run `make demo-up`", err)
	}
	_ = res.Body.Close()
}

// demoSSHSetup puts an "ssh" first on PATH that runs the real one with the
// demo's own configuration, so the user's ~/.ssh is never read. It skips the
// test when the demo's SSH server doesn't answer.
func demoSSHSetup(t *testing.T) {
	t.Helper()
	demoSSHSetupWith(t, "")
}

// demoSSHSetupWith is demoSSHSetup with extra lines of configuration before
// the demo's own, which they win over.
func demoSSHSetupWith(t *testing.T, extra string) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", demoSSH, time.Second)
	if err != nil {
		testenv.Unavailable(t, "the demo SSH server is not running (%v): run `make demo-ssh-up`", err)
	}
	_ = conn.Close()
	realSSH, err := exec.LookPath("ssh")
	require.NoError(t, err)
	_, file, _, _ := runtime.Caller(0)
	config := filepath.Join(filepath.Dir(file), "..", "..", "demo", ".ssh", "config")
	require.FileExists(t, config)

	bin := t.TempDir()
	if extra != "" {
		demo, err := os.ReadFile(config) //nolint:gosec // The demo's own configuration.
		require.NoError(t, err)
		config = filepath.Join(bin, "config")
		require.NoError(t, os.WriteFile(config, []byte(extra+"\n"+string(demo)), 0o600)) //nolint:gosec // The path is in the test's own temp directory.
	}
	script := "#!/bin/sh\nexec '" + realSSH + "' -F '" + config + "' \"$@\"\n"
	require.NoError(t, os.WriteFile(filepath.Join(bin, "ssh"), []byte(script), 0o700)) //nolint:gosec // The wrapper must be executable.
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// demoAudit is what an audit of the demo gives that must be the same on every
// run, over every transport.
type demoAudit struct {
	findings []string
	// checks are the progress lines of the checks, without times.
	checks []string
}

// auditDemo audits a site of demoConfig, checks what every run must hold and
// returns the findings and checks. Nothing of the connection may be left.
func auditDemo(t *testing.T, config, site string, flags ...string) demoAudit {
	t.Helper()
	// Short, because the path of the control socket is limited.
	tmp, err := os.MkdirTemp("/tmp", "wpa-e2e-")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(tmp) })
	t.Setenv("TMPDIR", tmp)

	start := time.Now()
	args := append([]string{"audit", "--no-llm", "--verbose", "--config", config, "--site", site}, flags...)
	code, stdout, stderr := runCLI(t.Context(), args...)
	t.Logf("%s took %s\n%s\n%s", site, time.Since(start).Round(time.Millisecond), stderr, stdout)

	assert.Equal(t, 1, code, "the seeded fatal error is critical")
	assert.Contains(t, stdout, "8 checks, ")
	assert.NotContains(t, stdout, "FAILED")
	for name, out := range map[string]string{"stdout": stdout, "stderr": stderr} {
		assert.NotContains(t, out, "acme-cache-entry", "%s has the value of an option", name)
		assert.NotContains(t, out, "acme-sync-state", "%s has the value of an option", name)
		assert.NotContains(t, out, "demo-only-password", "%s has the database password", name)
		assert.NotContains(t, out, "\x1b", "%s has an escape character", name)
	}

	entries, err := os.ReadDir(tmp)
	require.NoError(t, err)
	assert.Empty(t, entries, "the control directory is still there")
	if _, err := exec.LookPath("pgrep"); err == nil {
		assert.Eventually(t, func() bool {
			return exec.Command("pgrep", "-f", tmp).Run() != nil //nolint:gosec // A fixed program and a directory of the test.
		}, 5*time.Second, 100*time.Millisecond, "an ssh process is still running")
	}
	return demoAudit{findings: findings(stdout), checks: checks(stderr)}
}

var (
	checkRe  = regexp.MustCompile(`^  [✓✗!○] `)
	millisRe = regexp.MustCompile(`\d+ ms`)
)

// checks returns the progress lines of the checks in stderr, with times
// replaced, since they differ between runs.
func checks(stderr string) []string {
	var out []string
	for line := range strings.Lines(stderr) {
		if checkRe.MatchString(line) {
			out = append(out, millisRe.ReplaceAllString(strings.TrimSuffix(line, "\n"), "N ms"))
		}
	}
	return out
}

var findingRe = regexp.MustCompile(`(?ms)^(?:CRITICAL|WARNING|INFO) +(.+?)\s+\[rule: ([a-z-]+)\]$`)

// findings lists the rule and title of each finding of a report, in order. The
// titles name the subject of the rules that give several findings. The response
// time is left out: it is the one finding that can differ between two runs.
func findings(report string) []string {
	var out []string
	for _, m := range findingRe.FindAllStringSubmatch(report, -1) {
		if m[2] != "slow-ttfb" {
			out = append(out, m[2]+": "+strings.Join(strings.Fields(m[1]), " "))
		}
	}
	return out
}

// demoWP runs WP-CLI in the demo, as wp-agent does: in the cli context and
// without plugins or the theme, so that no site code runs.
func demoWP(t *testing.T, args ...string) string {
	t.Helper()
	args = append([]string{"exec", demoCLI, "wp", "--path=/var/www/html", "--context=cli", "--skip-plugins", "--skip-themes"}, args...)
	out, err := exec.CommandContext(t.Context(), "docker", args...).Output() //nolint:gosec // A fixed program and the test's own arguments.
	require.NoError(t, err)
	return string(out)
}

// tableState describes every table of the demo but the ones left out: its
// rows, the next ID it gives, and a checksum of its content. The next ID shows
// a row that was added and deleted again, which a count misses: WordPress does
// that when a user logs in and out, and a second process at the same time can
// leave the row behind.
func tableState(t *testing.T, except ...string) string {
	t.Helper()
	// MariaDB, which the demo pins, reads the next ID from the table. MySQL 8
	// caches it in information_schema for up to a day.
	require.Contains(t, demoWP(t, "db", "query", "SELECT VERSION()", "--skip-column-names"), "MariaDB",
		"the next IDs below are live only on MariaDB")
	var rows, tables []string
	for _, table := range strings.Fields(demoWP(t, "db", "tables", "--all-tables")) {
		if !slices.Contains(except, table) {
			rows = append(rows, "SELECT '"+table+"', COUNT(*), (SELECT AUTO_INCREMENT FROM information_schema.TABLES "+
				"WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = '"+table+"') FROM `"+table+"`")
			tables = append(tables, "`"+table+"`")
		}
	}
	require.Greater(t, len(rows), 10, "the demo has WordPress's tables")
	return "table, rows, next ID:\n" + demoWP(t, "db", "query", strings.Join(rows, " UNION ALL "), "--skip-column-names") +
		"checksums:\n" + demoWP(t, "db", "query", "CHECKSUM TABLE "+strings.Join(tables, ", "), "--skip-column-names")
}

// fatalStamp is the date of the seeded fatal error in the demo's log.
var fatalStamp = regexp.MustCompile(`\[(\d{2}-[A-Za-z]{3}-\d{4} \d{2}:\d{2}:\d{2}) UTC\] PHP Fatal error`)

// requireRecentSeed fails when the demo was seeded so long ago that its fatal
// error no longer counts as recent, which would change the exit code. The seed
// dates the error back from when it runs, so running it again fixes that.
func requireRecentSeed(t *testing.T) {
	t.Helper()
	res, err := (&http.Client{Timeout: 5 * time.Second}).Get(demoURL + "/wp-content/debug.log")
	require.NoError(t, err)
	defer res.Body.Close() //nolint:errcheck // Only read.
	log, err := io.ReadAll(res.Body)
	require.NoError(t, err)
	m := fatalStamp.FindSubmatch(log)
	require.NotNil(t, m, "the demo's log has no fatal error: run demo/seed.sh again")
	when, err := time.Parse("02-Jan-2006 15:04:05", string(m[1]))
	require.NoError(t, err)
	// A fatal error is recent for 7 days. An hour is left for the tests.
	if age := time.Since(when); age > 7*24*time.Hour-time.Hour {
		t.Fatalf("the demo's fatal error is %s old, too old to count as recent: run demo/seed.sh again", age.Round(time.Hour))
	}
}

func TestE2EAuditDemo(t *testing.T) {
	requireDemo(t)
	requireRecentSeed(t)
	config := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(config, []byte(demoConfig), 0o600))
	// The options table is where WordPress caches update data, which a
	// normal audit refreshes.
	before := tableState(t, "wp_options")
	var overDocker demoAudit

	t.Run("docker", func(t *testing.T) {
		overDocker = auditDemo(t, config, "docker")
		require.Len(t, overDocker.checks, 8)

		all := strings.Join(overDocker.findings, "\n")
		for _, rule := range []string{
			"autoload-size", "blocked-update", "cache-overlap", "public-error-log",
			"recent-fatal-errors", "leftover-tables", "orphaned-cron",
		} {
			assert.Contains(t, all, rule+": ")
		}
		assert.Equal(t, overDocker, auditDemo(t, config, "docker"), "two runs give the same findings")
	})
	t.Run("ssh", func(t *testing.T) {
		demoSSHSetup(t)

		assert.Equal(t, overDocker, auditDemo(t, config, "ssh"), "both transports give the same findings")
	})
	t.Run("ssh with a login banner", func(t *testing.T) {
		demoSSHSetup(t)

		// The banner would be log entries and error text if it got through.
		assert.Equal(t, overDocker, auditDemo(t, config, "ssh-banner"), "a login banner changes nothing")
	})
	t.Run("strict read-only, with stale update data", func(t *testing.T) {
		// Tests in other packages refresh the update data.
		testenv.HoldDemoStill(t)
		// Without update data, WordPress refreshes it whenever wp-admin loads,
		// as it does for data older than 12 hours. WP-CLI loads wp-admin when
		// it runs a command as an administrator.
		for _, name := range []string{"update_core", "update_plugins", "update_themes"} {
			demoWP(t, "transient", "delete", name, "--network")
		}
		still := tableState(t)

		auditDemo(t, config, "docker", "--strict-read-only")

		assert.Equal(t, still, tableState(t), "a strict audit writes nothing, the options table included")
	})
	assert.Equal(t, before, tableState(t, "wp_options"), "an audit writes no row, not even one that it deletes again")
}

// demoReport explains the demo's autoload-size finding.
const demoReport = `{"summary":"Options of a removed cache plugin fill the autoload.",` +
	`"explanations":[{"finding_id":"autoload-size","cause":"The acme_cache_ options make up 1.9 MB, and no installed code uses the prefix.",` +
	`"recommendation":"Back up the database, then delete the acme_cache_ options."}]}`

// TestE2EInvestigateDemo runs the investigation against the demo with a fake
// model: the calls it scripts run on the real site, over every transport. No
// request leaves this machine.
func TestE2EInvestigateDemo(t *testing.T) {
	requireDemo(t)
	requireRecentSeed(t)
	config := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(config, []byte(demoConfig), 0o600))

	for _, site := range []string{"docker", "ssh"} {
		t.Run(site, func(t *testing.T) {
			if site == "ssh" {
				demoSSHSetup(t)
			}
			tmp, err := os.MkdirTemp("/tmp", "wpa-e2e-")
			require.NoError(t, err)
			t.Cleanup(func() { _ = os.RemoveAll(tmp) })
			t.Setenv("TMPDIR", tmp)
			_, plain, _ := runCLI(t.Context(), "audit", "--no-llm", "--config", config, "--site", site)
			api := newFakeClaude(t,
				toolUse(1, "find_in_code", `{"text":"acme_cache_"}`),
				toolUse(2, "list_autoloaded_options", `{"prefix":"acme_cache_","limit":3}`),
				toolUse(3, "submit_report", demoReport),
			)

			code, stdout, stderr := runCLI(t.Context(), "audit", "--config", config, "--site", site)
			t.Logf("%s\n%s", stderr, stdout)

			assert.Equal(t, 1, code, "the seeded fatal error is critical")
			assert.Equal(t, findings(plain), findings(stdout), "the model changes no finding")
			assert.Contains(t, stderr, "Investigating\n"+
				"  → find_in_code(\"acme_cache_\")      no matches in installed code\n"+
				"  → list_autoloaded_options(prefix=\"acme_cache_\", limit=3)  ")
			assert.Contains(t, stdout, "Cause, per the model: The acme_cache_ options make up 1.9 MB")
			assert.Contains(t, stdout, "\n  Complete. claude-sonnet-5-5 took 3 turns")
			require.Equal(t, 3, api.count())
			search := string(api.request(1).Messages[2].Content[0])
			assert.Contains(t, search, "no matches in installed code", "the real search ran on the site")
			for name, out := range map[string]string{"stdout": stdout, "stderr": stderr} {
				assert.NotContains(t, out, "acme-cache-entry", "%s has the value of an option", name)
				assert.NotContains(t, out, "\x1b", "%s has an escape character", name)
			}
			if site == "docker" {
				var first struct {
					Text string `json:"text"`
				}
				require.NoError(t, json.Unmarshal(api.request(0).Messages[0].Content[0], &first))
				t.Logf("first message:\n%s", first.Text)
			}
		})
	}
}

// TestE2EAskDemo runs ask against the demo with a fake model: the model calls
// db_overview on the real site, and the autoload finding is appended to that
// result. No request leaves this machine.
func TestE2EAskDemo(t *testing.T) {
	requireDemo(t)
	requireRecentSeed(t)
	config := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(config, []byte(demoConfig), 0o600))
	tmp, err := os.MkdirTemp("/tmp", "wpa-e2e-")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(tmp) })
	t.Setenv("TMPDIR", tmp)
	api := newFakeClaude(t,
		toolUse(1, "db_overview", `{}`),
		toolUse(2, "submit_report", `{"summary":"The autoloaded options are too big.",`+
			`"explanations":[{"finding_id":"autoload-size","cause":"acme_cache_ options fill them.","recommendation":""}]}`),
	)

	code, stdout, stderr := runCLI(t.Context(), "ask", "--config", config, "--site", "docker", "Why is the database so heavy?")
	t.Logf("%s\n%s", stderr, stdout)

	assert.Equal(t, 0, code, "an answer, whatever the findings")
	require.Equal(t, 2, api.count())
	result := string(api.request(1).Messages[2].Content[0])
	assert.Contains(t, result, "wp-agent's rules found")
	assert.Contains(t, result, "Finding autoload-size (warning), from rule autoload-size", "the real result of db_overview completed the facts")
	assert.Equal(t, 1, strings.Count(result, "Finding autoload-size"))
	assert.Contains(t, stdout, "Question about docker")
	assert.Contains(t, stdout, "WARNING   Autoloaded options are ")
	assert.Contains(t, stdout, "Cause, per the model: acme_cache_ options fill them.")
	assert.Contains(t, stdout, "Not evaluated in this run")
	assert.NotContains(t, stdout, "CRITICAL", "read_error_log was never called, so the fatal error is not a finding")
	assert.Regexp(t, `\n  needs read_error_log +recent-fatal-errors, public-error-log\n`, stdout, "one line per tool that wasn't called")
	assert.Contains(t, stdout, "\n  For a full check, run wp-agent audit: it runs the tools that every rule needs.\n")
	for name, out := range map[string]string{"stdout": stdout, "stderr": stderr, "result": result} {
		assert.NotContains(t, out, "acme-cache-entry", "%s has the value of an option", name)
		assert.NotContains(t, out, "\x1b", "%s has an escape character", name)
	}
	entries, err := os.ReadDir(tmp)
	require.NoError(t, err)
	assert.Empty(t, entries, "the control directory is still there")
}

// TestE2EAuditDemoJSON audits the demo with --output json, and parses what
// standard output holds: one document, with the findings the text report has.
func TestE2EAuditDemoJSON(t *testing.T) {
	requireDemo(t)
	requireRecentSeed(t)
	config := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(config, []byte(demoConfig), 0o600))

	code, stdout, stderr := runCLI(t.Context(), "audit", "--no-llm", "--config", config, "--site", "docker", "--output", "json")

	assert.Equal(t, 1, code, "the seeded fatal error is critical: %s", stderr)
	var doc struct {
		SchemaVersion int    `json:"schema_version"`
		Mode          string `json:"mode"`
		Checks        int    `json:"checks"`
		PlannedChecks int    `json:"planned_checks"`
		Findings      []struct {
			RuleID   string `json:"rule_id"`
			Severity string `json:"severity"`
		} `json:"findings"`
		Investigation struct {
			Status string `json:"status"`
		} `json:"investigation"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &doc), stdout)
	assert.Equal(t, 1, doc.SchemaVersion)
	assert.Equal(t, "audit", doc.Mode)
	assert.Equal(t, 8, doc.Checks)
	assert.Equal(t, 8, doc.PlannedChecks)
	assert.Equal(t, "skipped", doc.Investigation.Status)
	var fatal bool
	for _, f := range doc.Findings {
		assert.Contains(t, []string{"critical", "warning", "info"}, f.Severity)
		fatal = fatal || (f.RuleID == "recent-fatal-errors" && f.Severity == "critical")
	}
	assert.True(t, fatal, "the seeded fatal error: %s", stdout)
	assert.NotContains(t, stdout, "demo-only-password")
	assert.NotContains(t, stdout, "\x1b")
}

// TestE2EInitDemo sets up the demo site with init, from scripted answers,
// then audits with the file it wrote. The configuration is in a temporary
// directory.
func TestE2EInitDemo(t *testing.T) {
	requireDemo(t)
	requireRecentSeed(t)
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	answers := "demo\ndocker\n" + demoCLI + "\n/var/www/html\n" + demoURL + "\n"

	var out strings.Builder
	err := runInit(t.Context(), initOptions{}, defaultInitDeps(), strings.NewReader(answers), &out)

	require.NoError(t, err, out.String())
	t.Log(out.String())
	assert.Contains(t, out.String(), "Connected. WordPress ")
	path := filepath.Join(xdg, "wp-agent", "config.yaml")
	require.FileExists(t, path)
	auditDemo(t, path, "demo")
}
