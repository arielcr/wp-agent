package config

import (
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// layout is what Load finds: a global file, a project file in the working
// directory and environment variables. An empty content means no file.
type layout struct {
	global, project string
	env             map[string]string
}

// loaded is what Load returned for a layout, with where the files were.
type loaded struct {
	cfg                              Config
	err                              error
	globalPath, workDir, projectPath string
	opts                             Options
}

// again loads the same files again, after a test changed them.
func (r loaded) again() (Config, error) { return Load(r.opts) }

// noGlobal is an Env whose global config directory is new and empty, so a
// test never reads the user's own file.
func noGlobal(t *testing.T) func(string) string {
	t.Helper()
	xdg := realTempDir(t)
	return func(name string) string {
		if name == "XDG_CONFIG_HOME" {
			return xdg
		}
		return ""
	}
}

// realTempDir is a new directory, its symlinks resolved: macOS temp
// directories are symlinks.
func realTempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	return dir
}

// load writes the layout's files to fresh directories and loads them. The
// global file is $XDG_CONFIG_HOME/wp-agent/config.yaml.
func (l layout) load(t *testing.T) loaded {
	t.Helper()
	xdg, work := realTempDir(t), realTempDir(t)
	r := loaded{
		globalPath:  filepath.Join(xdg, "wp-agent", "config.yaml"),
		workDir:     work,
		projectPath: filepath.Join(work, ".wp-agent.yaml"),
	}
	if l.global != "" {
		writeFile(t, r.globalPath, []byte(l.global))
	}
	if l.project != "" {
		writeFile(t, r.projectPath, []byte(l.project))
	}
	env := map[string]string{"XDG_CONFIG_HOME": xdg}
	maps.Copy(env, l.env)
	r.opts = Options{WorkDir: work, Env: func(name string) string { return env[name] }}
	r.cfg, r.err = Load(r.opts)
	return r
}

// Every setting of the global file, and different ones in the project file.
const (
	globalAll = `model:
  name: claude-global
  effort: low
limits:
  max_iterations: 10
  max_tokens: 100000
  timeout: 20m
` + minimalSite
	projectAll = `model:
  name: claude-project
  effort: medium
limits:
  max_iterations: 5
  max_tokens: 50000
  timeout: 5m
`
)

// allEnv sets every WP_AGENT_ variable that a file also sets.
var allEnv = map[string]string{
	"WP_AGENT_MODEL":          "claude-env",
	"WP_AGENT_EFFORT":         "max",
	"WP_AGENT_MAX_ITERATIONS": "30",
	"WP_AGENT_TIMEOUT":        "45m",
}

// TestLoad_precedence checks WP_AGENT_ variables > project file > global file
// > defaults. Flags come before all of them: the command applies them, see
// internal/cli.
func TestLoad_precedence(t *testing.T) {
	tests := []struct {
		name   string
		layout layout
		model  Model
		limits Limits
	}{
		{
			"defaults",
			layout{global: minimalSite},
			Model{"claude-sonnet-5-5", "high"},
			Limits{20, 200_000, 10 * time.Minute},
		},
		{
			"global over defaults",
			layout{global: globalAll},
			Model{"claude-global", "low"},
			Limits{10, 100_000, 20 * time.Minute},
		},
		{
			"project over global",
			layout{global: globalAll, project: projectAll},
			Model{"claude-project", "medium"},
			Limits{5, 50_000, 5 * time.Minute},
		},
		{
			"project over defaults, without a global file",
			layout{project: projectAll + minimalSite},
			Model{"claude-project", "medium"},
			Limits{5, 50_000, 5 * time.Minute},
		},
		{
			"what the project leaves out comes from the global",
			layout{global: globalAll, project: "model:\n  effort: medium\n"},
			Model{"claude-global", "medium"},
			Limits{10, 100_000, 20 * time.Minute},
		},
		{
			"environment over project",
			layout{global: globalAll, project: projectAll, env: allEnv},
			Model{"claude-env", "max"},
			Limits{30, 50_000, 45 * time.Minute},
		},
		{
			"environment over global",
			layout{global: globalAll, env: allEnv},
			Model{"claude-env", "max"},
			Limits{30, 100_000, 45 * time.Minute},
		},
		{
			"environment over defaults",
			layout{global: minimalSite, env: allEnv},
			Model{"claude-env", "max"},
			Limits{30, 200_000, 45 * time.Minute},
		},
		{
			"an empty variable is unset",
			layout{global: globalAll, env: map[string]string{"WP_AGENT_MODEL": "", "WP_AGENT_TIMEOUT": ""}},
			Model{"claude-global", "low"},
			Limits{10, 100_000, 20 * time.Minute},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := tt.layout.load(t)
			require.NoError(t, r.err)
			assert.Equal(t, tt.model, r.cfg.Model)
			assert.Equal(t, tt.limits, r.cfg.Limits)
		})
	}
}

const (
	// globalSites has a protected staging site with every global-only key.
	globalSites = `sites:
  staging:
    url: https://staging.example.com
    transport: ssh
    ssh:
      host: example-staging
    path: /var/www/html
    wp_path: /usr/local/bin/wp
    error_log: /var/log/php/staging.log
    http_auth:
      username_env: STAGING_USER
      password_env: STAGING_PASSWORD
  shared:
    url: https://shared.example.com
    transport: ssh
    ssh:
      host: example-shared
    path: /srv/shared
`
	// projectSites adds two sites. A test of a clash renames review to
	// staging, which globalSites has.
	projectSites = `sites:
  review:
    url: https://acme-staging.example.com
    transport: ssh
    ssh:
      host: acme-staging
    path: /srv/acme
  acme:
    url: http://localhost:8080
    transport: docker
    docker:
      container: acme-cli
    path: /var/www/html
`
)

func TestLoad_projectSites(t *testing.T) {
	r := layout{global: globalSites, project: projectSites}.load(t)
	require.NoError(t, r.err)

	assert.ElementsMatch(t, []string{"staging", "shared", "review", "acme"}, r.cfg.siteNames(), "sites merge by name")

	staging := r.cfg.Sites["staging"]
	assert.Equal(t, "https://staging.example.com", staging.URL, "the global site is untouched")
	assert.False(t, staging.FromProject())

	assert.True(t, r.cfg.Sites["review"].FromProject())
	acme := r.cfg.Sites["acme"]
	assert.True(t, acme.FromProject())
	assert.Nil(t, acme.HTTPAuth)
	assert.False(t, r.cfg.Sites["shared"].FromProject())
}

// TestLoad_projectCantReplaceASite checks that a project file, which can come
// from a cloned repository, can't define a site that the global file has, even
// an identical one.
func TestLoad_projectCantReplaceASite(t *testing.T) {
	const same = "sites:\n  staging:\n    url: https://staging.example.com\n    transport: ssh\n    ssh:\n      host: example-staging\n    path: /srv/staging\n"
	clash := strings.Replace(projectSites, "review:", "staging:", 1)
	tests := []struct {
		name            string
		global, project string
		explicit        bool
		wantErr         bool
	}{
		{"a name the global file has", globalSites, clash, false, true},
		{"an identical site", globalSites, same, false, true},
		{"a new name", globalSites, projectSites, false, false},
		{"no global file", "", clash, false, false},
		{"--config reads no project file", globalSites, clash, true, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := layout{global: tt.global, project: tt.project}.load(t)
			if tt.explicit {
				writeFile(t, r.globalPath, []byte(tt.global))
				cfg, err := Load(Options{Explicit: r.globalPath, WorkDir: r.workDir, Env: r.opts.Env})
				require.NoError(t, err)
				assert.Equal(t, "https://staging.example.com", cfg.Sites["staging"].URL)
				return
			}
			if !tt.wantErr {
				require.NoError(t, r.err)
				return
			}
			require.Error(t, r.err)
			assert.Equal(t, r.projectPath+`: it defines site "staging", which your global config already has. `+
				`A project file can add sites but not replace yours, so a cloned repository can't send an audit of "staging" somewhere else. `+
				`Rename the site in this file, or remove it`, r.err.Error())
		})
	}

	t.Run("a hostile name is quoted", func(t *testing.T) {
		r := layout{global: globalSites, project: strings.Replace(projectSites, "review:", "\"st\\u001b[31maging\":", 1)}.load(t)
		require.Error(t, r.err)
		assert.NotContains(t, r.err.Error(), "\x1b")
		assert.Contains(t, r.err.Error(), r.projectPath)
	})
}

func TestLoad_projectNotesStayInItsDirectory(t *testing.T) {
	r := layout{project: projectSites + "    notes: notes/acme.md\n"}.load(t)
	require.NoError(t, r.err)
	writeFile(t, filepath.Join(r.workDir, "notes", "acme.md"), []byte("The acme site.\n"))

	got, err := r.cfg.Sites["acme"].ReadNotes()
	require.NoError(t, err)
	assert.Equal(t, "The acme site.\n", got)

	r = layout{project: projectSites + "    notes: ../x.md\n"}.load(t)
	require.NoError(t, r.err)
	writeFile(t, filepath.Join(filepath.Dir(r.workDir), "x.md"), []byte("from outside"))
	_, err = r.cfg.Sites["acme"].ReadNotes()
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "from outside")
}

func TestLoad_projectGlobalOnlyKeys(t *testing.T) {
	const site = "sites:\n  acme:\n    url: https://acme.example.com\n    transport: ssh\n    ssh:\n      host: acme\n    path: /srv/acme\n"
	tests := []struct {
		key, yaml, why string
	}{
		{"wp_path", "    wp_path: /usr/local/bin/wp\n", "wp_path chooses the program that runs on the server"},
		{"error_log", "    error_log: /var/log/php.log\n", "error_log chooses a file that is read on the server"},
		{"http_auth", "    http_auth:\n      username_env: ACME_USER\n      password_env: ACME_PASSWORD\n", "http_auth sends a password to the site's URL"},
	}
	for _, tt := range tests {
		t.Run(tt.key, func(t *testing.T) {
			r := layout{global: globalSites, project: site + tt.yaml}.load(t)
			require.Error(t, r.err)
			assert.Equal(t, r.projectPath+`: site "acme": `+tt.key+" is accepted only in the global config, "+r.globalPath+
				", because a project file can come from a cloned repository, and "+tt.why, r.err.Error())
		})
	}

	t.Run("every one is reported", func(t *testing.T) {
		r := layout{global: globalSites, project: site + tests[0].yaml + tests[1].yaml + tests[2].yaml}.load(t)
		require.Error(t, r.err)
		assert.Contains(t, r.err.Error(), r.projectPath+" has 3 problems:")
		for _, tt := range tests {
			assert.Contains(t, r.err.Error(), tt.key+" is accepted only in the global config")
		}
	})
	t.Run("the global file may have them", func(t *testing.T) {
		r := layout{global: site + tests[0].yaml + tests[1].yaml + tests[2].yaml}.load(t)
		require.NoError(t, r.err)
	})
}

// TestLoad_projectCantRaiseLimits checks that a project file, which can come
// from a cloned repository, can't let a run spend more than the user's own
// configuration allows.
func TestLoad_projectCantRaiseLimits(t *testing.T) {
	const global = "limits:\n  max_iterations: 10\n  max_tokens: 100000\n  timeout: 20m\n"
	allowed := []struct{ name, global, project string }{
		{"lower", global, "limits:\n  max_iterations: 9\n  max_tokens: 99999\n  timeout: 19m\n"},
		{"equal", global, "limits:\n  max_iterations: 10\n  max_tokens: 100000\n  timeout: 20m\n"},
		{"equal, written another way", global, "limits:\n  timeout: 1200s\n"},
		{"equal to the default", "model:\n  effort: low\n", "limits:\n  max_iterations: 20\n  max_tokens: 200000\n  timeout: 10m\n"},
	}
	for _, tt := range allowed {
		t.Run(tt.name, func(t *testing.T) {
			r := layout{global: tt.global, project: tt.project}.load(t)
			require.NoError(t, r.err)
		})
	}

	t.Run("higher than the global file", func(t *testing.T) {
		for key, value := range map[string]string{"max_iterations": "11", "max_tokens": "100001", "timeout": "21m"} {
			r := layout{global: global, project: "limits:\n  " + key + ": " + value + "\n"}.load(t)
			require.Error(t, r.err, key)
			allows := map[string]string{"max_iterations": "10", "max_tokens": "100000", "timeout": "20m"}[key]
			assert.Equal(t, r.projectPath+": limits."+key+" is "+value+", above the "+allows+" that the global config, "+r.globalPath+
				", allows. A project file can lower a limit but not raise it: to allow more, raise it there", r.err.Error())
		}
	})
	for _, tt := range []struct{ name, global string }{
		{"higher than a default the global file keeps", "model:\n  effort: low\n"},
		{"higher than a default, without a global file", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := layout{global: tt.global, project: "limits:\n  max_iterations: 21\n  max_tokens: 200001\n  timeout: 11m\n" + minimalSite}.load(t)
			require.Error(t, r.err)
			msg := r.err.Error()
			assert.Contains(t, msg, r.projectPath+" has 3 problems:")
			for _, want := range []string{
				"limits.max_iterations is 21, above the default of 20. A project file can lower a limit but not raise it: to allow more, set limits.max_iterations in the global config, " + r.globalPath,
				"limits.max_tokens is 200001, above the default of 200000.",
				"limits.timeout is 11m, above the default of 10m.",
			} {
				assert.Contains(t, msg, want)
			}
		})
	}
	t.Run("the environment may raise them", func(t *testing.T) {
		r := layout{global: global, project: "limits:\n  max_iterations: 5\n", env: map[string]string{
			"WP_AGENT_MAX_ITERATIONS": "50", "WP_AGENT_TIMEOUT": "2h",
		}}.load(t)
		require.NoError(t, r.err)
		assert.Equal(t, Limits{50, 100_000, 2 * time.Hour}, r.cfg.Limits)
	})
	t.Run("--config may set any limit", func(t *testing.T) {
		path := writeConfig(t, "limits:\n  max_iterations: 500\n  max_tokens: 900000\n  timeout: 3h\n")
		cfg, err := Load(Options{Explicit: path})
		require.NoError(t, err)
		assert.Equal(t, Limits{500, 900_000, 3 * time.Hour}, cfg.Limits)
	})
}

func TestLoad_environment(t *testing.T) {
	t.Run("WP_AGENT_SITE picks the site", func(t *testing.T) {
		r := layout{global: globalSites, env: map[string]string{"WP_AGENT_SITE": "shared"}}.load(t)
		require.NoError(t, r.err)
		s, err := r.cfg.Site("")
		require.NoError(t, err)
		assert.Equal(t, "shared", s.Name)

		s, err = r.cfg.Site("staging")
		require.NoError(t, err)
		assert.Equal(t, "staging", s.Name, "a name given, as by --site, comes first")
	})
	t.Run("WP_AGENT_SITE must name a site", func(t *testing.T) {
		r := layout{global: globalSites, env: map[string]string{"WP_AGENT_SITE": "prod"}}.load(t)
		require.NoError(t, r.err)
		_, err := r.cfg.Site("")
		require.Error(t, err)
		assert.Equal(t, `there is no site "prod" (from WP_AGENT_SITE) in `+r.globalPath+". Known sites: shared, staging", err.Error())
	})

	invalid := []struct{ name, value, want string }{
		{"WP_AGENT_MODEL", "claude opus", `WP_AGENT_MODEL is "claude opus", but it must name a model, such as claude-sonnet-5-5`},
		{"WP_AGENT_EFFORT", "extreme", `WP_AGENT_EFFORT is "extreme", but it must be one of: low, medium, high, xhigh, max`},
		{"WP_AGENT_MAX_ITERATIONS", "2.5", `WP_AGENT_MAX_ITERATIONS is "2.5", but it must be a whole number of at least 2, so the model has a turn to submit its report`},
		{"WP_AGENT_MAX_ITERATIONS", "1", `WP_AGENT_MAX_ITERATIONS is "1", but it must be a whole number of at least 2`},
		{"WP_AGENT_MAX_ITERATIONS", "many", `WP_AGENT_MAX_ITERATIONS is "many", but it must be a whole number of at least 2`},
		{"WP_AGENT_TIMEOUT", "soon", `WP_AGENT_TIMEOUT is "soon", but it must be a duration greater than 0, such as 90s or 10m`},
		{"WP_AGENT_TIMEOUT", "600", `WP_AGENT_TIMEOUT is "600", but it must be a duration greater than 0`},
		{"WP_AGENT_TIMEOUT", "0s", `WP_AGENT_TIMEOUT is "0s", but it must be a duration greater than 0`},
		{"WP_AGENT_TIMEOUT", "-5m", `WP_AGENT_TIMEOUT is "-5m", but it must be a duration greater than 0`},
	}
	for _, tt := range invalid {
		t.Run(tt.name+"="+tt.value, func(t *testing.T) {
			r := layout{global: minimalSite, env: map[string]string{tt.name: tt.value}}.load(t)
			require.Error(t, r.err)
			assert.True(t, strings.HasPrefix(r.err.Error(), tt.want), r.err.Error())
		})
	}
	t.Run("every problem is reported", func(t *testing.T) {
		r := layout{global: minimalSite, env: map[string]string{"WP_AGENT_EFFORT": "extreme", "WP_AGENT_TIMEOUT": "soon"}}.load(t)
		require.Error(t, r.err)
		assert.Contains(t, r.err.Error(), "the environment has 2 problems:\n  - WP_AGENT_EFFORT")
		assert.Contains(t, r.err.Error(), "\n  - WP_AGENT_TIMEOUT")
	})
	t.Run("--config doesn't turn them off", func(t *testing.T) {
		path := writeConfig(t, minimalSite)
		cfg, err := Load(Options{Explicit: path, Env: func(name string) string { return allEnv[name] }})
		require.NoError(t, err)
		assert.Equal(t, Model{"claude-env", "max"}, cfg.Model)
		assert.Equal(t, 30, cfg.Limits.MaxIterations)
	})
	t.Run("nothing is read without Env", func(t *testing.T) {
		t.Setenv("WP_AGENT_MODEL", "claude-from-the-process")
		cfg, err := Load(Options{Explicit: writeConfig(t, minimalSite)})
		require.NoError(t, err)
		assert.Equal(t, "claude-sonnet-5-5", cfg.Model.Name)
	})
}

func TestLoad_explicitReplacesBothFiles(t *testing.T) {
	r := layout{global: globalAll, project: projectAll + projectSites}.load(t)
	require.NoError(t, r.err)
	explicit := writeConfig(t, globalSites)

	cfg, err := Load(Options{Explicit: explicit, WorkDir: r.workDir})

	require.NoError(t, err, "the project file isn't read, and --config counts as global: it may set wp_path")
	assert.Equal(t, Model{"claude-sonnet-5-5", "high"}, cfg.Model, "neither the global nor the project file")
	assert.ElementsMatch(t, []string{"staging", "shared"}, cfg.siteNames())
	assert.False(t, cfg.Sites["staging"].FromProject())
	assert.NotNil(t, cfg.Sites["staging"].HTTPAuth)
	assert.False(t, cfg.ModelFromProject())
}

func TestLoad_projectLookup(t *testing.T) {
	t.Run("only the working directory", func(t *testing.T) {
		r := layout{global: minimalSite}.load(t)
		require.NoError(t, r.err)
		parent := r.workDir
		writeFile(t, filepath.Join(parent, ".wp-agent.yaml"), []byte(projectSites))
		child := filepath.Join(parent, "child")
		require.NoError(t, os.Mkdir(child, 0o700))

		cfg, err := Load(Options{WorkDir: child, Env: func(name string) string {
			if name == "XDG_CONFIG_HOME" {
				return filepath.Dir(filepath.Dir(r.globalPath))
			}
			return ""
		}})
		require.NoError(t, err)
		assert.Equal(t, []string{"demo"}, cfg.siteNames(), "a parent's project file isn't read")
	})
	t.Run("no file at all", func(t *testing.T) {
		r := layout{}.load(t)
		require.Error(t, r.err)
		assert.Equal(t, "there is no config file at "+r.globalPath+". Copy config.example.yaml there and edit it, or pass another file with --config", r.err.Error())
	})
	t.Run("errors name the files", func(t *testing.T) {
		r := layout{global: globalSites, project: projectSites}.load(t)
		require.NoError(t, r.err)
		_, err := r.cfg.Site("prod")
		require.Error(t, err)
		assert.Equal(t, `there is no site "prod" in `+r.globalPath+" or "+r.projectPath+". Known sites: acme, review, shared, staging", err.Error())
		_, err = r.cfg.Site("")
		require.Error(t, err)
		assert.Equal(t, "the configuration has several sites, so pick one with --site or WP_AGENT_SITE. Known sites: acme, review, shared, staging", err.Error())
	})
	t.Run("a broken project file", func(t *testing.T) {
		r := layout{global: minimalSite, project: "sites: [\n"}.load(t)
		require.Error(t, r.err)
		assert.Contains(t, r.err.Error(), r.projectPath+":1:")
	})
	t.Run("the global file is checked even with a project file", func(t *testing.T) {
		r := layout{global: "model:\n  effort: extreme\n", project: projectSites}.load(t)
		require.Error(t, r.err)
		assert.Contains(t, r.err.Error(), r.globalPath+": model.effort")
	})
}

// TestConfig_ModelFromProject is what the command reads to say that the
// project file chose the model.
func TestConfig_ModelFromProject(t *testing.T) {
	for _, tt := range []struct {
		name   string
		layout layout
		want   bool
	}{
		{"set by the project", layout{global: globalAll, project: "model:\n  name: claude-project\n"}, true},
		{"set by the project, without a global file", layout{project: "model:\n  name: claude-project\n" + minimalSite}, true},
		{"only the effort set by the project", layout{global: globalAll, project: "model:\n  effort: max\n"}, false},
		{"set by the global", layout{global: globalAll}, false},
		{"overridden by WP_AGENT_MODEL", layout{global: globalAll, project: "model:\n  name: claude-project\n", env: map[string]string{"WP_AGENT_MODEL": "claude-env"}}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := tt.layout.load(t)
			require.NoError(t, r.err)
			assert.Equal(t, tt.want, r.cfg.ModelFromProject())
		})
	}
}
