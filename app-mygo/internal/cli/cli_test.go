package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/ipc"
	"github.com/vpsmaster/app-mygo/internal/risk"
)

type backend struct{ reg *actions.Registry }

func (b backend) Registry() *actions.Registry { return b.reg }
func (b backend) Caller(tok string) (actions.Caller, error) {
	if tok != "tk" {
		return actions.Caller{}, errors.New("bad token")
	}
	return actions.Caller{Source: "cli"}, nil
}

func env(t *testing.T, stdin string) (Env, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	dir, err := os.MkdirTemp("", "cli")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	var out, errb bytes.Buffer
	return Env{Stdin: strings.NewReader(stdin), Stdout: &out, Stderr: &errb, Getenv: func(string) string { return "" },
		Socket: filepath.Join(dir, "c.sock"), DBPath: filepath.Join(dir, "db", "v.db"), Exe: "/usr/bin/servermaster"}, &out, &errb
}

func serve(t *testing.T, sock string) {
	if runtime.GOOS == "windows" {
		t.Skip()
	}
	reg := actions.New(&actions.Env{}, actions.Action{Domain: "t", Op: "echo", Summary: "echo it", Risk: risk.Low,
		Params: []actions.Param{{Name: "msg", Type: actions.String}},
		Run: func(_ context.Context, _ *actions.Env, a actions.Args) (actions.Result, error) {
			return actions.Result{Summary: "echoed", Data: map[string]string{"msg": a.Str("msg")}}, nil
		}})
	s := ipc.NewServer(backend{reg})
	if err := s.Listen(sock); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
}

func TestIsCommand(t *testing.T) {
	for _, c := range []string{"mcp", "actions", "call", "tokens"} {
		if !IsCommand(c) {
			t.Errorf("%s", c)
		}
	}
	for _, c := range []string{"", "-db", "-i18n-template", "calls"} {
		if IsCommand(c) {
			t.Errorf("%q is not a command", c)
		}
	}
}

func TestCallActionsAndErrors(t *testing.T) {
	e, out, errb := env(t, "")
	serve(t, e.Socket)
	ctx := context.Background()

	if code := Run(ctx, []string{"call", "t.echo", "--json", `{"msg":"hi"}`, "--token", "tk"}, e); code != 0 {
		t.Fatalf("call: %d %s", code, errb)
	}
	var res struct {
		Summary string
		Data    map[string]string
	}
	if err := json.Unmarshal(out.Bytes(), &res); err != nil || res.Summary != "echoed" || res.Data["msg"] != "hi" {
		t.Fatalf("output %q %v", out, err)
	}

	out.Reset()
	if code := Run(ctx, []string{"actions"}, withToken(e, "tk")); code != 0 || !strings.Contains(out.String(), "t.echo") || !strings.Contains(out.String(), "echo it") {
		t.Fatalf("actions: %d %q", code, out)
	}
	out.Reset()
	if code := Run(ctx, []string{"actions", "--json"}, withToken(e, "tk")); code != 0 || !strings.Contains(out.String(), `"tool": "t_echo"`) {
		t.Fatalf("actions json: %d %q", code, out)
	}

	// stdin arguments, bad usage, no token, bad token
	e2, out2, _ := env(t, `{"msg":"stdin"}`)
	e2.Socket = e.Socket
	if code := Run(ctx, []string{"call", "t.echo", "--json", "-", "--token", "tk"}, e2); code != 0 || !strings.Contains(out2.String(), "stdin") {
		t.Fatalf("stdin: %d %q", code, out2)
	}
	for name, args := range map[string][]string{
		"no action":  {"call", "--token", "tk"},
		"bad json":   {"call", "t.echo", "--json", "{", "--token", "tk"},
		"no token":   {"call", "t.echo"},
		"no tokens":  {"tokens"},
		"bad tokens": {"tokens", "frob"},
	} {
		if code := Run(ctx, args, e); code != 2 {
			t.Errorf("%s: exit %d", name, code)
		}
	}
	if code := Run(ctx, []string{"call", "t.echo", "--token", "wrong"}, e); code != 1 || !strings.Contains(errb.String(), "unauthorized") {
		t.Errorf("bad token: %d %q", code, errb)
	}
	if code := Run(ctx, []string{"call", "t.nope", "--token", "tk"}, e); code != 1 {
		t.Errorf("unknown action: %d", code)
	}
}

func withToken(e Env, tok string) Env {
	e.Getenv = func(k string) string {
		if k == "SERVERMASTER_TOKEN" {
			return tok
		}
		return ""
	}
	return e
}

func TestNotRunning(t *testing.T) {
	e, _, errb := env(t, "")
	if code := Run(context.Background(), []string{"call", "t.echo", "--token", "tk"}, e); code != 1 || !strings.Contains(errb.String(), "not running") {
		t.Fatalf("%d %q", code, errb)
	}
}

func TestTokensCommands(t *testing.T) {
	e, out, errb := env(t, "")
	ctx := context.Background()
	if code := Run(ctx, []string{"tokens", "create", "claude", "--write", "--servers", "web-1, db-1", "--actions", "server.*"}, e); code != 0 {
		t.Fatalf("create: %d %s", code, errb)
	}
	s := out.String()
	i := strings.Index(s, "vpsm_")
	if i < 0 || !strings.Contains(s, `"mcpServers"`) || !strings.Contains(s, `"/usr/bin/servermaster"`) {
		t.Fatalf("create output %q", s)
	}
	out.Reset()
	if code := Run(ctx, []string{"tokens", "list"}, e); code != 0 || !strings.Contains(out.String(), "claude") || !strings.Contains(out.String(), "web-1,db-1") || strings.Contains(out.String(), "vpsm_") {
		t.Fatalf("list: %d %q", code, out)
	}
	if code := Run(ctx, []string{"tokens", "create", "claude"}, e); code != 1 {
		t.Errorf("duplicate: %d", code)
	}
	out.Reset()
	if code := Run(ctx, []string{"tokens", "revoke", "claude"}, e); code != 0 {
		t.Fatalf("revoke: %d %s", code, errb)
	}
	out.Reset()
	Run(ctx, []string{"tokens", "list", "--json"}, e)
	if strings.TrimSpace(out.String()) != "null" && !strings.Contains(out.String(), "[]") {
		t.Errorf("list after revoke: %q", out)
	}
	if code := Run(ctx, []string{"tokens", "revoke", "claude"}, e); code != 1 {
		t.Errorf("revoke twice: %d", code)
	}
	e.DBPath = filepath.Join(filepath.Dir(e.DBPath), "none.db")
	if code := Run(ctx, []string{"tokens", "list"}, e); code != 1 {
		t.Errorf("list without database: %d", code)
	}
}

func TestMCPSnippet(t *testing.T) {
	var m map[string]map[string]map[string]any
	if err := json.Unmarshal([]byte(MCPSnippet("/x/servermaster", "vpsm_abc")), &m); err != nil {
		t.Fatal(err)
	}
	v := m["mcpServers"]["servermaster"]
	if v["command"] != "/x/servermaster" || v["args"].([]any)[0] != "mcp" || v["env"].(map[string]any)["SERVERMASTER_TOKEN"] != "vpsm_abc" {
		t.Fatalf("%v", v)
	}
}

// `servermaster docs` prints the built-in specification without a token or a running app.
func TestDocsCommand(t *testing.T) {
	var out, errb bytes.Buffer
	e := Env{Stdout: &out, Stderr: &errb, Getenv: func(string) string { return "" }, Exe: "/opt/servermaster/servermaster"}
	if code := Run(context.Background(), []string{"docs"}, e); code != 0 || !strings.Contains(out.String(), "__VPSM_RESULT__") {
		t.Fatalf("docs: code %d, %q %q", code, out.String()[:min(80, out.Len())], errb.String())
	}
	out.Reset()
	if code := Run(context.Background(), []string{"docs", "path"}, e); code != 0 || strings.TrimSpace(out.String()) != "/opt/servermaster/docs" {
		t.Fatalf("docs path: %d %q", code, out.String())
	}
	out.Reset()
	if code := Run(context.Background(), []string{"docs", "examples"}, e); code != 0 || !strings.Contains(out.String(), "disk-usage.yaml") {
		t.Fatalf("docs examples: %d %q", code, out.String())
	}
}

// The token variable of the old name keeps working; the new one wins.
func TestLegacyTokenEnv(t *testing.T) {
	e, out, errb := env(t, "")
	serve(t, e.Socket)
	for name, vars := range map[string]map[string]string{
		"new":    {"SERVERMASTER_TOKEN": "tk"},
		"legacy": {"VPSMASTER_TOKEN": "tk"},
		"both":   {"SERVERMASTER_TOKEN": "tk", "VPSMASTER_TOKEN": "stale"},
	} {
		e.Getenv = func(k string) string { return vars[k] }
		out.Reset()
		errb.Reset()
		if code := Run(context.Background(), []string{"actions"}, e); code != 0 {
			t.Errorf("%s: %d %s", name, code, errb)
		}
	}
}
