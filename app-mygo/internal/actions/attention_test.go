package actions

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/attention"
)

// attnHost is a Host that also knows what the overview shows.
type attnHost struct {
	*fakeHost
	events []attention.Event
}

func (h attnHost) AttentionEvents() []attention.Event { return h.events }

func attnCall(t *testing.T, reg *Registry, name string, args any) (Result, error) {
	t.Helper()
	raw, _ := json.Marshal(args)
	asked := 0
	return reg.Call(context.Background(), approveAll(&asked), name, raw)
}

func TestAttnActionsDismissIgnoreRestore(t *testing.T) {
	env, host, _ := testEnv(t)
	reg := Default(env)
	ctx := context.Background()

	if _, err := attnCall(t, reg, "attention.dismiss", map[string]any{"key": "off-web-1", "mode": "handled"}); err != nil {
		t.Fatal(err)
	}
	if _, err := attnCall(t, reg, "attention.dismiss", map[string]any{"key": "warn-db-1", "mode": "ignore"}); err != nil {
		t.Fatal(err)
	}
	st := attention.Load(ctx, env.Core.Store)
	if !st.Hidden("off-web-1") || !st.Hidden("warn-db-1") || len(st.Dismissed) != 1 || len(st.Ignored) != 1 {
		t.Fatalf("state %+v", st)
	}
	if host.Settings != 2 {
		t.Errorf("the window should be told after each change, got %d", host.Settings)
	}
	res, err := attnCall(t, reg, "attention.list", nil)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(res.Data)
	var data struct {
		Handled []string                `json:"handled"`
		Ignored []attention.IgnoredItem `json:"ignored"`
	}
	_ = json.Unmarshal(b, &data)
	if len(data.Handled) != 1 || data.Handled[0] != "off-web-1" || len(data.Ignored) != 1 || data.Ignored[0].Key != "warn-db-1" {
		t.Fatalf("list %s", b)
	}
	if _, err := attnCall(t, reg, "attention.restore", map[string]any{"key": "warn-db-1"}); err != nil {
		t.Fatal(err)
	}
	if attention.Load(ctx, env.Core.Store).Hidden("warn-db-1") {
		t.Error("restore should show the event again")
	}
	if _, err := attnCall(t, reg, "attention.restore", map[string]any{"key": "nothing"}); !errors.Is(err, ErrBadArgs) {
		t.Errorf("restoring an unknown key: %v", err)
	}
	if _, err := attnCall(t, reg, "attention.dismiss", map[string]any{"key": "x", "mode": "later"}); err == nil {
		t.Error("an unknown mode should be refused")
	}
}

func TestAttnActionsCheckKeyAgainstTheWindow(t *testing.T) {
	env, host, _ := testEnv(t)
	ev := attention.Event{Key: "off-web-1", Kind: attention.KindOffline, Server: "web-1", Title: "web-1 离线", Detail: "18 分钟无响应"}
	env.Host = attnHost{host, []attention.Event{ev}}
	reg := Default(env)
	if _, err := attnCall(t, reg, "attention.dismiss", map[string]any{"key": "off-nope", "mode": "ignore"}); !errors.Is(err, ErrBadArgs) {
		t.Fatalf("a key that is not on the list: %v", err)
	}
	if _, err := attnCall(t, reg, "attention.dismiss", map[string]any{"key": ev.Key, "mode": "ignore"}); err != nil {
		t.Fatal(err)
	}
	st := attention.Load(context.Background(), env.Core.Store)
	if ig := st.Ignored[ev.Key]; ig.Title != ev.Title || ig.Server != "web-1" || ig.Detail != ev.Detail {
		t.Errorf("the ignore should keep what the event said: %+v", ig)
	}
	res, _ := attnCall(t, reg, "attention.list", nil)
	b, _ := json.Marshal(res.Data)
	var data struct{ Active []attention.Event }
	_ = json.Unmarshal(b, &data)
	if len(data.Active) != 0 {
		t.Errorf("an ignored event is not active: %s", b)
	}
}

func TestAttnSecurityAndRisk(t *testing.T) {
	reg := Default(&Env{})
	for name, want := range map[string]string{"attention.list": "low", "attention.dismiss": "medium", "attention.restore": "medium"} {
		a, ok := reg.Get(name)
		if !ok || a.Level(Args{}).String() != want {
			t.Errorf("%s: %v level %v, want %s", name, ok, a.Level(Args{}), want)
		}
	}
	if _, ok := SettingByKey(attention.SettingKey); ok {
		t.Error("ui.attention must not be a setting the assistant can write")
	}
	if NotOpen[attention.SettingKey] == "" {
		t.Error("ui.attention should be listed as not open")
	}
}
