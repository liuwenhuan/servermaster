package jobs

import (
	"context"
	"strings"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/sshx"
	"github.com/vpsmaster/app-mygo/internal/store"
)

func TestRecorderWritesHistory(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ids := []string{"a", "b", "c"}
	for _, id := range ids {
		if err := st.SaveServer(ctx, store.Server{ID: id, Alias: "s-" + id, Host: id, Username: "u", AuthType: "agent"}); err != nil {
			t.Fatal(err)
		}
	}
	exec := func(ctx context.Context, tg sshx.Target, cmd string, stdin []byte, out func([]byte)) (sshx.ExecResult, error) {
		if tg.ID == "b" {
			return sshx.ExecResult{ExitCode: 3, Stdout: []byte("bad")}, nil
		}
		return sshx.ExecResult{Stdout: []byte(strings.Repeat("x", 40<<10))}, nil
	}
	items := []Item{
		{ServerID: "a", Target: sshx.Target{ID: "a"}, Command: "x"},
		{ServerID: "b", Target: sshx.Target{ID: "b"}, Command: "x"},
		{ServerID: "c", Target: sshx.Target{ID: "c"}, Skip: "不适用"},
	}
	rec, err := NewRecorder(ctx, st, store.Job{ID: "j1", Kind: "command", Title: "x", Command: "x"}, ids)
	if err != nil {
		t.Fatal(err)
	}
	run := Start(exec, items, Options{Concurrency: 1})
	for range rec.Wrap(run.Events()) {
	}
	j, runs, err := st.GetJob(ctx, "j1")
	if err != nil || j.Source != "user" || len(runs) != 3 {
		t.Fatalf("%+v %d %v", j, len(runs), err)
	}
	want := map[string]string{"a": "ok", "b": "failed", "c": "skipped"}
	for _, r := range runs {
		if r.Status != want[r.ServerID] {
			t.Errorf("%s status %s want %s", r.ServerID, r.Status, want[r.ServerID])
		}
		if r.ServerID == "b" && (r.ExitCode == nil || *r.ExitCode != 3 || r.Output != "bad") {
			t.Errorf("b run %+v", r)
		}
		if r.ServerID == "a" && len(r.Output) > storedOutput+64 {
			t.Errorf("output not truncated: %d", len(r.Output))
		}
		if r.ServerID == "c" && r.Output != "不适用" {
			t.Errorf("skip reason %q", r.Output)
		}
	}
}

func TestRecorderFinishCancelsLeftovers(t *testing.T) {
	ctx := context.Background()
	st, _ := store.Open(":memory:")
	defer st.Close()
	_ = st.SaveServer(ctx, store.Server{ID: "a", Alias: "a", Host: "h", Username: "u", AuthType: "agent"})
	rec, err := NewRecorder(ctx, st, store.Job{ID: "j", Kind: "command", Title: "t"}, []string{"a"})
	if err != nil {
		t.Fatal(err)
	}
	rec.Finish()
	rec.Finish()
	_, runs, _ := st.GetJob(ctx, "j")
	if runs[0].Status != "cancelled" {
		t.Errorf("status %s", runs[0].Status)
	}
}
