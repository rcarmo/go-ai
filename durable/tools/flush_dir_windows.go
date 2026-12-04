package tools

import (
	"os"
	"syscall"
)

func openDirectoryForSync(path string) (*os.File, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, syscall.ENOTDIR
	}
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	// Directories require BACKUP_SEMANTICS; FlushFileBuffers requires write
	// access. OPEN_EXISTING never creates or truncates a competing path.
	handle, err := syscall.CreateFile(name, syscall.GENERIC_READ|syscall.GENERIC_WRITE,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE,
		nil, syscall.OPEN_EXISTING, syscall.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return nil, err
	}
	directory := os.NewFile(uintptr(handle), path)
	info, err = directory.Stat()
	if err != nil || !info.IsDir() {
		_ = directory.Close()
		if err == nil {
			err = syscall.ENOTDIR
		}
		return nil, err
	}
	return directory, nil
}
