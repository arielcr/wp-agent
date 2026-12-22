//go:build linux || darwin

package testenv

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// exclusive tries, without waiting, to lock the file the way HoldDemoStill
// does, and unlocks it at once.
func exclusive(t *testing.T) error {
	t.Helper()
	f, err := os.Open(lockPath)
	require.NoError(t, err)
	defer f.Close() //nolint:errcheck // Closing releases the lock.

	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) //nolint:gosec // A file descriptor fits an int.
}

func TestDemoLock(t *testing.T) {
	lockPath = filepath.Join(t.TempDir(), "demo.lock")

	t.Run("changes", func(t *testing.T) {
		ChangesDemo(t)
		ChangesDemo(t) // Tests that change the demo don't wait for each other.

		assert.ErrorIs(t, exclusive(t), syscall.EWOULDBLOCK, "a test that holds the demo still waits")
	})
	require.NoError(t, exclusive(t), "the lock ends with the test")

	t.Run("still", func(t *testing.T) {
		HoldDemoStill(t)

		assert.ErrorIs(t, exclusive(t), syscall.EWOULDBLOCK)
	})
	require.NoError(t, exclusive(t))
}
