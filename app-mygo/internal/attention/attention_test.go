package attention

import (
	"encoding/json"
	"testing"
	"time"
)

var t0 = time.Date(2026, 11, 14, 10, 0, 0, 0, time.UTC)

func ev(kind, server, sig string) Event {
	return Event{Key: MakeKey(kind, server, sig), Kind: kind, Server: server, Title: kind + server}
}

func ready(string) bool { return true }

func TestHandledComesBackAfterTheProblemWentAway(t *testing.T) {
	s := New()
	off := ev(KindOffline, "a", "")
	s.Handle(off.Key, t0)
	srv := map[string]bool{"a": true}
	if s.Prune(t0, []Event{off}, srv, ready, time.Minute) || !s.Hidden(off.Key) {
		t.Fatal("while the problem lasts it stays handled")
	}
	// gone: the grace period first
	s.Prune(t0.Add(time.Second), nil, srv, ready, time.Minute)
	if !s.Hidden(off.Key) {
		t.Fatal("a short gap must not clear it")
	}
	// it came back inside the grace: still handled, and the clock restarts
	s.Prune(t0.Add(30*time.Second), []Event{off}, srv, ready, time.Minute)
	s.Prune(t0.Add(50*time.Second), nil, srv, ready, time.Minute)
	if s.Prune(t0.Add(100*time.Second), nil, srv, ready, time.Minute) {
		t.Fatal("the clock restarted when it came back")
	}
	if !s.Prune(t0.Add(111*time.Second), nil, srv, ready, time.Minute) || s.Hidden(off.Key) {
		t.Fatal("gone long enough: the record goes")
	}
}

func TestHandledIsKeptForAServerWithoutData(t *testing.T) {
	s := New()
	off := ev(KindOffline, "a", "")
	s.Handle(off.Key, t0)
	notReady := func(string) bool { return false }
	if s.Prune(t0.Add(time.Hour), nil, map[string]bool{"a": true}, notReady, 0) || !s.Hidden(off.Key) {
		t.Fatal("no monitor data yet is not a recovery")
	}
}

func TestIgnoreSurvivesRecoveryButNotANewDueDate(t *testing.T) {
	s := New()
	due := ev(KindDue, "a", "2026-11-20")
	cpu := ev(KindWarn, "a", "")
	s.Ignore(due, t0)
	s.Ignore(cpu, t0)
	srv := map[string]bool{"a": true}
	if s.Prune(t0.Add(time.Hour), nil, srv, ready, 0) || !s.Hidden(due.Key) || !s.Hidden(cpu.Key) {
		t.Fatal("ignored events stay while they are not happening")
	}
	renewed := ev(KindDue, "a", "2026-12-20")
	if !s.Prune(t0.Add(2*time.Hour), []Event{renewed}, srv, ready, 0) {
		t.Fatal("a new date changes the state")
	}
	if s.Hidden(due.Key) || s.Hidden(renewed.Key) || !s.Hidden(cpu.Key) || len(s.Visible([]Event{renewed})) != 1 {
		t.Fatalf("the renewed event must show: %+v", s.Ignored)
	}
}

func TestDeletedServersAreForgotten(t *testing.T) {
	s := New()
	s.Handle(MakeKey(KindTraffic, "gone-1", ""), t0)
	s.Ignore(ev(KindWarn, "gone-1", ""), t0)
	s.Ignore(ev(KindWarn, "kept", ""), t0)
	if !s.Prune(t0, nil, map[string]bool{"kept": true}, ready, time.Hour) || len(s.Dismissed) != 0 || len(s.Ignored) != 1 {
		t.Fatalf("%+v", s)
	}
}

func TestParseAndRoundTrip(t *testing.T) {
	if s := Parse("not json"); s.Dismissed == nil || s.Ignored == nil {
		t.Fatal("bad data is an empty state")
	}
	s := New()
	s.Ignore(ev(KindOffline, "a", ""), t0)
	s.Handle("tr-a", t0)
	b := Parse(mustJSON(t, s))
	if !b.Hidden("off-a") || !b.Hidden("tr-a") || b.IgnoredList()[0].Title != "offa" {
		t.Fatalf("%+v", b)
	}
}

func mustJSON(t *testing.T, s *State) string {
	t.Helper()
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
