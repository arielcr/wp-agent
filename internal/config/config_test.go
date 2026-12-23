package config

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/domain"
)

const minimalSite = `
sites:
  demo:
    url: http://localhost:8080
    transport: docker
    docker:
      container: wp-agent-demo-cli
    path: /var/www/html
`

// writeConfig writes a config file in a fresh directory and returns its path.
func writeConfig(t *testing.T, content string) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir()) // macOS temp dirs are symlinks
	require.NoError(t, err)
	path := filepath.Join(dir, "config.yaml")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	return path
}

func loadString(t *testing.T, content string) (Config, error) {
	t.Helper()
	return Load(Options{Explicit: writeConfig(t, content)})
}

// isolateHome keeps a test away from the real user configuration.
func isolateHome(t *testing.T) (home, xdg string) {
	t.Helper()
	home, xdg = t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", xdg)
	return home, xdg
}

func TestLoad_example(t *testing.T) {
	cfg, err := Load(Options{Explicit: filepath.Join("..", "..", "config.example.yaml")})
	require.NoError(t, err)

	assert.Equal(t, "claude-sonnet-5-5", cfg.Model.Name)
	require.Contains(t, cfg.Sites, "staging")
	require.Contains(t, cfg.Sites, "demo")

	staging := cfg.Sites["staging"]
	assert.Equal(t, TransportSSH, staging.Transport)
	assert.NotEmpty(t, staging.SSH.Host)
	require.NotNil(t, staging.HTTPAuth)
	assert.NotEmpty(t, staging.WPPath)
	assert.NotEmpty(t, staging.ErrorLog)

	demo := cfg.Sites["demo"]
	assert.Equal(t, TransportDocker, demo.Transport)
	assert.Equal(t, "http://localhost:8080", demo.URL)
	assert.Equal(t, "wp-agent-demo-cli", demo.Docker.Container)
}

func TestLoad_defaults(t *testing.T) {
	cfg, err := loadString(t, minimalSite)
	require.NoError(t, err)

	assert.Equal(t, Model{Name: "claude-sonnet-5-5", Effort: "high"}, cfg.Model)
	assert.Equal(t, Limits{MaxIterations: 20, MaxTokens: 200_000, Timeout: 10 * time.Minute}, cfg.Limits)
}

func TestLoad_explicitValues(t *testing.T) {
	cfg, err := loadString(t, `
model:
  name: claude-opus-5-5
  effort: max
limits:
  max_iterations: 5
  max_tokens: 50000
  timeout: 90s
`+minimalSite)
	require.NoError(t, err)

	assert.Equal(t, Model{Name: "claude-opus-5-5", Effort: "max"}, cfg.Model)
	assert.Equal(t, Limits{MaxIterations: 5, MaxTokens: 50_000, Timeout: 90 * time.Second}, cfg.Limits)
}

func TestLoad_byteOrderMark(t *testing.T) {
	_, err := loadString(t, "\xEF\xBB\xBF"+minimalSite)
	require.NoError(t, err)
}

func TestLoad_validPorts(t *testing.T) {
	for _, u := range []string{"http://localhost:1", "http://localhost:8080", "https://example.com:65535"} {
		_, err := loadString(t, site("    url: "+u+"\n    transport: docker\n    docker:\n      container: c\n    path: /srv\n"))
		require.NoError(t, err, u)
	}
}

func TestLoad_emptyFile(t *testing.T) {
	cfg, err := loadString(t, "")
	require.NoError(t, err)
	assert.Empty(t, cfg.Sites)
	assert.Equal(t, 20, cfg.Limits.MaxIterations)
}

func TestLoad_yamlErrors(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    []string
	}{
		{"unknown top-level key", "model:\n  name: x\nbogus: 1\n", []string{`unknown field "bogus"`, ":3"}},
		{"unknown site key", "sites:\n  demo:\n    url: http://localhost\n    colour: red\n", []string{`unknown field "colour"`, ":4"}},
		{"unknown limits key", "limits:\n  max_iteration: 3\n", []string{`unknown field "max_iteration"`, ":2"}},
		{"syntax error", "sites: [\n", []string{":1"}},
		{"duplicate key", "model:\n  name: a\nmodel:\n  name: b\n", []string{"already defined", ":3"}},
		{"wrong type", "limits:\n  max_iterations: many\n", []string{":2"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := writeConfig(t, tt.content)
			_, err := Load(Options{Explicit: path})
			require.Error(t, err)
			assert.Contains(t, err.Error(), path)
			for _, want := range tt.want {
				assert.Contains(t, err.Error(), want)
			}
		})
	}
}

// TestLoad_oneDocument checks that a file with a second YAML document that
// isn't empty is refused, whatever the first one holds: an empty first
// document used to hide the second, and a second document that didn't decode
// was ignored. Empty documents, which editors and yq write, are fine.
func TestLoad_oneDocument(t *testing.T) {
	refused := []struct {
		name, content string
		line          int
	}{
		{"a second document", minimalSite + "---\nmodel:\n  name: other\n", 9},
		{"a second document after an empty one", minimalSite + "---\n# nothing\n---\nmodel:\n  name: other\n", 9},
		{"two documents after an empty first one", "---\n---\n" + minimalSite + "---\nmodel:\n  name: other\n", 11},
		{"a second document that doesn't decode", minimalSite + "---\nmodel: 1\nmodel: 2\n", 9},
		{"a broken second document", minimalSite + "---\nsites: [\n", 9},
		{"a document after the end marker", minimalSite + "...\n---\nmodel:\n  name: other\n", 9},
		{"content after the end marker", minimalSite + "...\nmodel:\n  name: other\n", 9},
	}
	for _, tt := range refused {
		t.Run(tt.name, func(t *testing.T) {
			path := writeConfig(t, tt.content)
			_, err := Load(Options{Explicit: path})
			require.Error(t, err)
			assert.Equal(t, fmt.Sprintf("%s:%d: the file has more than one YAML document, and a config file holds one. "+
				"Merge them, or remove all but one", path, tt.line), err.Error())
		})
	}

	// Each one is read whole: none may hide the site.
	accepted := []struct{ name, content string }{
		{"a start marker", "---\n" + minimalSite},
		{"an end marker", minimalSite + "...\n"},
		{"a comment after the end marker", minimalSite + "...\n# the end\n"},
		{"a directive", "%YAML 1.2\n---\n" + minimalSite},
		{"a marker in a comment", "# ---\n" + minimalSite},
		{"a marker in a quoted value", minimalSite + "    notes: '---'\n"},
		{"a marker in a block value", minimalSite + "    notes: |\n      ---\n"},
		{"an empty second document", minimalSite + "---\n"},
		{"a second document of comments", minimalSite + "---\n# c\n"},
		{"empty documents after the end marker", minimalSite + "...\n---\n...\n---\n"},
		{"an empty first document", "---\n---\n" + minimalSite},
		{"empty documents before", "# c\n---\n...\n---\n# c\n---\n" + minimalSite},
		{"a directive and an empty first document", "%YAML 1.2\n---\n---\n" + minimalSite},
	}
	for _, tt := range accepted {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := loadString(t, tt.content)
			require.NoError(t, err)
			assert.Contains(t, cfg.Sites, "demo")
		})
	}

	t.Run("only empty documents", func(t *testing.T) {
		cfg, err := loadString(t, "---\n---\n")
		require.NoError(t, err)
		assert.Empty(t, cfg.Sites)
	})
	t.Run("lines stay right after an empty first document", func(t *testing.T) {
		path := writeConfig(t, "---\n---\nlimits:\n  max_iterations: 2.5\n")
		_, err := Load(Options{Explicit: path})
		require.Error(t, err)
		assert.Contains(t, err.Error(), path+":4: limits.max_iterations must be a whole number")
	})
}

func site(extra string) string {
	return "sites:\n  s:\n" + extra
}

func TestLoad_invalid(t *testing.T) {
	ssh := "    transport: ssh\n    ssh:\n      host: example-staging\n    path: /var/www/html\n"
	tests := []struct {
		name    string
		content string
		want    string
	}{
		{"site name leading dash", "sites:\n  -x:\n    url: http://localhost\n", "start with a letter or digit"},
		{"site name leading dot", "sites:\n  .x:\n    url: http://localhost\n", "start with a letter or digit"},
		{"url port zero", site("    url: http://localhost:0\n"), "between 1 and 65535"},
		{"url port too high", site("    url: http://localhost:65536\n"), "between 1 and 65535"},
		{"ssh host semicolon", site("    url: https://example.com\n    transport: ssh\n    ssh:\n      host: 'h;x'\n    path: /var/www\n"), "~/.ssh/config"},
		{"ssh host option after user", site("    url: https://example.com\n    transport: ssh\n    ssh:\n      host: u@-h\n    path: /var/www\n"), "~/.ssh/config"},
		{"ssh host url", site("    url: https://example.com\n    transport: ssh\n    ssh:\n      host: ssh://h\n    path: /var/www\n"), "~/.ssh/config"},
		{"site name", "sites:\n  'bad name':\n    url: http://localhost\n", `site "bad name"`},
		{"url missing", site("    transport: docker\n"), "url"},
		{"url scheme", site("    url: ftp://example.com\n"), "http or https"},
		{"url no scheme", site("    url: example.com\n"), "http or https"},
		{"url no host", site("    url: http:///path\n"), "host"},
		{"url credentials", site("    url: https://user:secret@example.com\n"), "credentials"},
		{"url query", site("    url: https://example.com/?a=1\n"), "query"},
		{"url fragment", site("    url: https://example.com/#top\n"), "fragment"},
		{"transport missing", site("    url: https://example.com\n    path: /var/www\n"), "transport"},
		{"transport unknown", site("    url: https://example.com\n    transport: ftp\n"), `"ftp"`},
		{"path missing", site("    url: https://example.com\n" + strings.Replace(ssh, "    path: /var/www/html\n", "", 1)), "path"},
		{"path relative", site("    url: https://example.com\n    transport: ssh\n    ssh:\n      host: h\n    path: var/www\n"), "absolute"},
		{"path backslash", site("    url: https://example.com\n    transport: ssh\n    ssh:\n      host: h\n    path: '\\var\\www'\n"), "absolute"},
		{"path windows drive", site("    url: https://example.com\n    transport: ssh\n    ssh:\n      host: h\n    path: 'C:/www'\n"), "absolute"},
		{"wp_path relative", site("    url: https://example.com\n" + ssh + "    wp_path: wp\n"), "wp_path"},
		{"error_log relative", site("    url: https://example.com\n" + ssh + "    error_log: logs/php.log\n"), "error_log"},
		{"ssh host dash", site("    url: https://example.com\n    transport: ssh\n    ssh:\n      host: -oProxyCommand=x\n    path: /var/www\n"), "~/.ssh/config"},
		{"ssh host space", site("    url: https://example.com\n    transport: ssh\n    ssh:\n      host: 'a b'\n    path: /var/www\n"), "ssh.host"},
		{"ssh host missing", site("    url: https://example.com\n    transport: ssh\n    path: /var/www\n"), "ssh.host"},
		{"docker container dash", site("    url: https://example.com\n    transport: docker\n    docker:\n      container: -v\n    path: /var/www\n"), "docker.container"},
		{"docker container missing", site("    url: https://example.com\n    transport: docker\n    path: /var/www\n"), "docker.container"},
		{"ssh with docker block", site("    url: https://example.com\n" + ssh + "    docker:\n      container: c\n"), "docker"},
		{"docker with ssh block", site("    url: https://example.com\n    transport: docker\n    docker:\n      container: c\n    ssh:\n      host: h\n    path: /var/www\n"), "ssh"},
		{"http_auth missing password", site("    url: https://example.com\n" + ssh + "    http_auth:\n      username_env: U\n"), "password_env"},
		{"http_auth bad name", site("    url: https://example.com\n" + ssh + "    http_auth:\n      username_env: U\n      password_env: 'a b'\n"), "password_env"},
		{"effort", "model:\n  effort: extreme\n", "effort"},
		{"iterations zero", "limits:\n  max_iterations: 0\n", "max_iterations"},
		{"one iteration", "limits:\n  max_iterations: 1\n", "limits.max_iterations must be at least 2"},
		{"iterations negative", "limits:\n  max_iterations: -1\n", "max_iterations"},
		{"iterations not whole", "limits:\n  max_iterations: 2.5\n", ":2: limits.max_iterations must be a whole number, such as 20, not 2.5"},
		{"iterations a float", "limits:\n  max_iterations: 3.0\n", "limits.max_iterations must be a whole number"},
		{"iterations quoted", "limits:\n  max_iterations: '3'\n", "limits.max_iterations must be a whole number"},
		{"tokens not whole", "limits:\n  max_tokens: 1.5e5\n", ":2: limits.max_tokens must be a whole number, such as 200000, not 1.5e5"},
		{"model name", "model:\n  name: 'claude opus'\n", `model.name "claude opus" is not a model ID, such as claude-sonnet-5-5`},
		{"model name escape", "model:\n  name: \"claude\\e[31m\"\n", "model.name"},
		{"tokens zero", "limits:\n  max_tokens: 0\n", "max_tokens"},
		{
			"tokens under one call's room", fmt.Sprintf("limits:\n  max_tokens: %d\n", domain.MinTokenBudget-1),
			fmt.Sprintf("limits.max_tokens must be at least %d, not %d: each model call needs room for %d tokens of output, so with less no call is made",
				domain.MinTokenBudget, domain.MinTokenBudget-1, domain.MinTokenBudget),
		},
		{"timeout zero", "limits:\n  timeout: 0s\n", "timeout"},
		{"timeout negative", "limits:\n  timeout: -5m\n", "timeout"},
		{"timeout no unit", "limits:\n  timeout: '600'\n", "timeout"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := writeConfig(t, tt.content)
			_, err := Load(Options{Explicit: path})
			require.Error(t, err)
			assert.Contains(t, err.Error(), path)
			assert.Contains(t, err.Error(), tt.want)
		})
	}
}

func TestLoad_valid(t *testing.T) {
	tests := []struct {
		name    string
		content string
	}{
		{"ssh with user and host", site("    url: https://example.com/blog\n    transport: ssh\n    ssh:\n      host: deploy@example.com\n    path: /var/www/html\n")},
		{"site name punctuation", "sites:\n  acme.staging_2-b:\n    url: http://localhost\n    transport: docker\n    docker:\n      container: c.1_a-b\n    path: /srv\n"},
		{"all efforts", "model:\n  effort: xhigh\n"},
		{"room for one call", fmt.Sprintf("limits:\n  max_tokens: %d\n", domain.MinTokenBudget)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := loadString(t, tt.content)
			require.NoError(t, err)
		})
	}
}

func TestLoad_reportsAllProblems(t *testing.T) {
	path := writeConfig(t, `
model:
  effort: extreme
limits:
  max_iterations: 0
sites:
  a:
    url: ftp://example.com
    transport: ssh
    path: relative
  b:
    url: https://example.com
`)
	_, err := Load(Options{Explicit: path})
	require.Error(t, err)

	msg := err.Error()
	for _, want := range []string{"effort", "max_iterations", `site "a"`, `site "b"`, "http or https", "absolute", "ssh.host", "transport"} {
		assert.Contains(t, msg, want)
	}
}

func TestLoad_neverEchoesSecretLookingValues(t *testing.T) {
	_, err := loadString(t, site("    url: https://user:hunter2@example.com\n"))
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "hunter2")
}

func TestLoad_global(t *testing.T) {
	t.Run("uses XDG_CONFIG_HOME", func(t *testing.T) {
		_, xdg := isolateHome(t)
		dir := filepath.Join(xdg, "wp-agent")
		require.NoError(t, os.MkdirAll(dir, 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(minimalSite), 0o600))

		cfg, err := Load(Options{Env: os.Getenv})
		require.NoError(t, err)
		assert.Contains(t, cfg.Sites, "demo")
	})

	t.Run("falls back to home when XDG_CONFIG_HOME is unset", func(t *testing.T) {
		home, _ := isolateHome(t)
		t.Setenv("XDG_CONFIG_HOME", "")
		dir := filepath.Join(home, ".config", "wp-agent")
		require.NoError(t, os.MkdirAll(dir, 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(minimalSite), 0o600))

		_, err := Load(Options{Env: os.Getenv})
		require.NoError(t, err)
	})

	t.Run("ignores a relative XDG_CONFIG_HOME", func(t *testing.T) {
		home, _ := isolateHome(t)
		t.Setenv("XDG_CONFIG_HOME", "relative/dir")
		_, err := Load(Options{Env: os.Getenv})
		require.Error(t, err)
		assert.Contains(t, err.Error(), filepath.Join(home, ".config", "wp-agent", "config.yaml"))
	})

	t.Run("missing file says where it should be", func(t *testing.T) {
		_, xdg := isolateHome(t)
		_, err := Load(Options{Env: os.Getenv})
		require.Error(t, err)
		assert.Contains(t, err.Error(), filepath.Join(xdg, "wp-agent", "config.yaml"))
		assert.Contains(t, err.Error(), "config.example.yaml")
	})
}

func TestLoad_missingExplicitFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nope.yaml")
	_, err := Load(Options{Explicit: path})
	require.Error(t, err)
	assert.Contains(t, err.Error(), path)
}

func TestLoad_refusesWritableByOthers(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file modes mean nothing on Windows")
	}
	for _, mode := range []os.FileMode{0o620, 0o602, 0o666} {
		path := writeConfig(t, minimalSite)
		require.NoError(t, os.Chmod(path, mode))

		_, err := Load(Options{Explicit: path})
		require.Error(t, err, mode.String())
		assert.Contains(t, err.Error(), "chmod go-w "+path)
	}

	path := writeConfig(t, minimalSite)
	require.NoError(t, os.Chmod(path, 0o644)) //nolint:gosec // Testing that this mode is accepted.
	_, err := Load(Options{Explicit: path})
	require.NoError(t, err, "readable by others is fine")
}

func TestConfig_Site(t *testing.T) {
	two := minimalSite + `
  staging:
    url: https://staging.example.com
    transport: ssh
    ssh:
      host: example-staging
    path: /var/www/html
`
	t.Run("empty name with one site", func(t *testing.T) {
		cfg, err := loadString(t, minimalSite)
		require.NoError(t, err)
		s, err := cfg.Site("")
		require.NoError(t, err)
		assert.Equal(t, "demo", s.Name)
	})
	t.Run("empty name with several sites lists them", func(t *testing.T) {
		cfg, err := loadString(t, two)
		require.NoError(t, err)
		_, err = cfg.Site("")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "so pick one with --site or WP_AGENT_SITE. Known sites: demo, staging")
	})
	t.Run("empty name with no sites", func(t *testing.T) {
		cfg, err := loadString(t, "")
		require.NoError(t, err)
		_, err = cfg.Site("")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "no sites")
	})
	t.Run("known name", func(t *testing.T) {
		cfg, err := loadString(t, two)
		require.NoError(t, err)
		s, err := cfg.Site("staging")
		require.NoError(t, err)
		assert.Equal(t, "example-staging", s.SSH.Host)
	})
	t.Run("unknown name lists the known ones", func(t *testing.T) {
		cfg, err := loadString(t, two)
		require.NoError(t, err)
		_, err = cfg.Site("prod")
		require.Error(t, err)
		assert.Contains(t, err.Error(), `"prod"`)
		assert.Contains(t, err.Error(), "demo, staging")
	})
}

const authSite = `
sites:
  staging:
    url: https://staging.example.com
    transport: ssh
    ssh:
      host: example-staging
    path: /var/www/html
    http_auth:
      username_env: WPA_TEST_USER
      password_env: WPA_TEST_PASSWORD
`

func TestSite_Credentials(t *testing.T) {
	load := func(t *testing.T) Site {
		t.Helper()
		cfg, err := loadString(t, authSite)
		require.NoError(t, err)
		s, err := cfg.Site("staging")
		require.NoError(t, err)
		return s
	}

	t.Run("reads the environment", func(t *testing.T) {
		t.Setenv("WPA_TEST_USER", "alice")
		t.Setenv("WPA_TEST_PASSWORD", "s3cret")
		user, pass, err := load(t).Credentials()
		require.NoError(t, err)
		assert.Equal(t, "alice", user)
		assert.Equal(t, "s3cret", pass)
	})
	t.Run("none without http_auth", func(t *testing.T) {
		cfg, err := loadString(t, minimalSite)
		require.NoError(t, err)
		s, err := cfg.Site("demo")
		require.NoError(t, err)
		user, pass, err := s.Credentials()
		require.NoError(t, err)
		assert.Empty(t, user)
		assert.Empty(t, pass)
	})
	t.Run("unset variable is named, other value is not leaked", func(t *testing.T) {
		t.Setenv("WPA_TEST_USER", "alice")
		_, _, err := load(t).Credentials()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "WPA_TEST_PASSWORD")
		assert.NotContains(t, err.Error(), "alice")
	})
	t.Run("empty variable is an error too", func(t *testing.T) {
		t.Setenv("WPA_TEST_USER", "")
		t.Setenv("WPA_TEST_PASSWORD", "s3cret")
		_, _, err := load(t).Credentials()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "WPA_TEST_USER")
		assert.NotContains(t, err.Error(), "s3cret")
	})
	t.Run("the file loads even when the variables are unset", func(t *testing.T) {
		_ = load(t)
	})
}

// notesSite loads a site with notes: notes/staging.md in the directory of its
// own config file, and returns the site and that directory.
func notesSite(t *testing.T, notes string) (Site, string) {
	t.Helper()
	path := writeConfig(t, "sites:\n  s:\n    url: http://localhost\n    transport: docker\n    docker:\n      container: c\n    path: /srv\n    notes: '"+notes+"'\n")
	cfg, err := Load(Options{Explicit: path})
	require.NoError(t, err)
	s, err := cfg.Site("s")
	require.NoError(t, err)
	return s, filepath.Dir(path)
}

func writeFile(t *testing.T, path string, data []byte) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, data, 0o600))
}

func TestSite_ReadNotes(t *testing.T) {
	t.Run("reads a file", func(t *testing.T) {
		s, dir := notesSite(t, "notes/staging.md")
		writeFile(t, filepath.Join(dir, "notes", "staging.md"), []byte("Uses a CDN.\n"))
		got, err := s.ReadNotes()
		require.NoError(t, err)
		assert.Equal(t, "Uses a CDN.\n", got)
	})
	t.Run("no notes is empty", func(t *testing.T) {
		cfg, err := loadString(t, minimalSite)
		require.NoError(t, err)
		s, _ := cfg.Site("demo")
		got, err := s.ReadNotes()
		require.NoError(t, err)
		assert.Empty(t, got)
	})
	t.Run("exactly 16 KB is fine", func(t *testing.T) {
		s, dir := notesSite(t, "n.md")
		writeFile(t, filepath.Join(dir, "n.md"), []byte(strings.Repeat("a", 16*1024)))
		got, err := s.ReadNotes()
		require.NoError(t, err)
		assert.Len(t, got, 16*1024)
	})
	t.Run("over 16 KB fails", func(t *testing.T) {
		s, dir := notesSite(t, "n.md")
		writeFile(t, filepath.Join(dir, "n.md"), []byte(strings.Repeat("a", 16*1024+1)))
		_, err := s.ReadNotes()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "16 KB")
	})
	t.Run("missing file", func(t *testing.T) {
		s, dir := notesSite(t, "missing.md")
		_, err := s.ReadNotes()
		require.Error(t, err)
		assert.Contains(t, err.Error(), `can't read notes file "missing.md", which must be a file inside `+dir)
		assert.NotContains(t, err.Error(), "statat")
	})
	t.Run("a directory", func(t *testing.T) {
		s, dir := notesSite(t, "d")
		require.NoError(t, os.Mkdir(filepath.Join(dir, "d"), 0o700))
		_, err := s.ReadNotes()
		require.Error(t, err)
	})
	t.Run("not UTF-8, content not echoed", func(t *testing.T) {
		s, dir := notesSite(t, "n.md")
		writeFile(t, filepath.Join(dir, "n.md"), []byte("secret-\xff\xfe-text"))
		_, err := s.ReadNotes()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "UTF-8")
		assert.NotContains(t, err.Error(), "secret")
	})
	t.Run("NUL byte", func(t *testing.T) {
		s, dir := notesSite(t, "n.md")
		writeFile(t, filepath.Join(dir, "n.md"), []byte("a\x00b"))
		_, err := s.ReadNotes()
		require.Error(t, err)
	})
	t.Run("parent directory", func(t *testing.T) {
		s, dir := notesSite(t, "../x")
		writeFile(t, filepath.Join(filepath.Dir(dir), "x"), []byte("outside"))
		_, err := s.ReadNotes()
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "outside")
		assert.Equal(t, `site "s": notes file "../x" is not inside `+dir+
			", the directory of the config file that names it. Notes must be inside that directory", err.Error())
	})
	t.Run("absolute path", func(t *testing.T) {
		outside := filepath.Join(t.TempDir(), "x.md")
		writeFile(t, outside, []byte("outside"))
		s, _ := notesSite(t, filepath.ToSlash(outside))
		_, err := s.ReadNotes()
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "outside")
	})
	t.Run("symlink out of the directory", func(t *testing.T) {
		s, dir := notesSite(t, "link.md")
		outside := filepath.Join(t.TempDir(), "x.md")
		writeFile(t, outside, []byte("outside"))
		if err := os.Symlink(outside, filepath.Join(dir, "link.md")); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		_, err := s.ReadNotes()
		require.Error(t, err)
		assert.Contains(t, err.Error(), `site "s": can't read notes file "link.md", which must be a file inside `+dir+
			", the directory of the config file that names it: ")
		assert.NotContains(t, err.Error(), "statat", "no system call names")
		assert.NotContains(t, err.Error(), "outside")
	})
	t.Run("symlink to a directory outside", func(t *testing.T) {
		s, dir := notesSite(t, "linkdir/x.md")
		outside := t.TempDir()
		writeFile(t, filepath.Join(outside, "x.md"), []byte("outside"))
		if err := os.Symlink(outside, filepath.Join(dir, "linkdir")); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		_, err := s.ReadNotes()
		require.Error(t, err)
	})
	t.Run("symlink inside the directory is fine", func(t *testing.T) {
		s, dir := notesSite(t, "link.md")
		writeFile(t, filepath.Join(dir, "real.md"), []byte("inside"))
		if err := os.Symlink("real.md", filepath.Join(dir, "link.md")); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		got, err := s.ReadNotes()
		require.NoError(t, err)
		assert.Equal(t, "inside", got)
	})
}
