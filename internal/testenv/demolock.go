//go:build linux || darwin

package testenv

import (
	"errors"
	"os"
	"syscall"
	"testing"
	"time"
)

// lockPath is the file whose lock the demo's tests share across packages,
// which go test runs at the same time. It is in /tmp, not in TMPDIR, because
// tests change TMPDIR.
var lockPath = "/tmp/wp-agent-demo.lock"

// lockWait bounds the wait for the lock: a test that changes the demo runs
// for seconds, not minutes.
const lockWait = 2 * time.Minute

// ChangesDemo marks a test that changes data the demo caches, such as update
// data, while it runs. Such tests don't wait for each other, only for a test
// that holds the demo still.
func ChangesDemo(t testing.TB) {
	t.Helper()
	lockDemo(t, syscall.LOCK_SH)
}

// HoldDemoStill waits until no test changes the demo, and keeps them waiting
// until this test ends. Use it in a test that compares the whole database
// before and after. Such a test must not call ChangesDemo: it would wait for
// itself.
func HoldDemoStill(t testing.TB) {
	t.Helper()
	lockDemo(t, syscall.LOCK_EX)
}

func lockDemo(t testing.TB, how int) {
	t.Helper()
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatalf("open the demo's lock: %v", err)
	}
	for deadline := time.Now().Add(lockWait); ; time.Sleep(50 * time.Millisecond) {
		err = syscall.Flock(int(f.Fd()), how|syscall.LOCK_NB) //nolint:gosec // A file descriptor fits an int.
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) || time.Now().After(deadline) {
			_ = f.Close()
			t.Fatalf("lock the demo: %v", err)
		}
	}
	t.Cleanup(func() { _ = f.Close() }) // Closing the file releases the lock.
}
