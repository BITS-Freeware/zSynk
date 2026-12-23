//go:build !linux && !darwin

package engine

import "io/fs"

// fileID has nothing to offer here; the instance ID alone then names the
// data folder.
func fileID(fs.FileInfo) (string, bool) { return "", false }
