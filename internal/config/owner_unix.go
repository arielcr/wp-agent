//go:build unix

package config

import (
	"io/fs"
	"syscall"
)

// fileOwner returns the user ID that owns a file, and whether it is known.
func fileOwner(info fs.FileInfo) (uid uint32, ok bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return st.Uid, true
}
