//go:build !linux && !darwin

package organization

import "context"

func readDirectoryManifest(context.Context, string, string) (DiscManifest, error) {
	return DiscManifest{}, ErrMode
}
func readDiscManifest(context.Context, string, string) (DiscManifest, error) {
	return DiscManifest{}, ErrMode
}
