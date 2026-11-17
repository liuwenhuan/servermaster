package gui

import (
	"context"
	"fmt"
	"strings"
	"unicode"

	"github.com/vpsmaster/app-mygo/internal/files"
)

// The assistant's file attachments (spec/design/assistant-files.md). This file is what the interface asks of the
// file service, like agent_api.go does for the host monitoring service: the data the screens paint from and the
// methods behind the buttons. The default backend is fgCore (files_core.go, over internal/files); tests put a stand-in in App.files, and
// the real service (internal/files, internal/transfer) is put there by whoever wires it up.

// fgKind is what a file is, which decides its icon, whether the assistant may read it and what is offered for it.
type fgKind int

const (
	fgOther     fgKind = iota
	fgText             // plain text, markdown
	fgLog              // a log
	fgScript           // a shell, python, powershell … script
	fgConfig           // a configuration file (nginx.conf, sshd_config, a unit …)
	fgData             // csv, json, tsv
	fgDoc              // pdf, word
	fgArchive          // tar, zip, gz
	fgPackage          // deb, rpm
	fgImage            // png, jpg …
	fgSSHConfig        // an ssh client configuration
	fgHostList         // a host list (csv/json/yaml) the app can import
	fgBackup           // a .vpsm backup
	fgCmdYAML          // a custom command manifest
	fgBill             // a provider's bill
	fgKey              // a private key, .env, credentials: never sent to a model
	fgFolder           // a directory, expanded to a list
)

// fgReadable is whether a file of this kind can be shown to the model as text at all (a reading level applies).
func (k fgKind) readable() bool {
	switch k {
	case fgText, fgLog, fgScript, fgConfig, fgData, fgDoc, fgSSHConfig, fgHostList, fgCmdYAML, fgBill:
		return true
	}
	return false
}

// fgLevel is how much of a file the assistant may read (design section 3): 0 metadata and structure, 2 a sample,
// 3 the whole text, 4 the picture.
type fgLevel int

const (
	fgL0 fgLevel = 0
	fgL2 fgLevel = 2
	fgL3 fgLevel = 3
	fgL4 fgLevel = 4
)

func (l fgLevel) String() string { return fmt.Sprintf("L%d", int(l)) }

// fgAction is a recommended one-click action of a chip: pressing it says Prompt to the assistant for the user.
type fgAction struct {
	ID     string // "upload", "run", "deploy", "install", "import-ssh" …
	Label  string
	Prompt string
}

// fgAttachment is one attached file as the screens see it. Path never reaches the model; it is only for this computer.
type fgAttachment struct {
	ID        string // f1, f2 …: the only way the assistant names it
	Name      string // the file name, no directory
	Path      string // where it is on this computer
	Size      int64
	SHA256    string // hex, may be empty while it is being computed
	Kind      fgKind
	Level     fgLevel
	HardDeny  bool // private key, .env …: no level, never sent
	Invalid   bool // the file changed or is gone since it was attached
	Why       string
	Files     int  // folders: how many files it holds
	Generated bool // made by the assistant, only in the conversation
	Actions   []fgAction
}

// fgReject is a file that could not be attached, and why (a device, too big, too many).
type fgReject struct{ Name, Why string }

// fgRec is what a conversation keeps of an attachment: name, hash and size. The path stays on this computer so a
// reopened conversation can check the file is still the same.
type fgRec struct {
	ID    string `json:"i"`
	Name  string `json:"n"`
	SHA   string `json:"h,omitempty"`
	Size  int64  `json:"s,omitempty"`
	Kind  int    `json:"k,omitempty"`
	Path  string `json:"p,omitempty"`
	Level int    `json:"l,omitempty"`
	Hard  bool   `json:"d,omitempty"`
	Gone  bool   `json:"g,omitempty"` // marked invalid when the record was rebuilt
}

func (a fgAttachment) rec() fgRec {
	return fgRec{ID: a.ID, Name: a.Name, SHA: a.SHA256, Size: a.Size, Kind: int(a.Kind), Path: a.Path, Level: int(a.Level), Hard: a.HardDeny, Gone: a.Invalid}
}

func (r fgRec) attachment() fgAttachment {
	return fgAttachment{ID: r.ID, Name: r.Name, SHA256: r.SHA, Size: r.Size, Kind: fgKind(r.Kind), Path: r.Path, HardDeny: r.Hard, Invalid: r.Gone}
}

// fgProgress is an upload, run, download or pipe in flight, shown as one line of the conversation.
type fgProgress struct {
	ID     string // identifies the transfer
	Op     string // "upload", "run", "download", "pipe", "deploy"
	Name   string // the file
	Target string // where to (hosts, path)
	Done   int64
	Total  int64
	Speed  float64 // bytes per second
	State  string  // "running", "done", "failed", "cancelled"
	Err    string
}

// fgGenerated is a file the assistant wrote: it lives in the conversation, not on any disk.
type fgGenerated struct {
	ID      string
	Name    string
	Size    int64
	Preview string // the head of its text
	Saved   string // where the user saved it, once saved
}

// fgConfirm is what the confirmation card of a file operation shows besides the usual risk line (design 5.3).
type fgConfirm struct {
	Op        string // "upload", "run", "pipe", "deploy", "download"
	Name      string
	Size      int64
	SHA256    string
	Target    string // hosts
	Path      string // remote path
	Overwrite bool
	Backup    string // where the old file is kept
	Mode      string
	SysDir    bool     // a system directory
	Summary   string   // a script's lines and what it does
	RiskHits  []string // the rules a script matched
	VerifyCmd string   // deploy: the check run before the swap
	Rollback  string   // deploy: how a failure is undone
	Unchecked bool     // deploy: no check command is known for this file
}

// fgEvent is what the backend tells a conversation while the assistant works.
type fgEvent struct {
	Prog *fgProgress  // a transfer started or moved on
	Gen  *fgGenerated // the assistant produced a file
	Note string       // a line for the conversation, such as "已把 nginx.conf 的 120 行发给模型"
}

// fgImport says what a file dropped on the main window would be imported as.
type fgImport int

const (
	fgImpNone fgImport = iota // nothing the app imports: offer the assistant
	fgImpSSH
	fgImpHosts
	fgImpBackup
	fgImpCmd
	fgImpBill
)

// fgProbe is what the backend makes of a file dropped outside the assistant.
type fgProbe struct {
	Name   string
	Size   int64
	Kind   fgKind
	Import fgImport
	Hard   bool
}

// fileBackend is the file service. Methods that may take long (Add reads and hashes, Import parses) are called off the
// interface thread; Subscribe's callback may run on any goroutine.
type fileBackend interface {
	// Add attaches files (folders are expanded) to a conversation. Files that cannot be attached come back as rejects.
	Add(ctx context.Context, sess string, paths []string) ([]fgAttachment, []fgReject)
	List(sess string) []fgAttachment
	Remove(sess, id string) error
	// SetLevel sets how much of a file the assistant may read; it fails for files that may never be read and for levels
	// that are not there yet.
	SetLevel(sess, id string, lv fgLevel) error
	// Revalidate checks the attached files again (they may have changed) and returns the list with Invalid set.
	Revalidate(sess string) []fgAttachment
	// Restore re-attaches what a stored conversation had, if the files are still the same; the rest come back Invalid.
	Restore(ctx context.Context, sess string, recs []fgRec) []fgAttachment
	// Suggest is the recommended one-click actions of an attachment; host is the one host the conversation is about, "" for all.
	Suggest(att fgAttachment, host string) []fgAction
	// Subscribe delivers events of a conversation until cancel is called.
	Subscribe(sess string, fn func(fgEvent)) (cancel func())
	// ConfirmInfo is the details of the confirmation card the assistant asked for (nil result: a card without them).
	ConfirmInfo(sess, confirmID string) (fgConfirm, bool)
	Cancel(sess, transferID string)
	// SaveGenerated writes a generated attachment to a place the user chose.
	SaveGenerated(sess, id, dest string) error
	// Forget drops a conversation's attachments.
	Forget(sess string)

	// Probe looks at a file dropped on the main window; Import imports it (a message for the toast).
	Probe(path string) fgProbe
	Import(ctx context.Context, kind fgImport, path string) (string, error)
}

// fileAPI is the file service, or nil when there is none.
func (a *App) fileAPI() fileBackend {
	if a.files == nil {
		a.fgOnce.Do(func() {
			if a.files == nil {
				a.files = newFGCore(func() files.Limits {
					return files.LimitsFrom(func(key string) string { return a.setting(key, "") })
				})
			}
		})
	}
	return a.files
}

// fgEscName makes a file name safe to show: control characters, line breaks and the separators of the bidi
// override are written out instead of acting.
func fgEscName(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\t':
			b.WriteString(`\t`)
		case r == 0x1b:
			b.WriteString(`\e`)
		case unicode.IsControl(r) || (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069) || r == 0x200b:
			fmt.Fprintf(&b, `\u%04x`, r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// fgSuggest is the default set of recommended actions per kind.
func fgSuggest(att fgAttachment, host string) []fgAction {
	if att.HardDeny || att.Invalid || att.Generated {
		return nil
	}
	ref := fmt.Sprintf("%s（%s）", att.ID, fgEscName(att.Name))
	on := tr("到服务器上（请先问我目标服务器和路径）")
	onRun := tr("在服务器上（请先问我是哪台服务器）")
	if host != "" {
		on = fmt.Sprintf(tr("到 %s 上（请先问我目标路径）"), host)
		onRun = fmt.Sprintf(tr("在 %s 上"), host)
	}
	upload := fgAction{ID: "upload", Label: tr("上传"), Prompt: fmt.Sprintf(tr("把附件 %s 上传%s"), ref, on)}
	switch att.Kind {
	case fgScript:
		return []fgAction{{ID: "run", Label: tr("运行"), Prompt: fmt.Sprintf(tr("%s运行附件 %s，先告诉我它做什么"), onRun, ref)}, upload}
	case fgConfig:
		return []fgAction{{ID: "deploy", Label: tr("安全部署"), Prompt: fmt.Sprintf(tr("把附件 %s 作为配置安全部署%s"), ref, on)}, upload}
	case fgPackage:
		return []fgAction{{ID: "install", Label: tr("安装"), Prompt: fmt.Sprintf(tr("%s安装附件 %s"), onRun, ref)}, upload}
	case fgSSHConfig:
		return []fgAction{{ID: "import-ssh", Label: tr("导入主机"), Prompt: fmt.Sprintf(tr("把附件 %s 里的主机导入进来，先列给我确认"), ref)}}
	case fgHostList:
		return []fgAction{{ID: "import-hosts", Label: tr("导入主机"), Prompt: fmt.Sprintf(tr("把附件 %s 作为主机清单导入，先给我看预览"), ref)}}
	case fgBackup:
		return []fgAction{{ID: "import-backup", Label: tr("导入备份"), Prompt: fmt.Sprintf(tr("用附件 %s 导入备份"), ref)}}
	case fgCmdYAML:
		return []fgAction{{ID: "import-cmd", Label: tr("导入为命令"), Prompt: fmt.Sprintf(tr("把附件 %s 导入为自定义命令，先检查再让我确认"), ref)}}
	case fgBill:
		return []fgAction{{ID: "import-bill", Label: tr("导入账单"), Prompt: fmt.Sprintf(tr("把附件 %s 作为账单导入，先给我看预览"), ref)}}
	case fgImage:
		if att.Level >= fgL4 {
			return []fgAction{{ID: "look", Label: tr("看图"), Prompt: fmt.Sprintf(tr("看一下图片 %s，告诉我上面有什么"), ref)}, upload}
		}
		return []fgAction{upload}
	case fgFolder, fgDoc:
		return []fgAction{upload}
	case fgLog, fgText, fgData:
		return []fgAction{{ID: "analyze", Label: tr("分析"), Prompt: fmt.Sprintf(tr("看一下附件 %s，告诉我里面有什么"), ref)}, upload}
	}
	return []fgAction{upload}
}
