package organization

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

func cleanupIdentify(dir *os.File, name string) (cleanupEntry, string, error) {
	var st unix.Statx_t
	err := unix.Statx(int(dir.Fd()), name, unix.AT_SYMLINK_NOFOLLOW, unix.STATX_BASIC_STATS|unix.STATX_MNT_ID|unix.STATX_BTIME, &st)
	if errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EINVAL) || err == nil && st.Mask&unix.STATX_MNT_ID == 0 {
		return cleanupOlderLinux(dir, name)
	}
	if err != nil {
		return cleanupEntry{}, "", err
	}
	if st.Ino == 0 {
		return cleanupEntry{}, "", errKeepSource
	}
	e := cleanupEntry{ID: fmt.Sprintf("%d:%d:%d:%d:%d", st.Dev_major, st.Dev_minor, st.Ino, st.Btime.Sec, st.Btime.Nsec)}
	switch st.Mode & unix.S_IFMT {
	case unix.S_IFDIR:
		e.Directory = true
	case unix.S_IFREG:
		e.Size = int64(st.Size)
		e.Modified = st.Mtime.Sec*1e9 + int64(st.Mtime.Nsec)
	default:
		return cleanupEntry{}, "", errKeepSource
	}
	return e, strconv.FormatUint(st.Mnt_id, 10), nil
}

// Kernels before 5.8 expose mount IDs in fdinfo. Comparing only st_dev would
// allow a bind-mounted subtree on the same filesystem to be traversed.
func cleanupOlderLinux(dir *os.File, name string) (cleanupEntry, string, error) {
	fd, err := unix.Openat(int(dir.Fd()), name, unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return cleanupEntry{}, "", err
	}
	defer unix.Close(fd)
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return cleanupEntry{}, "", err
	}
	data, err := os.ReadFile(fmt.Sprintf("/proc/self/fdinfo/%d", fd))
	if err != nil {
		return cleanupEntry{}, "", err
	}
	mount := ""
	for _, line := range strings.Split(string(data), "\n") {
		if value, ok := strings.CutPrefix(line, "mnt_id:"); ok {
			mount = strings.TrimSpace(value)
			break
		}
	}
	if mount == "" || st.Ino == 0 {
		return cleanupEntry{}, "", errKeepSource
	}
	e := cleanupEntry{ID: fmt.Sprintf("%d:%d", st.Dev, st.Ino)}
	switch st.Mode & unix.S_IFMT {
	case unix.S_IFDIR:
		e.Directory = true
	case unix.S_IFREG:
		e.Size = st.Size
		e.Modified = st.Mtim.Nano()
	default:
		return cleanupEntry{}, "", errKeepSource
	}
	return e, mount, nil
}
