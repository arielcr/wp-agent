//go:build !(linux || darwin)

package testenv

import "testing"

// ChangesDemo marks a test that changes data the demo caches. Without flock,
// it does nothing.
func ChangesDemo(testing.TB) {}

// ReadsDemo marks a test that reads the demo. Without flock, it does nothing.
func ReadsDemo(testing.TB) {}

// HoldDemoStill skips the test: without flock, the tests that change the
// demo can't be kept waiting.
func HoldDemoStill(t testing.TB) {
	t.Helper()
	t.Skip("holding the demo still needs flock, which only Linux and macOS have here")
}
