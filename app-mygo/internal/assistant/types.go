// Package assistant is the chat engine behind the "助手" panel. It sits between a language model and
// the user's servers and enforces, in code rather than in the prompt:
//
//   - redaction: the model sees only placeholders (‹IP_1›, ‹fra-db-01.ip›), never real IPs, users or passwords;
//   - scope: a session is bound to all servers, one server or a selection, and tools cannot leave it;
//   - risk: read-only commands run at once, anything else waits for Session.Approve;
//   - audit: every message sent to the model is recorded exactly as sent.
//
// The engine knows nothing about SSH or the GUI: the host injects an Executor (and optionally a Terminal).
// The contract is documented in spec/squads.md (M5) and exercised by shared/testdata/assistant/scenarios.json.
package assistant

import (
	"context"
	"errors"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/llm"
	"github.com/vpsmaster/app-mygo/internal/redact"
	"github.com/vpsmaster/app-mygo/internal/risk"
)

// ScopeKind says which servers a session may touch.
type ScopeKind int

const (
	ScopeAll       ScopeKind = iota // every managed server
	ScopeServer                     // exactly one server (IDs[0])
	ScopeSelection                  // the listed servers only
	// ScopeAuthorTemplate is the assistant that only writes and tests commands (templates): the authoring tools of
	// the template domain, plus list_servers and run_template so a saved command can be tried on a server the user
	// names (approved as usual). Nothing else of the app or the servers is reachable. See author.go.
	ScopeAuthorTemplate
	// ScopeAuthorPlugin is the assistant that only writes plugins: the plugin authoring tools, no server at all.
	ScopeAuthorPlugin
)

// Authoring says whether the scope is one of the writing assistants (commands or plugins).
func (k ScopeKind) Authoring() bool { return k == ScopeAuthorTemplate || k == ScopeAuthorPlugin }

// Scope is the set of servers a session is allowed to act on, by server id.
type Scope struct {
	Kind ScopeKind
	IDs  []string
}

// ServerInfo is what the engine needs to know about a managed server.
type ServerInfo struct {
	ID     string
	Alias  string
	Group  string
	Tags   []string
	OS     string // linux | windows
	Online bool
	Redact redact.Server // real IP, hostname, user, password, passphrase: for the local redactor only, never sent
}

// CmdResult is the outcome of running something on one server.
type CmdResult struct {
	ExitCode int
	Output   string
}

// TemplatePlan describes a template for risk assessment and confirmation.
type TemplatePlan struct {
	Name    string
	Risk    risk.Level // declared risk
	Scripts []string   // the scripts that would run, rendered with the given parameters (all OS variants)
	// Shown are Scripts rendered with the secret parameters masked (same order), for the approval card and the job
	// history; Secret names those parameters. Both may be empty (Scripts are shown, with known secrets hidden).
	Shown  []string
	Secret []string
}

// Executor performs the actual work. It is injected by the host so the engine runs headless in tests.
// Implementations must be safe for concurrent use (a multi-server run calls Command in parallel).
type Executor interface {
	Servers(ctx context.Context) ([]ServerInfo, error)
	Status(ctx context.Context, serverID string) (any, error)
	Traffic(ctx context.Context, serverID string) (any, error)
	Billing(ctx context.Context, serverID string) (any, error)
	// Command runs a shell command; an error means it could not be run at all (connection failure).
	Command(ctx context.Context, serverID, command string) (CmdResult, error)
	PlanTemplate(ctx context.Context, templateID string, params map[string]any) (TemplatePlan, error)
	Template(ctx context.Context, serverID, templateID string, params map[string]any) (CmdResult, error)
	Test(ctx context.Context, serverID, kind string) (any, error)
}

// Terminal is implemented by the terminal window's host; the engine adds redaction and scope around it.
type Terminal interface {
	// Type puts text into the terminal without pressing Enter.
	Type(text string) error
	// Read returns the last n lines of terminal output.
	Read(n int) (string, error)
}

// Model is the language model; *llm.Client satisfies it.
type Model interface {
	Stream(ctx context.Context, msgs []llm.Message, tools []llm.Tool, onDelta func(llm.Delta)) (llm.Message, error)
}

// EventKind identifies an Event.
type EventKind int

const (
	EvDelta      EventKind = iota // Text: assistant text, placeholders already restored for display
	EvToolStart                   // Name, Args
	EvToolResult                  // Name, Summary, Redacted, IsError/ErrCode
	EvConfirm                     // ConfirmID, Targets, Command, Risk, Reason, Double: waiting for Approve
	EvSecret                      // ConfirmID, Text: the assistant asks the user for a secret (answer with ProvideSecret)
	EvDone                        // the turn finished
	EvError                       // Err: the turn failed; no EvDone follows
	// EvToolProgress: Call, Name, Hosts, Step: a running tool's servers and output so far (for the interface only; the
	// output is raw, never sent to the model). Always between the tool's EvToolStart and its EvToolResult.
	EvToolProgress
	// EvAutoApproved: Call, Command, Targets, Risk, Text: a call that would have asked was approved by the level the
	// user chose for this conversation (Session.SetApproval); Text is the level. No EvConfirm follows for it.
	EvAutoApproved
)

func (k EventKind) String() string {
	return [...]string{"delta", "tool_start", "tool_result", "confirm", "secret", "done", "error", "tool_progress", "auto_approved"}[k]
}

// Error codes carried by EvToolResult.ErrCode; the scenario vectors assert on them.
const (
	CodeSecretPlaceholder  = "secret_placeholder"
	CodeUnknownPlaceholder = "unknown_placeholder"
	CodeOutOfScope         = "out_of_scope"
	CodeUnknownServer      = "unknown_server"
	CodeDenied             = "denied"
	CodeBadArgs            = "bad_args"
	CodeUnknownTool        = "unknown_tool"
	CodeExecFailed         = "exec_failed"
	CodeNotPermitted       = "not_permitted" // the user has not allowed this (reading a file, a protected file)
	CodeFileChanged        = "file_changed"  // an attachment changed after the user approved it
)

// Event is one item of a turn's stream. Only the fields of its kind are set.
type Event struct {
	Kind EventKind

	Text string // EvDelta
	// Images, on an EvDelta, are pictures in the model's answer, shown on this computer only: never redacted, never
	// sent back to the model.
	Images []llm.Image

	Name string // EvToolStart, EvToolResult, EvToolProgress
	// Call is the id of the tool call an EvToolStart, EvToolResult, EvToolProgress or EvConfirm belongs to (several calls
	// of the same tool may follow each other; the interface matches them by this).
	Call string
	Args string // EvToolStart: the arguments as JSON, placeholders restored for display

	Summary  string // EvToolResult: one line for the collapsed tool row
	Redacted int    // EvToolResult: replacements made in the result before it went to the model
	IsError  bool   // EvToolResult
	ErrCode  string // EvToolResult: one of the Code* constants when IsError

	ConfirmID string     // EvConfirm: pass to Approve
	Targets   []string   // EvConfirm: server aliases
	Command   string     // EvConfirm: the real command (placeholders restored)
	Risk      risk.Level // EvConfirm
	Reason    string     // EvConfirm
	Double    bool       // EvConfirm: HIGH, the UI asks twice
	// Preview, on an EvConfirm of an action with files, is the real content the card shows: file name, size, SHA-256,
	// lines, risky lines, target, overwrite, backup, check command, rollback (nil otherwise).
	Preview *actions.Preview

	Err error // EvError

	// EvToolProgress
	Hosts []HostLive // the servers whose state or output changed since the previous event of this call
	Step  *StepLive  // the latest step of an action that works through a list (nil when unchanged or none)
}

// HostLive is what changed on one server of a running tool.
type HostLive struct {
	Server   string // alias
	State    string // queued running ok failed cancelled skipped; "" when only output came
	ExitCode int
	HasExit  bool
	Output   string // output that arrived since the previous event (raw); with Replace, everything that was kept
	Replace  bool   // the server finished: Output is its final output and replaces what was streamed
	Err      string
}

// StepLive is the step progress of an action ("3 of 10, now web-1 · ip-api.com").
type StepLive struct {
	Done, Total int
	Item        string
}

// Errors returned to the model (as tool errors) and matched with errors.Is.
var (
	ErrSecretPlaceholder = errors.New("secret placeholders are accepted only by run_command, terminal_type and the secret parameters of actions")
	ErrOutOfScope        = errors.New("server is outside this session's scope")
	ErrDenied            = errors.New("the user declined to run this")
)

// SentMessage is a message as it was sent to the model (redacted), for the "实际发送内容" view.
type SentMessage struct {
	Role     string
	Content  string
	Tools    string // JSON of the tool calls of an assistant message, if any
	Redacted int    // replacements made in this message
}
