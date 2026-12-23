package cli

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// stubSite is a site made of scripts, so that the whole command runs without a
// network. The "ssh" that is first on PATH runs its command on this machine, and
// the site's wp_path is a script that prints output captured from the demo.
type stubSite struct {
	t   *testing.T
	dir string
	// config is the path of a configuration with the one site "acme".
	config string
	// tmp is the TMPDIR of the run, which must be empty afterwards.
	tmp string
	// requests are the HTTP requests the site got.
	requests chan *http.Request
}

const sshScript = `#!/bin/sh
env >> 'DIR/env'
case " $* " in
  *" -M "*) echo open >> 'DIR/calls'; [ ! -f 'DIR/refuse' ] || { cat 'DIR/refuse' >&2; exit 255; }; exit 0 ;;
  *" -O exit "*) echo close >> 'DIR/calls'; [ ! -f 'DIR/slow-close' ] || sleep 4; exit 0 ;;
  *" -O check "*) exit 0 ;;
esac
for cmd; do :; done # the last argument is the command
exec sh -c "$cmd"
`

const wpScript = `#!/bin/sh
f='FIXTURES'
echo "$*" >> 'DIR/wp-calls'
case "$*" in
  *"core version"*) cat "$f/core_version.txt" ;;
  *"cli info"*) if [ -f 'DIR/cli-info' ]; then cat 'DIR/cli-info'; else cat "$f/cli_info.json"; fi ;;
  *"config list"*) cat "$f/config_list.json" ;;
  *"theme list --status=active"*) cat "$f/theme_list_active.json" ;;
  *"theme list"*) cat "$f/theme_list.json" ;;
  *"core check-update"*)
    [ ! -f 'DIR/fail-core' ] || { cat 'DIR/fail-core' >&2; exit 1; }
    cat "$f/core_check_update.json" ;;
  *"plugin list"*)
    echo list >> 'DIR/lists'
    [ ! -f 'DIR/hang' ] || { touch 'DIR/hanging'; exec sleep 5; }
    [ ! -f 'DIR/hang-second-list' ] || [ "$(wc -l < 'DIR/lists')" -lt 2 ] || { touch 'DIR/hanging'; exec sleep 5; }
    # With 'crash', the site's code dies with the fatal error captured from the demo.
    if [ -f 'DIR/crash' ]; then
      case "$*" in
        *--skip-plugins*) ;;
        *) sed -n '/^--- stderr ---$/,/^--- exit code ---$/p' "$f/error_fatal.txt" | sed '1d;$d' >&2; exit 1 ;;
      esac
    fi
    cat "$f/plugin_list.json" ;;
  *"db size"*) cat "$f/db_size.json" ;;
  *"--transients"*) cat "$f/option_list_transients.json" ;;
  *"option list"*) cat "$f/option_list.json" ;;
  *"cron event list"*) cat "$f/cron_event_list.json" ;;
  *"plugin update"*) cat "$f/plugin_update.json" ;;
  *"plugin get"*) cat "$f/plugin_get.json" ;;
  *) echo "unexpected: $*" >&2; exit 1 ;;
esac
`

func newStubSite(t *testing.T) *stubSite {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the stubs are shell scripts")
	}
	fixtures, err := filepath.Abs(filepath.Join("..", "tools", "testdata", "wpcli-3.0"))
	require.NoError(t, err)
	s := &stubSite{t: t, dir: t.TempDir(), requests: make(chan *http.Request, 100)}
	require.NoError(t, os.Mkdir(filepath.Join(s.dir, "bin"), 0o700))
	fill := strings.NewReplacer("DIR", s.dir, "FIXTURES", fixtures)
	s.script("ssh", fill.Replace(sshScript))
	s.script("acme-wp", fill.Replace(wpScript))
	t.Setenv("PATH", filepath.Join(s.dir, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))

	// Short, because the path of the control socket is limited.
	s.tmp, err = os.MkdirTemp("/tmp", "wpa-cli-")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(s.tmp) })
	t.Setenv("TMPDIR", s.tmp)

	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { s.requests <- r }))
	t.Cleanup(server.Close)
	s.write("error.log", fmt.Sprintf("[%s UTC] PHP Fatal error:  Uncaught Error: acme broke in /srv/acme/a.php:1\n",
		time.Now().UTC().Add(-50*time.Hour).Format("02-Jan-2006 15:04:05")))
	s.config = s.write("config.yaml", fmt.Sprintf(`sites:
  acme:
    url: %s
    transport: ssh
    ssh:
      host: example-host
    path: /var/www/html
    wp_path: %s
    error_log: %s
`, server.URL, filepath.Join(s.dir, "bin", "acme-wp"), filepath.Join(s.dir, "error.log")))
	return s
}

// script puts a program on the PATH of the run.
func (s *stubSite) script(name, content string) {
	s.t.Helper()
	require.NoError(s.t, os.WriteFile(filepath.Join(s.dir, "bin", name), []byte(content), 0o700)) //nolint:gosec // A stub must be executable.
}

// write creates a file in the site's directory. Some names change what the
// stubs do: see the scripts.
func (s *stubSite) write(name, content string) string {
	s.t.Helper()
	path := filepath.Join(s.dir, name)
	require.NoError(s.t, os.WriteFile(path, []byte(content), 0o600)) //nolint:gosec // The path is in the test's own temp directory.
	return path
}

// wpCalls lists the WP-CLI command lines that the site ran, one per line.
func (s *stubSite) wpCalls() string {
	b, err := os.ReadFile(filepath.Join(s.dir, "wp-calls"))
	if err != nil {
		return ""
	}
	return string(b)
}

// calls lists the connections opened and closed, such as "open close".
func (s *stubSite) calls() string {
	b, err := os.ReadFile(filepath.Join(s.dir, "calls"))
	if err != nil {
		return ""
	}
	return strings.Join(strings.Fields(string(b)), " ")
}

// waitFor waits until the stubs create a file.
func (s *stubSite) waitFor(name string) { //nolint:unparam // The stub files are named by the scripts; "hanging" is the one that tests wait for.
	s.t.Helper()
	require.Eventually(s.t, func() bool {
		_, err := os.Stat(filepath.Join(s.dir, name))
		return err == nil
	}, 10*time.Second, 10*time.Millisecond, "the stub never got to %s", name)
}

// requireClosed checks that the connection was closed and left nothing behind.
func (s *stubSite) requireClosed() {
	s.t.Helper()
	require.Equal(s.t, "open close", s.calls())
	entries, err := os.ReadDir(s.tmp)
	require.NoError(s.t, err)
	require.Empty(s.t, entries, "the control directory is still there")
}
