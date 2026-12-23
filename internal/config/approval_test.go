package config

import (
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// onlyTheFlagMessage is what every refusal of the approval mode says.
const onlyTheFlagMessage = "only the --approval flag sets the approval mode, never a config file or an environment variable"

// TestLoad_approvalIsNeverInAFile checks that no config file can set the
// approval mode, whatever its value: a project file can come from a cloned
// repository, and auto lets the model change a site without asking.
func TestLoad_approvalIsNeverInAFile(t *testing.T) {
	tests := []struct {
		name, yaml string
		line       int
		site       string
	}{
		{"auto", "approval: auto\n" + minimalSite, 1, ""},
		{"confirm", "approval: confirm\n" + minimalSite, 1, ""},
		{"read-only", "approval: read-only\n" + minimalSite, 1, ""},
		{"no value", minimalSite + "approval:\n", 9, ""},
		{"null", minimalSite + "approval: null\n", 9, ""},
		{"a list", minimalSite + "approval: [auto]\n", 9, ""},
		{"quoted key", `"approval": auto` + "\n" + minimalSite, 1, ""},
		{"flow mapping", "{approval: auto}\n", 1, ""},
		{"in a site", minimalSite + "    approval: auto\n", 9, "demo"},
	}
	want := func(path string, tt struct {
		name, yaml string
		line       int
		site       string
	},
	) string {
		where := ""
		if tt.site != "" {
			where = `site "` + tt.site + `": `
		}
		return path + ":" + strconv.Itoa(tt.line) + ": " + where + "approval is not a config key: " + onlyTheFlagMessage +
			". Remove it, and pass --approval on the command line when a run needs it"
	}
	for _, tt := range tests {
		t.Run("global, "+tt.name, func(t *testing.T) {
			r := layout{global: tt.yaml}.load(t)
			require.Error(t, r.err)
			assert.Equal(t, want(r.globalPath, tt), r.err.Error())
		})
		t.Run("project, "+tt.name, func(t *testing.T) {
			r := layout{project: tt.yaml}.load(t)
			require.Error(t, r.err)
			assert.Equal(t, want(r.projectPath, tt), r.err.Error())
		})
		t.Run("--config, "+tt.name, func(t *testing.T) {
			path := writeConfig(t, tt.yaml)
			_, err := Load(Options{Explicit: path})
			require.Error(t, err)
			assert.Equal(t, want(path, tt), err.Error())
		})
		t.Run("init's check, "+tt.name, func(t *testing.T) {
			err := CheckText("/home/me/.config/wp-agent/config.yaml", []byte(tt.yaml))
			require.Error(t, err)
			assert.Equal(t, want("/home/me/.config/wp-agent/config.yaml", tt), err.Error())
		})
	}

	t.Run("a site named approval is fine", func(t *testing.T) {
		r := layout{global: "sites:\n  approval:\n    url: http://localhost:8080\n    transport: docker\n    docker:\n      container: c\n    path: /var/www/html\n"}.load(t)
		require.NoError(t, r.err)
		assert.Contains(t, r.cfg.Sites, "approval")
	})
}

func TestLoad_approvalIsNeverInTheEnvironment(t *testing.T) {
	for _, value := range []string{"auto", "confirm", "read-only", "no", "0", "false", "anything"} {
		t.Run(value, func(t *testing.T) {
			r := layout{global: minimalSite, env: map[string]string{"WP_AGENT_APPROVAL": value}}.load(t)

			require.Error(t, r.err)
			assert.Equal(t, "WP_AGENT_APPROVAL is set, but "+onlyTheFlagMessage+
				". Unset it, and pass --approval on the command line when a run needs it", r.err.Error())
		})
	}
	t.Run("with --config", func(t *testing.T) {
		env := map[string]string{"WP_AGENT_APPROVAL": "auto"}
		_, err := Load(Options{Explicit: writeConfig(t, minimalSite), Env: func(name string) string { return env[name] }})
		require.Error(t, err)
		assert.Contains(t, err.Error(), onlyTheFlagMessage)
	})
	t.Run("with the other problems", func(t *testing.T) {
		r := layout{global: minimalSite, env: map[string]string{"WP_AGENT_APPROVAL": "auto", "WP_AGENT_TIMEOUT": "soon"}}.load(t)
		require.Error(t, r.err)
		assert.Contains(t, r.err.Error(), "the environment has 2 problems:\n  - WP_AGENT_APPROVAL is set")
	})
	t.Run("empty counts as unset, as for every WP_AGENT_ variable", func(t *testing.T) {
		r := layout{global: minimalSite, env: map[string]string{"WP_AGENT_APPROVAL": ""}}.load(t)
		require.NoError(t, r.err)
	})
}
