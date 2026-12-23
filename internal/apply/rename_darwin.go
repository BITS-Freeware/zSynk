package apply

import "golang.org/x/sys/unix"

func renameat(fromDir int, from string, toDir int, to string, how renameKind) error {
	flags := uint32(unix.RENAME_EXCL)
	if how == renameExchange {
		flags = unix.RENAME_SWAP
	}
	return unix.RenameatxNp(fromDir, from, toDir, to, flags)
}
