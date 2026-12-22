// Package testenv holds what tests in several packages share: the demo that
// integration tests need, and an environment without Claude credentials. Only
// test files import it.
package testenv

import (
	"os"
	"testing"
)

// RequireDemoVar names the environment variable that makes a missing demo a
// failure. CI sets it to 1 for the job that runs the integration tests, so a
// job whose demo never came up can't pass with every test skipped.
const RequireDemoVar = "WP_AGENT_REQUIRE_DEMO"

// Unavailable reports that the demo, or a program the demo tests need, is
// missing. It skips the test, so a developer without the demo sees the hint.
// When RequireDemoVar is 1, it fails the test with the same message instead.
//
// Use it only for a missing demo or program. A platform that can't run the
// test is a plain t.Skip everywhere.
func Unavailable(t testing.TB, format string, args ...any) {
	t.Helper()
	if os.Getenv(RequireDemoVar) == "1" {
		t.Fatalf(format, args...)
		return
	}
	t.Skipf(format, args...)
}

// anthropicVars are the variables the SDK reads, credentials or not.
var anthropicVars = []string{
	"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_PROFILE",
	"ANTHROPIC_BASE_URL", "ANTHROPIC_CUSTOM_HEADERS", "ANTHROPIC_WEBHOOK_SIGNING_KEY",
	"ANTHROPIC_FEDERATION_RULE_ID", "ANTHROPIC_ORGANIZATION_ID", "ANTHROPIC_SERVICE_ACCOUNT_ID",
	"ANTHROPIC_WORKSPACE_ID", "ANTHROPIC_SCOPE", "ANTHROPIC_IDENTITY_TOKEN_FILE", "ANTHROPIC_IDENTITY_TOKEN",
}

// IsolateAnthropic hides the machine's Claude credentials from the SDK for the
// rest of the test, and returns an empty directory that stands for the SDK's
// config directory. Its default chain reads ANTHROPIC_API_KEY,
// ANTHROPIC_AUTH_TOKEN, ANTHROPIC_PROFILE and the federation variables, then a
// profile from ANTHROPIC_CONFIG_DIR, else $XDG_CONFIG_HOME/anthropic, else
// $HOME/.config/anthropic (%APPDATA%\Anthropic on Windows). The variables are
// unset, and every one of those directories is the returned one.
//
// Use it in every test that builds a client or checks for credentials: an
// `ant auth login` profile on the machine would otherwise be found, and billed.
func IsolateAnthropic(t testing.TB) (configDir string) {
	t.Helper()
	for _, name := range anthropicVars {
		t.Setenv(name, "") // restores the original value after the test
		if err := os.Unsetenv(name); err != nil {
			t.Fatalf("unset %s: %v", name, err)
		}
	}
	dir := t.TempDir()
	for _, name := range []string{"ANTHROPIC_CONFIG_DIR", "XDG_CONFIG_HOME", "HOME", "USERPROFILE", "APPDATA"} {
		t.Setenv(name, dir)
	}
	return dir
}
