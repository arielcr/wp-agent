package terminal

import (
	"fmt"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// openPTY opens a pseudo-terminal pair: the side a user types on, and the
// terminal that a program reads as its standard input. The test closes both.
// The terminal side of macOS's /dev/ptmx is /dev/ttys with the minor number
// of the user's side, which is what ptsname(3) gives.
func openPTY(t *testing.T) (user, terminal *os.File) {
	t.Helper()
	m, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	require.NoError(t, err)
	user = os.NewFile(uintptr(m), "/dev/ptmx")
	t.Cleanup(func() { _ = user.Close() })
	require.NoError(t, unix.IoctlSetInt(m, unix.TIOCPTYGRANT, 0))
	require.NoError(t, unix.IoctlSetInt(m, unix.TIOCPTYUNLK, 0))
	var st unix.Stat_t
	require.NoError(t, unix.Fstat(m, &st))
	name := fmt.Sprintf("/dev/ttys%03d", unix.Minor(uint64(st.Rdev))) //nolint:gosec // A device number is never negative.
	s, err := unix.Open(name, unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	require.NoError(t, err)
	terminal = os.NewFile(uintptr(s), name)
	t.Cleanup(func() { _ = terminal.Close() })
	return user, terminal
}
