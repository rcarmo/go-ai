# Durable directory flush and shell transport

Go `72c4b058b3e27c01c1237a55b53802ee02e4e8ca` adds `LocalEnv.FlushDir` as the optional `durable.DirectoryFlusher` capability. It does not change `FileSystem`, so existing injected environments continue to compile. It opens the selected directory, syncs that handle and closes it on success or sync failure. It does not sync the parent or files within it, and does not add a flush to `CreateDir` or `WriteFile`.

On POSIX, `O_DIRECTORY` rejects non-directories at open, including a FIFO with no writer and a symlink to one. On Windows, the implementation checks the path, opens an existing directory for write access using `FILE_FLAG_BACKUP_SEMANTICS` and checks the handle before syncing. The Windows package cross-build passed; no Windows execution or power-loss test ran.

`FlushDir` uses the existing local-environment path rules: relative paths start at `cwd`, absolute paths are allowed, and normal symlinks are followed. This is path resolution, not sandbox containment. Pre-cancellation prevents opening the path; cancellation observed after successful sync returns `aborted` but does not undo the sync. No shell or model-tool registration changes.

## Source crosswalk

The three unchanged environment test files and relevant `env/index.ts`, `env/node.ts` and JSONL storage sources matched pi `867444aa64f64a5dd69efe74a620530fa5fd37ea`. The tests passed 107 cases under Node 22.23.5 and Vitest 4.1.12 with loopback only. The one skip was the Windows-only inherited-stdio descendant case in `env-node.test.ts`.

| Pinned `env-node.test.ts` | Go witness or boundary |
| --- | --- |
| 347–375: aborted filesystem operations | `TestV180FlushDirPreAborted` checks that directory flush returns `aborted`, even when the path does not exist. Other filesystem methods are unchanged. |
| 436–466: directory's own handle, closed afterwards; file and missing path errors | `TestV180FlushDirDirectoryAndFailures` checks success and exact typed error codes and paths. Linux syscall tracing recorded `openat(O_DIRECTORY)`, `fsync` and `close` on the same descriptor for `dir`. `TestV180FlushDirDoesNotLeakHandles` also exercises a real procfs sync failure and verifies no open directory descriptor is left. |
| 468–477: reject a FIFO without blocking | `TestV180FlushDirRejectsUnpairedFIFO` requires `not_directory` for both a FIFO and a symlink to it, with no writer. |
| 754–786: Windows Bash preserves a long multiline command and unsets its transport variable | The unchanged Linux-hosted upstream fixture passed. The pinned Windows Bash change uses `PI_BASH_COMMAND`, not stdin; stdin remains the legacy WSL transport. `TestV180ShellPOSIXLongMultilineCommand` checks the same 20,000-byte comment and stdout on Go's Unix argv route. It passed on the unchanged baseline and is not a mapping of the Windows transport. Go has no native Windows `LocalEnv.Exec`. |

## Storage boundary

The upstream calls are in JSONL storage: newly created directories' parents (`storage.ts:305–312`), newly named sidecars before the commit marker (`415–425`), and the storage directory during writable recovery (`686–695`). The Go port does not implement JSONL; these call orders are outside this SQLite packet. SQLite already uses WAL and `synchronous=FULL`. This change does not add environment pathname flushes to SQLite or alter existing file flushes or read-only opens.

## Verification

The flush witnesses failed to compile on unchanged Go `66514757` because `FlushDir` and `DirectoryFlusher` did not exist. The four flush cases and the POSIX shell control passed five rounds on the candidate. A broader seed-42 run passed 114 tool tests and 94 selected SQLite/WAL tests. No test deadline changed.

`GOOS=windows GOARCH=amd64 go build ./durable/tools` passed. A whole Go tools test-binary cross-build still fails at the pre-existing shell assertion in `environment_contract_test.go:216`, on both baseline and candidate. This is separate from the successful package cross-build. No Git Bash, MSYS or WSL process ran on real Windows.

The full offline `make test TEST_FLAGS='-count=1 -shuffle=42 -timeout=90m'` passed on `72c4b058` with Go 1.27.3 (Durable: 845.756 s). `make vet` and `make staticcheck` passed in loopback isolation; Staticcheck resolved modules from the local cache. A fresh clone reproduced the pinned path and test inventories and complete npm catalog differences. No live or release checks ran.
