package core

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/store"
)

// Since the app's window shows real values, a stored answer can hold a server password as itself. The masked history
// (actions: assistant, MCP, CLI) hides it; the plain form (the app's window) gives the texts as stored, only the secret
// placeholders whose values were never stored become the mark.
func TestSentHistoryPlainAndKnownSecrets(t *testing.T) {
	ctx := context.Background()
	c, _ := newTestCore(t)
	if _, err := c.SaveServer(ctx, store.Server{ID: "db", Alias: "db", Host: "203.0.113.41", Port: 22, Username: "root", AuthType: "password"}, Credentials{Password: "Srv-Pw-778"}); err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	saveChat(t, c, "c1", "1:db", t0,
		map[string]any{"k": ChatKindUser, "t": "登录 db，口令 Srv-Pw-778，再用 ‹SECRET_1› 试试", "at": t0.Unix()},
		map[string]any{"k": ChatKindConfirm, "c": "mysql -pSrv-Pw-778 -h 203.0.113.41", "z": "ran"},
		map[string]any{"k": ChatKindText, "t": "用 Srv-Pw-778 登录成功"},
	)
	masked, err := c.SentMessages(ctx, HistoryQuery{})
	if err != nil || len(masked) != 1 {
		t.Fatalf("%v %+v", err, masked)
	}
	if strings.Contains(masked[0].Text, "Srv-Pw-778") || masked[0].Omitted < 2 {
		t.Fatalf("masked: %+v", masked[0])
	}
	ex, _ := c.SentExchange(ctx, "c1", 0)
	if b, _ := json.Marshal(ex); strings.Contains(string(b), "Srv-Pw-778") {
		t.Fatalf("masked exchange: %s", b)
	}

	plain, _ := c.SentMessages(ctx, HistoryQuery{Plain: true})
	if len(plain) != 1 || plain[0].Text != "登录 db，口令 Srv-Pw-778，再用 ‹密码已省略› 试试" || plain[0].Omitted != 1 {
		t.Fatalf("plain: %+v", plain)
	}
	lx, err := c.SentExchangeLocal(ctx, "c1", 0)
	if err != nil {
		t.Fatal(err)
	}
	if lx.Question != plain[0].Text || len(lx.Answer) != 2 || !strings.Contains(lx.Answer[0].Text, "mysql -pSrv-Pw-778 -h 203.0.113.41") || lx.Answer[1].Text != "用 Srv-Pw-778 登录成功" {
		t.Fatalf("local exchange: %+v", lx)
	}
	// hiding works on the plain list too (the key is the masked text)
	if err := c.HideSentMessage(ctx, "c1", 0); err != nil {
		t.Fatal(err)
	}
	if l, _ := c.SentMessages(ctx, HistoryQuery{Plain: true}); len(l) != 0 {
		t.Fatalf("hidden message still listed: %+v", l)
	}
}
