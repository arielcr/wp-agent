package anthropic

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/anthropics/anthropic-sdk-go/v2/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/testenv"
)

// saveProfile writes a profile the way `ant auth login` does: a config file
// without a secret. No credentials file is written, because the check never
// reads one.
func saveProfile(t *testing.T, dir, name string) {
	t.Helper()
	require.NoError(t, config.SaveProfile(dir, name, &config.Config{
		AuthenticationInfo: config.NewUserOAuthAuthentication(""),
	}))
}

func TestHasCredentials(t *testing.T) {
	tests := []struct {
		name string
		// setup prepares the isolated environment and its config directory.
		setup func(t *testing.T, dir string)
		want  bool
	}{
		{"nothing", func(*testing.T, string) {}, false},
		{"API key", func(t *testing.T, _ string) { t.Setenv("ANTHROPIC_API_KEY", "test-key") }, true},
		{"empty API key", func(t *testing.T, _ string) { t.Setenv("ANTHROPIC_API_KEY", "") }, false},
		{"auth token", func(t *testing.T, _ string) { t.Setenv("ANTHROPIC_AUTH_TOKEN", "test-token") }, true},
		{"profile from ant auth login", func(t *testing.T, dir string) { saveProfile(t, dir, "default") }, true},
		{"active profile", func(t *testing.T, dir string) {
			saveProfile(t, dir, "work")
			require.NoError(t, config.SetActiveProfile(dir, "work"))
		}, true},
		{"named profile", func(t *testing.T, dir string) {
			saveProfile(t, dir, "work")
			t.Setenv("ANTHROPIC_PROFILE", "work")
		}, true},
		// The SDK doesn't fall back from a profile the user named.
		{"named profile that is missing", func(t *testing.T, dir string) {
			saveProfile(t, dir, "default")
			t.Setenv("ANTHROPIC_PROFILE", "work")
		}, false},
		{"profile without authentication", func(t *testing.T, dir string) {
			path := config.ProfilePath(dir, "default")
			require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
			require.NoError(t, os.WriteFile(path, []byte(`{"version":"1.0"}`), 0o600))
		}, false},
		{"federation", func(t *testing.T, _ string) {
			t.Setenv("ANTHROPIC_FEDERATION_RULE_ID", "fdrl_example")
			t.Setenv("ANTHROPIC_ORGANIZATION_ID", "org_example")
			t.Setenv("ANTHROPIC_IDENTITY_TOKEN_FILE", "/var/run/example/token")
		}, true},
		{"partial federation", func(t *testing.T, _ string) {
			t.Setenv("ANTHROPIC_FEDERATION_RULE_ID", "fdrl_example")
			t.Setenv("ANTHROPIC_IDENTITY_TOKEN", "example-token")
		}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := testenv.IsolateAnthropic(t)
			tt.setup(t, dir)

			assert.Equal(t, tt.want, HasCredentials())
		})
	}
}
