//go:build !linux && !darwin && !windows

package organization

import "os"

func cleanupIdentify(*os.File, string) (cleanupEntry, string, error) {
	return cleanupEntry{}, "", errKeepSource
}
func cleanupRemove(*os.File, string, cleanupEntry) error { return errKeepSource }
