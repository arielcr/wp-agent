// Package config loads the site configuration. The file lists the sites and
// the model settings. It never holds a secret: HTTP basic auth is given as the
// names of two environment variables, read only when the site is used.
package config

import (
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// Transport values.
const (
	TransportSSH    = "ssh"
	TransportDocker = "docker"
)

// maxNotesSize is the largest notes file we read, so a notes file can't fill
// the model's context.
const maxNotesSize = 16 * 1024

// Config is a loaded and validated configuration.
type Config struct {
	Model  Model
	Limits Limits
	Sites  map[string]Site

	path string // the file it came from, for error messages
}

// Model selects the model and how hard it thinks.
type Model struct {
	Name   string
	Effort string // low, medium, high, xhigh or max
}

// Limits bound an audit. Every field is positive: here nobody means "no
// limit" by 0.
type Limits struct {
	MaxIterations int
	MaxTokens     int64
	Timeout       time.Duration
}

// Site is one WordPress site and how to reach it.
type Site struct {
	Name      string
	URL       string
	Transport string // TransportSSH or TransportDocker
	// Path is the WordPress directory on the server. Always forward slashes.
	Path string
	// Notes is a file with context for the model, relative to the directory of
	// the config file (the real one, when the config is a symlink).
	Notes    string
	WPPath   string // optional: the wp program on the server
	ErrorLog string // optional: the PHP error log on the server
	SSH      SSH
	Docker   Docker
	HTTPAuth *HTTPAuth

	dir string // the directory of the config file, the root for Notes
}

// SSH is the SSH transport. Host is an alias from ~/.ssh/config or user@host.
type SSH struct{ Host string }

// Docker is the Docker transport.
type Docker struct{ Container string }

// HTTPAuth names the environment variables that hold the basic-auth login of
// a protected site.
type HTTPAuth struct{ UsernameEnv, PasswordEnv string }

// Site returns the named site. An empty name means the only site, and is an
// error when there are none or several.
func (c Config) Site(name string) (Site, error) {
	names := c.siteNames()
	if name == "" {
		switch len(names) {
		case 0:
			return Site{}, fmt.Errorf("%s defines no sites. Add one under \"sites:\"", c.path)
		case 1:
			name = names[0]
		default:
			return Site{}, fmt.Errorf("%s defines several sites, so pick one with --site. Known sites: %s", c.path, strings.Join(names, ", "))
		}
	}
	s, ok := c.Sites[name]
	if !ok {
		return Site{}, fmt.Errorf("there is no site %q in %s. Known sites: %s", name, c.path, strings.Join(names, ", "))
	}
	return s, nil
}

func (c Config) siteNames() []string {
	names := make([]string, 0, len(c.Sites))
	for name := range c.Sites {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// Credentials returns the basic-auth login from the environment. Without
// http_auth it returns empty strings. An unset or empty variable is an error
// that names the variable, never a value.
func (s Site) Credentials() (username, password string, err error) {
	if s.HTTPAuth == nil {
		return "", "", nil
	}
	username, err = s.env(s.HTTPAuth.UsernameEnv, "username_env")
	if err != nil {
		return "", "", err
	}
	password, err = s.env(s.HTTPAuth.PasswordEnv, "password_env")
	if err != nil {
		return "", "", err
	}
	return username, password, nil
}

func (s Site) env(name, key string) (string, error) {
	v := os.Getenv(name)
	if v == "" {
		return "", fmt.Errorf("site %q needs the environment variable %s (http_auth.%s), but it is unset or empty", s.Name, name, key)
	}
	return v, nil
}

// ReadNotes returns the contents of the notes file, or "" when the site has
// none. The file is opened through a root at the directory of the config
// file, so no "..", absolute path or symlink can leave it. The content never
// appears in an error.
func (s Site) ReadNotes() (string, error) {
	if s.Notes == "" {
		return "", nil
	}
	root, err := os.OpenRoot(s.dir)
	if err != nil {
		return "", fmt.Errorf("site %q: can't open the config directory to read its notes: %w", s.Name, err)
	}
	defer root.Close() //nolint:errcheck // Read-only use.

	// Check before opening: opening a named pipe waits for a writer.
	if info, err := root.Stat(s.Notes); err != nil {
		return "", fmt.Errorf("site %q: can't read notes file %q. It must be a file inside the directory of the config file: %w", s.Name, s.Notes, err)
	} else if !info.Mode().IsRegular() {
		return "", fmt.Errorf("site %q: notes file %q is not a regular file", s.Name, s.Notes)
	}
	f, err := root.Open(s.Notes)
	if err != nil {
		return "", fmt.Errorf("site %q: can't read notes file %q. It must be a file inside the directory of the config file: %w", s.Name, s.Notes, err)
	}
	defer f.Close() //nolint:errcheck // Read-only use.

	info, err := f.Stat()
	if err != nil {
		return "", fmt.Errorf("site %q: can't read notes file %q: %w", s.Name, s.Notes, err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("site %q: notes file %q is not a regular file", s.Name, s.Notes)
	}

	data, err := io.ReadAll(io.LimitReader(f, maxNotesSize+1))
	if err != nil {
		return "", fmt.Errorf("site %q: can't read notes file %q: %w", s.Name, s.Notes, err)
	}
	if len(data) > maxNotesSize {
		return "", fmt.Errorf("site %q: notes file %q is larger than 16 KB. Shorten it", s.Name, s.Notes)
	}
	if !utf8.Valid(data) || strings.IndexByte(string(data), 0) >= 0 {
		return "", fmt.Errorf("site %q: notes file %q is not UTF-8 text", s.Name, s.Notes)
	}
	return string(data), nil
}
