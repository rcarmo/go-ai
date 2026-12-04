//go:build unix

package tools

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/rcarmo/go-ai/durable"
)

// POSIX control for the long multiline command in env-node.test.ts:754–786.
// This does not exercise the upstream Git Bash/MSYS environment transport.
func TestV180ShellPOSIXLongMultilineCommand(t *testing.T) {
	env := LocalEnv(t.TempDir())
	inherit := false
	var mu sync.Mutex
	var output strings.Builder
	command := "printf 'START\\n'; # " + strings.Repeat("a ", 10_000) + "\ntrue\nprintf '%s\\n' \"${PI_BASH_COMMAND-unset}\" DONE"
	result, err := env.Exec(context.Background(), command, durable.ShellExecOptions{
		InheritEnv: &inherit,
		OnOutput: func(_ context.Context, text string) error {
			mu.Lock()
			defer mu.Unlock()
			output.WriteString(text)
			return nil
		},
	})
	if err != nil || result.ExitCode != 0 || output.String() != "START\nunset\nDONE\n" {
		t.Fatalf("long multiline command: result=%+v err=%v output=%q", result, err, output.String())
	}
}
