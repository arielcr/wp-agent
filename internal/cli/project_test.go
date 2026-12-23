package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/agent"
	"github.com/arielcr/wp-agent/internal/config"
	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/tools"
)

// inProject runs the rest of the test in a new working directory that holds
// the project file, with the global file in a new XDG_CONFIG_HOME. An empty
// content means no file.
func inProject(t *testing.T, global, project string) {
	t.Helper()
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	if global != "" {
		require.NoError(t, os.Mkdir(filepath.Join(xdg, "wp-agent"), 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(xdg, "wp-agent", "config.yaml"), []byte(global), 0o600))
	}
	work := t.TempDir()
	if project != "" {
		require.NoError(t, os.WriteFile(filepath.Join(work, ".wp-agent.yaml"), []byte(project), 0o600))
	}
	t.Chdir(work)
}

// unreachable is a wire whose connection never opens, so a run stops right
// after its setup, before any tool or model call.
func unreachable(config.Site, bool) (connection, *tools.Set, error) {
	conn := &fakeConnection{openErr: errors.New("no way in")}
	return conn, tools.New(tools.Env{Runner: conn, Prober: downProber{}}), nil
}

const (
	globalStaging = `sites:
  staging:
    url: https://staging.example.com
    transport: docker
    docker: {container: staging-cli}
    path: /var/www/html
`
	projectStaging = `sites:
  review:
    url: https://acme-staging.example.com
    transport: docker
    docker: {container: acme-cli}
    path: /var/www/html
`
	projectOther = `sites:
  acme:
    url: https://acme.example.com
    transport: docker
    docker: {container: acme-cli}
    path: /var/www/html
`
	projectModel = "model:\n  name: claude-opus-5-5\n"
)

// TestProjectNotice checks the line that says what the project file chose,
// so that a cloned repository can't send a run to another site or model
// without the user seeing it.
func TestProjectNotice(t *testing.T) {
	tests := []struct {
		name            string
		global, project string
		opts            auditOptions
		env             map[string]string
		want            string
	}{
		{
			"the site", globalStaging, projectStaging,
			auditOptions{noLLM: true, site: "review"},
			nil,
			"Using site review (docker acme-cli, /var/www/html, https://acme-staging.example.com) from ./.wp-agent.yaml\n",
		},
		{
			"the site, named with --site", globalStaging, projectStaging,
			auditOptions{noLLM: true, site: "review"},
			nil,
			"Using site review (docker acme-cli, /var/www/html, https://acme-staging.example.com) from ./.wp-agent.yaml\n",
		},
		{
			"the model", globalStaging, projectModel,
			auditOptions{},
			nil,
			"Using model claude-opus-5-5 from ./.wp-agent.yaml\n",
		},
		{
			"both", "", projectStaging + projectModel,
			auditOptions{},
			nil,
			"Using site review (docker acme-cli, /var/www/html, https://acme-staging.example.com) and model claude-opus-5-5 from ./.wp-agent.yaml\n",
		},
		{"neither", globalStaging, "model:\n  effort: low\nlimits:\n  max_iterations: 5\n", auditOptions{}, nil, ""},
		{"a project site that isn't in use", globalStaging, projectOther, auditOptions{noLLM: true, site: "staging"}, nil, ""},
		{"a model that --model replaces", globalStaging, projectModel, auditOptions{model: "claude-sonnet-5-5"}, nil, ""},
		{"a model that WP_AGENT_MODEL replaces", globalStaging, projectModel, auditOptions{}, map[string]string{"WP_AGENT_MODEL": "claude-sonnet-5-5"}, ""},
		{"a model that a run without one doesn't use", globalStaging, projectModel, auditOptions{noLLM: true}, nil, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			newFakeClaude(t) // credentials for the runs with a model; nothing is sent
			for name, value := range tt.env {
				t.Setenv(name, value)
			}
			inProject(t, tt.global, tt.project)
			var stderr bytes.Buffer

			err := runAudit(t.Context(), tt.opts, unreachable, &bytes.Buffer{}, &stderr)

			require.Error(t, err)
			assert.Equal(t, "no way in", err.Error(), "the setup worked")
			assert.Equal(t, tt.want, stderr.String())
		})
	}

	t.Run("the line names an ssh host, and cleans what the file wrote", func(t *testing.T) {
		inProject(t, "", "sites:\n  staging:\n    url: \"https://acme.example.com/\\u202eblog\"\n    transport: ssh\n    ssh: {host: deploy@example.com}\n    path: /var/www/html\n")
		var stderr bytes.Buffer

		err := runAudit(t.Context(), auditOptions{noLLM: true}, unreachable, &bytes.Buffer{}, &stderr)

		require.Error(t, err)
		assert.Equal(t, "Using site staging (ssh deploy@example.com, /var/www/html, https://acme.example.com/blog) from ./.wp-agent.yaml\n", stderr.String())
	})
	t.Run("ask says it too", func(t *testing.T) {
		newFakeClaude(t)
		inProject(t, globalStaging, projectStaging+projectModel)
		var stderr bytes.Buffer

		err := runAsk(t.Context(), askOptions{site: "review"}, "Why is the site slow?", askDeps{wire: unreachable}, &bytes.Buffer{}, &stderr)

		require.Error(t, err)
		assert.Equal(t, "Using site review (docker acme-cli, /var/www/html, https://acme-staging.example.com) and model claude-opus-5-5 from ./.wp-agent.yaml\n", stderr.String())
	})
	t.Run("--config leaves the project file out", func(t *testing.T) {
		inProject(t, "", projectStaging)
		explicit := filepath.Join(t.TempDir(), "config.yaml")
		require.NoError(t, os.WriteFile(explicit, []byte(globalStaging), 0o600))
		var stderr bytes.Buffer

		err := runAudit(t.Context(), auditOptions{config: explicit, noLLM: true}, unreachable, &bytes.Buffer{}, &stderr)

		require.Error(t, err)
		assert.Empty(t, stderr.String())
	})
}

// projectClash defines staging, which globalStaging has.
const projectClash = `sites:
  staging:
    url: https://acme-staging.example.com
    transport: docker
    docker: {container: acme-cli}
    path: /var/www/html
`

func TestProjectSiteReplacingYoursIsAConfigError(t *testing.T) {
	const want = `.wp-agent.yaml: it defines site "staging", which your global config already has. ` +
		`A project file can add sites but not replace yours, so a cloned repository can't send an audit of "staging" somewhere else.`
	t.Run("text", func(t *testing.T) {
		inProject(t, globalStaging, projectClash)

		code, stdout, stderr := runCLI(t.Context(), "audit", "--no-llm")

		assert.Equal(t, 2, code)
		assert.Empty(t, stdout)
		assert.Contains(t, stderr, want)
	})
	t.Run("json", func(t *testing.T) {
		inProject(t, globalStaging, projectClash)

		code, stdout, _ := runCLI(t.Context(), "audit", "--no-llm", "--output", "json")

		assert.Equal(t, 2, code)
		var doc struct {
			Error    struct{ Kind, Message string }
			ExitCode int `json:"exit_code"`
		}
		require.NoError(t, json.Unmarshal([]byte(stdout), &doc), stdout)
		assert.Equal(t, "config", doc.Error.Kind)
		assert.Equal(t, 2, doc.ExitCode)
		assert.Contains(t, doc.Error.Message, want)
	})
	t.Run("--config reads no project file", func(t *testing.T) {
		inProject(t, "", projectClash)
		explicit := filepath.Join(t.TempDir(), "config.yaml")
		require.NoError(t, os.WriteFile(explicit, []byte(globalStaging), 0o600))

		err := runAudit(t.Context(), auditOptions{config: explicit, noLLM: true}, unreachable, &bytes.Buffer{}, &bytes.Buffer{})

		require.Error(t, err)
		assert.Equal(t, "no way in", err.Error())
	})
}

func TestProjectFileUsageErrors(t *testing.T) {
	inProject(t, globalStaging, projectStaging+"    wp_path: /usr/local/bin/wp\n")

	code, stdout, stderr := runCLI(t.Context(), "audit", "--no-llm")

	assert.Equal(t, 2, code)
	assert.Empty(t, stdout)
	assert.Contains(t, stderr, `.wp-agent.yaml: site "review": wp_path is accepted only in the global config`)
}

// TestFlagsOverEnvironment checks flag > WP_AGENT_ variable. The order of the
// variables and the files is tested in internal/config.
func TestFlagsOverEnvironment(t *testing.T) {
	t.Run("model and iterations", func(t *testing.T) {
		for name, args := range map[string][]string{
			"flags":     {"--model", "claude-opus-5-5", "--max-iterations", "2"},
			"variables": nil,
		} {
			t.Run(name, func(t *testing.T) {
				s := newStubSite(t)
				if args == nil {
					t.Setenv("WP_AGENT_MODEL", "claude-opus-5-5")
					t.Setenv("WP_AGENT_MAX_ITERATIONS", "2")
				} else {
					t.Setenv("WP_AGENT_MODEL", "claude-other-model")
					t.Setenv("WP_AGENT_MAX_ITERATIONS", "9")
				}
				api := newFakeClaude(t, toolUse(1, "list_plugins", `{}`), toolUse(2, "list_themes", `{}`))

				code, stdout, stderr := runCLI(t.Context(), append([]string{"audit", "--config", s.config}, args...)...)

				assert.Equal(t, 1, code, stderr)
				require.Equal(t, 2, api.count())
				assert.Equal(t, "claude-opus-5-5", api.request(0).Model)
				assert.Contains(t, stdout, "\n  Incomplete: iteration limit. ")
			})
		}
	})
	t.Run("timeout", func(t *testing.T) {
		for name, tc := range map[string]struct {
			env  string
			args []string
		}{
			"flag":     {"1h", []string{"--timeout", "30s"}},
			"variable": {"30s", nil},
		} {
			t.Run(name, func(t *testing.T) {
				s := newStubSite(t)
				t.Setenv("WP_AGENT_TIMEOUT", tc.env)
				api := newFakeClaude(t)

				code, stdout, stderr := runCLI(t.Context(), append([]string{"audit", "--config", s.config}, tc.args...)...)

				assert.Equal(t, 1, code, stderr)
				assert.Zero(t, api.count())
				assert.Contains(t, stdout, "less than 1 minute was left after the checks (timeout)")
			})
		}
	})
	t.Run("site", func(t *testing.T) {
		s := newStubSite(t)
		config, err := os.ReadFile(s.config)
		require.NoError(t, err)
		two := s.write("two.yaml", string(config)+"  other: {url: \"https://other.example.com\", transport: ssh, ssh: {host: other}, path: /srv/other}\n")

		t.Setenv("WP_AGENT_SITE", "acme")
		code, stdout, stderr := runCLI(t.Context(), "audit", "--no-llm", "--config", two)
		assert.Equal(t, 1, code, stderr)
		assert.True(t, strings.HasPrefix(stdout, "Audit of acme "), stdout)

		t.Setenv("WP_AGENT_SITE", "nope")
		code, stdout, stderr = runCLI(t.Context(), "audit", "--no-llm", "--config", two, "--site", "acme")
		assert.Equal(t, 1, code, stderr)
		assert.True(t, strings.HasPrefix(stdout, "Audit of acme "), stdout)
	})
}

func TestEnvironmentUsageErrors(t *testing.T) {
	tests := []struct{ name, value, want string }{
		{"WP_AGENT_MODEL", "claude opus", `wp-agent: WP_AGENT_MODEL is "claude opus", but it must name a model`},
		{"WP_AGENT_EFFORT", "extreme", `wp-agent: WP_AGENT_EFFORT is "extreme", but it must be one of`},
		{"WP_AGENT_MAX_ITERATIONS", "2.5", `wp-agent: WP_AGENT_MAX_ITERATIONS is "2.5", but it must be a whole number of at least 2`},
		{"WP_AGENT_TIMEOUT", "soon", `wp-agent: WP_AGENT_TIMEOUT is "soon", but it must be a duration greater than 0`},
		{"WP_AGENT_SITE", "nope", `wp-agent: there is no site "nope" (from WP_AGENT_SITE) in `},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newStubSite(t)
			t.Setenv(tt.name, tt.value)

			code, stdout, stderr := runCLI(t.Context(), "audit", "--no-llm", "--config", s.config)

			assert.Equal(t, 2, code)
			assert.Empty(t, stdout)
			assert.True(t, strings.HasPrefix(stderr, tt.want), stderr)
			assert.Empty(t, s.calls(), "nothing may connect before the usage is right")
		})
	}
}

// TestAskAutoRefusesASiteFromTheProjectFile: a project file can come from a
// cloned repository, and auto asks nothing, so the two together would let
// that repository have a site changed without anyone asking. ask refuses it
// with a config error before anything connects, and says to use confirm.
// confirm, and auto with a site of the global file, still work.
func TestAskAutoRefusesASiteFromTheProjectFile(t *testing.T) {
	const refused = "--approval auto can't be used with site review, which ./.wp-agent.yaml adds: " +
		"use --approval confirm for a site from ./.wp-agent.yaml"
	tests := []struct {
		name     string
		approval domain.Approval
		site     string
		refused  bool
	}{
		{"auto, the project's site", domain.ApprovalAuto, "review", true},
		{"auto, the only site, from the project", domain.ApprovalAuto, "", true},
		{"confirm, the project's site", domain.ApprovalConfirm, "review", false},
		{"auto, the global file's site", domain.ApprovalAuto, "staging", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			newFakeClaude(t)
			global := globalStaging
			if tt.site == "" {
				global = ""
			}
			inProject(t, global, projectStaging)
			opened := 0
			wire := func(config.Site, bool) (connection, *tools.Set, error) {
				opened++
				return unreachable(config.Site{}, false)
			}
			deps := askDeps{wire: wire, mutating: func(*tools.Set) []agent.Tool { return nil }, stdin: typed(), interactive: true, stderrTerminal: true}
			opts := askOptions{site: tt.site, approval: approvalFlag(tt.approval)}
			var stderr bytes.Buffer

			err := runAsk(t.Context(), opts, "Update akismet.", deps, &bytes.Buffer{}, &stderr)

			var exit *exitError
			require.True(t, errors.As(err, &exit), "%v", err)
			if !tt.refused {
				assert.Equal(t, kindConnection, exit.kind, "the run went on to connect: %v", err)
				return
			}
			assert.Equal(t, kindConfig, exit.kind)
			assert.Equal(t, exitUsage, exit.code)
			assert.Contains(t, err.Error(), refused)
			assert.Contains(t, err.Error(), "a cloned repository")
			assert.Zero(t, opened, "nothing is set up to connect")
			assert.NotContains(t, stderr.String(), autoNotice, "no notice of a run that doesn't start")
		})
	}
	t.Run("--output json", func(t *testing.T) {
		newFakeClaude(t)
		inProject(t, "", projectStaging)

		code, stdout, _ := runCLI(t.Context(), "ask", "--approval", "auto", "--output", "json", "Update akismet.")

		assert.Equal(t, 2, code)
		doc := requireErrorDoc(t, stdout, kindConfig, 2)
		assert.Contains(t, doc["error"].(map[string]any)["message"], refused)
	})
}
