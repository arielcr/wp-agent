//go:build !unix

package config

import "io/fs"

// fileOwner reports no owner: Windows has no user IDs to compare.
func fileOwner(fs.FileInfo) (uid uint32, ok bool) { return 0, false }
