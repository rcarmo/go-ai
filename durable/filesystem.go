package durable

import "context"

// FileError adapts the pinned filesystem Result error to Go's error return.
// Code is portable; Cause is process-local and must not be persisted by tools.
type FileError struct {
	Code  string
	Path  string
	Cause error
}

func (e *FileError) Error() string { return "durable: filesystem " + e.Code }
func (e *FileError) Unwrap() error { return e.Cause }

type FileInfo struct {
	Name    string
	Path    string
	Kind    string // file, directory or symlink
	Size    int64
	MtimeMs int64
}
type TextLine struct {
	Text       string
	Terminated bool
}
type BinaryReader interface {
	Info(context.Context) (FileInfo, error)
	Read(context.Context, int64, int) ([]byte, error)
	ScanLines(context.Context, int64, *int64) (LineScan, error)
	Close(context.Context) error
}
type LineScan struct {
	Newlines                      int64
	Start, End                    int64
	FirstLineEnd, LastLineStart   int64
	SelectedBytes, FirstLineBytes int64
}
type DirPage struct {
	Entries []FileInfo
	Done    bool
}
type DirReader interface {
	Next(context.Context, int) (DirPage, error)
	Close(context.Context) error
}
type WatchTarget struct {
	Path          string
	Recursive     bool
	ExcludeHidden bool
	ExcludeNames  []string
}
type WatchChange struct {
	Paths    []string
	Overflow bool
	Error    *FileError
}
type FileWatcher interface {
	Mode() string
	Close(context.Context) error
}

// ExtendedFileSystem adds 1.0.4 capabilities without breaking existing injected
// environments. Production reads prefer this bounded positional interface.
type ExtendedFileSystem interface {
	FileSystem
	OpenBinaryReader(context.Context, string, bool) (BinaryReader, error)
	OpenDirReader(context.Context, string) (DirReader, error)
	Watch(context.Context, []WatchTarget, func(WatchChange)) (FileWatcher, error)
}

// FileSearchOptions configures an optional host-owned completion index.
// A nil Gitignore uses the host default (true); zero MaxEntries uses 500,000.
type FileSearchOptions struct {
	Gitignore  *bool
	Exclude    []string
	Defer      []string
	MaxEntries int
}

// FileSearchMatch uses a relative slash-separated path; Marks are UTF-16
// offsets suitable for highlighting. Symlinks count as non-directories.
type FileSearchMatch struct {
	Path  string
	Dir   bool
	Marks []int
}

type FileSearchResult struct {
	Matches   []FileSearchMatch
	Scanned   int
	Complete  bool
	Truncated bool
}

// FileSearch queries an incremental index. A zero limit uses 20 results.
// The caller closes the search when its completion surface is dismissed.
type FileSearch interface {
	Query(context.Context, string, int) (FileSearchResult, error)
	Close(context.Context) error
}

// FileSearcher is optional. A host that lacks the capability need not implement
// it; a host adapter may return FileError with Code "not_supported".
type FileSearcher interface {
	OpenFileSearch(context.Context, string, *FileSearchOptions) (FileSearch, error)
}

type TextLineReader interface {
	ReadLine(context.Context) (TextLine, bool, error)
	Close(context.Context) error
}

// DirectoryFlusher is the optional portable directory durability capability.
// FlushDir syncs persisted directory entries for that directory only. A new
// directory's own name lives in its parent; CreateDir does not sync either.
// Implementations return not_directory for a path that is not a directory.
type DirectoryFlusher interface {
	FlushDir(context.Context, string) error
}

// FileSystem is the native counterpart of the pinned portable filesystem.
// Equal IDs share one path namespace, independently of Cwd. Temporary paths
// belong to callers; Cleanup does not remove them.
type FileSystem interface {
	ExecutionEnvironment
	ID() string
	AbsolutePath(context.Context, string) (string, error)
	JoinPath(context.Context, ...string) (string, error)
	ReadTextFile(context.Context, string) (string, error)
	OpenTextLineReader(context.Context, string) (TextLineReader, error)
	ReadTextLines(context.Context, string, *int) ([]string, error)
	ReadBinaryFile(context.Context, string) ([]byte, error)
	WriteFile(context.Context, string, []byte) error
	AppendFile(context.Context, string, []byte) error
	TruncateFile(context.Context, string, int64) error
	FlushFile(context.Context, string) error
	RenameFile(context.Context, string, string) error
	FileInfo(context.Context, string) (FileInfo, error)
	ListDir(context.Context, string) ([]FileInfo, error)
	CanonicalPath(context.Context, string) (string, error)
	Exists(context.Context, string) (bool, error)
	CreateDir(context.Context, string, bool) error
	Remove(context.Context, string, bool, bool) error
	CreateTempDir(context.Context, string) (string, error)
	CreateTempFile(context.Context, string, string) (string, error)
	Cleanup(context.Context) error
}
