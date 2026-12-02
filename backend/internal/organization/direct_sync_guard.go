//go:build !windows

package organization

import "context"

func (s *JobLocks) directGuard(ctx context.Context, key string) (func(), error) {
	g, err := s.AcquireJob(ctx, key)
	if err != nil {
		return nil, err
	}
	return g.Close, nil
}
