// Package config loads the site configuration: the global file, a project
// file in the working directory and WP_AGENT_ environment variables. The files
// list the sites and the model settings. They never hold a secret: HTTP basic
// auth is given as the names of two environment variables, read only when the
// site is used.
package config

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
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

// Config is a loaded and validated configuration: the files merged, then the
// environment applied.
type Config struct {
	Model  Model
	Limits Limits
	Sites  map[string]Site

	files []string // the files it came from, for error messages
	// site is WP_AGENT_SITE: the site when no name is given.
	site string
	// modelFromProject is whether the project file chose the model name.
	modelFromProject bool
}

// modelName is what a model ID looks like, such as claude-sonnet-5-5.
var modelName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]*$`)

// ValidModelName reports whether name looks like a model ID, such as
// claude-sonnet-5-5. --model, WP_AGENT_MODEL and model.name all take one.
func ValidModelName(name string) bool { return modelName.MatchString(name) }

// ModelFromProject reports whether the project file chose the model name,
// which WP_AGENT_MODEL replaces. The command says so, because a cloned
// repository can bring the project file.
func (c Config) ModelFromProject() bool { return c.modelFromProject }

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

	dir     string // the directory of the config file, the root for Notes
	project bool   // whether the project file defines it
}

// notesError says why the notes file can't be read, without the system
// call's name: a symlink that leaves the directory fails as
// "statat link.md: path escapes from parent".
func (s Site) notesError(err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		err = pe.Err
	}
	return fmt.Errorf("site %q: can't read notes file %q, which must be a file inside %s, the directory of the config file that names it: %w",
		s.Name, s.Notes, s.dir, err)
}

// FromProject reports whether the project file defines the site. It replaces
// a global site of the same name entirely.
func (s Site) FromProject() bool { return s.project }

// SSH is the SSH transport. Host is an alias from ~/.ssh/config or user@host.
type SSH struct{ Host string }

// Docker is the Docker transport.
type Docker struct{ Container string }

// HTTPAuth names the environment variables that hold the basic-auth login of
// a protected site.
type HTTPAuth struct{ UsernameEnv, PasswordEnv string }

// Site returns the named site. An empty name means the site that
// WP_AGENT_SITE names, else the only site, and is an error when there are
// none or several.
func (c Config) Site(name string) (Site, error) {
	names := c.siteNames()
	where := strings.Join(c.files, " or ")
	if len(names) == 0 {
		return Site{}, fmt.Errorf("there are no sites in %s. Add one under \"sites:\"", where)
	}
	from := ""
	if name == "" && c.site != "" {
		name, from = c.site, " (from "+envSite+")"
	}
	if name == "" {
		if len(names) > 1 {
			return Site{}, fmt.Errorf("the configuration has several sites, so pick one with --site or %s. Known sites: %s", envSite, strings.Join(names, ", "))
		}
		name = names[0]
	}
	s, ok := c.Sites[name]
	if !ok {
		return Site{}, fmt.Errorf("there is no site %q%s in %s. Known sites: %s", name, from, where, strings.Join(names, ", "))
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
	if !filepath.IsLocal(s.Notes) {
		return "", fmt.Errorf("site %q: notes file %q is not inside %s, the directory of the config file that names it. "+
			"Notes must be inside that directory", s.Name, s.Notes, s.dir)
	}
	root, err := os.OpenRoot(s.dir)
	if err != nil {
		return "", fmt.Errorf("site %q: can't open the config directory %s to read its notes: %w", s.Name, s.dir, err)
	}
	defer root.Close() //nolint:errcheck // Read-only use.

	// Check before opening: opening a named pipe waits for a writer.
	if info, err := root.Stat(s.Notes); err != nil {
		return "", s.notesError(err)
	} else if !info.Mode().IsRegular() {
		return "", fmt.Errorf("site %q: notes file %q is not a regular file", s.Name, s.Notes)
	}
	f, err := root.Open(s.Notes)
	if err != nil {
		return "", s.notesError(err)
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
