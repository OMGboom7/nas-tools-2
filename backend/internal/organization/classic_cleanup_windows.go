package organization

import (
	"fmt"
	"os"
	"strconv"
	"unsafe"

	"golang.org/x/sys/windows"
)

func cleanupHandle(parent *os.File, name string, access uint32) (windows.Handle, error) {
	n, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return 0, err
	}
	attr := windows.OBJECT_ATTRIBUTES{RootDirectory: windows.Handle(parent.Fd()), ObjectName: n, Attributes: windows.OBJ_CASE_INSENSITIVE}
	attr.Length = uint32(unsafe.Sizeof(attr))
	var handle windows.Handle
	var status windows.IO_STATUS_BLOCK
	err = windows.NtCreateFile(&handle, access|windows.FILE_READ_ATTRIBUTES, &attr, &status, nil, 0, windows.FILE_SHARE_DELETE|windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, windows.FILE_OPEN,
		windows.FILE_OPEN_REPARSE_POINT|windows.FILE_OPEN_FOR_BACKUP_INTENT, 0, 0)
	return handle, err
}

func cleanupWindowsEntry(h windows.Handle) (cleanupEntry, string, error) {
	var st windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &st); err != nil {
		return cleanupEntry{}, "", err
	}
	if st.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || st.FileIndexHigh == 0 && st.FileIndexLow == 0 {
		return cleanupEntry{}, "", errKeepSource
	}
	e := cleanupEntry{ID: fmt.Sprintf("%d:%d:%d:%d", st.VolumeSerialNumber, st.FileIndexHigh, st.FileIndexLow, st.CreationTime.Nanoseconds())}
	if st.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 {
		e.Directory = true
	} else {
		e.Size = int64(st.FileSizeHigh)<<32 | int64(st.FileSizeLow)
		e.Modified = st.LastWriteTime.Nanoseconds()
	}
	return e, strconv.FormatUint(uint64(st.VolumeSerialNumber), 10), nil
}

func cleanupIdentify(dir *os.File, name string) (cleanupEntry, string, error) {
	if name == "." {
		return cleanupWindowsEntry(windows.Handle(dir.Fd()))
	}
	h, err := cleanupHandle(dir, name, 0)
	if err != nil {
		return cleanupEntry{}, "", err
	}
	defer windows.CloseHandle(h)
	return cleanupWindowsEntry(h)
}

func cleanupRemove(dir *os.File, name string, expected cleanupEntry) error {
	h, err := cleanupHandle(dir, name, windows.DELETE)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	entry, _, err := cleanupWindowsEntry(h)
	if err != nil {
		return err
	}
	if entry != expected {
		return errKeepSource
	}
	dispose := byte(1)
	return windows.SetFileInformationByHandle(h, windows.FileDispositionInfo, &dispose, 1)
}
