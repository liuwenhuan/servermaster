package gui

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// pxgFake is a stand-in proxy service.
type pxgFake struct {
	mu      sync.Mutex
	mode    string
	sys     pxgSystem
	list    []pxgProxy
	def     string
	pw      map[string]string
	srvProx map[string]string // server id -> proxy id
	n       int
	tested  []string
	testErr string
}

func newPxgFake() *pxgFake {
	return &pxgFake{mode: pxgModeSystem, pw: map[string]string{}, srvProx: map[string]string{}}
}

func (f *pxgFake) Mode() string { return f.mode }
func (f *pxgFake) SetMode(m string) error {
	if m == pxgModeCustom && f.def == "" {
		if len(f.list) == 0 {
			return errPxgNeedProxy()
		}
		f.def = f.list[0].ID
	}
	f.mode = m
	return nil
}
func (f *pxgFake) System() pxgSystem { return f.sys }
func (f *pxgFake) List() []pxgProxy {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]pxgProxy(nil), f.list...)
}
func (f *pxgFake) Default() string { return f.def }
func (f *pxgFake) SetDefault(id string) error {
	f.def = id
	if id != "" {
		f.mode = pxgModeCustom
	} else if f.mode == pxgModeCustom {
		f.mode = pxgModeSystem
	}
	return nil
}
func (f *pxgFake) Save(p pxgProxy, password string, clear bool) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if p.ID == "" {
		f.n++
		p.ID = fmt.Sprintf("px%d", f.n)
		p.HasPassword = password != ""
		f.pw[p.ID] = password
		f.list = append(f.list, p)
		return p.ID, nil
	}
	for i, o := range f.list {
		if o.ID == p.ID {
			switch {
			case clear:
				f.pw[p.ID] = ""
			case password != "":
				f.pw[p.ID] = password
			}
			p.HasPassword = f.pw[p.ID] != ""
			f.list[i] = p
		}
	}
	return p.ID, nil
}
func (f *pxgFake) Delete(id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, o := range f.list {
		if o.ID == id {
			f.list = append(f.list[:i], f.list[i+1:]...)
		}
	}
	if f.def == id {
		f.def = ""
	}
	return nil
}
func (f *pxgFake) ServersUsing(id string) []string {
	var out []string
	for s, p := range f.srvProx {
		if p == id {
			out = append(out, s)
		}
	}
	return out
}
func (f *pxgFake) Test(_ context.Context, id string) pxgTestResult {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tested = append(f.tested, id)
	if f.testErr != "" {
		return pxgTestResult{Err: f.testErr}
	}
	return pxgTestResult{OK: true, Elapsed: 87 * time.Millisecond}
}
func (f *pxgFake) TestSSH(_ context.Context, id, serverID string) pxgTestResult {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tested = append(f.tested, id+"@"+serverID)
	return pxgTestResult{OK: true, Elapsed: 120 * time.Millisecond}
}
