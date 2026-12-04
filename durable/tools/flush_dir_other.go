//go:build !unix && !windows

package tools

import (
	"errors"
	"os"
)

func openDirectoryForSync(string) (*os.File, error) { return nil, errors.ErrUnsupported }
