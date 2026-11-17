package ipc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/vpsmaster/app-mygo/internal/actions"
)

const maxLine = 8 << 20

// Server serves the control socket.
type Server struct {
	b    Backend
	mu   sync.Mutex
	ln   net.Listener
	path string
	conn map[net.Conn]struct{}
	wg   sync.WaitGroup
}

// NewServer makes a server on a backend; call Listen to start it.
func NewServer(b Backend) *Server { return &Server{b: b, conn: map[net.Conn]struct{}{}} }

// Listen creates the socket at path (directory 0700, socket 0600) and serves in the background. A socket file left
// by a dead process is replaced; one that still answers is an error.
func (s *Server) Listen(path string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ln != nil {
		return errors.New("ipc: already listening")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if _, err := os.Lstat(path); err == nil {
		if c, err := net.DialTimeout("unix", path, time.Second); err == nil {
			c.Close()
			return fmt.Errorf("ipc: %s is in use by another ServerMaster", path)
		}
		if err := os.Remove(path); err != nil {
			return err
		}
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	_ = os.Chmod(path, 0o600)
	s.ln, s.path = ln, path
	s.wg.Add(1)
	go s.accept(ln)
	return nil
}

// Path is the socket path while listening.
func (s *Server) Path() string { s.mu.Lock(); defer s.mu.Unlock(); return s.path }

// Close stops listening, drops the connections and removes the socket.
func (s *Server) Close() {
	s.mu.Lock()
	ln, path := s.ln, s.path
	s.ln, s.path = nil, ""
	for c := range s.conn {
		c.Close()
	}
	s.mu.Unlock()
	if ln != nil {
		ln.Close()
		_ = os.Remove(path)
	}
	s.wg.Wait()
}

func (s *Server) accept(ln net.Listener) {
	defer s.wg.Done()
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		s.mu.Lock()
		s.conn[c] = struct{}{}
		s.mu.Unlock()
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.serve(c)
			s.mu.Lock()
			delete(s.conn, c)
			s.mu.Unlock()
		}()
	}
}

// serve reads requests on a goroutine of its own, so that a closed connection cancels the call in progress.
func (s *Server) serve(c net.Conn) {
	defer c.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	reqs := make(chan Request)
	go func() {
		defer cancel()
		defer close(reqs)
		sc := bufio.NewScanner(c)
		sc.Buffer(make([]byte, 64<<10), maxLine)
		for sc.Scan() {
			var r Request
			if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
				r = Request{Op: "?bad"}
			}
			select {
			case reqs <- r:
			case <-ctx.Done():
				return
			}
		}
	}()
	enc := json.NewEncoder(c)
	for r := range reqs {
		if ctx.Err() != nil {
			return
		}
		if err := enc.Encode(s.handle(ctx, r)); err != nil {
			return
		}
	}
}

func (s *Server) handle(ctx context.Context, r Request) (resp Response) {
	defer func() {
		if p := recover(); p != nil {
			resp = errResp("internal", "internal error: %v", p)
		}
	}()
	caller, err := s.b.Caller(r.Token)
	if err != nil {
		return errResp("unauthorized", "%v", err)
	}
	reg := s.b.Registry()
	if r.Channel == "cli" {
		caller.Source = "cli"
	} else if caller.Source == "" || caller.Source == "cli" {
		caller.Source = "mcp"
	}
	switch r.Op {
	case "list":
		return okResp(listInfos(reg, caller.Source))
	case "describe":
		d, ok := reg.Describe(r.Action)
		if a, known := reg.Get(r.Action); ok && known && !reg.Visible(caller.Source, a) {
			ok = false
		}
		if !ok {
			return errResp("unknown_action", "unknown action %s", r.Action)
		}
		return okResp(d)
	case "call":
		args, err := s.secrets(ctx, reg, r)
		if err != nil {
			return errResp(actions.Code(err), "%v", err)
		}
		res, err := reg.Call(ctx, caller, r.Action, args)
		if err != nil {
			return errResp(actions.Code(err), "%v", err)
		}
		return okResp(Result{Summary: res.Summary, Data: toJSON(res.Data)})
	}
	return errResp("bad_request", "unknown op %q", r.Op)
}

// secrets applies the rule for Secret parameters of external callers: unless the user allowed passing them, a
// given value is dropped and the user types it in a dialog of the app (a missing required one too).
func (s *Server) secrets(ctx context.Context, reg *actions.Registry, r Request) (json.RawMessage, error) {
	sp, ok := s.b.(SecretPolicy)
	a, known := reg.Get(r.Action)
	if !ok || !known || sp.AllowSecrets() {
		return r.Args, nil
	}
	var args map[string]any
	if len(r.Args) > 0 && string(r.Args) != "null" {
		if err := json.Unmarshal(r.Args, &args); err != nil {
			return r.Args, nil // the registry reports the bad arguments
		}
	}
	if args == nil {
		args = map[string]any{}
	}
	changed := false
	for _, p := range a.Params {
		if p.Type != actions.Secret {
			continue
		}
		_, given := args[p.Name]
		if !given && !p.Required {
			continue
		}
		delete(args, p.Name)
		v, err := sp.AskSecret(ctx, fmt.Sprintf("%s: %s", a.Name(), p.Name))
		if err != nil {
			return nil, &actions.Error{Code: "denied", Err: fmt.Errorf("%w: no secret given", actions.ErrDenied)}
		}
		args[p.Name], changed = v, true
	}
	if !changed && len(args) == 0 {
		return r.Args, nil
	}
	return json.Marshal(args)
}

func listInfos(reg *actions.Registry, source string) []ActionInfo {
	tools := reg.MCPTools()
	byName := map[string]actions.ToolDef{}
	for _, t := range tools {
		byName[t.Name] = t
	}
	list := reg.ListFor(source)
	out := make([]ActionInfo, 0, len(list))
	for _, a := range list {
		t := byName[a.Domain+"_"+a.Op]
		out = append(out, ActionInfo{Name: a.Name(), Domain: a.Domain, Op: a.Op, Summary: a.Summary, Risk: a.Risk.String(),
			Tool: t.Name, Description: t.Description, Schema: t.Schema})
	}
	return out
}

func toJSON(v any) json.RawMessage {
	if v == nil {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return b
}

func okResp(v any) Response {
	b, err := json.Marshal(v)
	if err != nil {
		return errResp("internal", "%v", err)
	}
	return Response{OK: true, Result: b}
}
