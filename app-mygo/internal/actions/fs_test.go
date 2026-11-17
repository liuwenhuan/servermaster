package actions

// The fs actions end to end against SSH servers that run in this test process: golang.org/x/crypto/ssh serves exec
// requests with the local sh and the sftp subsystem with pkg/sftp, so the real core.Core, connection pool, transfer
// scripts, SFTP upload and SHA-256 checks all run. Each "server" works in its own temporary folder; nothing outside
// t.TempDir() is touched.

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"github.com/vpsmaster/app-mygo/internal/core"
	"github.com/vpsmaster/app-mygo/internal/files"
	"github.com/vpsmaster/app-mygo/internal/risk"
	"github.com/vpsmaster/app-mygo/internal/store"
	"github.com/vpsmaster/app-mygo/internal/transfer"
)

// fssServer is an SSH server on 127.0.0.1 whose commands run in the local sh with HOME set to home.
type fssServer struct {
	addr  string
	home  string
	execs atomic.Int32
	slow  atomic.Bool // stdout of commands is passed on slowly (to cancel transfers in the middle)

	mu      sync.Mutex
	keys    []ssh.PublicKey // accepted for public key logins
	env     []string        // added to the environment of commands (PATH with stand-in programs)
	noAgent bool            // refuse agent forwarding, as sshd with AllowAgentForwarding no
	// agent forwarding: what the server saw through each forwarded agent (the keys listed when it was asked for), and
	// the connection that forwarded it last
	agentLists [][]string
	agentConn  *ssh.ServerConn
	cmds       []string
}

func (s *fssServer) accept(k ssh.PublicKey) {
	s.mu.Lock()
	s.keys = append(s.keys, k)
	s.mu.Unlock()
}

func fssStart(t *testing.T) *fssServer {
	t.Helper()
	s := &fssServer{home: t.TempDir()}
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	signer, _ := ssh.NewSignerFromKey(priv)
	cfg := &ssh.ServerConfig{PasswordCallback: func(_ ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error) {
		if string(pw) != "pw" {
			return nil, errors.New("bad password")
		}
		return nil, nil
	}, PublicKeyCallback: func(_ ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		for _, a := range s.keys {
			if bytes.Equal(a.Marshal(), k.Marshal()) {
				return nil, nil
			}
		}
		return nil, errors.New("unknown key")
	}}
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	s.addr = ln.Addr().String()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go s.conn(c, cfg)
		}
	}()
	return s
}

func (s *fssServer) conn(c net.Conn, cfg *ssh.ServerConfig) {
	sc, chans, reqs, err := ssh.NewServerConn(c, cfg)
	if err != nil {
		c.Close()
		return
	}
	defer sc.Close()
	go ssh.DiscardRequests(reqs)
	for nc := range chans {
		if nc.ChannelType() != "session" {
			nc.Reject(ssh.UnknownChannelType, "no")
			continue
		}
		ch, creqs, err := nc.Accept()
		if err != nil {
			continue
		}
		go s.session(sc, ch, creqs)
	}
}

// forwardAgent serves the client's forwarded agent on a unix socket for the commands of one session, as sshd does,
// and lists its keys once through it.
func (s *fssServer) forwardAgent(sc *ssh.ServerConn) (string, error) {
	dir, err := os.MkdirTemp("", "fssag")
	if err != nil {
		return "", err
	}
	sock := filepath.Join(dir, "agent")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		return "", err
	}
	go func() { sc.Wait(); ln.Close(); os.RemoveAll(dir) }()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				ch, reqs, err := sc.OpenChannel("auth-agent@openssh.com", nil)
				if err != nil {
					return
				}
				go ssh.DiscardRequests(reqs)
				go func() { io.Copy(ch, c); ch.CloseWrite() }()
				io.Copy(c, ch)
				ch.Close()
			}()
		}
	}()
	var names []string
	if ch, reqs, err := sc.OpenChannel("auth-agent@openssh.com", nil); err == nil {
		go ssh.DiscardRequests(reqs)
		keys, _ := agent.NewClient(ch).List()
		for _, k := range keys {
			names = append(names, k.Format+" "+ssh.FingerprintSHA256(k))
		}
		ch.Close()
	}
	s.mu.Lock()
	s.agentLists = append(s.agentLists, names)
	s.agentConn = sc
	s.mu.Unlock()
	return sock, nil
}

func (s *fssServer) session(sc *ssh.ServerConn, ch ssh.Channel, reqs <-chan *ssh.Request) {
	var env []string
	for r := range reqs {
		switch r.Type {
		case "auth-agent-req@openssh.com":
			s.mu.Lock()
			refuse := s.noAgent
			s.mu.Unlock()
			if refuse {
				r.Reply(false, nil)
				continue
			}
			sock, err := s.forwardAgent(sc)
			r.Reply(err == nil, nil)
			if err == nil {
				env = append(env, "SSH_AUTH_SOCK="+sock)
			}
		case "exec":
			r.Reply(true, nil)
			var p struct{ Cmd string }
			ssh.Unmarshal(r.Payload, &p)
			go s.exec(ch, p.Cmd, env)
		case "subsystem":
			var p struct{ Name string }
			ssh.Unmarshal(r.Payload, &p)
			if p.Name != "sftp" {
				r.Reply(false, nil)
				continue
			}
			r.Reply(true, nil)
			go func() {
				srv, err := sftp.NewServer(ch, sftp.WithServerWorkingDirectory(s.home))
				if err == nil {
					srv.Serve()
				}
				ch.SendRequest("exit-status", false, ssh.Marshal(struct{ C uint32 }{0})) // as sshd's sftp-server
				ch.Close()
			}()
		default:
			if r.WantReply {
				r.Reply(r.Type == "env" || r.Type == "pty-req", nil)
			}
		}
	}
}

type fssSlow struct{ w io.Writer }

func (f fssSlow) Write(p []byte) (int, error) {
	time.Sleep(15 * time.Millisecond)
	return f.w.Write(p)
}

func (s *fssServer) exec(ch ssh.Channel, cmd string, env []string) {
	s.execs.Add(1)
	s.mu.Lock()
	s.cmds = append(s.cmds, cmd)
	extra := append([]string(nil), s.env...)
	s.mu.Unlock()
	c := exec.Command("sh", "-c", cmd)
	c.Dir = s.home
	fssLeader(c)
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "SSH_AUTH_SOCK=") { // never the developer's own agent
			c.Env = append(c.Env, kv)
		}
	}
	c.Env = append(append(append(c.Env, "HOME="+s.home), env...), extra...)
	// as sshd: the command's end does not wait for the client to close its stdin (rsync --server exits first)
	if in, err := c.StdinPipe(); err == nil {
		go func() { io.Copy(in, ch); in.Close() }()
	}
	var out io.Writer = ch
	if s.slow.Load() {
		out = fssSlow{ch}
	}
	c.Stdout = out
	c.Stderr = ch.Stderr()
	code := 0
	if err := c.Run(); err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitCode()
		} else {
			code = 127
		}
	}
	ch.SendRequest("exit-status", false, ssh.Marshal(struct{ C uint32 }{uint32(code)}))
	ch.Close()
}

// fssEnv is an Env whose two servers "a" and "b" are fake SSH servers, connected with a password.
func fssEnv(t *testing.T) (*Env, *Registry, map[string]*fssServer) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	sec := &core.MemSecrets{}
	c := core.New(core.Options{Store: st, Secrets: sec, Background: time.Hour})
	t.Cleanup(c.Close)
	ctx := context.Background()
	servers := map[string]*fssServer{}
	user := os.Getenv("USER")
	if user == "" {
		user = "tester"
	}
	for i, id := range []string{"a", "b"} {
		s := fssStart(t)
		servers[id] = s
		h, p, _ := net.SplitHostPort(s.addr)
		port, _ := strconv.Atoi(p)
		sv := store.Server{ID: id, Alias: id, Host: h, Port: port, Username: user, AuthType: "password", Sort: i}
		res, err := c.Probe(ctx, sv, core.Credentials{Password: "pw"})
		if err != nil {
			t.Fatal(err)
		}
		sv.HostKeyFP = res.Fingerprint
		if _, err := c.SaveServer(ctx, sv, core.Credentials{Password: "pw"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	fsHomes.Range(func(k, _ any) bool { fsHomes.Delete(k); return true })
	env := &Env{Core: c, Host: &fakeHost{}}
	return env, Default(env), servers
}

// fssCaller is the window's caller: it records the approvals it was asked for and answers them with answer.
type fssCaller struct {
	mu     sync.Mutex
	asked  []Request
	answer error
	prog   []Progress
}

func (f *fssCaller) caller(source string) Caller {
	return Caller{Source: source, Approve: func(_ context.Context, r Request) error {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.asked = append(f.asked, r)
		return f.answer
	}, Progress: func(p Progress) {
		f.mu.Lock()
		f.prog = append(f.prog, p)
		f.mu.Unlock()
	}}
}

func fssCall(t *testing.T, reg *Registry, c Caller, name string, args map[string]any) (map[string]any, error) {
	t.Helper()
	raw, _ := json.Marshal(args)
	res, err := reg.Call(context.Background(), c, name, raw)
	m := map[string]any{}
	if res.Data != nil {
		b, _ := json.Marshal(res.Data)
		json.Unmarshal(b, &m)
	}
	return m, err
}

func fssWrite(t *testing.T, p, content string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func fssRead(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func fssNoParts(t *testing.T, dirs ...string) {
	t.Helper()
	for _, d := range dirs {
		filepath.WalkDir(d, func(p string, de os.DirEntry, err error) error {
			if err == nil && strings.Contains(de.Name(), ".vpsm-part") {
				t.Errorf("left behind: %s", p)
			}
			return nil
		})
	}
}

func TestFsListMkdirRenameDelete(t *testing.T) {
	_, reg, srv := fssEnv(t)
	a := srv["a"]
	fssWrite(t, filepath.Join(a.home, "www", "index.html"), "<h1>hi</h1>")
	fssWrite(t, filepath.Join(a.home, ".profile"), "x")
	os.Symlink("www", filepath.Join(a.home, "site"))
	fc := &fssCaller{}
	gui := fc.caller("gui")

	m, err := fssCall(t, reg, gui, "fs.list", map[string]any{"server": "a"})
	if err != nil {
		t.Fatal(err)
	}
	if m["path"] != a.home || m["home"] != a.home {
		t.Fatalf("home listing %v", m)
	}
	names := map[string]map[string]any{}
	for _, e := range m["entries"].([]any) {
		en := e.(map[string]any)
		names[en["name"].(string)] = en
	}
	if names["site"]["kind"] != "link" || names["site"]["target"] != "www" || names["site"]["link_dir"] != true {
		t.Errorf("link %v", names["site"])
	}
	if _, ok := names[".profile"]; ok || m["hidden_not_shown"] != float64(1) {
		t.Errorf("hidden shown without asking: %v", m)
	}
	if len(fc.asked) != 0 {
		t.Error("a listing asked for approval")
	}
	m, _ = fssCall(t, reg, gui, "fs.list", map[string]any{"server": "a", "path": a.home, "hidden": true})
	if len(m["entries"].([]any)) != 3 {
		t.Errorf("with hidden: %v", m["entries"])
	}
	if _, err := fssCall(t, reg, gui, "fs.list", map[string]any{"server": "a", "path": filepath.Join(a.home, "nope")}); Code(err) != "not_found" {
		t.Errorf("missing folder: %v (%s)", err, Code(err))
	}

	// mkdir: medium, the click approves it without a question in the window (the caller is asked, says yes)
	nd := filepath.Join(a.home, "new folder")
	if _, err := fssCall(t, reg, gui, "fs.mkdir", map[string]any{"server": "a", "path": nd}); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(nd); err != nil || !fi.IsDir() {
		t.Fatal("folder not made")
	}
	if fc.asked[len(fc.asked)-1].Level != risk.Medium {
		t.Errorf("mkdir level %v", fc.asked[len(fc.asked)-1].Level)
	}
	if _, err := fssCall(t, reg, gui, "fs.mkdir", map[string]any{"server": "a", "path": nd}); Code(err) != "exists" {
		t.Errorf("mkdir again: %v", err)
	}

	// rename: onto an existing name is refused, a plain name is required
	if _, err := fssCall(t, reg, gui, "fs.rename", map[string]any{"server": "a", "path": nd, "new_name": "www"}); Code(err) != "exists" {
		t.Errorf("rename onto existing: %v", err)
	}
	if _, err := fssCall(t, reg, gui, "fs.rename", map[string]any{"server": "a", "path": nd, "new_name": "../x"}); Code(err) != "bad_args" {
		t.Errorf("rename to a path: %v", err)
	}
	if _, err := fssCall(t, reg, gui, "fs.rename", map[string]any{"server": "a", "path": nd, "new_name": "renamed"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(a.home, "renamed")); err != nil {
		t.Error("not renamed")
	}

	// delete: always high and asked; a denial changes nothing; the link goes, its target stays
	fc.answer = ErrDenied
	if _, err := fssCall(t, reg, gui, "fs.delete", map[string]any{"server": "a", "paths": []string{filepath.Join(a.home, "renamed")}}); Code(err) != "denied" {
		t.Errorf("denied delete: %v", err)
	}
	if _, err := os.Stat(filepath.Join(a.home, "renamed")); err != nil {
		t.Error("deleted although denied")
	}
	last := fc.asked[len(fc.asked)-1]
	if last.Level != risk.High || last.Preview == nil || !strings.Contains(last.Describe, "renamed") {
		t.Errorf("delete approval %+v", last)
	}
	fc.answer = nil
	m, err = fssCall(t, reg, gui, "fs.delete", map[string]any{"server": "a", "paths": []string{filepath.Join(a.home, "renamed"), filepath.Join(a.home, "site"), filepath.Join(a.home, "gone")}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(a.home, "site")); !os.IsNotExist(err) {
		t.Error("link not deleted")
	}
	if fssRead(t, filepath.Join(a.home, "www", "index.html")) != "<h1>hi</h1>" {
		t.Error("the link's target was deleted")
	}
	if rs := m["results"].([]any); len(rs) != 3 || rs[2].(map[string]any)["status"] != "missing" {
		t.Errorf("results %v", rs)
	}

	// never: the home folder itself, the root, a top-level system folder; whoever asks
	for _, p := range []string{a.home, "/", "/etc", a.home + "/"} {
		if _, err := fssCall(t, reg, gui, "fs.delete", map[string]any{"server": "a", "paths": []string{p}}); Code(err) != "not_permitted" {
			t.Errorf("delete %s: %v", p, err)
		}
	}
	if _, err := fssCall(t, reg, gui, "fs.rename", map[string]any{"server": "a", "path": "/usr", "new_name": "usr2"}); Code(err) != "not_permitted" {
		t.Errorf("rename /usr: %v", err)
	}
}

func TestFsUploadDownloadCopy(t *testing.T) {
	_, reg, srv := fssEnv(t)
	a, b := srv["a"], srv["b"]
	fc := &fssCaller{}
	gui := fc.caller("gui")
	local := t.TempDir()
	big := bytes.Repeat([]byte("0123456789abcdef"), 1<<16) // 1 MiB
	fssWrite(t, filepath.Join(local, "big.bin"), string(big))
	fssWrite(t, filepath.Join(local, "site", "index.html"), "home")
	fssWrite(t, filepath.Join(local, "site", "css", "a.css"), "body{}")
	fssWrite(t, filepath.Join(local, "site", "node_modules", "m.js"), "kept: no excludes in the file window")
	os.MkdirAll(filepath.Join(a.home, "in"), 0o755)

	// upload a file: SHA-256 of the server's copy is what was sent
	m, err := fssCall(t, reg, gui, "fs.upload", map[string]any{"server": "a", "local": filepath.Join(local, "big.bin"), "remote_dir": filepath.Join(a.home, "in")})
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(big)
	if m["sha256"] != hex.EncodeToString(sum[:]) || fssRead(t, filepath.Join(a.home, "in", "big.bin")) != string(big) {
		t.Fatalf("upload %v", m)
	}
	var done bool
	for _, p := range fc.prog {
		done = done || p.State == "done" && p.Done == int64(len(big)) && p.Op == "upload"
	}
	if !done {
		t.Errorf("no finished progress: %+v", fc.prog)
	}
	// again: exists unless overwrite; overwrite is high risk
	if _, err := fssCall(t, reg, gui, "fs.upload", map[string]any{"server": "a", "local": filepath.Join(local, "big.bin"), "remote_dir": filepath.Join(a.home, "in")}); Code(err) != "exists" {
		t.Errorf("upload onto existing: %v (%s)", err, Code(err))
	}
	fssWrite(t, filepath.Join(local, "big.bin"), "small now")
	if _, err := fssCall(t, reg, gui, "fs.upload", map[string]any{"server": "a", "local": filepath.Join(local, "big.bin"), "remote_dir": filepath.Join(a.home, "in"), "overwrite": true}); err != nil {
		t.Fatal(err)
	}
	if fssRead(t, filepath.Join(a.home, "in", "big.bin")) != "small now" || fc.asked[len(fc.asked)-1].Level != risk.High {
		t.Error("overwrite")
	}
	// rename on the way
	if _, err := fssCall(t, reg, gui, "fs.upload", map[string]any{"server": "a", "local": filepath.Join(local, "big.bin"), "remote_dir": filepath.Join(a.home, "in"), "name": "big (1).bin"}); err != nil {
		t.Fatal(err)
	}
	// a folder, nothing excluded
	if _, err := fssCall(t, reg, gui, "fs.upload", map[string]any{"server": "a", "local": filepath.Join(local, "site"), "remote_dir": filepath.Join(a.home, "in")}); err != nil {
		t.Fatal(err)
	}
	if fssRead(t, filepath.Join(a.home, "in", "site", "css", "a.css")) != "body{}" || fssRead(t, filepath.Join(a.home, "in", "site", "node_modules", "m.js")) == "" {
		t.Error("folder upload")
	}

	// download a file and a folder
	out := t.TempDir()
	if _, err := fssCall(t, reg, gui, "fs.download", map[string]any{"server": "a", "remote_path": filepath.Join(a.home, "in", "big (1).bin"), "save_to": filepath.Join(out, "x.bin")}); err != nil {
		t.Fatal(err)
	}
	if fssRead(t, filepath.Join(out, "x.bin")) != "small now" {
		t.Error("download")
	}
	if _, err := fssCall(t, reg, gui, "fs.download", map[string]any{"server": "a", "remote_path": filepath.Join(a.home, "in", "big (1).bin"), "save_to": filepath.Join(out, "x.bin")}); Code(err) != "exists" {
		t.Errorf("download onto existing: %v", err)
	}
	if _, err := fssCall(t, reg, gui, "fs.download", map[string]any{"server": "a", "remote_path": filepath.Join(a.home, "in", "site"), "save_to": filepath.Join(out, "site")}); err != nil {
		t.Fatal(err)
	}
	if fssRead(t, filepath.Join(out, "site", "index.html")) != "home" {
		t.Error("folder download")
	}

	// copy between the two servers, a file and a folder, streamed through this machine
	os.MkdirAll(filepath.Join(b.home, "dst"), 0o755)
	if _, err := fssCall(t, reg, gui, "fs.copy", map[string]any{"server": "a", "path": filepath.Join(a.home, "in", "big.bin"), "to_server": "b", "to_dir": filepath.Join(b.home, "dst")}); err != nil {
		t.Fatal(err)
	}
	if _, err := fssCall(t, reg, gui, "fs.copy", map[string]any{"server": "a", "path": filepath.Join(a.home, "in", "site"), "to_server": "b", "to_dir": filepath.Join(b.home, "dst")}); err != nil {
		t.Fatal(err)
	}
	if fssRead(t, filepath.Join(b.home, "dst", "big.bin")) != "small now" || fssRead(t, filepath.Join(b.home, "dst", "site", "css", "a.css")) != "body{}" {
		t.Error("copy")
	}
	if _, err := fssCall(t, reg, gui, "fs.copy", map[string]any{"server": "a", "path": filepath.Join(a.home, "in", "big.bin"), "to_server": "b", "to_dir": filepath.Join(b.home, "dst")}); Code(err) != "exists" {
		t.Errorf("copy onto existing: %v", err)
	}
	fssNoParts(t, a.home, b.home, out)
}

// Cancelling a transfer (through the Cancel of its progress events, as the queue's button does) stops it and leaves no
// temporary file on either side.
func TestFsCancelLeavesNothing(t *testing.T) {
	_, reg, srv := fssEnv(t)
	a := srv["a"]
	local := t.TempDir()
	fssWrite(t, filepath.Join(local, "big.bin"), strings.Repeat("z", 3<<20))
	fssWrite(t, filepath.Join(a.home, "src", "big.bin"), strings.Repeat("y", 3<<20))
	a.slow.Store(true)
	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{"fs.download", map[string]any{"server": "a", "remote_path": filepath.Join(a.home, "src", "big.bin"), "save_to": filepath.Join(local, "got.bin")}},
		{"fs.download", map[string]any{"server": "a", "remote_path": filepath.Join(a.home, "src"), "save_to": filepath.Join(local, "gotdir")}},
	} {
		var once sync.Once
		c := Caller{Source: "gui", Approve: func(context.Context, Request) error { return nil }, Progress: func(p Progress) {
			if p.Done > 0 && p.Cancel != nil {
				once.Do(p.Cancel)
			}
		}}
		raw, _ := json.Marshal(tc.args)
		_, err := reg.Call(context.Background(), c, tc.name, raw)
		if Code(err) != "cancelled" {
			t.Errorf("%s: %v (%s)", tc.name, err, Code(err))
		}
	}
	if _, err := os.Stat(filepath.Join(local, "got.bin")); !os.IsNotExist(err) {
		t.Error("a cancelled download left its file")
	}
	if _, err := os.Stat(filepath.Join(local, "gotdir")); !os.IsNotExist(err) {
		t.Error("a cancelled folder download left its folder")
	}
	fssNoParts(t, a.home, local)
}

// Key and credential files: the assistant and external programs are refused; the user's own click in the window is
// asked at High risk with the reason. authorized_keys is always asked.
func TestFsSensitiveFiles(t *testing.T) {
	env, reg, srv := fssEnv(t)
	a := srv["a"]
	fssWrite(t, filepath.Join(a.home, ".ssh", "id_ed25519"), "-----BEGIN OPENSSH PRIVATE KEY-----\nx\n-----END OPENSSH PRIVATE KEY-----\n")
	out := t.TempDir()
	args := map[string]any{"server": "a", "remote_path": filepath.Join(a.home, ".ssh", "id_ed25519"), "save_to": filepath.Join(out, "k")}
	fc := &fssCaller{}
	if _, err := fssCall(t, reg, fc.caller("mcp"), "fs.download", args); Code(err) != "not_permitted" {
		t.Errorf("mcp download of a key: %v", err)
	}
	if _, err := fssCall(t, reg, fc.caller("gui"), "fs.download", args); err != nil {
		t.Fatal(err)
	}
	r := fc.asked[len(fc.asked)-1]
	if r.Level != risk.High || r.Preview.PathRisk != "high" || !strings.Contains(strings.Join(r.Preview.Notes, " "), "私钥") {
		t.Errorf("gui approval %+v %v", r.Level, r.Preview.Notes)
	}
	// the assistant names attachments, never paths; a copy of a key between servers is refused too
	if _, err := fssCall(t, reg, fc.caller("assistant"), "fs.copy", map[string]any{"server": "a", "path": filepath.Join(a.home, ".ssh", "id_ed25519"), "to_server": "b", "to_dir": srv["b"].home}); Code(err) != "not_permitted" {
		t.Errorf("assistant copy of a key: %v", err)
	}
	// authorized_keys: high and always asked, even with an auto-approving caller
	auto := Caller{Source: "assistant", Auto: func(Request) bool { return true }, Approve: func(_ context.Context, r Request) error {
		fc.asked = append(fc.asked, r)
		return ErrDenied
	}}
	n := len(fc.asked)
	if _, err := fssCall(t, reg, auto, "fs.delete", map[string]any{"server": "a", "paths": []string{filepath.Join(a.home, ".ssh", "authorized_keys")}}); Code(err) != "denied" {
		t.Errorf("authorized_keys delete: %v", err)
	}
	if len(fc.asked) != n+1 || !fc.asked[n].Preview.AlwaysAsk {
		t.Error("authorized_keys was not asked")
	}
	_ = env
}

// A symbolic link that points elsewhere is rated by where it really ends, and a link changed after the approval stops
// the change.
func TestFsLinksRatedAndRechecked(t *testing.T) {
	_, reg, srv := fssEnv(t)
	a := srv["a"]
	os.MkdirAll(filepath.Join(a.home, "real"), 0o755)
	os.Symlink(filepath.Join(a.home, "real"), filepath.Join(a.home, "via"))
	os.Symlink("/etc", filepath.Join(a.home, "etc-link"))
	fc := &fssCaller{}
	gui := fc.caller("gui")
	// a folder made through a link to /etc: high risk, the real path shown
	fc.answer = ErrDenied
	fssCall(t, reg, gui, "fs.mkdir", map[string]any{"server": "a", "path": filepath.Join(a.home, "etc-link", "zzz-vpsm-test")})
	r := fc.asked[len(fc.asked)-1]
	if r.Level != risk.High || !strings.Contains(r.Preview.RemotePath, "/etc/zzz-vpsm-test") {
		t.Errorf("mkdir through a link to /etc: %v %q", r.Level, r.Preview.RemotePath)
	}
	// the link changes between the approval and the change
	fc.answer = nil
	c := Caller{Source: "gui", Approve: func(context.Context, Request) error {
		os.Remove(filepath.Join(a.home, "via"))
		os.MkdirAll(filepath.Join(a.home, "other"), 0o755)
		os.Symlink(filepath.Join(a.home, "other"), filepath.Join(a.home, "via"))
		return nil
	}}
	raw, _ := json.Marshal(map[string]any{"server": "a", "path": filepath.Join(a.home, "via", "made")})
	if _, err := reg.Call(context.Background(), c, "fs.mkdir", raw); Code(err) != "changed" {
		t.Errorf("changed link: %v", err)
	}
	if _, err := os.Stat(filepath.Join(a.home, "other", "made")); err == nil {
		t.Error("made through the changed link")
	}
}

// The windows-style paths of the arguments are checked before any server is reached.
func TestFsArgumentChecks(t *testing.T) {
	_, reg, srv := fssEnv(t)
	fc := &fssCaller{}
	gui := fc.caller("gui")
	// background work of the core right after the servers were added (system information) settles first
	before := srv["a"].execs.Load()
	for stable := 0; stable < 4; {
		time.Sleep(100 * time.Millisecond)
		if n := srv["a"].execs.Load(); n != before {
			before, stable = n, 0
		} else {
			stable++
		}
	}
	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{"fs.list", map[string]any{"server": "a", "path": "relative"}},
		{"fs.mkdir", map[string]any{"server": "a", "path": "x/y"}},
		{"fs.upload", map[string]any{"server": "a", "local": "rel.txt", "remote_dir": "/tmp"}},
		{"fs.delete", map[string]any{"server": "a", "paths": []string{}}},
		{"fs.list", map[string]any{"server": "nope"}},
	} {
		if _, err := fssCall(t, reg, gui, tc.name, tc.args); Code(err) != "bad_args" {
			t.Errorf("%s %v: %v", tc.name, tc.args, err)
		}
	}
	if srv["a"].execs.Load() != before {
		t.Error("a bad call reached the server")
	}
	// the assistant gives attachment ids, not paths
	if _, err := fssCall(t, reg, fc.caller("assistant"), "fs.upload", map[string]any{"server": "a", "local": "/etc/passwd", "remote_dir": "/tmp"}); Code(err) != "bad_args" {
		t.Errorf("assistant with a path: %v", err)
	}
	if _, err := fssCall(t, reg, fc.caller("assistant"), "fs.download", map[string]any{"server": "a", "remote_path": "/tmp/x", "save_to": "/tmp/y"}); Code(err) != "bad_args" {
		t.Errorf("assistant with a save path: %v", err)
	}
	_ = transfer.ErrExists
}

// The assistant uploads an attachment by its id: the approval is bound to the file's hash, the name is the
// attachment's, and a protected attachment (a key) is refused.
func TestFsUploadAttachmentByAssistant(t *testing.T) {
	_, reg, srv := fssEnv(t)
	a := srv["a"]
	dir := t.TempDir()
	fssWrite(t, filepath.Join(dir, "site.conf"), "server {}\n")
	fssWrite(t, filepath.Join(dir, "id_ed25519"), "-----BEGIN OPENSSH PRIVATE KEY-----\nx\n-----END OPENSSH PRIVATE KEY-----\n")
	set := files.NewSet(files.DefaultLimits())
	added, errs := set.Add(filepath.Join(dir, "site.conf"), filepath.Join(dir, "id_ed25519"))
	if len(errs) > 0 || len(added) != 2 {
		t.Fatalf("%v %v", added, errs)
	}
	fc := &fssCaller{}
	c := fc.caller("assistant")
	c.Files = factResolver{set}
	c.Redact = func(s string) string { return s }
	if _, err := fssCall(t, reg, c, "fs.upload", map[string]any{"server": "a", "local": added[0].ID, "remote_dir": a.home}); err != nil {
		t.Fatal(err)
	}
	if fssRead(t, filepath.Join(a.home, "site.conf")) != "server {}\n" {
		t.Error("not uploaded")
	}
	r := fc.asked[len(fc.asked)-1]
	if r.Preview == nil || len(r.Preview.Files) != 1 || r.Preview.Files[0].SHA256 == "" {
		t.Errorf("approval without the file's hash: %+v", r.Preview)
	}
	if _, err := fssCall(t, reg, c, "fs.upload", map[string]any{"server": "a", "local": added[1].ID, "remote_dir": a.home}); Code(err) != "not_permitted" {
		t.Errorf("key attachment: %v", err)
	}
}
