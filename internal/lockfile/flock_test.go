//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd

package lockfile

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// A lock file that's a link is refused, so Acquire never writes through it
// to another file.
func TestAcquireRefusesALink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "notes.md")
	must(t, os.WriteFile(target, []byte("keep me"), 0o600))
	path := filepath.Join(dir, "lock")
	must(t, os.Symlink(target, path))
	if l, err := Acquire(path); err == nil {
		_ = l.Release()
		t.Fatal("locked through a link")
	}
	if b, err := os.ReadFile(target); err != nil || string(b) != "keep me" {
		t.Fatalf("the link's target changed: %q, %v", b, err)
	}
}

func TestLockErrorsSayWhatTheyMean(t *testing.T) {
	if err := lockError(syscall.EWOULDBLOCK); !errors.Is(err, ErrLocked) {
		t.Errorf("EWOULDBLOCK: %v", err)
	}
	for _, e := range []error{syscall.ENOTSUP, syscall.EOPNOTSUPP, syscall.ENOLCK} {
		if err := lockError(e); !errors.Is(err, errors.ErrUnsupported) || errors.Is(err, ErrLocked) {
			t.Errorf("%v: %v", e, err)
		}
	}
	if err := lockError(syscall.EIO); errors.Is(err, errors.ErrUnsupported) || errors.Is(err, ErrLocked) {
		t.Errorf("EIO: %v", err)
	}
}
