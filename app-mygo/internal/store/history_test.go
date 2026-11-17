package store

import (
	"context"
	"errors"
	"testing"
)

func openMem(t *testing.T) *Store {
	t.Helper()
	s, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestJobHistory(t *testing.T) {
	ctx := context.Background()
	s := openMem(t)
	for _, id := range []string{"a", "b"} {
		if err := s.SaveServer(ctx, Server{ID: id, Alias: "srv-" + id, Host: "h" + id, Username: "u", AuthType: "agent"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SaveJob(ctx, Job{ID: "j1", Kind: "command", Title: "df", Command: "df -h", Source: "user", CreatedAt: 100}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveJob(ctx, Job{ID: "j2", Kind: "template", Title: "升级", TemplateID: "upgrade", Params: map[string]any{"x": true}, Source: "assistant", CreatedAt: 200}); err != nil {
		t.Fatal(err)
	}
	zero := 0
	id1, err := s.SaveJobRun(ctx, JobRun{JobID: "j1", ServerID: "a", Status: "running", StartedAt: 100})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveJobRun(ctx, JobRun{ID: id1, JobID: "j1", ServerID: "a", Status: "ok", ExitCode: &zero, StartedAt: 100, EndedAt: 101, Output: "fine"}); err != nil {
		t.Fatal(err)
	}
	one := 1
	if _, err := s.SaveJobRun(ctx, JobRun{JobID: "j1", ServerID: "b", Status: "failed", ExitCode: &one, Output: "boom"}); err != nil {
		t.Fatal(err)
	}
	list, err := s.ListJobs(ctx, 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].ID != "j2" || list[1].Total != 2 || list[1].OK != 1 || list[1].Failed != 1 {
		t.Fatalf("list %+v", list)
	}
	if list[0].Params["x"] != true {
		t.Errorf("params %v", list[0].Params)
	}
	j, runs, err := s.GetJob(ctx, "j1")
	if err != nil || j.Command != "df -h" || len(runs) != 2 || runs[0].Alias != "srv-a" || runs[0].ExitCode == nil || *runs[0].ExitCode != 0 || runs[1].Output != "boom" {
		t.Fatalf("get %+v %+v %v", j, runs, err)
	}
	if _, _, err := s.GetJob(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("want ErrNotFound, got %v", err)
	}
	// Deleting a server cascades to its runs.
	if err := s.DeleteServer(ctx, "b"); err != nil {
		t.Fatal(err)
	}
	if _, runs, _ = s.GetJob(ctx, "j1"); len(runs) != 1 {
		t.Errorf("runs after server delete: %d", len(runs))
	}
	if err := s.PruneJobs(ctx, 150); err != nil {
		t.Fatal(err)
	}
	if list, _ = s.ListJobs(ctx, 10, 0); len(list) != 1 {
		t.Errorf("prune left %d", len(list))
	}
}

func TestTemplatesAndProviders(t *testing.T) {
	ctx := context.Background()
	s := openMem(t)
	if err := s.SaveTemplate(ctx, TemplateRow{ID: "t1", Name: "n", Risk: "low", Scripts: `{"linux":"uptime"}`}); err != nil {
		t.Fatal(err)
	}
	rows, _ := s.Templates(ctx)
	if len(rows) != 1 || rows[0].Params != "[]" {
		t.Fatalf("%+v", rows)
	}
	_ = s.DeleteTemplate(ctx, "t1")
	if rows, _ = s.Templates(ctx); len(rows) != 0 {
		t.Fatal("not deleted")
	}

	if id := s.DefaultProviderID(ctx); id != "" {
		t.Fatalf("default %q", id)
	}
	for i, id := range []string{"p1", "p2"} {
		if err := s.SaveProvider(ctx, Provider{ID: id, Kind: "openai", Name: id, BaseURL: "http://x/v1", Model: "m", Sort: i, Trusted: i == 1}); err != nil {
			t.Fatal(err)
		}
	}
	if id := s.DefaultProviderID(ctx); id != "p1" {
		t.Errorf("fallback default %q", id)
	}
	if err := s.SetDefaultProvider(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("set default of missing: %v", err)
	}
	_ = s.SetDefaultProvider(ctx, "p2")
	if id := s.DefaultProviderID(ctx); id != "p2" {
		t.Errorf("default %q", id)
	}
	p, _ := s.Provider(ctx, "p2")
	if !p.Trusted {
		t.Error("trusted lost")
	}
	_ = s.DeleteProvider(ctx, "p2")
	if id := s.DefaultProviderID(ctx); id != "p1" {
		t.Errorf("default after delete %q", id)
	}
}

func TestChatAudit(t *testing.T) {
	ctx := context.Background()
	s := openMem(t)
	if err := s.CreateChatSession(ctx, "c1", "", ""); err != nil {
		t.Fatal(err)
	}
	_ = s.AddChatMessage(ctx, "c1", "user", "hi ‹IP_1›", "")
	_ = s.AddChatMessage(ctx, "c1", "tool", "{}", `{"name":"x"}`)
	_ = s.SaveRedactEntry(ctx, "c1", "‹IP_1›", "IP", []byte{1, 2})
	msgs, _ := s.ChatMessages(ctx, "c1")
	if len(msgs) != 2 || msgs[1].ToolJSON != `{"name":"x"}` {
		t.Fatalf("%+v", msgs)
	}
	if m, _ := s.RedactEntries(ctx, "c1"); len(m["‹IP_1›"]) != 2 {
		t.Fatal("redact map")
	}
	_ = s.DeleteChatSession(ctx, "c1")
	if m, _ := s.RedactEntries(ctx, "c1"); len(m) != 0 {
		t.Fatal("map survived session")
	}
}
