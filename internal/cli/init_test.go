package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/config"
	"github.com/arielcr/wp-agent/internal/testenv"
	"github.com/arielcr/wp-agent/internal/tools"
	"github.com/arielcr/wp-agent/internal/wpcli"
)

// initConn is the connection of an init test: it answers "wp core version"
// and records what it was asked.
type initConn struct {
	openErr, closeErr error
	// runErr is returned by every command. out is what "wp core version"
	// prints, and exit its exit code.
	runErr error
	out    string
	exit   int
	stderr string

	opened, closed int
	argvs          [][]string
}

func (c *initConn) Open(context.Context) error { c.opened++; return c.openErr }
func (c *initConn) Close() error               { c.closed++; return c.closeErr }
func (c *initConn) HasTimeout() bool           { return true }
func (c *initConn) Run(_ context.Context, cmd tools.Command) (tools.Output, error) {
	c.argvs = append(c.argvs, cmd.Argv)
	if c.runErr != nil {
		return tools.Output{}, c.runErr
	}
	return tools.Output{Stdout: c.out, Stderr: c.stderr, ExitCode: c.exit}, nil
}

// initTest is one run of init in a temporary XDG_CONFIG_HOME.
type initTest struct {
	t    *testing.T
	xdg  string
	path string // the global config file, which may not exist
	conn *initConn
	// sites are the sites init made the connection for.
	sites []config.Site
	// loads counts the calls of the loader. failLoadFrom, when above 0, makes
	// the loader fail from that call on.
	loads, failLoadFrom int
}

func newInitTest(t *testing.T) *initTest {
	t.Helper()
	// No credentials, whatever the machine has: init never calls a model.
	testenv.IsolateAnthropic(t)
	xdg := filepath.Join(t.TempDir(), "xdg")
	require.NoError(t, os.Mkdir(xdg, 0o700))
	t.Setenv("XDG_CONFIG_HOME", xdg)
	return &initTest{
		t: t, xdg: xdg, path: filepath.Join(xdg, "wp-agent", "config.yaml"),
		conn: &initConn{out: "6.8.1\n"},
	}
}

func (h *initTest) deps() initDeps {
	return initDeps{
		wire: func(site config.Site, _ bool) (connection, *tools.Set, error) {
			h.sites = append(h.sites, site)
			return h.conn, tools.New(tools.Env{Runner: h.conn, Prober: downProber{}, WP: wpcli.Builder{Path: site.Path}}), nil
		},
		env: func(k string) string { return os.Getenv(k) },
		load: func(o config.Options) (config.Config, error) {
			h.loads++
			if h.failLoadFrom > 0 && h.loads >= h.failLoadFrom {
				return config.Config{}, errors.New("the loader refused it")
			}
			return config.Load(o)
		},
	}
}

// run runs init with the lines as standard input.
func (h *initTest) run(opts initOptions, input string) (out string, err error) {
	h.t.Helper()
	var buf bytes.Buffer
	err = runInit(h.t.Context(), opts, h.deps(), strings.NewReader(input), &buf)
	return buf.String(), err
}

// write puts a file at the global path, in a directory of its own.
func (h *initTest) write(content string, mode os.FileMode) {
	h.t.Helper()
	require.NoError(h.t, os.MkdirAll(filepath.Dir(h.path), 0o700))
	require.NoError(h.t, os.WriteFile(h.path, []byte(content), mode))
}

func (h *initTest) read() string {
	h.t.Helper()
	b, err := os.ReadFile(h.path)
	require.NoError(h.t, err)
	return string(b)
}

func (h *initTest) load() config.Config {
	h.t.Helper()
	cfg, err := config.Load(config.Options{Env: os.Getenv})
	require.NoError(h.t, err)
	return cfg
}

// requireExit checks that err is an *exitError with the code and kind.
func requireExit(t *testing.T, err error, code int, kind string) *exitError {
	t.Helper()
	var e *exitError
	require.ErrorAs(t, err, &e)
	assert.Equal(t, code, e.code, "%v", err)
	assert.Equal(t, kind, e.kind, "%v", err)
	return e
}

const acmeAnswers = "acme\nssh\nexample-host\n/var/www/html\nhttps://example.com\n"

func TestInitWritesAConfigThatLoads(t *testing.T) {
	h := newInitTest(t)

	out, err := h.run(initOptions{}, acmeAnswers)

	require.NoError(t, err, out)
	site, err := h.load().Site("acme")
	require.NoError(t, err)
	assert.Equal(t, "https://example.com", site.URL)
	assert.Equal(t, config.TransportSSH, site.Transport)
	assert.Equal(t, "example-host", site.SSH.Host)
	assert.Equal(t, "/var/www/html", site.Path)

	// The connection was tested with one read-only command, then closed.
	assert.Equal(t, 1, h.conn.opened)
	assert.Equal(t, 1, h.conn.closed)
	require.Len(t, h.conn.argvs, 1)
	assert.Equal(t, []string{"wp", "--path=/var/www/html", "--no-color", "--skip-plugins", "--skip-themes", "core", "version"}, h.conn.argvs[0])
	assert.Contains(t, out, "WordPress 6.8.1")

	// The last message says where the file is and what to do next.
	assert.Contains(t, out, h.path)
	assert.Contains(t, out, "wp-agent audit --site acme --no-llm")
	assert.Contains(t, out, "ANTHROPIC_API_KEY")
	assert.Contains(t, out, "ant auth login")
	for _, key := range []string{"wp_path", "error_log", "notes", "http_auth", "username_env", "password_env"} {
		assert.Contains(t, out, key, "the message says how to add %s", key)
	}
}

func TestInitFileAndDirectoryModes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no unix modes")
	}
	h := newInitTest(t)

	_, err := h.run(initOptions{}, acmeAnswers)
	require.NoError(t, err)

	file, err := os.Stat(h.path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), file.Mode().Perm())
	dir, err := os.Stat(filepath.Dir(h.path))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o700), dir.Mode().Perm())
}

func TestInitDockerTransport(t *testing.T) {
	h := newInitTest(t)

	out, err := h.run(initOptions{}, "demo\ndocker\nwp-agent-demo-cli\n/var/www/html\nhttp://localhost:8080\n")

	require.NoError(t, err, out)
	site, err := h.load().Site("demo")
	require.NoError(t, err)
	assert.Equal(t, config.TransportDocker, site.Transport)
	assert.Equal(t, "wp-agent-demo-cli", site.Docker.Container)
	assert.Empty(t, site.SSH.Host)
	assert.Contains(t, out, "Container name", "the third question is about the container")
	assert.NotContains(t, h.read(), "ssh:")
}

func TestInitTransportDefaultsToSSH(t *testing.T) {
	h := newInitTest(t)

	_, err := h.run(initOptions{}, "acme\n\nexample-host\n/var/www/html\nhttps://example.com\n")

	require.NoError(t, err)
	site, err := h.load().Site("acme")
	require.NoError(t, err)
	assert.Equal(t, config.TransportSSH, site.Transport)
}

// Each invalid answer is refused with the loader's reason and asked again.
func TestInitAsksAgainWithTheReason(t *testing.T) {
	tests := []struct {
		name string
		// before are the answers up to the question, after the answers from it on.
		before, bad, reason, after string
	}{
		{"name", "", "-bad", "the name must start with a letter or digit", "acme\nssh\nexample-host\n/var/www/html\nhttps://example.com\n"},
		{"name with a space", "", "my site", "the name must start with a letter or digit", "acme\nssh\nexample-host\n/var/www/html\nhttps://example.com\n"},
		{"empty name", "", "", "the name must start with a letter or digit", "acme\nssh\nexample-host\n/var/www/html\nhttps://example.com\n"},
		{"transport", "acme\n", "ftp", `must be "ssh" or "docker"`, "ssh\nexample-host\n/var/www/html\nhttps://example.com\n"},
		{"ssh host", "acme\nssh\n", "bad host;rm", "ssh.host", "example-host\n/var/www/html\nhttps://example.com\n"},
		{"empty ssh host", "acme\nssh\n", "", "ssh.host is required", "example-host\n/var/www/html\nhttps://example.com\n"},
		{"container", "acme\ndocker\n", "-nope", "docker.container", "wp-agent-demo-cli\n/var/www/html\nhttps://example.com\n"},
		{"relative path", "acme\nssh\nexample-host\n", "var/www", "absolute path on the server", "/var/www/html\nhttps://example.com\n"},
		{"windows path", "acme\nssh\nexample-host\n", `C:\www`, "absolute path on the server", "/var/www/html\nhttps://example.com\n"},
		{"empty path", "acme\nssh\nexample-host\n", "", "path is required", "/var/www/html\nhttps://example.com\n"},
		{"url scheme", "acme\nssh\nexample-host\n/var/www/html\n", "ftp://example.com", "http or https", "https://example.com\n"},
		{"url credentials", "acme\nssh\nexample-host\n/var/www/html\n", "https://u:p@example.com", "must not contain credentials", "https://example.com\n"},
		{"url fragment", "acme\nssh\nexample-host\n/var/www/html\n", "https://example.com/#top", "must not have a fragment", "https://example.com\n"},
		{"url fragment without a path", "acme\nssh\nexample-host\n/var/www/html\n", "https://example.com#top", "must not have a fragment", "https://example.com\n"},
		{"url query", "acme\nssh\nexample-host\n/var/www/html\n", "https://example.com/?a=1", "query string", "https://example.com\n"},
		{"url port", "acme\nssh\nexample-host\n/var/www/html\n", "https://example.com:99999", "port must be between", "https://example.com\n"},
		{"empty url", "acme\nssh\nexample-host\n/var/www/html\n", "", "url is required", "https://example.com\n"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := newInitTest(t)
			input := tc.before + tc.bad + "\n" + tc.after
			if strings.HasPrefix(tc.before, "acme\ndocker") {
				input = strings.Replace(input, "ssh\nexample-host", "docker\nexample-host", 1)
			}

			out, err := h.run(initOptions{}, input)

			require.NoError(t, err, out)
			assert.Contains(t, out, tc.reason)
			assert.Equal(t, 1, strings.Count(out, tc.reason), "the reason is shown once: %s", out)
			_, err = h.load().Site("acme")
			require.NoError(t, err)
			assert.Equal(t, 1, h.conn.opened, "one connection, for the valid answers only")
		})
	}
}

// Nothing in the dialogue asks for a secret.
func TestInitNeverAsksForACredential(t *testing.T) {
	h := newInitTest(t)

	out, err := h.run(initOptions{}, acmeAnswers)

	require.NoError(t, err)
	dialogue, _, ok := strings.Cut(out, "Saved ")
	require.True(t, ok, out)
	for _, word := range []string{"password", "passphrase", "token", "secret", "API key", "private key"} {
		assert.NotContains(t, strings.ToLower(dialogue), strings.ToLower(word), "asked about %q", word)
	}
	last := -1
	for _, q := range []string{"Site name", "Transport", "SSH host", "WordPress path", "Site URL"} {
		i := strings.Index(dialogue, q)
		assert.Greater(t, i, last, "the questions come in order, and %q is one of them: %s", q, dialogue)
		last = i
	}
	assert.NotContains(t, h.read(), "password")
}

const existingConfig = `# My wp-agent configuration.
model:
  name: claude-sonnet-5-5   # the default
  effort: high

limits:
  max_iterations: 12

sites:
  # The staging site.
  staging:
    url: https://staging.example.com
    transport: ssh
    ssh:
      host: example-staging
    path: /var/www/staging

  other:   # kept
    url: https://other.example.com
    transport: ssh
    ssh: {host: example-other}
    path: /var/www/other
    wp_path: /usr/local/bin/wp
`

func TestInitAddsToAnExistingConfigKeepingItsText(t *testing.T) {
	h := newInitTest(t)
	h.write(existingConfig, 0o600)

	out, err := h.run(initOptions{}, acmeAnswers)

	require.NoError(t, err, out)
	got := h.read()
	assert.True(t, strings.HasPrefix(got, existingConfig), "every line before is untouched:\n%s", got)
	assert.Contains(t, got[len(existingConfig):], "acme:")
	cfg := h.load()
	assert.Len(t, cfg.Sites, 3)
	assert.Equal(t, "/usr/local/bin/wp", cfg.Sites["other"].WPPath)
	assert.Equal(t, 12, cfg.Limits.MaxIterations)
}

func TestInitKeepsTheModeOfAnExistingFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no unix modes")
	}
	h := newInitTest(t)
	h.write(existingConfig, 0o644)

	_, err := h.run(initOptions{}, acmeAnswers)

	require.NoError(t, err)
	info, err := os.Stat(h.path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o644), info.Mode().Perm(), "the file was the user's, and it keeps its mode")
}

func TestInitAnExistingNameIsReplacedOnlyOnYes(t *testing.T) {
	const old = `sites:
  acme:
    url: https://old.example.com
    transport: ssh
    ssh:
      host: old-host
    path: /var/www/old
    notes: notes.md
  keep:
    url: https://keep.example.com
    transport: ssh
    ssh: {host: keep-host}
    path: /var/www/keep
`
	for _, tc := range []struct {
		answer   string
		replaced bool
	}{
		{"y", true},
		{"yes", true},
		{"Y", true},
		{"YES", true},
		{"Yes", true},
		{" yes ", true},
		{"", false},
		{"n", false},
		{"no", false},
		{"yep", false},
		{"sure", false},
		{"ye", false},
		{"yes please", false},
		{"true", false},
	} {
		t.Run(tc.answer, func(t *testing.T) {
			h := newInitTest(t)
			h.write(old, 0o600)
			// A no asks for another name: the next one is new.
			input := "acme\n" + tc.answer + "\n"
			if tc.replaced {
				input += strings.TrimPrefix(acmeAnswers, "acme\n")
			} else {
				input += acmeAnswers
				input = strings.Replace(input, "\nacme\nssh", "\nnewname\nssh", 1)
			}

			out, err := h.run(initOptions{}, input)

			require.NoError(t, err, out)
			cfg := h.load()
			assert.Contains(t, out, "already exists")
			if tc.replaced {
				assert.Len(t, cfg.Sites, 2)
				assert.Equal(t, "https://example.com", cfg.Sites["acme"].URL)
				assert.Equal(t, "example-host", cfg.Sites["acme"].SSH.Host)
				assert.Empty(t, cfg.Sites["acme"].Notes, "the replaced site is replaced whole")
				assert.Equal(t, 1, strings.Count(h.read(), "acme:"))
			} else {
				assert.Len(t, cfg.Sites, 3)
				assert.Equal(t, "https://old.example.com", cfg.Sites["acme"].URL, "never overwritten without a yes")
				assert.Equal(t, "notes.md", cfg.Sites["acme"].Notes)
				assert.Contains(t, cfg.Sites, "newname")
			}
			assert.Equal(t, "https://keep.example.com", cfg.Sites["keep"].URL)
		})
	}
}

func TestInitEndOfInputIsNoToReplacing(t *testing.T) {
	h := newInitTest(t)
	const old = "sites:\n  acme:\n    url: https://old.example.com\n    transport: ssh\n    ssh: {host: old}\n    path: /var/www/old\n"
	h.write(old, 0o600)

	out, err := h.run(initOptions{}, "acme\n")

	_ = requireExit(t, err, exitUsage, kindUsage)
	assert.Equal(t, old, h.read())
	assert.Zero(t, h.conn.opened)
	assert.Contains(t, out, "already exists")
}

func TestInitFailedConnection(t *testing.T) {
	for name, fail := range map[string]func(*initConn){
		"the connection": func(c *initConn) {
			c.openErr = errors.New("Could not connect to example-host over SSH. Connection refused")
		},
		"wp-cli":    func(c *initConn) { c.exit, c.stderr = 1, "Error: This does not seem to be a WordPress installation." },
		"not found": func(c *initConn) { c.exit, c.stderr = 127, "sh: wp: not found" },
	} {
		t.Run(name, func(t *testing.T) {
			h := newInitTest(t)
			fail(h.conn)

			out, err := h.run(initOptions{}, acmeAnswers+"\n")

			e := requireExit(t, err, exitIncomplete, kindConnection)
			assert.Contains(t, e.Error(), "not saved")
			assert.Contains(t, out, "Save the site anyway? [y/N]")
			assert.Contains(t, out, "Could not", "the error is shown, with its hint")
			assert.NoFileExists(t, h.path, "the default is no")
			assert.Equal(t, 1, h.conn.closed)
		})
	}
}

func TestInitFailedConnectionShowsTheErrorAndItsHint(t *testing.T) {
	h := newInitTest(t)
	h.conn.openErr = errors.New("could not connect to \"example-host\" over SSH. Try \"ssh example-host\" by hand to see what is wrong")

	out, _ := h.run(initOptions{}, acmeAnswers)

	assert.Contains(t, out, `could not connect to "example-host" over SSH`)
	assert.Contains(t, out, `Try "ssh example-host" by hand`)
}

func TestInitSaveAnywayOnlyOnYes(t *testing.T) {
	for _, tc := range []struct {
		answer string
		saved  bool
	}{
		{"y", true},
		{"YES", true},
		{"yes", true},
		{"", false},
		{"n", false},
		{"no", false},
		{"maybe", false},
		{"yy", false},
	} {
		t.Run(tc.answer, func(t *testing.T) {
			h := newInitTest(t)
			h.conn.openErr = errors.New("Connection refused")

			out, err := h.run(initOptions{}, acmeAnswers+tc.answer+"\n")

			if tc.saved {
				require.NoError(t, err, out)
				_, err = h.load().Site("acme")
				require.NoError(t, err)
				assert.Contains(t, out, "not tested", "the final message says the connection was never confirmed")
				assert.Contains(t, out, "wp-agent audit --site acme --no-llm")
			} else {
				_ = requireExit(t, err, exitIncomplete, kindConnection)
				assert.NoFileExists(t, h.path)
			}
		})
	}
}

func TestInitEndOfInputAfterAFailedTestSavesNothing(t *testing.T) {
	h := newInitTest(t)
	h.conn.openErr = errors.New("Connection refused")

	_, err := h.run(initOptions{}, acmeAnswers)

	_ = requireExit(t, err, exitIncomplete, kindConnection)
	assert.NoFileExists(t, h.path)
}

func TestInitEndOfInputInAQuestion(t *testing.T) {
	h := newInitTest(t)

	out, err := h.run(initOptions{}, "acme\nssh\n")

	e := requireExit(t, err, exitUsage, kindUsage)
	assert.Contains(t, e.Error(), "nothing was written")
	assert.Contains(t, out, "SSH host")
	assert.NoFileExists(t, h.path)
	assert.Zero(t, h.conn.opened)
}

func TestInitLastLineWithoutANewline(t *testing.T) {
	h := newInitTest(t)

	_, err := h.run(initOptions{}, "acme\nssh\nexample-host\n/var/www/html\nhttps://example.com")

	require.NoError(t, err)
	_, err = h.load().Site("acme")
	require.NoError(t, err)
}

// When Load refuses what was written, the original file comes back.
func TestInitRestoresTheFileWhenLoadRefusesIt(t *testing.T) {
	t.Run("an existing file", func(t *testing.T) {
		h := newInitTest(t)
		h.write(existingConfig, 0o600)
		h.failLoadFrom = 2 // the check before the questions passes
		before, err := os.Stat(h.path)
		require.NoError(t, err)

		out, err := h.run(initOptions{}, acmeAnswers)

		e := requireExit(t, err, exitUsage, kindConfig)
		assert.Contains(t, e.Error(), "the loader refused it")
		assert.Contains(t, e.Error(), "original file is back")
		assert.Equal(t, existingConfig, h.read())
		after, err := os.Stat(h.path)
		require.NoError(t, err)
		assert.Equal(t, before.Mode(), after.Mode())
		assert.NotContains(t, out, "Saved ")
		assertNoTemp(t, filepath.Dir(h.path))
	})
	t.Run("a new file", func(t *testing.T) {
		h := newInitTest(t)
		h.failLoadFrom = 1

		_, err := h.run(initOptions{}, acmeAnswers)

		e := requireExit(t, err, exitUsage, kindConfig)
		assert.Contains(t, e.Error(), "the loader refused it")
		assert.NoFileExists(t, h.path, "there was no file before")
		assertNoTemp(t, filepath.Dir(h.path))
	})
}

// A config that doesn't load stays as it is, and the questions are not asked.
func TestInitRefusesABrokenConfigBeforeAsking(t *testing.T) {
	h := newInitTest(t)
	const broken = "sites: [\n"
	h.write(broken, 0o600)

	out, err := h.run(initOptions{}, acmeAnswers)

	_ = requireExit(t, err, exitUsage, kindConfig)
	assert.Equal(t, broken, h.read())
	assert.NotContains(t, out, "Site name")
	assert.Zero(t, h.conn.opened)
}

func TestInitWritesThroughASymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	h := newInitTest(t)
	dotfiles := filepath.Join(t.TempDir(), "dotfiles")
	require.NoError(t, os.Mkdir(dotfiles, 0o700))
	target := filepath.Join(dotfiles, "wp-agent.yaml")
	require.NoError(t, os.WriteFile(target, []byte(existingConfig), 0o600))
	require.NoError(t, os.MkdirAll(filepath.Dir(h.path), 0o700))
	require.NoError(t, os.Symlink(target, h.path))

	_, err := h.run(initOptions{}, acmeAnswers)

	require.NoError(t, err)
	info, err := os.Lstat(h.path)
	require.NoError(t, err)
	assert.NotZero(t, info.Mode()&os.ModeSymlink, "the link is still a link")
	b, err := os.ReadFile(target) //nolint:gosec // A temporary directory of the test.
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(string(b), existingConfig))
	assert.Contains(t, string(b), "acme:")
}

func TestInitConfigFlagNamesTheFile(t *testing.T) {
	h := newInitTest(t)
	custom := filepath.Join(t.TempDir(), "mine", "sites.yaml")

	out, err := h.run(initOptions{config: custom}, acmeAnswers)

	require.NoError(t, err, out)
	assert.NoFileExists(t, h.path, "the global file is not touched")
	cfg, err := config.Load(config.Options{Explicit: custom})
	require.NoError(t, err)
	assert.Contains(t, cfg.Sites, "acme")
	assert.Contains(t, out, custom)
	assert.Contains(t, out, "wp-agent audit --config "+custom+" --site acme --no-llm", "the command that works with the file")
}

func TestInitStopsOnInterrupt(t *testing.T) {
	t.Run("in a question", func(t *testing.T) {
		h := newInitTest(t)
		pr, pw := io.Pipe()
		defer pw.Close() //nolint:errcheck // Closing a pipe doesn't fail.
		ctx, cancel := context.WithCancel(t.Context())
		go func() {
			_, _ = pw.Write([]byte("acme\n"))
			time.Sleep(50 * time.Millisecond)
			cancel()
		}()

		var buf bytes.Buffer
		err := runInit(ctx, initOptions{}, h.deps(), pr, &buf)

		e := requireExit(t, err, exitIncomplete, kindInterrupted)
		assert.Contains(t, e.Error(), "interrupted")
		assert.NoFileExists(t, h.path)
		assert.Zero(t, h.conn.opened)
	})
	t.Run("at the question of saving anyway", func(t *testing.T) {
		h := newInitTest(t)
		h.conn.openErr = errors.New("Connection refused")
		pr, pw := io.Pipe()
		defer pw.Close() //nolint:errcheck // Closing a pipe doesn't fail.
		ctx, cancel := context.WithCancel(t.Context())
		go func() {
			_, _ = pw.Write([]byte(acmeAnswers))
			time.Sleep(50 * time.Millisecond)
			cancel()
		}()

		var buf bytes.Buffer
		err := runInit(ctx, initOptions{}, h.deps(), pr, &buf)

		e := requireExit(t, err, exitIncomplete, kindInterrupted)
		assert.Contains(t, e.Error(), "interrupted")
		assert.Contains(t, e.Error(), "nothing was written")
		assert.NotContains(t, e.Error(), "connection test failed")
		assert.NoFileExists(t, h.path, "Ctrl-C is a no")
	})
}

// A close error goes to the writer of the conversation, not to os.Stderr.
func TestInitReportsACloseErrorOnItsOwnWriter(t *testing.T) {
	h := newInitTest(t)
	h.conn.closeErr = errors.New("the socket would not close")

	out, err := h.run(initOptions{}, acmeAnswers)

	require.NoError(t, err, out)
	assert.Contains(t, out, "wp-agent: the socket would not close")
}

func TestInitNeverCallsAModel(t *testing.T) {
	// newInitTest isolates the credentials: init must work without any.
	h := newInitTest(t)

	out, err := h.run(initOptions{}, acmeAnswers)

	require.NoError(t, err, out)
	assert.NotContains(t, out, "no Claude API credentials")
}

func TestInitNonInteractive(t *testing.T) {
	h := newInitTest(t)
	want := "init asks questions, so it needs a terminal. Edit the config file instead: " + h.path

	for _, tc := range []struct {
		name string
		args []string
	}{
		{"flag", []string{"init", "--non-interactive"}},
		{"flag first", []string{"--non-interactive", "init"}},
		{"stdin is not a terminal", []string{"init"}}, // go test's standard input is /dev/null
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, stdout, stderr := runCLI(t.Context(), tc.args...)

			assert.Equal(t, 2, code)
			assert.Empty(t, stdout)
			assert.Contains(t, stderr, want)
			assert.Contains(t, stderr, "docs/configuration.md")
			assert.NotContains(t, stderr, "Usage:")
		})
	}
	assert.NoFileExists(t, h.path)
	assert.Zero(t, h.conn.opened)
}

func TestInitNonInteractiveJSON(t *testing.T) {
	h := newInitTest(t)

	for _, args := range [][]string{
		{"init", "--non-interactive", "--output", "json"},
		{"--output=json", "init", "--non-interactive"},
	} {
		code, stdout, stderr := runCLI(t.Context(), args...)

		assert.Equal(t, 2, code, stderr)
		doc := parseJSONOnly(t, stdout)
		errDoc, ok := doc["error"].(map[string]any)
		require.True(t, ok, stdout)
		assert.Equal(t, "usage", errDoc["kind"])
		assert.Contains(t, errDoc["message"], h.path)
		assert.EqualValues(t, 2, doc["exit_code"])
	}
}

func TestInitWithAConfigFlagNamesItWhenNotInteractive(t *testing.T) {
	newInitTest(t)
	custom := filepath.Join(t.TempDir(), "sites.yaml")

	code, _, stderr := runCLI(t.Context(), "init", "--non-interactive", "--config", custom)

	assert.Equal(t, 2, code)
	assert.Contains(t, stderr, "Edit the config file instead: "+custom)
}

func TestInitIsInTheHelp(t *testing.T) {
	code, stdout, _ := runCLI(t.Context(), "--help")

	assert.Equal(t, 0, code)
	assert.Regexp(t, `(?m)^  init +\S`, stdout)

	code, stdout, _ = runCLI(t.Context(), "init", "--help")
	assert.Equal(t, 0, code)
	assert.Contains(t, stdout, "--config")
	assert.Contains(t, stdout, "never asks for or stores a secret")
}

// assertNoTemp checks that a write left no temporary file in dir.
func assertNoTemp(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	require.NoError(t, err)
	for _, e := range entries {
		assert.NotContains(t, e.Name(), ".tmp", "a temporary file is left")
	}
}

// A config that can't take the site is found right after the name, before
// the other questions and the connection test.
func TestInitFindsAConfigItCannotChangeBeforeAsking(t *testing.T) {
	t.Run("sites in flow style", func(t *testing.T) {
		h := newInitTest(t)
		const flow = "sites: {one: {url: \"https://one.example.com\", transport: ssh, ssh: {host: one}, path: /srv/one}}\n"
		h.write(flow, 0o600)

		out, err := h.run(initOptions{}, acmeAnswers)

		e := requireExit(t, err, exitUsage, kindConfig)
		assert.Contains(t, e.Error(), "add the site by hand")
		assert.Contains(t, out, "Site name")
		assert.NotContains(t, out, "Transport")
		assert.Zero(t, h.conn.opened)
		assert.Equal(t, flow, h.read())
	})
	t.Run("a directory that can't be written", func(t *testing.T) {
		if runtime.GOOS == "windows" || os.Getuid() == 0 {
			t.Skip("needs a directory that the user can't write to")
		}
		h := newInitTest(t)
		require.NoError(t, os.Chmod(h.xdg, 0o500))       //nolint:gosec // A directory that can't be written is the point.
		t.Cleanup(func() { _ = os.Chmod(h.xdg, 0o700) }) //nolint:gosec // Back so that the test directory can be removed.

		out, err := h.run(initOptions{}, acmeAnswers)

		e := requireExit(t, err, exitUsage, kindConfig)
		assert.Contains(t, e.Error(), "can't write the config file")
		assert.NotContains(t, out, "Transport")
		assert.Zero(t, h.conn.opened)
	})
	t.Run("a config directory that can't be written", func(t *testing.T) {
		if runtime.GOOS == "windows" || os.Getuid() == 0 {
			t.Skip("needs a directory that the user can't write to")
		}
		h := newInitTest(t)
		h.write(existingConfig, 0o600)
		dir := filepath.Dir(h.path)
		require.NoError(t, os.Chmod(dir, 0o500))       //nolint:gosec // A directory that can't be written is the point.
		t.Cleanup(func() { _ = os.Chmod(dir, 0o700) }) //nolint:gosec // Back so that the test directory can be removed.

		out, err := h.run(initOptions{}, acmeAnswers)

		_ = requireExit(t, err, exitUsage, kindConfig)
		assert.NotContains(t, out, "Transport")
		assert.Equal(t, existingConfig, h.read())
	})
	t.Run("a quoted sites key", func(t *testing.T) {
		h := newInitTest(t)
		const quoted = "\"sites\":\n  one:\n    url: https://one.example.com\n    transport: ssh\n    ssh: {host: one}\n    path: /srv/one\n"
		h.write(quoted, 0o600)

		out, err := h.run(initOptions{}, acmeAnswers)

		e := requireExit(t, err, exitUsage, kindConfig)
		assert.Contains(t, e.Error(), "sites")
		assert.Contains(t, out, "Site name")
		assert.NotContains(t, out, "Transport")
		assert.Zero(t, h.conn.opened)
		assert.Equal(t, quoted, h.read())
	})
	t.Run("a config directory that anyone can write to", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("Windows has no such mode")
		}
		h := newInitTest(t)
		dir := filepath.Dir(h.path)
		require.NoError(t, os.Mkdir(dir, 0o700))
		require.NoError(t, os.Chmod(dir, 0o777)) //nolint:gosec // A directory that anyone can write to is the point.

		out, err := h.run(initOptions{}, acmeAnswers)

		e := requireExit(t, err, exitUsage, kindConfig)
		assert.Contains(t, e.Error(), "chmod o-w")
		assert.Contains(t, out, "Site name")
		assert.NotContains(t, out, "Transport")
		assert.Zero(t, h.conn.opened)
		assert.NoFileExists(t, h.path)
	})
}

// A directory that init created for a file it then removed goes too, if it is
// empty. One that was there before stays.
func TestInitRestoreRemovesTheDirectoryItCreated(t *testing.T) {
	t.Run("created", func(t *testing.T) {
		h := newInitTest(t)
		h.failLoadFrom = 1

		_, err := h.run(initOptions{}, acmeAnswers)

		_ = requireExit(t, err, exitUsage, kindConfig)
		assert.NoDirExists(t, filepath.Dir(h.path))
		assert.DirExists(t, h.xdg, "what was there before stays")
	})
	t.Run("created, several levels", func(t *testing.T) {
		h := newInitTest(t)
		h.failLoadFrom = 1
		custom := filepath.Join(h.xdg, "a", "b", "sites.yaml")

		_, err := h.run(initOptions{config: custom}, acmeAnswers)

		_ = requireExit(t, err, exitUsage, kindConfig)
		assert.NoDirExists(t, filepath.Join(h.xdg, "a"))
		assert.DirExists(t, h.xdg)
	})
	t.Run("there before", func(t *testing.T) {
		h := newInitTest(t)
		require.NoError(t, os.MkdirAll(filepath.Dir(h.path), 0o700))
		h.failLoadFrom = 1

		_, err := h.run(initOptions{}, acmeAnswers)

		_ = requireExit(t, err, exitUsage, kindConfig)
		assert.DirExists(t, filepath.Dir(h.path))
	})
}

func TestInitHelpSaysTheExitCodes(t *testing.T) {
	_, stdout, _ := runCLI(t.Context(), "init", "--help")

	assert.Contains(t, stdout, "Exit codes:")
	assert.Regexp(t, `(?m)^  2 .*(end of input|input ends)`, stdout)
	assert.Regexp(t, `(?m)^  3 .*Ctrl-C`, stdout)
}
