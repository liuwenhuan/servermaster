package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/remote"
	"github.com/vpsmaster/app-mygo/internal/store"
)

const svcDay0 = int64(1763000000) / 86400 * 86400 // a UTC midnight

func svcNewService(t *testing.T) (*Service, *store.Store, *int64) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	for _, id := range []string{"s1", "s2"} {
		if err := st.SaveServer(context.Background(), store.Server{ID: id, Alias: id, Host: "203.0.113.1", Port: 22, Username: "root", AuthType: "password"}); err != nil {
			t.Fatal(err)
		}
	}
	now := svcDay0 + 10*86400
	return &Service{Store: st, Now: func() time.Time { return time.Unix(now, 0) }}, st, &now
}

// reply builds the output of the read script.
func svcReply(m map[string]any) []byte {
	base := map[string]any{"v": 1, "kind": "agent", "installed": true, "fmt": 2, "version": 2, "install_id": "aaaa1111aaaa1111",
		"installed_at": svcDay0 + 3600, "scheduler": "systemd"}
	for k, v := range m {
		base[k] = v
	}
	b, _ := json.Marshal(base)
	return append([]byte("some noise\n"+remote.Marker), append(b, '\n')...)
}

func svcMustRead(t *testing.T, m map[string]any) Read {
	t.Helper()
	r, err := ParseRead(svcReply(m))
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func svcApply(t *testing.T, s *Service, id string, m map[string]any) Outcome {
	t.Helper()
	out, err := s.Apply(context.Background(), id, svcMustRead(t, m))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

type svcRow = []any

func TestParseReadVariants(t *testing.T) {
	// not installed
	r, err := ParseRead([]byte(`__VPSM__{"v":1,"kind":"agent","installed":false}` + "\n"))
	if err != nil || r.Installed {
		t.Fatalf("not installed: %+v %v", r, err)
	}
	// the script's own error
	r, err = ParseRead([]byte(`__VPSM__{"v":1,"kind":"agent","installed":true,"error":"cannot read /var/lib/vpsmaster"}` + "\n"))
	if err != nil || r.Err == "" || len(r.Traffic) != 0 {
		t.Fatalf("error: %+v %v", r, err)
	}
	// wrong kind, no result line
	if _, err := ParseRead([]byte(`__VPSM__{"v":1,"kind":"vnstat"}`)); err == nil {
		t.Error("a vnstat result was accepted")
	}
	if _, err := ParseRead([]byte("hello\n")); err == nil {
		t.Error("no result line was accepted")
	}
	// rows: good ones are kept, malformed ones are counted, an hour is floored, detail may be a string
	r = svcMustRead(t, map[string]any{
		"traffic":     []any{svcRow{3600*5 + 10, "eth0", 100, 200}, svcRow{"x", "eth0", 1, 1}, svcRow{3600, "", 1, 1}, svcRow{3600, "eth0", -1, 1}},
		"traffic_cur": []any{svcRow{3600 * 6, "eth0", 5, 6}},
		"sys":         []any{svcRow{100, 12.5, 0.31, 41.2, 63.0}, svcRow{100, "bad", 1, 1, 1}, svcRow{100, 1}},
		"events": []any{
			svcRow{200, "net_down", "internet", "critical", "internet unreachable", map[string]any{"started": 150}},
			svcRow{201, "boot", "-", "weird-level", "boot", "{\"gap_s\":5}"},
			svcRow{202, "boot", "-", "info", "boot", "not json"},
			svcRow{203, "boot", "-", "info", "boot"},
			svcRow{0, "boot", "-", "info", "bad ts"},
		},
		"truncated": true, "last_sample": 99,
	})
	if len(r.Traffic) != 1 || r.Traffic[0].Hour != 3600*5 || r.Traffic[0].RX != 100 || len(r.TrafficCur) != 1 || len(r.Sys) != 1 || len(r.Events) != 4 || r.Skipped != 6 {
		t.Fatalf("rows: %+v", r)
	}
	if !r.Truncated || r.LastSample != 99 || r.InstallID == "" || r.Fmt != 2 {
		t.Errorf("header: %+v", r)
	}
	if r.Events[1].Level != LevelInfo || r.Events[1].Detail != `{"gap_s":5}` || r.Events[2].Detail != `{"raw":"not json"}` || r.Events[3].Detail != "{}" {
		t.Errorf("events: %+v", r.Events)
	}
}

func TestReadHostArgsAndRunner(t *testing.T) {
	old := BuildRead
	defer func() { BuildRead = old }()
	var got []remote.Arg
	var fam remote.Family
	BuildRead = func(f remote.Family, args ...remote.Arg) (remote.Script, error) {
		fam, got = f, args
		return remote.Script{Command: "fake"}, nil
	}
	run := func(ctx context.Context, sc remote.Script, _ func([]byte)) ([]byte, int, error) {
		return svcReply(map[string]any{}), 0, nil
	}
	r, err := ReadHost(context.Background(), run, remote.Windows, Cursors{Traffic: 3600, Sys: 7, Event: -5})
	if err != nil || !r.Installed {
		t.Fatalf("%+v %v", r, err)
	}
	want := "SINCE_TRAFFIC=3600 SINCE_SYS=7 SINCE_EVENT=0 LIMIT=5000"
	var parts []string
	for _, a := range got {
		parts = append(parts, a.Var+"="+a.Val)
	}
	if fam != remote.Windows || strings.Join(parts, " ") != want {
		t.Errorf("args %v family %v", parts, fam)
	}
	_, err = ReadHost(context.Background(), func(context.Context, remote.Script, func([]byte)) ([]byte, int, error) {
		return []byte("nothing\n"), 0, nil
	}, remote.Linux, Cursors{})
	if err == nil {
		t.Error("an answer without a result line should be an error")
	}
}

func TestApplyCursorsAndDedupe(t *testing.T) {
	s, st, _ := svcNewService(t)
	ctx := context.Background()
	out := svcApply(t, s, "s1", map[string]any{
		"traffic":     []any{svcRow{svcDay0 + 3600, "eth0", 1000, 2000}},
		"traffic_cur": []any{svcRow{svcDay0 + 7200, "eth0", 10, 20}},
		"sys":         []any{svcRow{svcDay0 + 4000, 10.0, 0.1, 40.0, 60.0}, svcRow{svcDay0 + 4300, 20.0, 0.2, 41.0, 60.0}},
		"events": []any{
			svcRow{svcDay0 + 5000, "threshold_start", "cpu", "warn", "cpu high", map[string]any{"value": 93.2, "threshold": 85}},
			svcRow{svcDay0 + 5000, "threshold_start", "mem", "warn", "mem high", map[string]any{"value": 95.0, "threshold": 90}}, // same second, other object
			svcRow{svcDay0 + 5000, "boot", "-", "info", "boot", map[string]any{"gap_s": 0}},                                      // same second, other kind
		},
		"last_sample": svcDay0 + 5400,
	})
	if out.Again || !out.State.Installed || out.State.Version != 2 || out.State.Scheduler != "systemd" || out.State.InstallID == "" || !out.State.Known {
		t.Fatalf("state %+v", out)
	}
	if !out.State.LastSample.Equal(time.Unix(svcDay0+5400, 0)) || !out.State.InstalledAt.Equal(time.Unix(svcDay0+3600, 0)) {
		t.Errorf("times %+v", out.State)
	}
	if _, n, _ := s.Events(ctx, "s1", Query{}); n != 3 {
		t.Fatalf("events %d, the three of one second must all be kept", n)
	}
	// the current hour is stored too
	if rx, tx, _ := st.AgentTrafficSum(ctx, "s1", svcDay0, svcDay0+86400); rx != 1010 || tx != 2020 {
		t.Errorf("traffic %d %d", rx, tx)
	}
	cur := s.Cursors(ctx, "s1")
	if cur.Traffic != svcDay0+3600 || cur.Sys != svcDay0+4300-slack || cur.Event != svcDay0+5000-slack {
		t.Errorf("cursors %+v", cur)
	}

	// a second read from those cursors repeats rows: nothing is counted twice; the hour row is replaced by the final one
	out = svcApply(t, s, "s1", map[string]any{
		"traffic": []any{svcRow{svcDay0 + 3600, "eth0", 1500, 2500}, svcRow{svcDay0 + 7200, "eth0", 300, 400}},
		"sys":     []any{svcRow{svcDay0 + 4300, 20.0, 0.2, 41.0, 60.0}, svcRow{svcDay0 + 4600, 30.0, 0.3, 42.0, 60.0}},
		"events": []any{
			svcRow{svcDay0 + 5000, "threshold_start", "cpu", "warn", "cpu high", map[string]any{"value": 93.2}},
			svcRow{svcDay0 + 5200, "threshold_end", "cpu", "info", "cpu normal", map[string]any{"peak": 97.0, "duration_s": 200}},
		},
		"traffic_cur": []any{svcRow{svcDay0 + 7200, "eth0", 999, 999}}, // an older partial figure of an hour the file now has
		"last_sample": svcDay0 + 5700,
	})
	if _, n, _ := s.Events(ctx, "s1", Query{}); n != 4 {
		t.Errorf("events after the second read: %d", n)
	}
	if rx, _, _ := st.AgentTrafficSum(ctx, "s1", svcDay0+3600, svcDay0+3600+1); rx != 1500 {
		t.Errorf("hour not replaced: %d", rx)
	}
	if rx, _, _ := st.AgentTrafficSum(ctx, "s1", svcDay0+7200, svcDay0+7200+1); rx != 300 {
		t.Errorf("the file's row must win over traffic_cur of the same hour: %d", rx)
	}
	if pts, _ := s.Samples(ctx, "s1", time.Unix(svcDay0, 0)); len(pts) != 3 {
		t.Errorf("samples %d", len(pts))
	}
	if cur = s.Cursors(ctx, "s1"); cur.Traffic != svcDay0+7200 || cur.Event != svcDay0+5200-slack {
		t.Errorf("cursors %+v", cur)
	}
	// the other host has nothing
	if _, n, _ := s.Events(ctx, "s2", Query{}); n != 0 || s.Cursors(ctx, "s2") != (Cursors{}) {
		t.Error("hosts are mixed up")
	}
	_ = out
}

func TestApplyTruncatedAsksAgainOnlyWhileProgressing(t *testing.T) {
	s, _, _ := svcNewService(t)
	first := svcApply(t, s, "s1", map[string]any{"truncated": true,
		"events": []any{svcRow{svcDay0 + 4000, "boot", "-", "info", "a", map[string]any{}}, svcRow{svcDay0 + 4100, "boot", "-", "info", "b", map[string]any{}}}})
	if !first.Again {
		t.Fatal("a truncated answer that moved the cursor must be followed by another read")
	}
	// the same rows again, still truncated: no progress, do not loop
	second := svcApply(t, s, "s1", map[string]any{"truncated": true,
		"events": []any{svcRow{svcDay0 + 4000, "boot", "-", "info", "a", map[string]any{}}, svcRow{svcDay0 + 4100, "boot", "-", "info", "b", map[string]any{}}}})
	if second.Again {
		t.Error("no progress but asked again: this would loop for ever")
	}
	// a short answer is final
	if third := svcApply(t, s, "s1", map[string]any{"events": []any{svcRow{svcDay0 + 9000, "boot", "-", "info", "c", map[string]any{}}}}); third.Again {
		t.Error("an untruncated answer is final")
	}
}

func TestApplyNotInstalledAndErrors(t *testing.T) {
	s, st, _ := svcNewService(t)
	ctx := context.Background()
	out, err := s.Apply(ctx, "s1", Read{Installed: false})
	if err != nil || out.State.Installed || !out.State.Known {
		t.Fatalf("not installed: %+v %v", out, err)
	}
	// installed, then the script reports an error: the error is kept in the state, the data stays
	svcApply(t, s, "s1", map[string]any{"events": []any{svcRow{svcDay0 + 4000, "boot", "-", "info", "a", map[string]any{}}}})
	out, err = s.Apply(ctx, "s1", Read{Installed: true, Err: "disk full"})
	if err == nil || out.State.Err != "disk full" || !out.State.Installed {
		t.Fatalf("error: %+v %v", out, err)
	}
	if _, n, _ := s.Events(ctx, "s1", Query{}); n != 1 {
		t.Error("an error must not drop the cache")
	}
	svcApply(t, s, "s1", map[string]any{})
	if got, _, _ := s.State(ctx, "s1"); got.Err != "" {
		t.Errorf("error stays after a good read: %q", got.Err)
	}
	// NoteError only touches hosts that have been read
	if err := s.NoteError(ctx, "s2", "x"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := st.AgentState(ctx, "s2"); ok {
		t.Error("NoteError created a state for a host never read")
	}
	if err := s.NoteError(ctx, "s1", "timeout"); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := s.State(ctx, "s1"); got.Err != "timeout" {
		t.Errorf("note: %+v", got)
	}
	// uninstalled on the host: the state says so, the archive stays
	if err := s.MarkRemoved(ctx, "s1"); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := s.State(ctx, "s1"); got.Installed || !got.Known {
		t.Errorf("removed: %+v", got)
	}
	if _, n, _ := s.Events(ctx, "s1", Query{}); n != 1 {
		t.Error("the archive was dropped")
	}
}

func TestCacheRebuildOnFmtAndInstallChange(t *testing.T) {
	s, st, _ := svcNewService(t)
	ctx := context.Background()
	data := map[string]any{
		"traffic": []any{svcRow{svcDay0 + 3600, "eth0", 1000, 2000}},
		"events":  []any{svcRow{svcDay0 + 4000, "boot", "-", "info", "a", map[string]any{}}},
		"sys":     []any{svcRow{svcDay0 + 4000, 1.0, 1.0, 1.0, 1.0}},
	}
	svcApply(t, s, "s1", data)
	// remember what the app had counted before the install, as the traffic code does
	row, _, _ := st.AgentState(ctx, "s1")
	row.BasePeriod, row.BaseRX, row.BaseTX, row.ConfHash = "2026-11-01", 5, 6, "h"
	if err := st.SaveAgentState(ctx, row); err != nil {
		t.Fatal(err)
	}

	// the host's format changed (an upgrade): everything is read again from 0; what was counted before stays
	out := svcApply(t, s, "s1", map[string]any{"fmt": 3, "version": 3})
	if !out.Again {
		t.Fatal("a new format must make the app read again")
	}
	if _, n, _ := s.Events(ctx, "s1", Query{}); n != 0 {
		t.Errorf("the cache of the old format is still there: %d", n)
	}
	if rx, _, _ := st.AgentTrafficSum(ctx, "s1", 0, svcDay0*2); rx != 0 {
		t.Error("traffic cache kept")
	}
	if c := s.Cursors(ctx, "s1"); c != (Cursors{}) {
		t.Errorf("cursors not reset: %+v", c)
	}
	row, _, _ = st.AgentState(ctx, "s1")
	if row.Fmt != 3 || row.BasePeriod != "2026-11-01" || row.ConfHash != "h" {
		t.Errorf("fmt change must keep the base and the config hash: %+v", row)
	}
	out = svcApply(t, s, "s1", map[string]any{"fmt": 3, "version": 3, "events": data["events"]})
	if out.Again {
		t.Error("reset loop")
	}
	if _, n, _ := s.Events(ctx, "s1", Query{}); n != 1 {
		t.Error("not refilled")
	}

	// a reinstall (new install id, new install time): the cache is dropped, the base and the config hash are forgotten
	out = svcApply(t, s, "s1", map[string]any{"fmt": 3, "install_id": "bbbb2222bbbb2222", "installed_at": svcDay0 + 9000})
	if !out.Again {
		t.Fatal("a new install must make the app read again")
	}
	row, _, _ = st.AgentState(ctx, "s1")
	if row.InstallID != "bbbb2222bbbb2222" || row.InstalledAt != svcDay0+9000 || row.BasePeriod != "" || row.BaseRX != 0 || row.ConfHash != "" {
		t.Errorf("after reinstall: %+v", row)
	}
	if _, n, _ := s.Events(ctx, "s1", Query{}); n != 0 {
		t.Error("old install's events kept")
	}
	// the other host was not touched
	svcApply(t, s, "s2", data)
	svcApply(t, s, "s1", map[string]any{"fmt": 3, "install_id": "cccc3333cccc3333"})
	if _, n, _ := s.Events(ctx, "s2", Query{}); n != 1 {
		t.Error("another host's cache was dropped")
	}
}

func TestRollupAndOverview(t *testing.T) {
	s, _, now := svcNewService(t)
	ctx := context.Background()
	installed := svcDay0 + 3600 // 01:00 of day 0
	down1 := svcDay0 + 10*3600
	// day 0: one outage of 30 minutes; day 1: a reboot after 10 minutes of downtime, 2 route changes, 3 alerts;
	// an outage from 23:30 on day 1 to 00:30 on day 2 (spans midnight)
	night := svcDay0 + 2*86400 - 1800
	out := svcApply(t, s, "s1", map[string]any{
		"installed_at": installed, "last_sample": svcDay0 + 3*86400,
		"events": []any{
			svcRow{down1, "net_down", "internet", "critical", "down", map[string]any{"started": down1}},
			svcRow{down1 + 1800, "net_up", "internet", "info", "up", map[string]any{"started": down1, "duration_s": 1800}},
			svcRow{svcDay0 + 86400 + 3600, "boot", "-", "info", "boot", map[string]any{"gap_s": 600, "unclean": false}},
			svcRow{svcDay0 + 86400 + 5000, "route_change", "1.1.1.1", "warn", "changed", map[string]any{}},
			svcRow{svcDay0 + 86400 + 6000, "route_change", "223.5.5.5", "warn", "changed", map[string]any{}},
			svcRow{svcDay0 + 86400 + 7000, "threshold_start", "cpu", "warn", "x", map[string]any{}},
			svcRow{svcDay0 + 86400 + 7100, "threshold_start", "mem", "warn", "x", map[string]any{}},
			svcRow{svcDay0 + 86400 + 7200, "threshold_start", "disk", "warn", "x", map[string]any{}},
			svcRow{night, "net_down", "internet", "critical", "down", map[string]any{"started": night}},
			svcRow{night + 3600, "net_up", "internet", "info", "up", map[string]any{"started": night, "duration_s": 3600}},
		},
	})
	_ = out
	all, err := s.Overview(ctx, "s1", time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	recorded := (3*86400 - 3600) - 600
	if all.Outages != 2 || all.OutageSec != 1800+3600 || all.RouteChanges != 2 || all.Alerts != 3 || all.Boots != 1 || int(all.Recorded.Seconds()) != recorded {
		t.Fatalf("overview %+v (recorded want %d)", all, recorded)
	}
	if want := 1 - float64(5400)/float64(recorded); all.Availability < want-1e-9 || all.Availability > want+1e-9 {
		t.Errorf("availability %v want %v", all.Availability, want)
	}
	// the outage over midnight is split between the days; the count goes to the day it began
	d2, _ := s.Overview(ctx, "s1", time.Unix(svcDay0+2*86400, 0))
	if d2.OutageSec != 1800 || d2.Outages != 0 {
		t.Errorf("from day 2: %+v", d2)
	}
	d1, _ := s.Overview(ctx, "s1", time.Unix(svcDay0+86400, 0))
	if d1.Outages != 1 || d1.OutageSec != 3600 || d1.RouteChanges != 2 || d1.Boots != 1 {
		t.Errorf("from day 1: %+v", d1)
	}

	// incremental: a new outage starts and is still open; only its days change, the others stay as they were
	*now += 86400
	svcApply(t, s, "s1", map[string]any{"installed_at": installed, "last_sample": svcDay0 + 4*86400,
		"events": []any{svcRow{svcDay0 + 3*86400 + 3600, "net_down", "internet", "critical", "down", map[string]any{"started": svcDay0 + 3*86400 + 3600}}}})
	open, _ := s.Overview(ctx, "s1", time.Time{})
	if open.Outages != 3 || open.OutageSec != 5400+(86400-3600) {
		t.Errorf("open outage runs to the last sample: %+v", open)
	}
	d1b, _ := s.Overview(ctx, "s1", time.Unix(svcDay0+86400, 0))
	if d1b.OutageSec != d1.OutageSec+(86400-3600) || d1b.Boots != 1 {
		t.Errorf("days before were disturbed: %+v", d1b)
	}
	// it recovers 2 hours later: the open interval closes at the real end
	svcApply(t, s, "s1", map[string]any{"installed_at": installed, "last_sample": svcDay0 + 4*86400 + 600,
		"events": []any{svcRow{svcDay0 + 3*86400 + 3600 + 7200, "net_up", "internet", "info", "up", map[string]any{"started": svcDay0 + 3*86400 + 3600, "duration_s": 7200}}}})
	done, _ := s.Overview(ctx, "s1", time.Time{})
	if done.Outages != 3 || done.OutageSec != 5400+7200 {
		t.Errorf("closed outage: %+v", done)
	}
	// the same data read again changes nothing
	svcApply(t, s, "s1", map[string]any{"installed_at": installed, "last_sample": svcDay0 + 4*86400 + 600,
		"events": []any{svcRow{svcDay0 + 3*86400 + 3600 + 7200, "net_up", "internet", "info", "up", map[string]any{"started": svcDay0 + 3*86400 + 3600, "duration_s": 7200}}}})
	if again, _ := s.Overview(ctx, "s1", time.Time{}); again != done {
		t.Errorf("a repeated read changed the overview: %+v vs %+v", again, done)
	}
}

func TestOverviewWithoutData(t *testing.T) {
	s, _, _ := svcNewService(t)
	o, err := s.Overview(context.Background(), "s1", time.Time{})
	if err != nil || o.Availability != 1 || o.Outages != 0 || o.Recorded != 0 {
		t.Errorf("empty overview %+v %v", o, err)
	}
}

func TestEventQuery(t *testing.T) {
	s, _, _ := svcNewService(t)
	ctx := context.Background()
	var evs []any
	for i := 0; i < 30; i++ { // 30 route changes, one a minute
		evs = append(evs, svcRow{svcDay0 + 5000 + int64(i)*60, "route_change", "1.1.1.1", "warn", fmt.Sprintf("route to 1.1.1.1 changed %d", i), map[string]any{"changes": []any{map[string]any{"hop": 5, "from": "203.0.113.1", "to": "198.51.100.9"}}}})
	}
	evs = append(evs,
		svcRow{svcDay0 + 100, "net_down", "internet", "critical", "internet unreachable", map[string]any{"started": svcDay0 + 100, "targets": map[string]any{"8.8.8.8": "timeout"}}},
		svcRow{svcDay0 + 700, "net_up", "internet", "info", "internet back", map[string]any{"started": svcDay0 + 100, "duration_s": 600}},
		svcRow{svcDay0 + 800, "target_down", "db.Example.com", "warn", "target down", map[string]any{"targets": map[string]any{"db.example.com": "dns_fail"}}},
		svcRow{svcDay0 + 900, "boot", "-", "info", "host booted", map[string]any{}},
		svcRow{svcDay0 + 950, "route_baseline", "100%_target", "info", "baseline", map[string]any{}})
	svcApply(t, s, "s1", map[string]any{"events": evs})

	q := func(q Query) ([]Event, int) {
		got, n, err := s.Events(ctx, "s1", q)
		if err != nil {
			t.Fatal(err)
		}
		return got, n
	}
	if got, n := q(Query{}); n != 35 || len(got) != 35 || got[0].Kind != "route_change" || got[0].TS.Unix() != svcDay0+5000+29*60 {
		t.Fatalf("all: %d %d, newest first: %+v", n, len(got), got[0])
	}
	if got, n := q(Query{Kinds: []string{"net_down", "net_up"}}); n != 2 || got[0].Kind != "net_up" || got[1].Kind != "net_down" {
		t.Errorf("kinds: %d %+v", n, got)
	}
	if _, n := q(Query{MinLevel: LevelWarn}); n != 32 {
		t.Errorf("warn and above: %d", n)
	}
	if got, n := q(Query{MinLevel: LevelCritical}); n != 1 || got[0].Level != LevelCritical {
		t.Errorf("critical: %d", n)
	}
	// text: every word, case-insensitive, in target, summary or detail
	if got, n := q(Query{Text: "DNS_FAIL"}); n != 1 || got[0].Kind != "target_down" {
		t.Errorf("text in detail: %d %+v", n, got)
	}
	if _, n := q(Query{Text: "example.com db"}); n != 1 {
		t.Errorf("two words: %d", n)
	}
	if _, n := q(Query{Text: "example.com nothere"}); n != 0 {
		t.Errorf("a missing word: %d", n)
	}
	if got, n := q(Query{Text: "100%_target"}); n != 1 || got[0].Kind != "route_baseline" {
		t.Errorf("LIKE characters are literal: %d", n)
	}
	if _, n := q(Query{Text: "%"}); n != 1 {
		t.Errorf("a lone %% matches only what contains it: %d", n)
	}
	// time range
	if _, n := q(Query{Since: time.Unix(svcDay0+700, 0), Until: time.Unix(svcDay0+900, 0)}); n != 2 {
		t.Errorf("range [700,900): %d", n)
	}
	// pages: total is for the whole result, the pages tile it
	p1, n1 := q(Query{Kinds: []string{"route_change"}, Limit: 12})
	p2, _ := q(Query{Kinds: []string{"route_change"}, Limit: 12, Offset: 12})
	p3, _ := q(Query{Kinds: []string{"route_change"}, Limit: 12, Offset: 24})
	if n1 != 30 || len(p1) != 12 || len(p2) != 12 || len(p3) != 6 {
		t.Fatalf("pages: %d %d %d %d", n1, len(p1), len(p2), len(p3))
	}
	if p1[11].TS.Unix() <= p2[0].TS.Unix() || p2[11].TS.Unix() <= p3[0].TS.Unix() {
		t.Error("pages overlap or are out of order")
	}
	var d map[string]any
	if err := json.Unmarshal(p1[0].Detail, &d); err != nil || d["changes"] == nil {
		t.Errorf("detail is not kept as JSON: %s", p1[0].Detail)
	}
	if p1[0].ServerID != "s1" {
		t.Error("server id missing")
	}
}

func TestRetention(t *testing.T) {
	s, st, now := svcNewService(t)
	ctx := context.Background()
	n := *now
	old := n - 401*86400
	mid := n - 20*86400
	svcApply(t, s, "s1", map[string]any{
		"last_sample": n,
		"traffic":     []any{svcRow{old / 3600 * 3600, "eth0", 1, 1}, svcRow{mid / 3600 * 3600, "eth0", 2, 2}},
		"sys":         []any{svcRow{old, 1.0, 1.0, 1.0, 1.0}, svcRow{mid, 2.0, 2.0, 2.0, 2.0}, svcRow{n - 3600, 3.0, 3.0, 3.0, 3.0}},
		"events":      []any{svcRow{old, "boot", "-", "info", "old", map[string]any{}}, svcRow{mid, "boot", "-", "info", "mid", map[string]any{}}},
	})
	if _, total, _ := s.Events(ctx, "s1", Query{}); total != 1 {
		t.Errorf("events older than 400 days: %d left", total)
	}
	if rx, _, _ := st.AgentTrafficSum(ctx, "s1", 0, n); rx != 2 {
		t.Errorf("traffic kept: %d", rx)
	}
	raw, _ := st.AgentSys(ctx, "s1", 0)
	hours, _ := st.AgentSysHours(ctx, "s1", 0, n+3600)
	if len(raw) != 1 || len(hours) != 2 { // 5-minute data only 14 days, hourly figures stay (the 401-day-old hour is gone)
		t.Errorf("sys: %d raw, %d hourly", len(raw), len(hours))
	}
	// the cap of 20000 events per host keeps the newest
	var rows []store.AgentEventRow
	for i := 0; i < store.AgentEventKeepMax+50; i++ {
		rows = append(rows, store.AgentEventRow{TS: n - 3600 + int64(i)/10, Kind: "boot", Target: fmt.Sprint(i), Level: "info", Summary: "x", Detail: "{}"})
	}
	if _, err := st.AddAgentEvents(ctx, "s1", rows); err != nil {
		t.Fatal(err)
	}
	if err := st.PruneAgent(ctx, "s1", time.Unix(n, 0)); err != nil {
		t.Fatal(err)
	}
	if _, total, _ := s.Events(ctx, "s1", Query{}); total != store.AgentEventKeepMax {
		t.Errorf("cap: %d", total)
	}
	got, _, _ := s.Events(ctx, "s1", Query{Limit: 1})
	if got[0].TS.Unix() != n-3600+int64(store.AgentEventKeepMax+49)/10 {
		t.Errorf("the cap dropped the newest instead of the oldest: %v", got[0].TS)
	}
}

func TestSamplesHourlyBeforeRaw(t *testing.T) {
	s, st, now := svcNewService(t)
	ctx := context.Background()
	n := *now
	// an old hour that only exists as hourly figures, plus recent 5-minute data (two samples in one hour)
	oldHour := (n - 30*86400) / 3600 * 3600
	if err := st.PutAgentSys(ctx, "s1", []store.AgentSysRow{{TS: oldHour + 10, CPU: 10, Load: 1, Mem: 50, Disk: 70}, {TS: oldHour + 310, CPU: 30, Load: 3, Mem: 60, Disk: 71}}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AgentSys(ctx, "s1", 0); err != nil {
		t.Fatal(err)
	}
	if err := st.PruneAgent(ctx, "s1", time.Unix(n, 0)); err != nil { // raw rows of 30 days ago go, the hour stays
		t.Fatal(err)
	}
	svcApply(t, s, "s1", map[string]any{"sys": []any{svcRow{n - 7200, 40.0, 0.4, 41.0, 61.0}, svcRow{n - 6900, 60.0, 0.6, 43.0, 62.0}}})
	pts, err := s.Samples(ctx, "s1", time.Unix(n-40*86400, 0))
	if err != nil || len(pts) != 3 {
		t.Fatalf("%d points, %v", len(pts), err)
	}
	if pts[0].TS.Unix() != oldHour || pts[0].CPU != 20 || pts[0].Load != 2 || pts[0].Mem != 55 || pts[0].Disk != 71 {
		t.Errorf("hourly point: %+v", pts[0])
	}
	if pts[1].CPU != 40 || pts[2].CPU != 60 || !pts[1].TS.Before(pts[2].TS) {
		t.Errorf("raw points: %+v %+v", pts[1], pts[2])
	}
	if recent, _ := s.Samples(ctx, "s1", time.Unix(n-3*86400, 0)); len(recent) != 2 {
		t.Errorf("recent: %d", len(recent))
	}
}

func TestStateFromRowOutdated(t *testing.T) {
	st := StateFromRow(store.AgentStateRow{Installed: true, Version: ScriptVersion - 1}, true)
	if !st.Outdated {
		t.Error("an older script is outdated")
	}
	if StateFromRow(store.AgentStateRow{Installed: true, Version: ScriptVersion}, true).Outdated || StateFromRow(store.AgentStateRow{Version: 1}, true).Outdated {
		t.Error("outdated is for installed hosts running an older script only")
	}
}
