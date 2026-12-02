//go:build !darwin && !linux && !windows

package fsutil

import (
	"errors"
	"os"
)

func RenameExclusive(from, to string) error { return errors.ErrUnsupported }

func RenameExclusiveIn(dir *os.File, from, to string) error { return errors.ErrUnsupported }
