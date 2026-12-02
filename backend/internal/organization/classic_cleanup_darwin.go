package organization

import (
	"fmt"
	"os"
	"strconv"

	"golang.org/x/sys/unix"
)

func cleanupIdentify(dir *os.File, name string) (cleanupEntry, string, error) {
	var st unix.Stat_t
	if err := unix.Fstatat(int(dir.Fd()), name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return cleanupEntry{}, "", err
	}
	e := cleanupEntry{ID: fmt.Sprintf("%d:%d:%d:%d", st.Dev, st.Ino, st.Btim.Sec, st.Btim.Nsec)}
	switch st.Mode & unix.S_IFMT {
	case unix.S_IFDIR:
		e.Directory = true
	case unix.S_IFREG:
		e.Size = st.Size
		e.Modified = st.Mtim.Nano()
	default:
		return cleanupEntry{}, "", errKeepSource
	}
	return e, strconv.FormatInt(int64(st.Dev), 10), nil
}
