//go:build !aix && !darwin && !dragonfly && !freebsd && !linux && !netbsd && !openbsd && !solaris

package hardlinks

import "os"

// SameFile performs the authoritative comparison on platforms with opaque file IDs.
func identity(os.FileInfo) [2]uint64 { return [2]uint64{} }
