package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/agent"
	"github.com/vpsmaster/app-mygo/internal/remote"
	"github.com/vpsmaster/app-mygo/internal/sshx"
	"github.com/vpsmaster/app-mygo/internal/store"
	"github.com/vpsmaster/app-mygo/internal/templates"
	"github.com/vpsmaster/app-mygo/internal/traffic"
)

// agentRig is a Core with a Linux and a Windows server whose hosts are played by functions.
type agentRig struct {
	c     *Core
	reads []string // the "command" of every read: family and cursors
	mu    sync.Mutex
	reply func(id string) ([]byte, error) // what a read answers
	base  int64                           // midnight UTC three days ago
}

func newAgentRig(t *testing.T) *agentRig {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ctx := context.Background()
	for _, s := range []store.Server{
		{ID: "lin", Alias: "lin-1", Host: "203.0.113.1", Port: 22, Username: "alice", AuthType: "password"},
		{ID: "win", Alias: "win-1", Host: "203.0.113.2", Port: 22, Username: "admin", AuthType: "password", OSFamily: "windows"},
	} {
		if err := st.SaveServer(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	c := New(Options{Store: st, Secrets: &MemSecrets{}, Background: time.Hour})
	t.Cleanup(c.Close)
	if _, err := c.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	rig := &agentRig{c: c, base: time.Now().Unix()/86400*86400 - 3*86400}
	old := agent.BuildRead
	t.Cleanup(func() { agent.BuildRead = old })
	agent.BuildRead = func(f remote.Family, args ...remote.Arg) (remote.Script, error) {
		var v []string
		for _, a := range args {
			v = append(v, a.Var+"="+a.Val)
		}
		return remote.Script{Command: string(f) + " " + strings.Join(v, " ")}, nil
	}
	c.ReadRunner = func(id string) remote.Runner {
		return func(ctx context.Context, sc remote.Script, _ func([]byte)) ([]byte, int, error) {
			rig.mu.Lock()
			rig.reads = append(rig.reads, id+": "+sc.Command)
			f := rig.reply
			rig.mu.Unlock()
			out, err := f(id)
			return out, 0, err
		}
	}
	return rig
}

func (r *agentRig) answer(m map[string]any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reply = func(string) ([]byte, error) { return agentReply(m), nil }
}

func agentReply(m map[string]any) []byte {
	base := map[string]any{"v": 1, "kind": "agent", "installed": true, "fmt": 2, "version": 2, "install_id": "aaaa1111aaaa1111", "scheduler": "systemd"}
	for k, v := range m {
		base[k] = v
	}
	b, _ := json.Marshal(base)
	return []byte(remote.Marker + string(b) + "\n")
}

type row = []any

func TestAgentSyncStoresAndAccounts(t *testing.T) {
	r := newAgentRig(t)
	ctx := context.Background()
	c := r.c
	inst := r.base + 3600
	// the app had counted something of this period before
	if err := c.Store.SetTrafficMonth(ctx, store.TrafficMonth{ServerID: "lin", PeriodStart: traffic.PeriodStart(time.Now(), 1).Format("2006-01-02"), RX: 100, TX: 200, Source: traffic.SourceCounters}); err != nil {
		t.Fatal(err)
	}
	r.answer(map[string]any{
		"installed_at": inst, "last_sample": r.base + 2*86400,
		"traffic":     []any{row{r.base + 3600, "eth0", 1000, 2000}},
		"traffic_cur": []any{row{r.base + 7200, "eth0", 10, 20}},
		"sys":         []any{row{r.base + 4000, 12.5, 0.3, 41.0, 63.0}},
		"events": []any{
			row{r.base + 5000, "net_down", "internet", "critical", "internet unreachable", map[string]any{"started": r.base + 5000}},
			row{r.base + 5600, "net_up", "internet", "info", "internet back", map[string]any{"started": r.base + 5000, "duration_s": 600}},
		},
	})
	if st := c.AgentState(ctx, "lin"); st.Known || st.Installed {
		t.Fatalf("before any read: %+v", st)
	}
	st, err := c.AgentSync(ctx, "lin")
	if err != nil {
		t.Fatal(err)
	}
	if !st.Known || !st.Installed || st.Version != 2 || st.Scheduler != "systemd" || st.InstallID == "" || !st.ConfPending {
		t.Fatalf("state: %+v (a host nobody sent a configuration to has one pending)", st)
	}
	if len(r.reads) != 1 || r.reads[0] != "lin: linux SINCE_TRAFFIC=0 SINCE_SYS=0 SINCE_EVENT=0 LIMIT=5000" {
		t.Fatalf("reads %q", r.reads)
	}
	evs, total, err := c.AgentEvents(ctx, "lin", agent.Query{})
	if err != nil || total != 2 || evs[0].Kind != "net_up" {
		t.Fatalf("events %d %+v %v", total, evs, err)
	}
	ov, _ := c.AgentOverview(ctx, "lin", time.Time{})
	if ov.Outages != 1 || ov.OutageSec != 600 || ov.Recorded <= 0 {
		t.Errorf("overview %+v", ov)
	}
	if pts, _ := c.AgentSamples(ctx, "lin", time.Unix(r.base, 0)); len(pts) != 1 || pts[0].CPU != 12.5 {
		t.Errorf("samples %+v", pts)
	}
	// the traffic of the period is the host's, on top of what the app had counted before the install
	ts, err := c.TrafficStatus(ctx, "lin")
	if err != nil {
		t.Fatal(err)
	}
	inPeriod := inst >= traffic.PeriodStart(time.Now(), 1).Unix()
	if ts.Source != traffic.SourceAgent && inPeriod {
		t.Errorf("traffic status %+v", ts)
	}
	if inPeriod && (ts.RX < 100+1010 || ts.TX < 200+2020) {
		t.Errorf("figures %+v", ts)
	}

	// the next read continues from the cursors
	r.answer(map[string]any{"installed_at": inst, "last_sample": r.base + 2*86400 + 60})
	if _, err := c.AgentSync(ctx, "lin"); err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("lin: linux SINCE_TRAFFIC=%d SINCE_SYS=%d SINCE_EVENT=%d LIMIT=5000", r.base+3600, r.base+4000-3600, r.base+5600-3600)
	if r.reads[len(r.reads)-1] != want {
		t.Errorf("second read %q want %q", r.reads[len(r.reads)-1], want)
	}
	if got := c.AgentStates(ctx); len(got) != 1 || !got["lin"].Installed {
		t.Errorf("states %+v", got)
	}

	// a host that cannot be reached: the cache and the figures stay, the reason is in the state
	r.mu.Lock()
	r.reply = func(string) ([]byte, error) { return nil, errors.New("dial tcp: i/o timeout") }
	r.mu.Unlock()
	st, err = c.AgentSync(ctx, "lin")
	if err == nil || st.Err == "" || !st.Installed {
		t.Fatalf("unreachable: %+v %v", st, err)
	}
	if _, total, _ := c.AgentEvents(ctx, "lin", agent.Query{}); total != 2 {
		t.Error("the cache was dropped")
	}
	// ... and clears with the next good read
	r.answer(map[string]any{"installed_at": inst, "last_sample": r.base + 2*86400 + 120})
	if st, err = c.AgentSync(ctx, "lin"); err != nil || st.Err != "" {
		t.Errorf("recovered: %+v %v", st, err)
	}
	if _, err := c.AgentSync(ctx, "nope"); err == nil {
		t.Error("unknown server")
	}
}

func TestAgentSyncPagesThroughTruncatedReads(t *testing.T) {
	r := newAgentRig(t)
	ctx := context.Background()
	var n atomic.Int32
	r.mu.Lock()
	r.reply = func(string) ([]byte, error) {
		switch n.Add(1) {
		case 1:
			return agentReply(map[string]any{"truncated": true, "events": []any{row{r.base + 100, "boot", "-", "info", "a", map[string]any{}}, row{r.base + 200, "boot", "-", "info", "b", map[string]any{}}}}), nil
		case 2:
			return agentReply(map[string]any{"truncated": true, "events": []any{row{r.base + 300, "boot", "-", "info", "c", map[string]any{}}}}), nil
		}
		return agentReply(map[string]any{"events": []any{row{r.base + 400, "boot", "-", "info", "d", map[string]any{}}}}), nil
	}
	r.mu.Unlock()
	if _, err := r.c.AgentSync(ctx, "lin"); err != nil {
		t.Fatal(err)
	}
	if n.Load() != 3 {
		t.Errorf("%d reads", n.Load())
	}
	if _, total, _ := r.c.AgentEvents(ctx, "lin", agent.Query{}); total != 4 {
		t.Errorf("events %d", total)
	}
}

func TestAgentSyncOfOneHostIsMerged(t *testing.T) {
	r := newAgentRig(t)
	ctx := context.Background()
	release := make(chan struct{})
	var calls atomic.Int32
	r.mu.Lock()
	r.reply = func(string) ([]byte, error) {
		calls.Add(1)
		<-release
		return agentReply(map[string]any{}), nil
	}
	r.mu.Unlock()
	var wg sync.WaitGroup
	states := make([]agent.State, 5)
	for i := range states {
		wg.Add(1)
		go func() {
			defer wg.Done()
			states[i], _ = r.c.AgentSync(ctx, "lin")
		}()
	}
	time.Sleep(100 * time.Millisecond)
	close(release)
	wg.Wait()
	if calls.Load() != 1 {
		t.Errorf("%d reads for 5 overlapping syncs", calls.Load())
	}
	for _, s := range states {
		if !s.Installed {
			t.Errorf("a caller got %+v", s)
		}
	}
	// afterwards a new call reads again
	r.mu.Lock()
	r.reply = func(string) ([]byte, error) { calls.Add(1); return agentReply(map[string]any{}), nil }
	r.mu.Unlock()
	if _, err := r.c.AgentSync(ctx, "lin"); err != nil || calls.Load() != 2 {
		t.Errorf("calls %d %v", calls.Load(), err)
	}
}

func TestAgentConfigDefaultsOverridesAndPending(t *testing.T) {
	r := newAgentRig(t)
	ctx := context.Background()
	c := r.c
	lin, over, err := c.AgentConfig(ctx, "lin")
	if err != nil || over || lin.NetIntervalS != 60 {
		t.Fatalf("linux default: %+v %v %v", lin, over, err)
	}
	if win, _, _ := c.AgentConfig(ctx, "win"); win.NetIntervalS != 120 {
		t.Errorf("windows default %+v", win)
	}
	if _, _, err := c.AgentConfig(ctx, "nope"); err == nil {
		t.Error("unknown server")
	}

	// invalid configurations are refused and change nothing
	bad := agent.Default(false)
	bad.CustomTargets = []string{"a;b"}
	if err := c.SetAgentConfig(ctx, "", &bad); err == nil {
		t.Error("an invalid global configuration was saved")
	}
	if err := c.SetAgentConfig(ctx, "nope", &bad); err == nil {
		t.Error("a configuration for an unknown server was saved")
	}
	if g, _, _ := c.AgentConfig(ctx, ""); len(g.CustomTargets) != 0 {
		t.Errorf("global changed: %+v", g)
	}

	// both hosts have the service, with the default configuration
	r.answer(map[string]any{})
	for _, id := range []string{"lin", "win"} {
		if _, err := c.AgentSync(ctx, id); err != nil {
			t.Fatal(err)
		}
		_, hash, err := c.agentRender(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.agentService().SetConfHash(ctx, id, hash); err != nil {
			t.Fatal(err)
		}
		if c.AgentState(ctx, id).ConfPending {
			t.Fatalf("%s is pending right after it was given its configuration", id)
		}
	}
	// the host's own setting; then a change of the global default reaches only the host without one
	own := agent.Default(true)
	own.ThCPU = 50
	if err := c.SetAgentConfig(ctx, "win", &own); err != nil {
		t.Fatal(err)
	}
	if got, over, _ := c.AgentConfig(ctx, "win"); !over || got.ThCPU != 50 {
		t.Errorf("override %+v %v", got, over)
	}
	if !c.AgentState(ctx, "win").ConfPending || c.AgentState(ctx, "lin").ConfPending {
		t.Error("only the host whose own configuration changed is pending")
	}
	_, h, _ := c.agentRender(ctx, "win")
	_ = c.agentService().SetConfHash(ctx, "win", h)
	g := agent.Config{CustomTargets: []string{"db.example.com"}} // everything else unset: each host's own defaults
	if err := c.SetAgentConfig(ctx, "", &g); err != nil {
		t.Fatal(err)
	}
	if !c.AgentState(ctx, "lin").ConfPending || c.AgentState(ctx, "win").ConfPending {
		t.Errorf("a global change reaches the host that follows it only: lin=%v win=%v", c.AgentState(ctx, "lin").ConfPending, c.AgentState(ctx, "win").ConfPending)
	}
	if got, over, _ := c.AgentConfig(ctx, "lin"); over || len(got.CustomTargets) != 1 {
		t.Errorf("lin follows the global: %+v %v", got, over)
	}
	// removing the override makes the host follow the global again (and so differ from what it was given)
	if err := c.SetAgentConfig(ctx, "win", nil); err != nil {
		t.Fatal(err)
	}
	if got, over, _ := c.AgentConfig(ctx, "win"); over || len(got.CustomTargets) != 1 || got.NetIntervalS != 120 {
		t.Errorf("win after reset: %+v %v", got, over)
	}
	if !c.AgentState(ctx, "win").ConfPending {
		t.Error("win differs from what it was given")
	}
	// a host without the service is never pending
	if err := c.agentService().MarkRemoved(ctx, "lin"); err != nil {
		t.Fatal(err)
	}
	if c.AgentState(ctx, "lin").ConfPending {
		t.Error("pending without the service")
	}
}

func TestAgentStateFromSysinfo(t *testing.T) {
	r := newAgentRig(t)
	ctx := context.Background()
	if err := r.c.Store.SaveSysinfo(ctx, "win", []byte(`{"v":1,"kind":"sysinfo","agent":{"installed":true,"version":1,"fmt":2}}`)); err != nil {
		t.Fatal(err)
	}
	st := r.c.AgentState(ctx, "win")
	if st.Known || !st.Installed || st.Version != 1 || !st.Outdated {
		t.Errorf("from sysinfo: %+v", st)
	}
	if all := r.c.AgentStates(ctx); !all["win"].Installed || len(all) != 1 {
		t.Errorf("states %+v", all)
	}
	if st := r.c.AgentState(ctx, "lin"); st.Installed {
		t.Errorf("lin: %+v", st)
	}
	var si remote.Sysinfo
	if err := json.Unmarshal([]byte(`{"agent":{"installed":true,"version":2,"fmt":2}}`), &si); err != nil || !si.Agent.Installed || si.Agent.Version != 2 {
		t.Errorf("remote.Sysinfo does not carry the agent field: %+v %v", si, err)
	}
}

func TestAgentPassReadsInstalledHostsOnly(t *testing.T) {
	r := newAgentRig(t)
	ctx := context.Background()
	if err := r.c.Store.SaveSysinfo(ctx, "win", []byte(`{"v":1,"kind":"sysinfo","agent":{"installed":true,"version":2,"fmt":2}}`)); err != nil {
		t.Fatal(err)
	}
	r.answer(map[string]any{})
	r.c.agentPass(ctx)
	if len(r.reads) != 1 || !strings.HasPrefix(r.reads[0], "win: windows ") {
		t.Fatalf("reads %q: a Windows host that has the service is read, a host without is not", r.reads)
	}
	// a failing host does not stop the pass
	r.mu.Lock()
	r.reply = func(id string) ([]byte, error) {
		if id == "win" {
			return nil, errors.New("boom")
		}
		return agentReply(map[string]any{}), nil
	}
	r.mu.Unlock()
	_, _ = r.c.AgentSync(ctx, "lin") // lin now has the service too
	r.c.agentPass(ctx)
	if len(r.reads) < 4 {
		t.Errorf("reads %q", r.reads)
	}
}

// ---- install, configure, remove

type execCall struct {
	id, command string
	stdin       []byte
	root        bool
}

func fakeTemplates(t *testing.T) {
	t.Helper()
	old := AgentTemplates
	t.Cleanup(func() { AgentTemplates = old })
	AgentTemplates = func() ([]templates.Template, error) {
		return []templates.Template{
			{ID: agent.TemplateInstall, Root: true, Result: true, Params: []templates.Param{{Name: agent.ParamConfig, Type: templates.TString}},
				Scripts: map[string]string{"linux": "echo install {{配置}}", "windows": "Write-Output {{配置}}"}},
			{ID: agent.TemplateConfigure, Root: true, Result: true, Params: []templates.Param{{Name: agent.ParamConfig, Type: templates.TString}},
				Scripts: map[string]string{"linux": "echo configure {{配置}}"}},
			{ID: agent.TemplateUninstall, Root: true, Result: true, Params: []templates.Param{{Name: agent.ParamDeleteData, Type: templates.TBool}},
				Scripts: map[string]string{"linux": "echo uninstall {{#if 删除历史数据}}purge{{/if}}", "windows": "Write-Output bye"}},
		}, nil
	}
}

func okResult(summary string) []byte {
	return []byte("noise\n__VPSM_RESULT__" + fmt.Sprintf(`{"ok":true,"summary":%q,"blocks":[{"kind":"kv","pairs":[["version","2"]]}]}`, summary) + "\n")
}

func TestAgentInstallConfigureUninstall(t *testing.T) {
	r := newAgentRig(t)
	fakeTemplates(t)
	ctx := context.Background()
	c := r.c
	var mu sync.Mutex
	var calls []execCall
	out := func(id string) ([]byte, int) { return okResult("done " + id), 0 }
	c.Exec = func(ctx context.Context, id, command string, stdin []byte, root bool) (sshx.ExecResult, error) {
		mu.Lock()
		calls = append(calls, execCall{id, command, stdin, root})
		mu.Unlock()
		b, code := out(id)
		return sshx.ExecResult{Stdout: b, ExitCode: code}, nil
	}
	r.answer(map[string]any{"install_id": "iiii1111iiii1111", "installed_at": r.base + 100})

	res, err := c.AgentInstall(ctx, []string{"lin", "win"})
	if err != nil || len(res) != 2 {
		t.Fatalf("%v %v", res, err)
	}
	for _, x := range res {
		if !x.OK || x.Err != "" || x.Alias == "" {
			t.Errorf("result %+v", x)
		}
		var rs struct {
			OK      bool   `json:"ok"`
			Summary string `json:"summary"`
		}
		if json.Unmarshal(x.Result, &rs) != nil || !rs.OK || rs.Summary != "done "+x.ServerID {
			t.Errorf("result JSON %s", x.Result)
		}
	}
	by := map[string]execCall{}
	for _, cl := range calls {
		by[cl.id] = cl
	}
	lin, win := by["lin"], by["win"]
	if lin.command != "sh -s" || !lin.root || !strings.Contains(string(lin.stdin), "internet_targets=1.1.1.1 8.8.8.8 223.5.5.5") || !strings.Contains(string(lin.stdin), "net_interval_s=60") {
		t.Errorf("linux call: %+v", lin)
	}
	if !strings.HasPrefix(win.command, "powershell ") || win.root || win.stdin != nil {
		t.Errorf("windows call: %+v", win)
	}
	// the config text the host got is the one that now counts as sent: nothing is pending, the host was read after it
	if st := c.AgentState(ctx, "lin"); !st.Installed || st.ConfPending || st.InstallID != "iiii1111iiii1111" {
		t.Errorf("state after install: %+v", st)
	}
	if st := c.AgentState(ctx, "win"); !st.Installed || st.ConfPending {
		t.Errorf("windows state after install: %+v", st)
	}

	// a host's own setting makes it pending; pushing it sends the new text and clears that
	own := agent.Default(false)
	own.CustomTargets = []string{"db.example.com"}
	_ = c.SetAgentConfig(ctx, "lin", &own)
	if !c.AgentState(ctx, "lin").ConfPending {
		t.Fatal("not pending")
	}
	calls = nil
	res, err = c.AgentPushConfig(ctx, []string{"lin"})
	if err != nil || !res[0].OK || len(calls) != 1 || !strings.Contains(string(calls[0].stdin), "custom_targets=db.example.com") {
		t.Fatalf("push: %+v %v %+v", res, err, calls)
	}
	if c.AgentState(ctx, "lin").ConfPending {
		t.Error("still pending after the push")
	}
	// a host that does not have the service gets nothing
	_ = c.agentService().MarkRemoved(ctx, "win")
	calls = nil
	r.answer(map[string]any{"installed": false})
	res, _ = c.AgentPushConfig(ctx, []string{"win"})
	if res[0].OK || res[0].Err == "" || len(calls) != 0 {
		t.Errorf("push to a host without the service: %+v %v", res, calls)
	}

	// uninstall: the option reaches the script; the state says it is gone, the archive stays
	calls = nil
	r.answer(map[string]any{})
	res, _ = c.AgentUninstall(ctx, []string{"lin"}, true)
	if !res[0].OK || len(calls) != 1 || !strings.Contains(string(calls[0].stdin), "purge") {
		t.Fatalf("uninstall: %+v %+v", res, calls)
	}
	if st := c.AgentState(ctx, "lin"); st.Installed || !st.Known {
		t.Errorf("state after uninstall: %+v", st)
	}
	calls = nil
	_, _ = c.AgentUninstall(ctx, []string{"lin"}, false)
	if strings.Contains(string(calls[0].stdin), "purge") {
		t.Error("data deleted without being asked")
	}
	if _, err := c.AgentInstall(ctx, nil); err == nil {
		t.Error("no servers")
	}
}

func TestAgentOperationFailures(t *testing.T) {
	r := newAgentRig(t)
	fakeTemplates(t)
	ctx := context.Background()
	c := r.c
	r.answer(map[string]any{})
	reply := func(stdout string, stderr string, code int, err error) {
		c.Exec = func(context.Context, string, string, []byte, bool) (sshx.ExecResult, error) {
			return sshx.ExecResult{Stdout: []byte(stdout), Stderr: []byte(stderr), ExitCode: code}, err
		}
	}
	// the script reports its own failure
	reply("log line\n__VPSM_RESULT__{\"ok\":false,\"error\":\"no systemd and no cron\"}\n", "", 1, nil)
	res, _ := c.AgentInstall(ctx, []string{"lin"})
	if res[0].OK || res[0].Err != "no systemd and no cron" || !strings.Contains(res[0].Log, "log line") {
		t.Errorf("reported failure: %+v", res[0])
	}
	if c.AgentState(ctx, "lin").Installed {
		t.Error("a failed install left a state")
	}
	// no result line at all from a template that promises one
	reply("hello\n", "", 0, nil)
	if res, _ = c.AgentInstall(ctx, []string{"lin"}); res[0].OK || res[0].Err == "" {
		t.Errorf("no result: %+v", res[0])
	}
	// a crash: the exit code and the last line of the log say why
	reply("", "sudo: a password is required\n", 1, nil)
	if res, _ = c.AgentInstall(ctx, []string{"lin"}); res[0].OK || !strings.Contains(res[0].Err, "password is required") {
		t.Errorf("crash: %+v", res[0])
	}
	// an exit code that says failure beats an ok result
	reply(string(okResult("x")), "", 3, nil)
	if res, _ = c.AgentInstall(ctx, []string{"lin"}); res[0].OK {
		t.Errorf("exit 3 with ok result: %+v", res[0])
	}
	// the connection fails
	reply("", "", -1, errors.New("ssh: handshake failed"))
	if res, _ = c.AgentInstall(ctx, []string{"lin"}); res[0].OK || res[0].Err != "ssh: handshake failed" {
		t.Errorf("connection: %+v", res[0])
	}
	// a template this OS does not have; a template that is missing; an unknown server
	reply(string(okResult("x")), "", 0, nil)
	if res, _ = c.AgentPushConfig(ctx, []string{"win"}); res[0].OK {
		t.Errorf("configure on windows with no windows script: %+v", res[0])
	}
	if res, _ = c.AgentInstall(ctx, []string{"ghost"}); res[0].OK || res[0].Err == "" {
		t.Errorf("ghost: %+v", res[0])
	}
	AgentTemplates = func() ([]templates.Template, error) { return nil, nil }
	if res, _ = c.AgentInstall(ctx, []string{"lin"}); res[0].OK || !strings.Contains(res[0].Err, agent.TemplateInstall) {
		t.Errorf("missing template: %+v", res[0])
	}
}

func TestAgentWindowsLongScriptGoesThroughStdin(t *testing.T) {
	r := newAgentRig(t)
	old := AgentTemplates
	defer func() { AgentTemplates = old }()
	long := strings.Repeat("Write-Output 'padding line to make the script long'\n", 400)
	AgentTemplates = func() ([]templates.Template, error) {
		return []templates.Template{{ID: agent.TemplateInstall, Root: true, Result: true, Params: []templates.Param{{Name: agent.ParamConfig, Type: templates.TString}},
			Scripts: map[string]string{"windows": long + "Write-Output {{配置}}"}}}, nil
	}
	var cmd string
	var in []byte
	r.c.Exec = func(_ context.Context, id, command string, stdin []byte, root bool) (sshx.ExecResult, error) {
		cmd, in = command, stdin
		if root {
			t.Error("windows must not be elevated")
		}
		return sshx.ExecResult{Stdout: okResult("ok")}, nil
	}
	r.answer(map[string]any{})
	res, _ := r.c.AgentInstall(context.Background(), []string{"win"})
	if !res[0].OK {
		t.Fatalf("%+v", res[0])
	}
	if len(cmd) >= 2000 || !strings.HasSuffix(string(in), "#END\r\n") {
		t.Errorf("command %d chars, stdin %d bytes", len(cmd), len(in))
	}
}
