package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/risk"
)

type fakeBackend struct {
	reg      *actions.Registry
	approve  func(ctx context.Context, r actions.Request) error
	allowSec bool
	asked    atomic.Int32
	secret   string
	started  chan struct{}
	canceled chan struct{}
}

func (f *fakeBackend) Registry() *actions.Registry { return f.reg }
func (f *fakeBackend) Caller(token string) (actions.Caller, error) {
	if token != "good" {
		return actions.Caller{}, errors.New("bad token")
	}
	return actions.Caller{Source: "mcp", Token: "t", Approve: f.approve}, nil
}
func (f *fakeBackend) AllowSecrets() bool { return f.allowSec }
func (f *fakeBackend) AskSecret(context.Context, string) (string, error) {
	f.asked.Add(1)
	return f.secret, nil
}

func newBackend() *fakeBackend {
	f := &fakeBackend{started: make(chan struct{}, 8), canceled: make(chan struct{}, 8), secret: "typed"}
	f.approve = func(context.Context, actions.Request) error { return nil }
	f.reg = actions.New(&actions.Env{},
		actions.Action{Domain: "t", Op: "echo", Summary: "echo", Risk: risk.Low,
			Params: []actions.Param{{Name: "msg", Type: actions.String, Required: true}},
			Run: func(_ context.Context, _ *actions.Env, a actions.Args) (actions.Result, error) {
				return actions.Result{Summary: "ok", Data: map[string]string{"msg": a.Str("msg")}}, nil
			}},
		actions.Action{Domain: "t", Op: "write", Summary: "write", Risk: risk.Medium,
			Run: func(context.Context, *actions.Env, actions.Args) (actions.Result, error) {
				return actions.Result{Summary: "done"}, nil
			}},
		actions.Action{Domain: "t", Op: "login", Summary: "login", Risk: risk.Low,
			Params: []actions.Param{{Name: "password", Type: actions.Secret, Required: true}},
			Run: func(_ context.Context, _ *actions.Env, a actions.Args) (actions.Result, error) {
				return actions.Result{Data: map[string]string{"got": a.Str("password")}}, nil
			}},
		actions.Action{Domain: "t", Op: "slow", Summary: "slow", Risk: risk.Low,
			Run: func(ctx context.Context, _ *actions.Env, _ actions.Args) (actions.Result, error) {
				f.started <- struct{}{}
				<-ctx.Done()
				f.canceled <- struct{}{}
				return actions.Result{}, ctx.Err()
			}},
	)
	return f
}

func sockPath(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("short unix paths")
	}
	dir, err := os.MkdirTemp("", "ipc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return filepath.Join(dir, "sub", "c.sock")
}

func start(t *testing.T, b Backend) (*Server, string) {
	t.Helper()
	p := sockPath(t)
	s := NewServer(b)
	if err := s.Listen(p); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s, p
}

func TestListCallDescribe(t *testing.T) {
	_, p := start(t, newBackend())
	st, err := os.Stat(p)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("socket %v %v", st, err)
	}
	if d, _ := os.Stat(filepath.Dir(p)); d.Mode().Perm() != 0o700 {
		t.Errorf("dir mode %v", d.Mode())
	}
	c := NewClient(p, "good")
	ctx := context.Background()
	l, err := c.List(ctx)
	if err != nil || len(l) != 4 || l[0].Tool != "t_echo" || l[0].Name != "t.echo" || len(l[0].Schema) == 0 {
		t.Fatalf("list %+v %v", l, err)
	}
	res, err := c.Call(ctx, "t.echo", json.RawMessage(`{"msg":"hi"}`))
	if err != nil || res.Summary != "ok" || string(res.Data) != `{"msg":"hi"}` {
		t.Fatalf("call %+v %v", res, err)
	}
	if _, err := c.Call(ctx, "t.write", nil); err != nil {
		t.Fatalf("approved write: %v", err)
	}
	d, err := c.Describe(ctx, "t.echo")
	if err != nil || d["name"] != "t.echo" {
		t.Fatalf("describe %v %v", d, err)
	}
	if _, err := c.Describe(ctx, "t.nope"); CodeOf(err) != "unknown_action" {
		t.Errorf("describe unknown: %v", err)
	}
	if _, err := c.Call(ctx, "t.echo", json.RawMessage(`{}`)); CodeOf(err) != "bad_args" {
		t.Errorf("bad args: %v", err)
	}
	if _, err := c.Call(ctx, "t.nope", nil); CodeOf(err) != "unknown_action" {
		t.Errorf("unknown: %v", err)
	}
}

func TestDenied(t *testing.T) {
	b := newBackend()
	b.approve = func(context.Context, actions.Request) error { return actions.ErrDenied }
	_, p := start(t, b)
	_, err := NewClient(p, "good").Call(context.Background(), "t.write", nil)
	if CodeOf(err) != "denied" {
		t.Fatalf("got %v", err)
	}
}

func TestBadToken(t *testing.T) {
	_, p := start(t, newBackend())
	for _, tok := range []string{"", "evil"} {
		c := NewClient(p, tok)
		if _, err := c.List(context.Background()); CodeOf(err) != "unauthorized" {
			t.Errorf("token %q: %v", tok, err)
		}
		if _, err := c.Call(context.Background(), "t.echo", json.RawMessage(`{"msg":"x"}`)); CodeOf(err) != "unauthorized" {
			t.Errorf("token %q call: %v", tok, err)
		}
	}
}

func TestNotRunning(t *testing.T) {
	p := sockPath(t)
	if _, err := Dial(p); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("dial: %v", err)
	}
	if _, err := NewClient(p, "x").List(context.Background()); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("list: %v", err)
	}
}

func TestStaleSocketReplacedButLiveOneKept(t *testing.T) {
	p := sockPath(t)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	// a stale socket: bound, then abandoned without removing the file
	ln, err := net.Listen("unix", p)
	if err != nil {
		t.Fatal(err)
	}
	ln.(*net.UnixListener).SetUnlinkOnClose(false)
	ln.Close()
	if _, err := os.Lstat(p); err != nil {
		t.Fatal("stale socket file missing")
	}
	s := NewServer(newBackend())
	if err := s.Listen(p); err != nil {
		t.Fatalf("stale socket not replaced: %v", err)
	}
	defer s.Close()
	if _, err := Dial(p); err != nil {
		t.Fatal(err)
	}
	if err := NewServer(newBackend()).Listen(p); err == nil {
		t.Fatal("a live socket was taken over")
	}
	if _, err := Dial(p); err != nil {
		t.Fatalf("the live server was disturbed: %v", err)
	}
	s.Close()
	if _, err := os.Lstat(p); !os.IsNotExist(err) {
		t.Error("socket not removed on close")
	}
}

func TestConcurrentClients(t *testing.T) {
	_, p := start(t, newBackend())
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c := NewClient(p, "good")
			for j := 0; j < 5; j++ {
				res, err := c.Call(context.Background(), "t.echo", json.RawMessage(`{"msg":"m"}`))
				if err != nil || string(res.Data) != `{"msg":"m"}` {
					t.Errorf("call: %v %s", err, res.Data)
					return
				}
			}
		}()
	}
	wg.Wait()
}

func TestDisconnectCancelsTheCall(t *testing.T) {
	b := newBackend()
	_, p := start(t, b)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, err := NewClient(p, "good").Call(ctx, "t.slow", nil); done <- err }()
	select {
	case <-b.started:
	case <-time.After(3 * time.Second):
		t.Fatal("call did not start")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("client error %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("client did not return")
	}
	select {
	case <-b.canceled:
	case <-time.After(3 * time.Second):
		t.Fatal("the app's call was not cancelled")
	}
}

func TestSecretsAskedUnlessAllowed(t *testing.T) {
	b := newBackend()
	_, p := start(t, b)
	c := NewClient(p, "good")
	res, err := c.Call(context.Background(), "t.login", json.RawMessage(`{"password":"sneaky"}`))
	if err != nil || string(res.Data) != `{"got":"typed"}` || b.asked.Load() != 1 {
		t.Fatalf("not asked: %s %v asked=%d", res.Data, err, b.asked.Load())
	}
	if res, err = c.Call(context.Background(), "t.login", nil); err != nil || string(res.Data) != `{"got":"typed"}` {
		t.Fatalf("missing secret: %s %v", res.Data, err)
	}
	b.allowSec = true
	res, err = c.Call(context.Background(), "t.login", json.RawMessage(`{"password":"direct"}`))
	if err != nil || string(res.Data) != `{"got":"direct"}` || b.asked.Load() != 2 {
		t.Fatalf("allowed: %s %v asked=%d", res.Data, err, b.asked.Load())
	}
}

func TestGarbageLine(t *testing.T) {
	_, p := start(t, newBackend())
	conn, err := net.Dial("unix", p)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.Write([]byte("not json\n"))
	var buf [512]byte
	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, err := conn.Read(buf[:])
	if err != nil || n == 0 {
		t.Fatalf("no answer: %v", err)
	}
}
