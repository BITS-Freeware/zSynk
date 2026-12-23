//go:build unix

package fsmeta

import (
	"io/fs"
	"syscall"
)

// Volume names the file system fi is on, by its device number. Two files
// with the same number are on the same volume. It reports false when
// that can't be told.
func Volume(fi fs.FileInfo) (uint64, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return uint64(st.Dev), true // Dev is an int32 on Darwin
}
