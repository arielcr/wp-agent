// Package testenv holds what tests in several packages share: the demo that
// integration tests need, and an environment without Claude credentials. Only
// test files import it.
package testenv

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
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
//
// Unless DOCKER_CONFIG is set, it first points it at the user's
// $HOME/.docker, so the docker CLI keeps its context: see dockerConfig.
func IsolateAnthropic(t testing.TB) (configDir string) {
	t.Helper()
	for _, name := range anthropicVars {
		t.Setenv(name, "") // restores the original value after the test
		if err := os.Unsetenv(name); err != nil {
			t.Fatalf("unset %s: %v", name, err)
		}
	}
	if docker, ok := dockerConfig(); ok {
		t.Setenv(dockerConfigVar, docker)
	}
	dir := t.TempDir()
	for _, name := range configDirVars {
		t.Setenv(name, dir)
	}
	return dir
}

// configDirVars name the directories where the SDK looks for a profile: its
// own config directory, then the XDG and home directories (on Windows,
// %APPDATA%; USERPROFILE is Windows' home).
var configDirVars = []string{"ANTHROPIC_CONFIG_DIR", "XDG_CONFIG_HOME", "HOME", "USERPROFILE", "APPDATA"}

// dockerConfigVar names the docker CLI's config directory.
const dockerConfigVar = "DOCKER_CONFIG"

// dockerConfig returns the docker CLI's config directory, $HOME/.docker, while
// HOME is still the user's, and whether DOCKER_CONFIG should be set to it:
// only when it is unset or empty, which the CLI treats alike. The directory
// holds the context the CLI uses, such as Colima's or OrbStack's, so with HOME
// isolated and no DOCKER_CONFIG, the CLI would fall back to the default
// socket and the demo's tests would skip or fail.
func dockerConfig() (string, bool) {
	if os.Getenv(dockerConfigVar) != "" {
		return "", false
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", false
	}
	return filepath.Join(home, ".docker"), true
}

// IsolateAnthropicMain runs the tests of m without the machine's Claude
// credentials, and returns their exit code. Call it from TestMain in every
// package whose tests can build a Claude client:
//
//	func TestMain(m *testing.M) { os.Exit(testenv.IsolateAnthropicMain(m)) }
//
// Before any test runs, it unsets every ANTHROPIC_* variable and points
// ANTHROPIC_CONFIG_DIR, XDG_CONFIG_HOME and HOME (USERPROFILE and APPDATA on
// Windows) at a new empty directory, which it removes afterwards. No test can
// then find a key or an `ant auth login` profile, whether it isolates itself
// or not. A test that needs one of the variables sets it itself. Unless
// DOCKER_CONFIG is set, it first points it at the user's $HOME/.docker, so the
// docker CLI keeps its context.
func IsolateAnthropicMain(m interface{ Run() int }) int {
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(strings.ToUpper(name), "ANTHROPIC_") {
			if err := os.Unsetenv(name); err != nil {
				fmt.Fprintf(os.Stderr, "testenv: unset %s: %v\n", name, err)
				return 1
			}
		}
	}
	if docker, ok := dockerConfig(); ok {
		if err := os.Setenv(dockerConfigVar, docker); err != nil {
			fmt.Fprintf(os.Stderr, "testenv: set %s: %v\n", dockerConfigVar, err)
			return 1
		}
	}
	dir, err := os.MkdirTemp("", "wp-agent-test-")
	if err != nil {
		fmt.Fprintf(os.Stderr, "testenv: %v\n", err)
		return 1
	}
	defer func() { _ = os.RemoveAll(dir) }()
	for _, name := range configDirVars {
		if err := os.Setenv(name, dir); err != nil {
			fmt.Fprintf(os.Stderr, "testenv: set %s: %v\n", name, err)
			return 1
		}
	}
	return m.Run()
}
