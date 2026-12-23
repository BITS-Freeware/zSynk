//go:build !unix

package fsmeta

import "io/fs"

// Volume can't tell file systems apart here.
func Volume(fs.FileInfo) (uint64, bool) { return 0, false }
