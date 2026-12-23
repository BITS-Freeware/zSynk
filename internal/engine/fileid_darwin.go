//go:build darwin

package engine

import (
	"fmt"
	"io/fs"
	"syscall"
)

// fileID names the file on disk by its inode number and the time its inode
// was made or last changed. A copy or a restore of the file gets a new one,
// even where the inode number is reused.
func fileID(st fs.FileInfo) (string, bool) {
	if s, ok := st.Sys().(*syscall.Stat_t); ok {
		return fmt.Sprintf("%d.%d.%d", s.Ino, s.Ctimespec.Sec, s.Ctimespec.Nsec), true
	}
	return "", false
}
