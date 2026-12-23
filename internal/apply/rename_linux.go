package apply

import "golang.org/x/sys/unix"

func renameat(fromDir int, from string, toDir int, to string, how renameKind) error {
	flags := uint(unix.RENAME_NOREPLACE)
	if how == renameExchange {
		flags = unix.RENAME_EXCHANGE
	}
	return unix.Renameat2(fromDir, from, toDir, to, flags)
}
