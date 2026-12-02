//go:build !unix

package mediameta

import "os"

const ProbeReadFlags = os.O_RDONLY
