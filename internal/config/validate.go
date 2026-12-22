package config

import (
	"fmt"
	"net/url"
	"path"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/arielcr/wp-agent/internal/domain"
)

// minMaxTokens is the smallest token budget that allows a model call: the
// loop doesn't make one with less than 1,024 tokens of the budget left, the
// least that a short report needs.
const minMaxTokens = 1024

var (
	siteNameRe  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	containerRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)
	envNameRe   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	efforts     = []string{"low", "medium", "high", "xhigh", "max"}
)

// problemsError reports every problem of a file at once, so the user fixes
// them in one pass.
func problemsError(path string, problems []string) error {
	if len(problems) == 1 {
		return fmt.Errorf("%s: %s", path, problems[0])
	}
	return fmt.Errorf("%s has %d problems:\n  - %s", path, len(problems), strings.Join(problems, "\n  - "))
}

// validate checks the values of a file that has its defaults, and returns
// every problem found.
func (f file) validate() []string {
	var problems []string
	add := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }

	if !slices.Contains(efforts, f.Model.Effort) {
		add("model.effort is %q, but it must be one of: %s", f.Model.Effort, strings.Join(efforts, ", "))
	}
	if *f.Limits.MaxIterations < 2 {
		add("limits.max_iterations must be at least 2, so the model has a turn to submit its report, not %d", *f.Limits.MaxIterations)
	}
	if *f.Limits.MaxTokens < minMaxTokens {
		add("limits.max_tokens must be at least %d, not %d: each model call needs room for %d tokens of output, so with less no call is made",
			minMaxTokens, *f.Limits.MaxTokens, minMaxTokens)
	}
	if d, err := time.ParseDuration(*f.Limits.Timeout); err != nil {
		add("limits.timeout is %q, but it must be a duration such as 90s or 10m", *f.Limits.Timeout)
	} else if d <= 0 {
		add("limits.timeout must be greater than 0, not %q", *f.Limits.Timeout)
	}

	names := make([]string, 0, len(f.Sites))
	for name := range f.Sites {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		for _, p := range f.Sites[name].validate(name) {
			add("site %q: %s", name, p)
		}
	}
	return problems
}

func (s fileSite) validate(name string) []string {
	var problems []string
	add := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }

	if !siteNameRe.MatchString(name) {
		add("the name must start with a letter or digit and may then have letters, digits, \".\", \"_\" and \"-\"")
	}
	if err := checkURL(s.URL); err != "" {
		add("%s", err)
	}
	switch s.Transport {
	case TransportSSH:
		if s.SSH == nil || s.SSH.Host == "" {
			add("ssh.host is required with transport ssh")
		} else if !domain.ValidSSHHost(s.SSH.Host) {
			add("ssh.host %q is not valid. Use a plain host name, user@host, or an alias from ~/.ssh/config: names with other characters need an alias there", s.SSH.Host)
		}
		if s.Docker != nil {
			add("the docker block doesn't belong with transport ssh. Remove it")
		}
	case TransportDocker:
		if s.Docker == nil || s.Docker.Container == "" {
			add("docker.container is required with transport docker")
		} else if !containerRe.MatchString(s.Docker.Container) {
			add("docker.container %q is not a valid container name. It must start with a letter or digit and may then have letters, digits, \".\", \"_\" and \"-\"", s.Docker.Container)
		}
		if s.SSH != nil {
			add("the ssh block doesn't belong with transport docker. Remove it")
		}
	case "":
		add("transport is required. Use %q or %q", TransportSSH, TransportDocker)
	default:
		add("transport is %q, but it must be %q or %q", s.Transport, TransportSSH, TransportDocker)
	}

	for _, p := range []struct{ key, value string }{{"path", s.Path}, {"wp_path", s.WPPath}, {"error_log", s.ErrorLog}} {
		if p.value == "" {
			if p.key == "path" {
				add("path is required: the WordPress directory on the server")
			}
			continue
		}
		if !isServerPath(p.value) {
			add("%s %q must be an absolute path on the server, with forward slashes, such as /var/www/html", p.key, p.value)
		}
	}

	if a := s.HTTPAuth; a != nil {
		for _, e := range []struct{ key, value string }{{"username_env", a.UsernameEnv}, {"password_env", a.PasswordEnv}} {
			switch {
			case e.value == "":
				add("http_auth.%s is required: the name of an environment variable", e.key)
			case !envNameRe.MatchString(e.value):
				add("http_auth.%s %q is not a valid environment variable name. Give the name, not the value", e.key, e.value)
			}
		}
	}
	return problems
}

// checkURL returns what is wrong with a site URL, or "".
func checkURL(raw string) string {
	if raw == "" {
		return "url is required, for example https://example.com"
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return "url must use http or https, such as https://example.com"
	}
	switch {
	case u.Hostname() == "":
		return "url must have a host"
	case u.User != nil:
		return "url must not contain credentials. Use http_auth for a protected site"
	case u.RawQuery != "" || u.ForceQuery:
		return "url must not have a query string"
	case badPort(u.Port()):
		return "url port must be between 1 and 65535"
	case u.Fragment != "" || strings.Contains(raw, "#"):
		return "url must not have a fragment"
	}
	return ""
}

// isServerPath reports whether p is an absolute path on a unix server. It is
// not filepath.IsAbs, which depends on the user's own system.
func isServerPath(p string) bool {
	if !path.IsAbs(p) || strings.Contains(p, `\`) {
		return false
	}
	return !strings.ContainsFunc(p, unicode.IsControl)
}

// badPort reports whether a port that is present is outside 1 to 65535.
func badPort(port string) bool {
	if port == "" {
		return false
	}
	n, err := strconv.Atoi(port)
	return err != nil || n < 1 || n > 65535
}
