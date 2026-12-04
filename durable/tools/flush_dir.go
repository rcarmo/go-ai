package tools

import (
	"context"
	"errors"
)

// FlushDir syncs the directory's own metadata, not its parent or its files.
// It follows the same path resolution as the other LocalEnv operations.
func (e *Env) FlushDir(ctx context.Context, path string) error {
	absolute, err := e.AbsolutePath(ctx, path)
	if err != nil {
		return err
	}
	directory, err := openDirectoryForSync(absolute)
	if err != nil {
		return fileError(absolute, err)
	}
	syncErr := directory.Sync()
	if err := errors.Join(syncErr, directory.Close()); err != nil {
		return fileError(absolute, err)
	}
	return contextFile(ctx, absolute)
}
