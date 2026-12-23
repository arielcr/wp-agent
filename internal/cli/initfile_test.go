package cli

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/config"
)

var acmeSite = siteAnswers{
	Name: "acme", Transport: config.TransportSSH, Host: "example-host", Path: "/var/www/html", URL: "https://example.com",
}

// loadText loads a config given as text, through a file of its own.
func loadText(t *testing.T, text string) config.Config {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(path, []byte(text), 0o600))
	cfg, err := config.Load(config.Options{Explicit: path})
	require.NoError(t, err, text)
	return cfg
}

func TestAddSite(t *testing.T) {
	tests := []struct {
		name string
		src  string
		// prefix is what must stay at the start of the result, and suffix at its end.
		prefix, suffix string
		sites          []string
	}{
		{"empty file", "", "sites:\n  acme:\n", "", []string{"acme"}},
		{"only comments", "# nothing yet\n", "# nothing yet\n\nsites:\n  acme:\n", "", []string{"acme"}},
		{"no newline at the end", "model:\n  effort: low", "model:\n  effort: low\n\nsites:\n  acme:\n", "", []string{"acme"}},
		{"sites empty", "sites:\n", "sites:\n  acme:\n", "", []string{"acme"}},
		{"sites empty flow", "model:\n  effort: low\nsites: {}  # none yet\n", "model:\n  effort: low\nsites:  # none yet\n  acme:\n", "", []string{"acme"}},
		{"sites null", "sites: null\n", "sites:\n  acme:\n", "", []string{"acme"}},
		{
			"last key",
			"# top\nmodel:\n  effort: low # why\n\nsites:\n  # the first\n  one:\n    url: https://one.example.com\n    transport: ssh\n    ssh: {host: one}\n    path: /srv/one\n\n# end\n",
			"# top\nmodel:\n  effort: low # why\n\nsites:\n  # the first\n  one:\n    url: https://one.example.com\n    transport: ssh\n    ssh: {host: one}\n    path: /srv/one\n",
			"\n# end\n",
			[]string{"one", "acme"},
		},
		{
			"another key follows, with four spaces",
			"sites:\n    one:\n        url: https://one.example.com\n        transport: ssh\n        ssh: {host: one}\n        path: /srv/one\n\nlimits:\n  max_iterations: 5 # kept\n",
			"sites:\n    one:\n        url: https://one.example.com\n        transport: ssh\n        ssh: {host: one}\n        path: /srv/one\n    acme:\n        url: https://example.com\n",
			"\nlimits:\n  max_iterations: 5 # kept\n",
			[]string{"one", "acme"},
		},
		{
			"a comment at the left margin ends the sites",
			"sites:\n  one:\n    url: https://one.example.com\n    transport: ssh\n    ssh: {host: one}\n    path: /srv/one\n# limits come next\nlimits:\n  max_iterations: 5\n",
			"sites:\n  one:\n    url: https://one.example.com\n    transport: ssh\n    ssh: {host: one}\n    path: /srv/one\n  acme:\n",
			"# limits come next\nlimits:\n  max_iterations: 5\n",
			[]string{"one", "acme"},
		},
		{
			"windows line endings",
			"sites:\r\n  one:\r\n    url: https://one.example.com\r\n    transport: ssh\r\n    ssh: {host: one}\r\n    path: /srv/one\r\n",
			"sites:\r\n  one:\r\n    url: https://one.example.com\r\n    transport: ssh\r\n    ssh: {host: one}\r\n    path: /srv/one\r\n  acme:\r\n",
			"\r\n",
			[]string{"one", "acme"},
		},
		{
			"byte order mark",
			"\xEF\xBB\xBFsites:\n  one:\n    url: https://one.example.com\n    transport: ssh\n    ssh: {host: one}\n    path: /srv/one\n",
			"\xEF\xBB\xBFsites:\n  one:\n", "",
			[]string{"one", "acme"},
		},
		{
			"document start",
			"---\nsites:\n  one: {url: \"https://one.example.com\", transport: ssh, ssh: {host: one}, path: /srv/one}\n",
			"---\nsites:\n  one: {url: \"https://one.example.com\", transport: ssh, ssh: {host: one}, path: /srv/one}\n  acme:\n", "",
			[]string{"one", "acme"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := addSite(tc.src, acmeSite, false)

			require.NoError(t, err)
			assert.True(t, strings.HasPrefix(got, tc.prefix), "prefix %q in:\n%s", tc.prefix, got)
			assert.True(t, strings.HasSuffix(got, tc.suffix), "suffix %q in:\n%s", tc.suffix, got)
			cfg := loadText(t, got)
			for _, name := range tc.sites {
				assert.Contains(t, cfg.Sites, name)
			}
			assert.Len(t, cfg.Sites, len(tc.sites))
			assert.Equal(t, "https://example.com", cfg.Sites["acme"].URL)
			assert.Equal(t, "example-host", cfg.Sites["acme"].SSH.Host)
			assert.True(t, strings.HasSuffix(got, "\n"))
			// Everything of the original is still there, in order.
			for _, line := range strings.Split(strings.TrimSpace(strings.ReplaceAll(tc.src, "\r\n", "\n")), "\n") {
				if strings.HasPrefix(line, "sites: {}") || strings.HasPrefix(line, "sites: null") {
					continue
				}
				assert.Contains(t, strings.ReplaceAll(got, "\r\n", "\n"), line)
			}
		})
	}
}

func TestAddSiteKeepsTheOrderOfTheOriginalLines(t *testing.T) {
	got, err := addSite(existingConfig, acmeSite, false)

	require.NoError(t, err)
	assert.Equal(t, existingConfig, got[:len(existingConfig)])
}

func TestAddSiteDocker(t *testing.T) {
	site := siteAnswers{Name: "demo", Transport: config.TransportDocker, Host: "wp-agent-demo-cli", Path: "/var/www/html", URL: "http://localhost:8080"}

	got, err := addSite("", site, false)

	require.NoError(t, err)
	assert.Equal(t, "sites:\n  demo:\n    url: http://localhost:8080\n    transport: docker\n    docker:\n      container: wp-agent-demo-cli\n    path: /var/www/html\n", got)
	cfg := loadText(t, got)
	assert.Equal(t, "wp-agent-demo-cli", cfg.Sites["demo"].Docker.Container)
}

func TestAddSiteReplace(t *testing.T) {
	const src = `# header
sites:
  # about staging
  staging:   # the old one
    url: https://old.example.com
    transport: ssh
    ssh:
      host: old-host
    path: /var/www/old
    wp_path: /usr/local/bin/wp

    # a note inside
    notes: notes.md
  # between the sites
  other:
    url: https://other.example.com
    transport: ssh
    ssh: {host: other}
    path: /srv/other
limits:
  max_iterations: 5
`
	site := acmeSite
	site.Name = "staging"

	got, err := addSite(src, site, true)

	require.NoError(t, err)
	assert.Contains(t, got, "# header\nsites:\n  # about staging\n  staging:\n    url: https://example.com\n")
	assert.Contains(t, got, "  # between the sites\n  other:\n")
	assert.Contains(t, got, "limits:\n  max_iterations: 5\n")
	assert.NotContains(t, got, "old-host")
	assert.NotContains(t, got, "a note inside")
	cfg := loadText(t, got)
	assert.Len(t, cfg.Sites, 2)
	assert.Equal(t, "https://example.com", cfg.Sites["staging"].URL)
	assert.Empty(t, cfg.Sites["staging"].WPPath)
	assert.Equal(t, "https://other.example.com", cfg.Sites["other"].URL)
}

func TestAddSiteReplaceFlowSiteAndQuotedKey(t *testing.T) {
	const src = "sites:\n  \"acme\": {url: \"https://old.example.com\", transport: ssh, ssh: {host: old}, path: /srv/old}\n  keep: {url: \"https://keep.example.com\", transport: ssh, ssh: {host: keep}, path: /srv/keep}\n"

	got, err := addSite(src, acmeSite, true)

	require.NoError(t, err)
	cfg := loadText(t, got)
	assert.Len(t, cfg.Sites, 2)
	assert.Equal(t, "https://example.com", cfg.Sites["acme"].URL)
	assert.Equal(t, 1, strings.Count(got, "acme"))
}

func TestAddSiteReplaceTheLastSite(t *testing.T) {
	const src = "sites:\n  acme:\n    url: https://old.example.com\n    transport: ssh\n    ssh: {host: old}\n    path: /srv/old\n"

	got, err := addSite(src, acmeSite, true)

	require.NoError(t, err)
	assert.Equal(t, "sites:\n  acme:\n    url: https://example.com\n    transport: ssh\n    ssh:\n      host: example-host\n    path: /var/www/html\n", got)
}

func TestAddSiteRefuses(t *testing.T) {
	tests := []struct{ name, src, want string }{
		{"sites is a list", "sites:\n  - name: x\n", "block"},
		{"sites in flow style", "sites: {one: {url: \"https://o.example.com\"}}\n", "add the site by hand"},
		{"sites is a scalar", "sites: none\n", "add the site by hand"},
		{"the name exists", "sites:\n  acme:\n    url: https://old.example.com\n", "already"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := addSite(tc.src, acmeSite, false)

			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
	t.Run("replacing a name that isn't there", func(t *testing.T) {
		_, err := addSite("sites:\n  one:\n    url: https://one.example.com\n", acmeSite, true)

		require.Error(t, err)
	})
}

// Whatever the user types, what is written reads back as the same values.
func TestAddSiteQuotesWhatNeedsIt(t *testing.T) {
	tests := []siteAnswers{
		{Name: "123", Transport: "ssh", Host: "10.0.0.1", Path: "/srv/a b", URL: "https://example.com"},
		{Name: "true", Transport: "ssh", Host: "host", Path: "/srv/#hash", URL: "https://example.com/blog"},
		{Name: "null", Transport: "ssh", Host: "user@host", Path: "/srv/a: b", URL: "https://example.com:8443"},
		{Name: "1.5", Transport: "docker", Host: "web.1", Path: `/srv/"quoted"`, URL: "http://localhost:8080"},
		{Name: "yes", Transport: "ssh", Host: "no", Path: "/srv/é", URL: "https://example.com"},
		{Name: "a.b-c_d", Transport: "ssh", Host: "::1", Path: "/srv/'single'", URL: "https://example.com/x/"},
	}
	for _, site := range tests {
		t.Run(site.Name, func(t *testing.T) {
			got, err := addSite("", site, false)

			require.NoError(t, err)
			cfg := loadText(t, got)
			require.Contains(t, cfg.Sites, site.Name, got)
			loaded := cfg.Sites[site.Name]
			assert.Equal(t, site.URL, loaded.URL)
			assert.Equal(t, site.Path, loaded.Path)
			if site.Transport == "docker" {
				assert.Equal(t, site.Host, loaded.Docker.Container)
			} else {
				assert.Equal(t, site.Host, loaded.SSH.Host)
			}
		})
	}
}

func TestWriteFileAtomically(t *testing.T) {
	t.Run("a new file and its directories", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "a", "b", "config.yaml")

		require.NoError(t, writeFileAtomically(path, []byte("one\n"), 0o600))

		b, err := os.ReadFile(path) //nolint:gosec // A temporary directory of the test.
		require.NoError(t, err)
		assert.Equal(t, "one\n", string(b))
		assertNoTemp(t, filepath.Dir(path))
		if runtime.GOOS != "windows" {
			for _, d := range []string{filepath.Dir(path), filepath.Dir(filepath.Dir(path))} {
				info, err := os.Stat(d)
				require.NoError(t, err)
				assert.Equal(t, os.FileMode(0o700), info.Mode().Perm(), d)
			}
			info, err := os.Stat(path)
			require.NoError(t, err)
			assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
		}
	})
	t.Run("replaces by renaming", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "config.yaml")
		require.NoError(t, os.WriteFile(path, []byte("old\n"), 0o600))
		// A reader that opened the file before keeps seeing the old content, whole.
		reader, err := os.Open(path) //nolint:gosec // A temporary directory of the test.
		require.NoError(t, err)
		defer reader.Close() //nolint:errcheck // Read-only.
		before, err := os.Stat(path)
		require.NoError(t, err)

		require.NoError(t, writeFileAtomically(path, []byte("new\n"), 0o600))

		after, err := os.Stat(path)
		require.NoError(t, err)
		if runtime.GOOS != "windows" {
			assert.False(t, os.SameFile(before, after), "a new file took the place of the old one")
		}
		b := make([]byte, 16)
		n, _ := reader.Read(b)
		assert.Equal(t, "old\n", string(b[:n]))
		assertNoTemp(t, filepath.Dir(path))
	})
	t.Run("a failure leaves the original and no temporary file", func(t *testing.T) {
		if runtime.GOOS == "windows" || os.Getuid() == 0 {
			t.Skip("needs a directory that the user can't write to")
		}
		dir := t.TempDir()
		path := filepath.Join(dir, "config.yaml")
		require.NoError(t, os.WriteFile(path, []byte("old\n"), 0o600))
		require.NoError(t, os.Chmod(dir, 0o500)) //nolint:gosec // A directory that can't be written is the point.
		//nolint:gosec // Back to what the test directory needs to be removed.
		t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

		err := writeFileAtomically(path, []byte("new\n"), 0o600)

		require.Error(t, err)
		b, readErr := os.ReadFile(path) //nolint:gosec // A temporary directory of the test.
		require.NoError(t, readErr)
		assert.Equal(t, "old\n", string(b))
		assertNoTemp(t, dir)
	})
}
