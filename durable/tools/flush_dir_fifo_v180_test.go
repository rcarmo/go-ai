//go:build linux || darwin || dragonfly || freebsd || netbsd || openbsd

package tools

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// env-node.test.ts:468–477. No process opens this FIFO for writing.
func TestV180FlushDirRejectsUnpairedFIFO(t *testing.T) {
	root := t.TempDir()
	pipe := filepath.Join(root, "pipe")
	if err := syscall.Mkfifo(pipe, 0o600); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(root, "pipe-link")
	if err := os.Symlink(pipe, alias); err != nil {
		t.Fatal(err)
	}
	env := LocalEnv(root)
	for _, path := range []string{pipe, alias} {
		done := make(chan error, 1)
		go func() { done <- env.FlushDir(context.Background(), path) }()
		select {
		case err := <-done:
			checkFlushDirError(t, err, "not_directory", path)
		case <-time.After(3 * time.Second):
			t.Fatal("flush blocked opening an unpaired FIFO", path)
		}
	}
}
