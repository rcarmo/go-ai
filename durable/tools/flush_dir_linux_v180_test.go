//go:build linux

package tools

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// Check the lifetime of real descriptors, including a real fsync failure.
func TestV180FlushDirDoesNotLeakHandles(t *testing.T) {
	scratch := t.TempDir()
	proc, err := filepath.EvalSymlinks("/proc/self")
	if err != nil {
		t.Skip("requires procfs for a sync failure and descriptor inspection")
	}
	fdDir := filepath.Join(proc, "fd")
	count := func(dir string) int {
		t.Helper()
		entries, err := os.ReadDir(fdDir)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, entry := range entries {
			if target, err := os.Readlink(filepath.Join(fdDir, entry.Name())); err == nil && target == dir {
				n++
			}
		}
		return n
	}
	scratchBefore, procBefore := count(scratch), count(proc)
	env := LocalEnv(scratch)
	for range 8 {
		if err := env.FlushDir(context.Background(), "."); err != nil {
			t.Fatal(err)
		}
		if err := env.FlushDir(context.Background(), proc); !errors.Is(err, syscall.EINVAL) {
			t.Fatalf("expected procfs fsync error: %v", err)
		}
	}
	if count(scratch) != scratchBefore || count(proc) != procBefore {
		t.Fatal("directory descriptor leaked on sync success or failure")
	}
}
