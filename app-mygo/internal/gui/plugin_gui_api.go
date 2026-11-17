package gui

import (
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/plugin/mgr"
	"github.com/vpsmaster/app-mygo/internal/portable"
)

// The plug-in pages of the interface (settings 插件, the import window, the assistant's "插件已编写完成" card and the
// plug-in parts of 导入与导出). Everything the interface asks of the plug-in manager is the pluginBackend below, in
// view types of its own so that this file does not depend on how the manager stores things; a stand-in goes into
// App.plug in tests, the adapter of the real manager is plugin_gui_real.go.

// Where a plug-in came from (pguiInfo.Source).
const (
	pguiSrcBuiltin = "builtin"
	pguiSrcZip     = "zip"
	pguiSrcGit     = "git"
	pguiSrcAI      = "ai"
)

// pguiInfo is one row of the list.
type pguiInfo struct {
	ID, Name, Version, Description string
	Author, Homepage, License      string
	Icon                           string // SVG text, optional (the first letter of the name is drawn without it)
	Source                         string // pguiSrc*
	SourceNote                     string // file name or git URL
	Enabled                        bool
	Pending                        bool // installed, not enabled yet
	Configured                     bool // every required setting of the default profile is filled
	Dangerous                      bool // runs code / ships executables / downloads code
	UpdateAvail                    bool
	CanRollback                    bool
	Multi                          bool // profiles: multiple
	Profiles                       []string
	Default                        string // the default profile
	MCP, CLI                       bool   // open to MCP / CLI callers
	Hash                           string // SHA-256 of the installed package: what a risk confirmation is bound to
}

// pguiAck is the user's confirmation of a risky plug-in: the real state of the risk tick or dialog and the hash of the
// package they were shown. The manager checks both, so a button that is not disabled is not the only guard.
type pguiAck struct {
	Risk bool
	Hash string
}

// pguiField is one entry of the manifest's settings.
type pguiField struct {
	Key, Label, Type string // string | secret | bool | int | choice
	Required         bool
	Help             string
	Choices          []string
	Default          string
}

// pguiAction is one action a plug-in registers.
type pguiAction struct {
	Name, Risk, Summary string // Risk: low | medium | high
}

// pguiExec is an executable or script a plug-in ships, with its hash.
type pguiExec struct{ Path, SHA256 string }

// pguiThird is a declared source of third-party code.
type pguiThird struct{ Name, URL string }

// pguiDetail is everything the detail page shows.
type pguiDetail struct {
	pguiInfo
	Help       string // the deployment instructions, markdown
	Fields     []pguiField
	Hosts      []string // permissions.network
	Secrets    []string // permissions.secrets
	Execs      []pguiExec
	ThirdParty []pguiThird
	Actions    []pguiAction
}

// pguiValues is the saved state of one profile. A secret is never given back: only whether it is set.
type pguiValues struct {
	Values    map[string]string
	SecretSet map[string]bool
}

// pguiTest is the outcome of 测试连接.
type pguiTest struct {
	OK      bool
	Message string
	Took    time.Duration
}

// pguiSource is where an import reads from.
type pguiSource struct {
	Kind string // "file" | "git"
	Path string // file
	URL  string // git, https only
	Ref  string // git: branch, tag or commit; optional
}

// pguiSourceInfo says where a package comes from, with what identifies it.
type pguiSourceInfo struct {
	Kind   string // pguiSrcZip | pguiSrcGit | pguiSrcAI
	Name   string // the file name
	SHA256 string // of the archive
	URL    string // git
	Commit string // git: the commit that was read
	Ref    string
}

// pguiDiff is what an update changes in the permissions (the manager's PermissionDiff).
type pguiDiff struct {
	From        string // the installed version
	Hosts       []string
	Secrets     []string
	Actions     []string // new actions, "name (risk)"
	Raised      []string // actions whose risk went up
	NewExec     bool
	NewDanger   bool // the old version was not dangerous, this one is
	Unchanged   bool
	Description string
}

// pguiPreview is the answer of an inspection: what the confirmation window shows before anything is installed.
type pguiPreview struct {
	Token                         string // identifies the staged package for PluginInstall / PluginDiscard
	ID, Name, Version, Desc       string
	Author, Homepage              string
	Dangerous                     bool
	Source                        pguiSourceInfo
	Hosts, Secrets                []string
	Actions                       []pguiAction
	Execs                         []pguiExec
	ThirdParty                    []pguiThird
	Files                         []string // the files of the package (an AI draft lists them)
	Update                        *pguiDiff
	Replaces                      string // the installed version this one replaces
	Builtin                       bool   // same id as a built-in plug-in: cannot be imported
	Warnings                      []string
	Profiles                      string // "single" | "multiple"
	SettingsCount, HelpLines      int
	DangerReasons                 []string
	Hash                          string // SHA-256 of the whole package (covers every executable): the confirmation is bound to it
	AuthorUnverified, HomepageSet bool
}

// pguiBackupOpts are the plug-in parts of an export.
type pguiBackupOpts struct {
	Plugins  bool
	Commands bool
	Secrets  bool // the plug-ins' secrets, only in an encrypted export
}

// pguiBackupPlugin is a plug-in found in a backup.
type pguiBackupPlugin struct {
	ID, Name, Version string
	Dangerous         bool
	HasConfig         bool // settings (and profile names) are in the backup
	HasSecrets        bool
	Installed         string // the version installed here, "" when not
	ConfigOnly        bool   // an official plug-in: the backup holds only its configuration (and secrets)
	LocalSecrets      bool   // this machine already has a token where the backup's go
}

// pguiBackupCmd is a custom command found in a backup.
type pguiBackupCmd struct {
	ID, Name, Group string
	Conflict        bool // a custom command of this name exists here
	Builtin         bool // the backup holds an edited built-in: it is applied as an override of the built-in
}

// pguiBackupPreview is what a backup holds that the plug-in pages let the user pick from.
type pguiBackupPreview struct {
	Plugins  []pguiBackupPlugin
	Commands []pguiBackupCmd
}

// pguiBackupPick is the choice made for one plug-in.
type pguiBackupPick struct{ Restore, Config, OverwriteSecrets bool }

// Conflict answers for a custom command.
const (
	pguiCmdOverwrite = "overwrite"
	pguiCmdSkip      = "skip"
	pguiCmdRename    = "rename"
)

// pguiBackupSel is what to restore.
type pguiBackupSel struct {
	Plugins  map[string]pguiBackupPick // by plug-in id; missing = not restored
	Commands map[string]string         // by command id: "" = not imported, "import", or a pguiCmd* answer for a conflict
	Trusted  map[string]bool           // dangerous plug-ins the user has confirmed
}

// pguiBackupResult is the outcome of a restore.
type pguiBackupResult struct {
	Message  string
	Warnings []string
	Pending  []portable.PendingSecret
}

// pluginBackend is what the plug-in pages ask of the plug-in manager. Calls that read the network or a disk
// (PluginInspect, PluginTest, the backup ones) run off the interface thread.
type pluginBackend interface {
	PluginList() []pguiInfo
	PluginDetail(id string) (pguiDetail, error)
	PluginManifest(id string) (string, error)
	PluginSetEnabled(id string, on bool, ack pguiAck) error
	PluginGlobalExpose() (mcp, cli bool)
	PluginSetGlobalExpose(channel string, on bool) error // channel "mcp" | "cli"
	PluginSetExpose(id, channel string, on bool, ack pguiAck) error

	PluginAddProfile(id, name string) error
	PluginRenameProfile(id, from, to string) error
	PluginDeleteProfile(id, name string) error
	PluginSetDefaultProfile(id, name string) error
	PluginSettings(id, profile string) (pguiValues, error)
	// PluginSaveSettings stores the plain values, the secrets that were typed (empty ones are left as they are) and
	// removes the secrets named in clear.
	PluginSaveSettings(id, profile string, values map[string]string, secrets map[string]string, clear []string) error
	PluginTest(id, profile string) pguiTest

	PluginExport(id, path string) error // the package without configuration or secrets
	PluginDelete(id string) error
	PluginRollback(id string) error

	PluginInspect(src pguiSource) (pguiPreview, error)
	PluginInstall(token string, ack pguiAck) (pguiInfo, error) // installed, not enabled
	PluginDiscard(token string)
	// PluginReviewDraft checks the files of a plug-in the assistant wrote and describes them for the card in the chat;
	// nothing is written. PluginInstallDraft installs them (installed, not enabled) after the user confirmed.
	PluginReviewDraft(files map[string]string) (pguiPreview, error)
	PluginInstallDraft(files map[string]string, ack pguiAck) (pguiInfo, error)

	PluginBackupExport(opts pguiBackupOpts, password string) ([]byte, error)
	PluginBackupPreview(data []byte, password string) (pguiBackupPreview, error)
	PluginBackupApply(data []byte, password string, sel pguiBackupSel) (pguiBackupResult, error)
}

// pguiApp is what the interface keeps about plug-ins besides the settings page's own state.
type pguiApp struct {
	imp     *pguiImport // the import window
	risk    *pguiRisk   // a risk confirmation
	bk      *pguiBackup // the backup restore choice (导入与导出)
	opts    pguiBackupOpts
	optsSet bool
	sync    bool // tests: run background work inline
	enabled bool // EnablePlugins: the manager is built with the action registry
	m       *mgr.Manager
	opt     func(*mgr.Options) // tests: adjust the manager options before it is built
	stale   atomic.Bool        // the manager reported a change: the page re-reads
}

// plugAPI is the plug-in manager, or nil when there is none.
func (a *App) plugAPI() pluginBackend {
	if a.plug != nil {
		return a.plug
	}
	return realPluginBackend(a)
}

// pguiGo runs work off the interface thread and done on it (both inline in tests).
func (a *App) pguiGo(work func(), done func()) {
	if a.pg.sync {
		work()
		done()
		return
	}
	go func() {
		work()
		a.update(done)
	}()
}

// pguiSourceLabel is the word for a plug-in's origin.
func pguiSourceLabel(src string) string {
	switch src {
	case pguiSrcBuiltin:
		return tr("官方")
	case pguiSrcGit:
		return "git"
	case pguiSrcAI:
		return tr("AI 生成")
	}
	return tr("压缩包")
}

// pguiRiskLabel is the word, colour and weak colour of an action's risk.
func pguiRiskLabel(tk *Tokens, r string) (string, ui.Color, ui.Color) {
	switch r {
	case "high":
		return tr("高风险"), tk.Bad, tk.BadWeak
	case "medium":
		return tr("中风险"), tk.Warn, tk.WarnWeak
	}
	return tr("只读"), tk.OK, tk.OKWeak
}

// pguiDangerText is the warning shown wherever a plug-in that runs code is imported.
func pguiDangerText() string {
	return tr("这个插件会在你的电脑上以你的身份运行代码，可以读写你的文件、访问网络、读取它拿到的密钥。应用无法限制它。只导入你信任来源的插件。")
}

func msDur(ms int64) time.Duration { return time.Duration(ms) * time.Millisecond }
