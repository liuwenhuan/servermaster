// Package ipc is the local control channel: the running app listens on a unix socket (0600, in the user's config
// directory) and the command line and the MCP server connect to it with an access token. The approval dialogs are
// the app's, so external callers get the same rules as the assistant.
//
// Protocol: JSON lines. One request per line {"token","op":"list"|"call"|"describe","action","args"}, one response
// per line {"ok":true,"result":…} or {"ok":false,"error":{"code","message"}}. A connection carries requests one
// after the other; closing it cancels the call in progress.
package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/appdir"
)

// Backend is what the app gives to the server.
type Backend interface {
	Registry() *actions.Registry
	// Caller validates the token and builds who is calling: scopes (Allow), policy (Auto) and the dialog (Approve).
	Caller(token string) (actions.Caller, error)
}

// SecretPolicy is an optional extension of Backend for Secret parameters: when AllowSecrets is false, a secret
// given by the caller is dropped and the user is asked with AskSecret instead.
type SecretPolicy interface {
	AllowSecrets() bool
	AskSecret(ctx context.Context, prompt string) (string, error)
}

// Request is one line from a client.
type Request struct {
	Token string `json:"token,omitempty"`
	// Channel says which front end speaks: "mcp" (the default) or "cli". Plugins are opened to the two separately.
	Channel string          `json:"channel,omitempty"`
	Op      string          `json:"op"` // list, call, describe
	Action  string          `json:"action,omitempty"`
	Args    json.RawMessage `json:"args,omitempty"`
}

// Response is one line to a client.
type Response struct {
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *Error          `json:"error,omitempty"`
}

// Error is an error as the protocol carries it.
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *Error) Error() string { return e.Message }

// Result is what a call returns.
type Result struct {
	Summary string          `json:"summary,omitempty"`
	Data    json.RawMessage `json:"data,omitempty"`
}

// ActionInfo describes one action for lists: Tool is the MCP tool name ("domain_op").
type ActionInfo struct {
	Name        string          `json:"name"` // domain.op
	Domain      string          `json:"domain"`
	Op          string          `json:"op"`
	Summary     string          `json:"summary"`
	Risk        string          `json:"risk"`
	Tool        string          `json:"tool"`
	Description string          `json:"description"` // Summary plus the approval note
	Schema      json.RawMessage `json:"schema"`
}

// ErrNotRunning is what a client reports when nobody listens on the socket.
var ErrNotRunning = errors.New("ServerMaster is not running (start the app and turn on 'AI and automation' in its settings)")

// SocketPath is <UserConfigDir>/servermaster/control.sock.
func SocketPath() string {
	dir := appdir.ConfigDir()
	if dir == "" {
		dir = filepath.Join(os.TempDir(), appdir.Name)
	}
	return filepath.Join(dir, "control.sock")
}

func errResp(code, format string, a ...any) Response {
	return Response{Error: &Error{Code: code, Message: fmt.Sprintf(format, a...)}}
}
