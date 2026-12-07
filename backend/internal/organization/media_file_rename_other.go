//go:build !linux && !darwin

package organization

import (
	"context"
	"errors"
)

func RenameMediaFile(context.Context, string, LibraryRoot, string, string, string) error {
	return errors.ErrUnsupported
}
