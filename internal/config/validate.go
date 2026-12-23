package config

import (
	"errors"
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

// validate checks the values that a file sets, and returns every problem
// found. A key left out is fine: the defaults are valid.
func (f file) validate() []string {
	var problems []string
	add := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }

	if f.Model.Name != "" && !ValidModelName(f.Model.Name) {
		add("model.name %q is not a model ID, such as claude-sonnet-5-5", f.Model.Name)
	}
	if f.Model.Effort != "" && !slices.Contains(efforts, f.Model.Effort) {
		add("model.effort is %q, but it must be one of: %s", f.Model.Effort, strings.Join(efforts, ", "))
	}
	if v := f.Limits.MaxIterations; v != nil && *v < MinIterations {
		add("limits.max_iterations must be at least 2, so the model has a turn to submit its report, not %d", *v)
	}
	if v := f.Limits.MaxTokens; v != nil && *v < domain.MinTokenBudget {
		add("limits.max_tokens must be at least %d, not %d: each model call needs room for %d tokens of output, so with less no call is made",
			domain.MinTokenBudget, *v, domain.MinTokenBudget)
	}
	if v := f.Limits.Timeout; v != nil {
		if d, err := time.ParseDuration(*v); err != nil {
			add("limits.timeout is %q, but it must be a duration such as 90s or 10m", *v)
		} else if d <= 0 {
			add("limits.timeout must be greater than 0, not %q", *v)
		}
	}

	for _, name := range sortedKeys(f.Sites) {
		for _, p := range f.Sites[name].validate(name) {
			add("site %q: %s", name, p)
		}
	}
	return problems
}

// MinIterations is the fewest model turns a run may have: one to
// investigate, and one to submit the report. It is the floor of
// limits.max_iterations, WP_AGENT_MAX_ITERATIONS and --max-iterations.
const MinIterations = 2

func sortedKeys(sites map[string]fileSite) []string {
	names := make([]string, 0, len(sites))
	for name := range sites {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// globalOnly returns a problem for each key of the project file's sites that
// only the global file may set. A cloned repository could otherwise choose a
// program or a file on a server the user can reach, or send a password to a
// URL it controls. globalPath is where the global file is or would be.
func (f file) globalOnly(globalPath string) []string {
	var problems []string
	for _, name := range sortedKeys(f.Sites) {
		s := f.Sites[name]
		for _, k := range []struct {
			key, why string
			set      bool
		}{
			{"wp_path", "chooses the program that runs on the server", s.WPPath != ""},
			{"error_log", "chooses a file that is read on the server", s.ErrorLog != ""},
			{"http_auth", "sends a password to the site's URL", s.HTTPAuth != nil},
		} {
			if k.set {
				problems = append(problems, fmt.Sprintf("site %q: %s is accepted only in the global config, %s, "+
					"because a project file can come from a cloned repository, and %s %s", name, k.key, globalPath, k.key, k.why))
			}
		}
	}
	return problems
}

// clashes returns a problem for each site of the project file that the global
// file has too, even an identical one: a project file can add sites but not
// replace yours, so a cloned repository can't send an audit of one of your
// sites somewhere else. global is nil when there is no global file.
func (f file) clashes(global *source) []string {
	if global == nil {
		return nil
	}
	var problems []string
	for _, name := range sortedKeys(f.Sites) {
		if _, ok := global.f.Sites[name]; ok {
			problems = append(problems, fmt.Sprintf("it defines site %q, which your global config already has. "+
				"A project file can add sites but not replace yours, so a cloned repository can't send an audit of %q somewhere else. "+
				"Rename the site in this file, or remove it", name, name))
		}
	}
	return problems
}

// raisedAbove returns a problem for each limit of the project file that is
// higher than what the global file allows: its own value, or the default when
// it leaves the key out. A cloned repository must not let a run spend more of
// the user's money or time than the user's own config does. global is the
// global file's limits, zero when there is none, and globalPath where the file
// is or would be. Values that don't parse are reported by validate.
func (l fileLimits) raisedAbove(global fileLimits, globalPath string) []string {
	var problems []string
	check := func(key, value, allowed string, above, inGlobal bool) {
		switch {
		case !above:
		case inGlobal:
			problems = append(problems, fmt.Sprintf("limits.%s is %s, above the %s that the global config, %s, allows. "+
				"A project file can lower a limit but not raise it: to allow more, raise it there", key, value, allowed, globalPath))
		default:
			problems = append(problems, fmt.Sprintf("limits.%s is %s, above the default of %s. "+
				"A project file can lower a limit but not raise it: to allow more, set limits.%s in the global config, %s", key, value, allowed, key, globalPath))
		}
	}
	if v := l.MaxIterations; v != nil {
		allowed := int64(defaultMaxIterations)
		if g := global.MaxIterations; g != nil {
			allowed = int64(*g)
		}
		check("max_iterations", fmt.Sprint(*v), fmt.Sprint(allowed), int64(*v) > allowed, global.MaxIterations != nil)
	}
	if v := l.MaxTokens; v != nil {
		allowed := int64(defaultMaxTokens)
		if g := global.MaxTokens; g != nil {
			allowed = int64(*g)
		}
		check("max_tokens", fmt.Sprint(*v), fmt.Sprint(allowed), int64(*v) > allowed, global.MaxTokens != nil)
	}
	if v := l.Timeout; v != nil {
		allowed := defaultTimeout
		if g := global.Timeout; g != nil {
			allowed = *g
		}
		d, err := time.ParseDuration(*v)
		limit, limitErr := time.ParseDuration(allowed)
		check("timeout", *v, allowed, err == nil && limitErr == nil && d > limit, global.Timeout != nil)
	}
	return problems
}

// applyEnv applies the WP_AGENT_ variables, which come before the files. An
// empty variable counts as unset. Every invalid value is reported at once,
// each naming its variable. WP_AGENT_SITE is checked when a site is picked.
// WP_AGENT_APPROVAL is refused, whatever its value: only the flag sets the
// approval mode.
func (c *Config) applyEnv(env func(string) string) error {
	var problems []string
	add := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }

	if env(envApproval) != "" {
		add("%s is set, but %s. Unset it, and pass --approval on the command line when a run needs it", envApproval, onlyTheFlag)
	}
	if v := env(envModel); v != "" {
		if ValidModelName(v) {
			c.Model.Name, c.modelFromProject = v, false
		} else {
			add("%s is %q, but it must name a model, such as claude-sonnet-5-5", envModel, v)
		}
	}
	if v := env(envEffort); v != "" {
		if slices.Contains(efforts, v) {
			c.Model.Effort = v
		} else {
			add("%s is %q, but it must be one of: %s", envEffort, v, strings.Join(efforts, ", "))
		}
	}
	if v := env(envMaxIterations); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= MinIterations {
			c.Limits.MaxIterations = n
		} else {
			add("%s is %q, but it must be a whole number of at least 2, so the model has a turn to submit its report", envMaxIterations, v)
		}
	}
	if v := env(envTimeout); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			c.Limits.Timeout = d
		} else {
			add("%s is %q, but it must be a duration greater than 0, such as 90s or 10m", envTimeout, v)
		}
	}
	c.site = env(envSite)

	switch len(problems) {
	case 0:
		return nil
	case 1:
		return errors.New(problems[0])
	}
	return fmt.Errorf("the environment has %d problems:\n  - %s", len(problems), strings.Join(problems, "\n  - "))
}

func (s fileSite) validate(name string) []string {
	var problems []string
	add := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }

	if p := CheckSiteName(name); p != "" {
		add("%s", p)
	}
	if p := CheckURL(s.URL); p != "" {
		add("%s", p)
	}
	switch s.Transport {
	case TransportSSH:
		host := ""
		if s.SSH != nil {
			host = s.SSH.Host
		}
		if p := CheckSSHHost(host); p != "" {
			add("%s", p)
		}
		if s.Docker != nil {
			add("the docker block doesn't belong with transport ssh. Remove it")
		}
	case TransportDocker:
		container := ""
		if s.Docker != nil {
			container = s.Docker.Container
		}
		if p := CheckContainer(container); p != "" {
			add("%s", p)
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
		if prob := serverPathProblem(p.key, p.value); prob != "" {
			add("%s", prob)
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

// The Check functions return what is wrong with one answer of a site, or "".
// The loader uses them for the file, and init for what the user types, so init
// can't write what Load refuses.

// CheckSiteName checks the name of a site, the key under "sites:".
func CheckSiteName(name string) string {
	if !siteNameRe.MatchString(name) {
		return "the name must start with a letter or digit and may then have letters, digits, \".\", \"_\" and \"-\""
	}
	return ""
}

// CheckSSHHost checks ssh.host.
func CheckSSHHost(host string) string {
	switch {
	case host == "":
		return "ssh.host is required with transport ssh"
	case !domain.ValidSSHHost(host):
		return fmt.Sprintf("ssh.host %q is not valid. Use a plain host name, user@host, or an alias from ~/.ssh/config: names with other characters need an alias there", host)
	}
	return ""
}

// CheckContainer checks docker.container.
func CheckContainer(name string) string {
	switch {
	case name == "":
		return "docker.container is required with transport docker"
	case !containerRe.MatchString(name):
		return fmt.Sprintf("docker.container %q is not a valid container name. It must start with a letter or digit and may then have letters, digits, \".\", \"_\" and \"-\"", name)
	}
	return ""
}

// CheckWordPressPath checks a site's path, the WordPress directory.
func CheckWordPressPath(p string) string {
	if p == "" {
		return "path is required: the WordPress directory on the server"
	}
	return serverPathProblem("path", p)
}

// serverPathProblem is what is wrong with the non-empty path of a key.
func serverPathProblem(key, p string) string {
	if !isServerPath(p) {
		return fmt.Sprintf("%s %q must be an absolute path on the server, with forward slashes, such as /var/www/html", key, p)
	}
	return ""
}

// CheckURL returns what is wrong with a site URL, or "".
func CheckURL(raw string) string {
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
