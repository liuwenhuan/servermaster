package actions

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/updates"
)

type fakeSelfUpdate struct {
	found     *updates.Found
	installed string
}

func (f *fakeSelfUpdate) Enabled() bool { return true }
func (f *fakeSelfUpdate) Check(context.Context) (*updates.Found, error) {
	return f.found, nil
}

// useUpdateService points the actions at a service of a build that can update itself, with 0.2.0 published.
func useUpdateService(t *testing.T, e *Env) (*updates.Service, *fakeSelfUpdate, *int) {
	t.Helper()
	self := &fakeSelfUpdate{}
	self.found = &updates.Found{Version: "0.2.0", Notes: "## 0.2.0\n\n- " + strings.Repeat("改进", 1000), Date: time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC),
		Install: func(_ context.Context, p func(int64, int64)) error { p(1, 1); self.installed = "0.2.0"; return nil }}
	relaunched := 0
	svc := &updates.Service{}
	svc.Configure(updates.Options{Build: updates.Build{Version: "0.1.0", FeedURL: "https://dl.example.com/sm"}, Self: self,
		KV: e.Core.Store, Relaunch: func() { relaunched++ }})
	old, oldDelay := UpdateService, relaunchDelay
	UpdateService = func() *updates.Service { return svc }
	relaunchDelay = time.Millisecond
	t.Cleanup(func() { UpdateService, relaunchDelay = old, oldDelay })
	return svc, self, &relaunched
}

func TestUpdateCheckAndInstall(t *testing.T) {
	e, _, _ := testEnv(t)
	_, self, relaunched := useUpdateService(t, e)
	reg := Default(e)
	ctx := context.Background()

	asked := 0
	// A caller whose policy approves everything without asking: the install must still be asked.
	caller := Caller{Source: "assistant", Auto: func(Request) bool { return true },
		Approve: func(_ context.Context, r Request) error {
			asked++
			if !strings.Contains(r.Describe, "ServerMaster 0.") || !strings.Contains(r.Describe, "重启") {
				t.Errorf("describe %q", r.Describe)
			}
			return nil
		}}

	res, err := reg.Call(ctx, caller, "app.update_check", json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	d := res.Data.(map[string]any)
	if d["current"] != "0.1.0" || d["latest"] != "0.2.0" || d["update"] != true || d["can_self_update"] != true {
		t.Fatalf("%v", d)
	}
	if n := len([]rune(d["notes"].(string))); n > notesMax+1 {
		t.Errorf("notes not shortened: %d", n)
	}
	if asked != 0 {
		t.Fatal("a read-only check was asked")
	}

	if _, err := reg.Call(ctx, caller, "app.update_install", json.RawMessage(`{"version":"0.3.0"}`)); err == nil {
		t.Fatal("installed a version that was not found")
	}
	res, err = reg.Call(ctx, caller, "app.update_install", json.RawMessage(`{"version":"0.2.0"}`))
	if err != nil {
		t.Fatal(err)
	}
	if asked != 2 {
		t.Fatalf("install asked %d times for two calls: auto-approval must not cover it", asked)
	}
	if self.installed != "0.2.0" || !strings.Contains(res.Summary, "0.2.0") {
		t.Fatalf("%q %+v", self.installed, res)
	}
	time.Sleep(50 * time.Millisecond)
	if *relaunched != 1 {
		t.Fatalf("relaunched %d", *relaunched)
	}

	// denied: nothing installed
	self.installed = ""
	deny := Caller{Source: "assistant", Approve: func(context.Context, Request) error { return ErrDenied }}
	if _, err := reg.Call(ctx, deny, "app.update_install", json.RawMessage(`{"version":"0.2.0","restart":false}`)); err == nil || self.installed != "" {
		t.Fatalf("%v %q", err, self.installed)
	}
}

// A build without a channel (a development build) answers the check without a request, and refuses to install.
func TestUpdateCheckUnconfigured(t *testing.T) {
	e, _, _ := testEnv(t)
	svc := &updates.Service{}
	svc.Configure(updates.Options{Build: updates.Build{Version: "0.1.0"}})
	old := UpdateService
	UpdateService = func() *updates.Service { return svc }
	t.Cleanup(func() { UpdateService = old })
	asked := 0
	reg := Default(e)
	res, err := reg.Call(context.Background(), approveAll(&asked), "app.update_check", json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	if d := res.Data.(map[string]any); d["reason"] != updates.ReasonNotConfigured || d["update"] != false {
		t.Fatalf("%v", d)
	}
	if _, err := reg.Call(context.Background(), approveAll(&asked), "app.update_install", json.RawMessage(`{"version":"0.2.0"}`)); err == nil {
		t.Fatal("installed without a channel")
	}
}

// The assistant may turn the daily check on and off, but not installing without asking.
func TestUpdateSettingsWritable(t *testing.T) {
	e, _, _ := testEnv(t)
	asked := 0
	reg := Default(e)
	ctx := context.Background()
	if _, err := reg.Call(ctx, approveAll(&asked), "settings.set", json.RawMessage(`{"key":"update.auto_check","value":"false"}`)); err != nil {
		t.Fatal(err)
	}
	if v := e.Core.Store.Setting(ctx, updates.KeyAutoCheck, ""); v != "false" {
		t.Fatalf("auto_check %q", v)
	}
	if _, err := reg.Call(ctx, approveAll(&asked), "settings.set", json.RawMessage(`{"key":"update.auto_install","value":"true"}`)); err == nil {
		t.Fatal("the assistant turned on automatic installs")
	}
	if v := e.Core.Store.Setting(ctx, updates.KeyAutoInstall, "false"); v != "false" {
		t.Fatalf("auto_install %q", v)
	}
	for _, k := range []string{updates.KeySkipped, updates.KeyLastCheck} {
		if _, err := reg.Call(ctx, approveAll(&asked), "settings.set", json.RawMessage(`{"key":"`+k+`","value":"x"}`)); err == nil {
			t.Errorf("%s is writable", k)
		}
	}
}
