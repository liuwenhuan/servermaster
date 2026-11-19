package gui

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/ipc"
	"github.com/vpsmaster/app-mygo/internal/tokens"
)

// Settings of the approval policy and of the external access. None of them can be changed by the assistant
// (AIWritable false): the approval policy, the access tokens and the switch of the control channel stay in the
// user's hands.
const (
	keyApproveAssistant = "approve.assistant"
	keyApproveExternal  = "approve.external"
	keyApproveHighOK    = "approve.high_ok"
	keyMCPEnabled       = "mcp.enabled"
	keyMCPAllowSecrets  = "mcp.allow_secrets"
	keyActionLog        = "ai.action_log"
)

// approveLevels are the values of approve.assistant / approve.external, in order.
var approveLevels = []string{"off", "read", "medium", "high"}

// logEntry is one line of the audit trail.
type logEntry struct {
	Time time.Time `json:"time"`
	actions.Event
}

const logKeep = 100

// extState is the state of the external access that goroutines share with the window: the action registry, the
// audit trail, the control server and the approval questions waiting for the user.
type extState struct {
	mu    sync.Mutex
	reg   *actions.Registry
	log   []logEntry
	asks  []*ask
	srv   *ipc.Server
	err   string // why the control channel could not start
	sock  string // test override of the socket path
	toks  *tokens.Store
	timer time.Duration // test override of the approval timeout
}

func (a *App) extS() *extState {
	a.extOnce.Do(func() { a.ext = &extState{} })
	return a.ext
}

// actionRegistry is the registry of all actions of the app, built on first use.
func (a *App) actionRegistry() *actions.Registry {
	e := a.extS()
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.reg == nil {
		env := &actions.Env{Core: a.Core, Host: a, Terminals: termService{a}, OpenExternal: a.openExternal}
		e.reg = actions.Default(env)
		e.reg.SetLocalGate(a.localGate)
		a.buildPluginManager(env, e.reg)
	}
	return e.reg
}

// tokenStore is the list of access tokens (read from the database on every use).
func (a *App) tokenStore() *tokens.Store {
	e := a.extS()
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.toks == nil {
		e.toks = tokens.New(a.Core.Store)
	}
	return e.toks
}

// --- actions.Host ---

// Reload re-reads servers, groups and billing after an action changed them.
func (a *App) Reload(ctx context.Context) error {
	list, err := a.Core.Reload(ctx)
	if err != nil {
		return err
	}
	a.update(func() {
		a.setServers(list)
		a.refreshBilling()
		a.refreshTraffic()
	})
	return nil
}

// ReloadSettings re-reads the settings after an action changed them.
func (a *App) ReloadSettings(context.Context) error {
	a.update(func() {
		a.loadPrefs()
		a.attnReload()
		a.syncControl()
		if a.settings != nil && a.settings.mdl != nil {
			a.settings.mdl.loaded = false // providers may have changed
		}
	})
	return nil
}

// Record keeps the audit trail: the last entries in memory and in the settings.
func (a *App) Record(ev actions.Event) {
	e := a.extS()
	e.mu.Lock()
	a.loadLogLocked(e)
	e.log = append(e.log, logEntry{Time: time.Now(), Event: ev})
	if len(e.log) > logKeep {
		e.log = e.log[len(e.log)-logKeep:]
	}
	b, _ := json.Marshal(e.log)
	e.mu.Unlock()
	a.saveSetting(keyActionLog, string(b))
	a.templatesChanged(ev)
}

// actionLog returns the audit trail, oldest first (read from the settings on first use).
func (a *App) actionLog() []logEntry {
	e := a.extS()
	e.mu.Lock()
	defer e.mu.Unlock()
	a.loadLogLocked(e)
	return append([]logEntry(nil), e.log...)
}

func (a *App) loadLogLocked(e *extState) {
	if e.log == nil {
		_ = json.Unmarshal([]byte(a.setting(keyActionLog, "[]")), &e.log)
		if e.log == nil {
			e.log = []logEntry{}
		}
	}
}

// settingBool reads a switch setting; "true", "1", "on" and "yes" are on.
func (a *App) settingBool(key string) bool {
	switch strings.ToLower(a.setting(key, "")) {
	case "true", "1", "on", "yes":
		return true
	}
	return false
}

func (a *App) saveBool(key string, v bool) {
	a.saveSetting(key, map[bool]string{true: "true", false: "false"}[v])
}
