//go:build !linux && !darwin

package apply

import "errors"

func renameat(int, string, int, string, renameKind) error { return errors.ErrUnsupported }
