//go:build unix

package tools

import (
	"os"
	"syscall"
)

func openDirectoryForSync(path string) (*os.File, error) {
	// Let the open itself reject every non-directory. Checking a path and
	// then opening without O_DIRECTORY can block if it is replaced by a FIFO.
	return os.OpenFile(path, os.O_RDONLY|syscall.O_DIRECTORY, 0)
}
