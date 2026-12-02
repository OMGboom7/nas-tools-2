package fsutil

import (
	"errors"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Existing path-based callers use their own fallback on Windows.
func RenameExclusive(from, to string) error { return errors.ErrUnsupported }

// Open the source relative to the same directory used to create the stage.
// An unqualified destination with a null RootDirectory stays in that directory.
func RenameExclusiveIn(dir *os.File, from, to string) error {
	src, err := windows.NewNTUnicodeString(from)
	if err != nil {
		return err
	}
	dest, err := windows.UTF16FromString(to)
	if err != nil {
		return err
	}
	oa := windows.OBJECT_ATTRIBUTES{RootDirectory: windows.Handle(dir.Fd()), ObjectName: src, Attributes: windows.OBJ_CASE_INSENSITIVE}
	oa.Length = uint32(unsafe.Sizeof(oa))
	var srcHandle windows.Handle
	var status windows.IO_STATUS_BLOCK
	err = windows.NtCreateFile(&srcHandle, windows.DELETE, &oa, &status, nil, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, windows.FILE_OPEN, windows.FILE_OPEN_REPARSE_POINT|windows.FILE_OPEN_FOR_BACKUP_INTENT, 0, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(srcHandle)
	type renameInfo struct {
		Replace uint32
		Root    windows.Handle
		Length  uint32
		Name    [1]uint16
	}
	var layout renameInfo
	chars := dest[:len(dest)-1]
	b := make([]byte, int(unsafe.Offsetof(layout.Name))+len(chars)*2)
	info := (*renameInfo)(unsafe.Pointer(&b[0]))
	info.Length = uint32(2 * len(chars))
	copy(unsafe.Slice(&info.Name[0], len(chars)), chars)
	err = windows.NtSetInformationFile(srcHandle, &status, &b[0], uint32(len(b)), windows.FileRenameInformation)
	if errors.Is(err, windows.STATUS_OBJECT_NAME_COLLISION) {
		return os.ErrExist
	}
	return err
}
