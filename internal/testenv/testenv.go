// Package testenv holds what the integration tests share. Only test files
// import it.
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
