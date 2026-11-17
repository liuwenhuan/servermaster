package store

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func qhisChat(id, scope string, kind int, title, search string, at time.Time) AIChat {
	return AIChat{ID: id, ScopeKey: scope, ScopeKind: kind, ScopeLabel: "标签 " + scope, Hosts: "host-" + id, Title: title,
		Search: search, Body: `[{"k":0,"t":"` + title + `"}]`, Created: at, Updated: at}
}

// Real file database: the conversations of every scope survive closing and opening the database again, several times,
// and never leak into another scope.
func TestQhisChatsSurviveReopenPerScope(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "sub", "v.db")
	base := time.Now().Add(-time.Hour).Truncate(time.Second)
	scopes := map[string]int{"all": 0, "1:srv-a": 1, "2:srv-a,srv-b": 2, "2:srv-a,srv-b,srv-c": 2, "1:srv-b": 1}

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	i := 0
	for key, kind := range scopes {
		for n := 0; n < 3; n++ {
			i++
			id := fmt.Sprintf("c%02d", i)
			c := qhisChat(id, key, kind, "title-"+key+"-"+fmt.Sprint(n), "text "+key, base.Add(time.Duration(i)*time.Minute))
			if err := s.SaveAIChat(ctx, c); err != nil {
				t.Fatal(err)
			}
		}
	}
	for round := 0; round < 3; round++ {
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if s, err = Open(path); err != nil {
			t.Fatalf("reopen %d: %v", round, err)
		}
		for key := range scopes {
			c, err := s.LatestAIChat(ctx, key)
			if err != nil || c.ID == "" {
				t.Fatalf("round %d scope %q: %v %+v", round, key, err, c)
			}
			if c.ScopeKey != key || !strings.HasSuffix(c.Title, "-2") {
				t.Errorf("round %d scope %q got %q (%s)", round, key, c.Title, c.ScopeKey)
			}
		}
		if c, err := s.LatestAIChat(ctx, "2:other"); err != nil || c.ID != "" {
			t.Errorf("an unknown scope found something: %+v %v", c, err)
		}
		all, err := s.SearchAIChats(ctx, "", 0)
		if err != nil || len(all) != 15 {
			t.Fatalf("round %d: %d chats, %v", round, len(all), err)
		}
	}
	// A save after a reopen keeps the creation time and moves the update.
	old, _ := s.AIChatByID(ctx, "c01")
	up := old
	up.Title, up.Updated, up.Created = "renamed", time.Now(), time.Now().Add(time.Hour)
	if err := s.SaveAIChat(ctx, up); err != nil {
		t.Fatal(err)
	}
	got, _ := s.AIChatByID(ctx, "c01")
	if got.Title != "renamed" || !got.Created.Equal(old.Created) || !got.Updated.After(old.Updated) {
		t.Errorf("update changed the wrong columns: %+v vs %+v", got, old)
	}
	if got.ScopeKey != old.ScopeKey {
		t.Errorf("scope key moved: %q -> %q", old.ScopeKey, got.ScopeKey)
	}
	s.Close()
}

func TestQhisChatsSearchAndDelete(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "v.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	at := time.Now()
	chats := []AIChat{
		qhisChat("1", "all", 0, "检查 nginx 状态", "检查 nginx 状态\n正常 deploy.sh\n", at),
		qhisChat("2", "1:x", 1, "Disk usage", "Disk usage\nUPPER Case reply\n", at.Add(time.Second)),
		qhisChat("3", "all", 0, "100% 完成", "100% 完成 a_b\n", at.Add(2*time.Second)),
		qhisChat("4", "all", 0, "plain", "plainxyz\n", at.Add(3*time.Second)),
	}
	chats[1].Hosts = "fra-db-01"
	for _, c := range chats {
		if err := s.SaveAIChat(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	find := func(q string) string {
		out, err := s.SearchAIChats(ctx, q, 50)
		if err != nil {
			t.Fatalf("%q: %v", q, err)
		}
		var ids []string
		for _, c := range out {
			ids = append(ids, c.ID)
			if c.Body != "" {
				t.Errorf("the list rows carry the body")
			}
		}
		return strings.Join(ids, ",")
	}
	for q, want := range map[string]string{
		"nginx": "1", "状态": "1", "deploy.sh": "1", "fra-db": "2", "upper case": "2", "DISK": "2",
		"100%": "3", "a_b": "3", "%": "3", "_": "3", "nginx 正常": "1", "nginx disk": "", "": "4,3,2,1",
		"不存在": "", "'; DROP TABLE ai_chat;--": "", `\`: "",
	} {
		if got := find(q); got != want {
			t.Errorf("search %q = %q, want %q", q, got, want)
		}
	}
	// Scope label is searchable too.
	if got := find("标签 1:x"); got != "2" {
		t.Errorf("scope label search = %q", got)
	}
	if err := s.DeleteAIChat(ctx, "1"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteAIChat(ctx, "nope"); err != nil {
		t.Errorf("deleting a missing chat: %v", err)
	}
	if got := find(""); got != "4,3,2" {
		t.Errorf("after delete %q", got)
	}
	if _, err := s.AIChatByID(ctx, "1"); err == nil {
		t.Error("deleted chat still there")
	}
	if err := s.ClearAIChats(ctx); err != nil {
		t.Fatal(err)
	}
	if got := find(""); got != "" {
		t.Errorf("after clear %q", got)
	}
}

// A thousand and more conversations: the list stays capped and quick, search still finds a needle, and the latest
// of a scope is the last one saved.
func TestQhisChatsLargeHistory(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "v.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	base := time.Now().Add(-24 * time.Hour)
	filler := strings.Repeat("some long answer about nginx and disk usage. ", 200) // ~9 KB of search text
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	const n = 2500
	for i := 0; i < n; i++ {
		search := filler
		if i == 1234 {
			search += " needle-ünïcode-针"
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO ai_chat(id, scope_key, scope_kind, scope_label, hosts, title, search, body, created_at, updated_at)
			VALUES(?,?,?,?,?,?,?,?,?,?)`, fmt.Sprintf("id%05d", i), fmt.Sprintf("1:s%d", i%7), 1, "仅 s", "s", fmt.Sprintf("chat %d", i), search, "[]",
			base.Unix(), base.Add(time.Duration(i)*time.Second).Unix())
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	t0 := time.Now()
	list, err := s.SearchAIChats(ctx, "", 300)
	d1 := time.Since(t0)
	if err != nil || len(list) != 300 || list[0].ID != "id02499" {
		t.Fatalf("list: %d %v first=%v", len(list), err, list[0].ID)
	}
	t0 = time.Now()
	hit, err := s.SearchAIChats(ctx, "needle-ünïcode-针", 300)
	d2 := time.Since(t0)
	if err != nil || len(hit) != 1 || hit[0].ID != "id01234" {
		t.Fatalf("needle: %v %v", hit, err)
	}
	c, err := s.LatestAIChat(ctx, "1:s3")
	if err != nil || c.ID != "id02495" {
		t.Errorf("latest of scope: %q %v", c.ID, err)
	}
	t.Logf("%d chats: list %v, search %v", n, d1, d2)
	if d1 > 2*time.Second || d2 > 3*time.Second {
		t.Errorf("too slow: list %v search %v", d1, d2)
	}
}

// Saves that race (every change of the conversation saves in the background) must not lose the last one.
func TestQhisChatsConcurrentSaves(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "v.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 30; i++ {
				c := qhisChat(fmt.Sprintf("c%d", g), "all", 0, "t", "x", time.Now())
				c.Body = fmt.Sprintf("[%d]", i)
				if err := s.SaveAIChat(ctx, c); err != nil {
					t.Error(err)
					return
				}
			}
		}()
	}
	wg.Wait()
	all, _ := s.SearchAIChats(ctx, "", 0)
	if len(all) != 8 {
		t.Fatalf("%d chats", len(all))
	}
	for g := 0; g < 8; g++ {
		c, _ := s.AIChatByID(ctx, fmt.Sprintf("c%d", g))
		if c.Body != "[29]" {
			t.Errorf("c%d body %s", g, c.Body)
		}
	}
}
