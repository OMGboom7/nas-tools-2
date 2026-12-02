package organization

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/0xforee/nas-tools/backend/internal/winlock"
)

func (s *JobLocks) directGuard(ctx context.Context, key string) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	release, err := winlock.Hold(filepath.Join(s.guardRoot, ".nastool-"+key+".lock"), true)
	if errors.Is(err, winlock.ErrBusy) {
		return nil, ErrBusy
	}
	return release, err
}
