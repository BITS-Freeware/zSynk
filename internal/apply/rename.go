package apply

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"syscall"
)

// renameKind is a rename that does more than replace what's at the
// destination, which a plain one does without a trace.
type renameKind int

const (
	// renameNew fails with fs.ErrExist if the destination exists.
	renameNew renameKind = iota
	// renameExchange swaps the two paths' files or folders in one step.
	renameExchange
)

// errNoRename means the file system can't do that kind of rename.
var errNoRename = errors.New("apply: this file system has no such rename")

// renameWith is renameat; tests replace it with a file system that can't.
var renameWith = renameat

// rename renames from to to inside root. Each parent is opened through
// root, so no link leads the rename out of it.
func rename(root *os.Root, from, to string, how renameKind) error {
	fromDir, err := root.Open(path.Dir(from))
	if err != nil {
		return err
	}
	defer fromDir.Close()
	toDir, err := root.Open(path.Dir(to))
	if err != nil {
		return err
	}
	defer toDir.Close()
	err = renameWith(int(fromDir.Fd()), path.Base(from), int(toDir.Fd()), path.Base(to), how)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, errors.ErrUnsupported), errors.Is(err, syscall.EINVAL):
		// ENOSYS, ENOTSUP, and EOPNOTSUPP are ErrUnsupported; network and
		// FUSE file systems say EINVAL.
		return errNoRename
	default:
		return &fs.PathError{Op: "rename", Path: to, Err: err}
	}
}
