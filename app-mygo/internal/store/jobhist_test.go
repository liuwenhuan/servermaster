package store

import (
	"context"
	"testing"
)

func TestListJobsForAndTrim(t *testing.T) {
	ctx := context.Background()
	s := openMem(t)
	for _, id := range []string{"a", "b", "c"} {
		if err := s.SaveServer(ctx, Server{ID: id, Alias: "srv-" + id, Host: "h" + id, Username: "u", AuthType: "agent"}); err != nil {
			t.Fatal(err)
		}
	}
	code := 3
	add := func(id string, at int64, runs map[string]string) {
		if err := s.SaveJob(ctx, Job{ID: id, Kind: "command", Title: id, Command: id, Source: "user", CreatedAt: at}); err != nil {
			t.Fatal(err)
		}
		for sid, st := range runs {
			r := JobRun{JobID: id, ServerID: sid, Status: st, StartedAt: at, EndedAt: at + 4}
			if st == "failed" {
				r.ExitCode = &code
			}
			if _, err := s.SaveJobRun(ctx, r); err != nil {
				t.Fatal(err)
			}
		}
	}
	add("j1", 100, map[string]string{"a": "ok", "b": "failed"})
	add("j2", 200, map[string]string{"b": "ok"})
	add("j3", 300, map[string]string{"c": "running"})

	list, err := s.ListJobsFor(ctx, []string{"a"}, 10, 0)
	if err != nil || len(list) != 1 || list[0].ID != "j1" || list[0].Total != 1 || list[0].OK != 1 || list[0].Servers != 2 {
		t.Fatalf("a: %+v %v", list, err)
	}
	list, _ = s.ListJobsFor(ctx, []string{"b"}, 10, 0)
	if len(list) != 2 || list[0].ID != "j2" || list[1].Failed != 1 || list[1].ExitCode != 3 || list[1].Ended-list[1].Started != 4 {
		t.Fatalf("b: %+v", list)
	}
	list, _ = s.ListJobsFor(ctx, []string{"a", "c"}, 10, 0)
	if len(list) != 2 || list[0].ID != "j3" || list[0].Pending() != 1 {
		t.Fatalf("a+c: %+v", list)
	}

	// keep the newest two, then nothing before 250
	if err := s.TrimJobs(ctx, 2, 0); err != nil {
		t.Fatal(err)
	}
	if all, _ := s.ListJobs(ctx, 10, 0); len(all) != 2 || all[1].ID != "j2" {
		t.Fatalf("keep 2: %+v", all)
	}
	if list, _ := s.ListJobsFor(ctx, []string{"a"}, 10, 0); len(list) != 0 {
		t.Fatalf("runs of a trimmed job remain: %+v", list)
	}
	if err := s.TrimJobs(ctx, 0, 250); err != nil {
		t.Fatal(err)
	}
	if all, _ := s.ListJobs(ctx, 10, 0); len(all) != 1 || all[0].ID != "j3" {
		t.Fatalf("before 250: %+v", all)
	}
}
