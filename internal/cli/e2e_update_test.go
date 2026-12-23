//go:build integration

package cli

import (
	"bytes"
	"context"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/testenv"
	"github.com/arielcr/wp-agent/internal/tools"
)

const (
	demoPath = "/var/www/html"
	// demoBackups is where WordPress moves a plugin while it updates it. It
	// leaves the directory behind, empty.
	demoBackups = demoPath + "/wp-content/upgrade-temp-backup"
	// demoCache is where WP-CLI keeps the plugins it downloaded.
	demoCache = "/tmp/.wp-cli/cache/plugin"
)

// transient reports whether an option is a transient. The update of a plugin
// and its restore write only those where WordPress caches update data, which
// audits refresh too (see the design's 7.3). Other transients expire and come
// back on the next load of WordPress, which can happen meanwhile.
func transient(name string) bool {
	return strings.HasPrefix(name, "_transient_") || strings.HasPrefix(name, "_site_transient_")
}

// unhex decodes the hex that MariaDB's HEX() printed.
func unhex(s string) string {
	b, err := hex.DecodeString(s)
	if err != nil {
		return s
	}
	return string(b)
}

// demoRun runs a program in the demo's WP-CLI container as its own user, the
// site's, with ctx: a cleanup has no t.Context().
func demoRun(ctx context.Context, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, "docker", append([]string{"exec", demoCLI}, args...)...) //nolint:gosec // A fixed program and the test's own arguments.
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("%s: %w: %s", strings.Join(args, " "), err, stderr.String())
	}
	return string(out), nil
}

// demoQuery runs SQL in the demo's database and returns its rows, without
// the column names.
func demoQuery(ctx context.Context, sql string) (string, error) {
	return demoRun(ctx, "wp", "--path="+demoPath, "--context=cli", "--skip-plugins", "--skip-themes",
		"db", "query", sql, "--skip-column-names")
}

// optionRow is one row of wp_options, with its texts in hex, so no SQL is
// written from them.
type optionRow struct{ id, autoload, value string }

// demoState is what the update of a plugin could change, and what the
// test puts back.
type demoState struct {
	// files has a line for every entry of the site: its mode, owner and name,
	// and the size and MD5 of each file. A directory's size depends on the
	// filesystem, so it is left out.
	files string
	// options are the transients, kept whole to put them back, and sums
	// every row of wp_options, both by the name in hex.
	options map[string]optionRow
	sums    map[string]string
	// nextOption is the next ID of wp_options.
	nextOption string
	// tables is tableState: every table's rows, next ID and checksum.
	tables  string
	cached  []string
	backups bool
}

func readDemo(t *testing.T) demoState {
	t.Helper()
	ctx := context.Background()
	var s demoState
	var err error
	s.files, err = demoRun(ctx, "sh", "-c", "cd "+demoPath+" && { "+
		"find . -type d -exec stat -c '%A %u:%g %n' {} + && "+
		"find . ! -type d -exec stat -c '%A %u:%g %s %n' {} + && "+
		"find . -type f -exec md5sum {} + ; } | sort")
	require.NoError(t, err)
	require.Greater(t, strings.Count(s.files, "\n"), 1000, "the site's files")

	s.sums, err = optionSums(ctx)
	require.NoError(t, err)
	full, err := demoQuery(ctx, "SELECT HEX(option_name), option_id, HEX(autoload), HEX(option_value) FROM wp_options "+
		"WHERE LEFT(option_name, 11) = '_transient_' OR LEFT(option_name, 16) = '_site_transient_'")
	require.NoError(t, err)
	s.options = map[string]optionRow{}
	for line := range strings.Lines(full) {
		f := strings.Split(strings.TrimSuffix(line, "\n"), "\t")
		require.Len(t, f, 4, line)
		_, err := strconv.ParseUint(f[1], 10, 64)
		require.NoError(t, err, line)
		s.options[f[0]] = optionRow{id: f[1], autoload: f[2], value: f[3]}
	}
	require.NotEmpty(t, s.options, "the demo has update data")
	s.nextOption, err = demoQuery(ctx, "SELECT AUTO_INCREMENT FROM information_schema.TABLES "+
		"WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'wp_options'")
	require.NoError(t, err)
	s.nextOption = strings.TrimSpace(s.nextOption)
	s.tables = tableState(t)

	cached, err := demoRun(ctx, "sh", "-c", "ls "+demoCache+" 2>/dev/null || true")
	require.NoError(t, err)
	s.cached = strings.Fields(cached)
	_, err = demoRun(ctx, "test", "-e", demoBackups)
	s.backups = err == nil
	return s
}

// optionSums returns every row of wp_options by its name in hex: its ID,
// autoload and the MD5 of its value.
func optionSums(ctx context.Context) (map[string]string, error) {
	rows, err := demoQuery(ctx, "SELECT HEX(option_name), option_id, autoload, MD5(option_value) FROM wp_options")
	if err != nil {
		return nil, err
	}
	sums := map[string]string{}
	for line := range strings.Lines(rows) {
		name, rest, ok := strings.Cut(strings.TrimSuffix(line, "\n"), "\t")
		if !ok {
			return nil, fmt.Errorf("a row of wp_options without columns: %q", line)
		}
		sums[name] = rest
	}
	return sums, nil
}

// changedOptions returns the names, in hex, of the rows of wp_options that
// differ between two states, added and removed ones included.
func changedOptions(before, after map[string]string) []string {
	var names []string
	for name, sum := range after {
		if before[name] != sum {
			names = append(names, name)
		}
	}
	for name := range before {
		if _, ok := after[name]; !ok {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

// putBack makes the demo as before was: akismet at 5.0, with its files, the
// transients' rows as they were, with their IDs, and the next ID, no
// directory of temporary backups if there was none, and no new download in
// WP-CLI's cache. Every step runs, even when one fails. It logs the rows it
// put back.
func putBack(t *testing.T, before demoState) {
	t.Helper()
	ctx := context.Background()
	version, err := demoRun(ctx, "wp", "--path="+demoPath, "--context=cli", "--skip-plugins", "--skip-themes", "plugin", "get", "akismet", "--field=version")
	if err != nil || strings.TrimSpace(version) != "5.0" {
		if _, err := demoRun(ctx, "wp", "--path="+demoPath, "--context=cli", "plugin", "install", "akismet", "--version=5.0", "--force"); err != nil {
			t.Errorf("put akismet 5.0 back: %v", err)
		}
	}
	if !before.backups {
		if _, err := demoRun(ctx, "sh", "-c", "rmdir "+demoBackups+"/plugins "+demoBackups+" 2>/dev/null || true"); err != nil {
			t.Errorf("remove the directory of temporary backups: %v", err)
		}
	}
	if cached, err := demoRun(ctx, "sh", "-c", "ls "+demoCache+" 2>/dev/null || true"); err == nil {
		for _, f := range strings.Fields(cached) {
			if !slices.Contains(before.cached, f) {
				if _, err := demoRun(ctx, "rm", "-f", demoCache+"/"+f); err != nil {
					t.Errorf("remove WP-CLI's download %s: %v", f, err)
				}
			}
		}
	}

	now, err := optionSums(ctx)
	if err != nil {
		t.Errorf("read the options: %v", err)
		return
	}
	var sql, names []string
	for _, name := range changedOptions(before.sums, now) {
		names = append(names, unhex(name))
		if !transient(unhex(name)) {
			t.Errorf("the option %q changed, and it isn't a transient: put it back by hand", unhex(name))
			continue
		}
		sql = append(sql, "DELETE FROM wp_options WHERE option_name = UNHEX('"+name+"')")
		if row, ok := before.options[name]; ok {
			sql = append(sql, fmt.Sprintf("INSERT INTO wp_options (option_id, option_name, option_value, autoload) "+
				"VALUES (%s, UNHEX('%s'), UNHEX('%s'), UNHEX('%s'))", row.id, name, row.value, row.autoload))
		}
	}
	t.Logf("rows of wp_options put back: %q", names)
	sql = append(sql, "ALTER TABLE wp_options AUTO_INCREMENT = "+before.nextOption)
	if _, err := demoQuery(ctx, strings.Join(sql, "; ")); err != nil {
		t.Errorf("put the update data back: %v", err)
	}
}

// TestE2EUpdatePluginDemo updates akismet, the demo's old plugin, with ask
// --approval confirm, a fake model and the terminal's question answered with
// a scripted yes: the real update_plugin, over the docker transport. Then it
// installs akismet 5.0 again with the command the result gives, and puts back
// what the update wrote, so that the demo, which other tests share, is as the
// seed left it: every file of the site, akismet's included, every row of the
// database and every table's next ID. The update writes only update data, in
// three transients of wp_options, an empty directory for temporary backups,
// and WP-CLI's download of the new version. It holds the demo still meanwhile.
func TestE2EUpdatePluginDemo(t *testing.T) {
	requireDemo(t)
	requireRecentSeed(t)
	testenv.HoldDemoStill(t)
	version, err := demoRun(t.Context(), "wp", "--path="+demoPath, "--context=cli", "--skip-plugins", "--skip-themes", "plugin", "get", "akismet", "--field=version")
	require.NoError(t, err)
	require.Equal(t, "5.0", strings.TrimSpace(version), "the seed pins akismet 5.0: run demo/seed.sh")
	before := readDemo(t)
	restore := sync.OnceFunc(func() { putBack(t, before) })
	t.Cleanup(restore) // also when the test fails halfway

	config := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(config, []byte(demoConfig), 0o600))
	api := newFakeClaude(t,
		toolUse(1, "update_plugin", `{"plugin":"akismet"}`),
		toolUse(2, "submit_report", `{"summary":"akismet is updated."}`),
	)
	deps := askDeps{
		wire: wire, mutating: (*tools.Set).Mutating, stdin: typed("y"),
		interactive: true, stderrTerminal: true,
	}
	opts := askOptions{config: config, site: "docker", approval: approvalFlag(domain.ApprovalConfirm), failOn: failOnFlag(domain.SeverityCritical)}
	var stdout, stderr bytes.Buffer

	err = runAsk(t.Context(), opts, "Update akismet.", deps, &stdout, &stderr)

	t.Logf("stderr:\n%s\nstdout:\n%s", stderr.String(), stdout.String())
	require.NoError(t, err)
	prompt := regexp.MustCompile(`\n  Site        docker \(docker wp-agent-demo-cli, /var/www/html, http://localhost:8080\)\n` +
		`  Tool        update_plugin\n` +
		`  Action      Update the plugin akismet from 5\.0 to (\d[0-9A-Za-z.-]*)\. No backup is made\. ` +
		`To go back: wp plugin install akismet --version=5\.0 --force \(works only for plugins from WordPress\.org\)\.\n` +
		`  Parameters  plugin: akismet\n` +
		`Run it\? Only y or yes runs it \[y/N\]: `).FindStringSubmatch(stderr.String())
	require.NotNil(t, prompt, "the question")
	updated := prompt[1]
	require.NotEqual(t, "5.0", updated)

	result := string(api.request(1).Messages[2].Content[0])
	assert.Contains(t, result, "Updated akismet from 5.0 to "+updated+".")
	assert.Contains(t, result, "Installed version now: "+updated+".")
	assert.Contains(t, result, "Home page: 200, as before the update.")
	assert.Contains(t, stdout.String(), `  PERFORMED  update_plugin {"plugin":"akismet"}`+"\n")
	assert.Contains(t, stdout.String(), "             Result: akismet 5.0 → "+updated+"; home page 200\n")
	now, err := demoRun(t.Context(), "wp", "--path="+demoPath, "--context=cli", "--skip-plugins", "--skip-themes", "plugin", "get", "akismet", "--field=version")
	require.NoError(t, err)
	require.Equal(t, updated, strings.TrimSpace(now), "the demo's akismet was updated")

	// The command the result gives to go back, run as the user would run it
	// in the site's directory.
	back := regexp.MustCompile(`To go back: (wp plugin install akismet --version=5\.0 --force) \(works only for plugins from WordPress\.org\)\.`).
		FindStringSubmatch(result)
	require.NotNil(t, back, "the restore command")
	words := strings.Fields(back[1])
	_, err = demoRun(t.Context(), append([]string{"wp", "--path=" + demoPath, "--context=cli"}, words[1:]...)...)
	require.NoError(t, err)
	restore()

	after := readDemo(t)
	assert.Equal(t, before.files, after.files, "every file of the site, akismet's included, as before")
	assert.Empty(t, changedOptions(before.sums, after.sums), "every option as before")
	assert.Equal(t, before.nextOption, after.nextOption)
	assert.Equal(t, before.tables, after.tables, "every table's rows, next ID and checksum, as before")
	assert.Equal(t, before.cached, after.cached, "WP-CLI's downloads, as before")
	assert.Equal(t, before.backups, after.backups)
}
