//go:build unix || windows

package tools

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/rcarmo/go-ai/durable"
)

func checkFlushDirError(t *testing.T, err error, code, path string) {
	t.Helper()
	var failure *durable.FileError
	if !errors.As(err, &failure) || failure.Code != code || (path != "" && failure.Path != path) {
		t.Fatalf("flush error=%#v, want code=%q path=%q", err, code, path)
	}
}

// env-node.test.ts:436–466: the selected directory, a regular file and a missing path.
func TestV180FlushDirDirectoryAndFailures(t *testing.T) {
	root := t.TempDir()
	env := LocalEnv(root)
	ctx := context.Background()
	if err := env.CreateDir(ctx, "dir", false); err != nil {
		t.Fatal(err)
	}
	if err := env.WriteFile(ctx, filepath.Join("dir", "file.txt"), []byte("durable")); err != nil {
		t.Fatal(err)
	}
	var flusher durable.DirectoryFlusher = env
	if err := flusher.FlushDir(ctx, "dir"); err != nil {
		t.Fatal(err)
	}
	checkFlushDirError(t, flusher.FlushDir(ctx, filepath.Join("dir", "file.txt")), "not_directory", filepath.Join(root, "dir", "file.txt"))
	checkFlushDirError(t, flusher.FlushDir(ctx, "missing"), "not_found", filepath.Join(root, "missing"))
	if got, err := os.ReadFile(filepath.Join(root, "dir", "file.txt")); err != nil || string(got) != "durable" {
		t.Fatal("file changed on directory flush", string(got), err)
	}
}

// env-node.test.ts:347–375: cancellation takes precedence over opening the path.
func TestV180FlushDirPreAborted(t *testing.T) {
	env := LocalEnv(t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	checkFlushDirError(t, env.FlushDir(ctx, "."), "aborted", "")
	checkFlushDirError(t, env.FlushDir(ctx, "missing"), "aborted", "")
}
