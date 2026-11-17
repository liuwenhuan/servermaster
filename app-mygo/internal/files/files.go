// Package files is the model of the files a user attaches to the AI assistant: what an attachment is, how much of it
// the model may see (read levels and the hard-deny list), the local summaries that stand in for content, hash
// binding for approvals, and the risk of remote target paths and scripts. It does not talk to servers; the transfer
// code and the actions build on it. See spec/design/assistant-files.md and assistant-files-contract.md.
//
// The package never redacts: Peek and Full return raw text, and whoever sends it to a model must pass it through
// internal/redact first.
package files

import (
	"errors"
	"fmt"
	"strconv"
	"time"
)

// Level is how much of a file the assistant may read.
type Level int

const (
	L0 Level = iota // metadata only: name, size, kind, short hash
	L1              // structure summary made on this machine (default)
	L2              // text sampling: head, tail, keyword lines
	L3              // whole text up to a size
	L4              // the image itself
)

func (l Level) String() string { return "L" + strconv.Itoa(int(l)) }

// Kind is the type of a file.
type Kind string

const (
	KindText      Kind = "text"
	KindLog       Kind = "log"
	KindCSV       Kind = "csv"
	KindJSON      Kind = "json"
	KindYAML      Kind = "yaml"
	KindArchive   Kind = "archive"
	KindScript    Kind = "script"
	KindPackage   Kind = "package"
	KindImage     Kind = "image"
	KindPDF       Kind = "pdf"
	KindKey       Kind = "key"
	KindConfig    Kind = "config"
	KindSSHConfig Kind = "sshconfig"
	KindBackup    Kind = "backup"
	KindTemplate  Kind = "template"
	KindDir       Kind = "dir"
	KindOther     Kind = "other"
)

// textual says whether the content of a file of this kind is text the assistant may be allowed to read (L2, L3).
func (k Kind) textual() bool {
	switch k {
	case KindText, KindLog, KindCSV, KindJSON, KindYAML, KindScript, KindConfig, KindSSHConfig, KindTemplate:
		return true
	}
	return false
}

// Limits are the size and count limits of the attachments.
type Limits struct {
	MaxFile     int64    // one file
	MaxTotal    int64    // all attachments of a session
	MaxDirFiles int      // files in a directory
	MaxListed   int      // files listed in a directory attachment (the rest are only counted)
	Exclude     []string // globs matched against every name when a directory is expanded
}

// DefaultLimits are 200 MB per file, 1 GB per session, 5000 files per directory, 200 listed, and no .git,
// node_modules or *.log.
func DefaultLimits() Limits {
	return Limits{MaxFile: 200 << 20, MaxTotal: 1 << 30, MaxDirFiles: 5000, MaxListed: 200, Exclude: []string{".git", "node_modules", "*.log"}}
}

// The setting keys (registered in internal/actions).
const (
	SettingMaxFileMB   = "files.max_file_mb"
	SettingMaxTotalMB  = "files.max_total_mb"
	SettingMaxDirFiles = "files.max_dir_files"
	SettingBackup      = "files.backup_before_overwrite"
	SettingUploadDir   = "files.upload_dir"
)

// LimitsFrom reads the limits from the settings; get returns the stored value of a key ("" when unset).
func LimitsFrom(get func(key string) string) Limits {
	l := DefaultLimits()
	if get == nil {
		return l
	}
	num := func(key string) int64 {
		n, err := strconv.ParseInt(get(key), 10, 64)
		if err != nil || n <= 0 {
			return 0
		}
		return n
	}
	if n := num(SettingMaxFileMB); n > 0 {
		l.MaxFile = n << 20
	}
	if n := num(SettingMaxTotalMB); n > 0 {
		l.MaxTotal = n << 20
	}
	if n := num(SettingMaxDirFiles); n > 0 {
		l.MaxDirFiles = int(n)
	}
	return l
}

// Errors; AddError.Err and the methods return these (test with errors.Is).
var (
	ErrNotExist         = errors.New("files: no such file or folder")
	ErrSpecial          = errors.New("files: not a regular file or folder (device, pipe or socket)")
	ErrTooLarge         = errors.New("files: too large")
	ErrTotalTooLarge    = errors.New("files: the attachments of this session would exceed the total limit")
	ErrTooManyFiles     = errors.New("files: too many files in the folder")
	ErrHardDeny         = errors.New("files: this file is never given to the model")
	ErrLevel            = errors.New("files: the read level of this attachment does not allow that")
	ErrStale            = errors.New("files: the attachment is no longer valid (the file is gone or has changed)")
	ErrChanged          = errors.New("files: the file changed after it was approved")
	ErrNoSuchAttachment = errors.New("files: no such attachment")
)

// AddError is why one path could not be added.
type AddError struct {
	Path string
	Err  error
}

func (e *AddError) Error() string { return fmt.Sprintf("%s: %v", e.Path, e.Err) }
func (e *AddError) Unwrap() error { return e.Err }

// Attachment is one attached file, directory or generated content.
type Attachment struct {
	ID        string
	Name      string // DisplayName of the base name: the only name the model sees
	Path      string // real path with symbolic links resolved; "" for generated content. Never sent to the model.
	GivenPath string // the path as the user gave it
	Linked    bool   // GivenPath is a symbolic link
	Size      int64  // for a directory the sum of its files
	Kind      Kind
	SHA256    string // hex; for a directory the hash of its manifest (see Bind)
	ModTime   time.Time
	Level     Level
	HardDeny  bool
	DenyWhy   string // why, in the interface language
	KeyList   string // KeyListAuthorized / KeyListKnownHosts: a key-list file, readable by the assistant up to L1 only (see keylist.go)
	Generated bool
	Stale     bool
	Dir       *DirInfo
	Added     time.Time

	content []byte // generated content
	lim     Limits // the limits it was added under (a directory's exclusions decide what its hash covers)
}

// DirInfo is the manifest of a directory attachment.
type DirInfo struct {
	Files     []DirEntry // at most Limits.MaxListed, sorted by Rel
	FileCount int
	Excluded  int
	Skipped   int // symbolic links and special files, not followed
	Truncated bool
}

// DirEntry is one file of a directory attachment; Rel uses "/".
type DirEntry struct {
	Rel  string
	Size int64
}

// Short is the first 12 characters of the SHA-256.
func (a Attachment) Short() string {
	if len(a.SHA256) > 12 {
		return a.SHA256[:12]
	}
	return a.SHA256
}

// ModelView is what the model gets at level L0: no path, no directory names.
func (a Attachment) ModelView() map[string]any {
	m := map[string]any{
		"id": a.ID, "name": a.Name, "size": a.Size, "kind": string(a.Kind), "sha12": a.Short(),
		"level": a.Level.String(), "valid": !a.Stale, "hard_deny": a.HardDeny,
	}
	if a.Generated {
		m["generated"] = true
	}
	if a.KeyList != "" {
		m["max_level"] = L1.String() // a key list: counts and fingerprints only
	}
	if a.Dir != nil {
		m["files"] = a.Dir.FileCount
	}
	return m
}
