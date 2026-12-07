//go:build migrationaudit

package httpserver

import "testing"

func TestReleaseNameParity(t *testing.T) {
	checkReleaseNameFields(t)
}
