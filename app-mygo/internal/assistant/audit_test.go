package assistant

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/llm"
	"github.com/vpsmaster/app-mygo/internal/store"
)

type memKeys struct {
	mu sync.Mutex
	m  map[string][]byte
}

func (k *memKeys) Get(key string) ([]byte, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if v, ok := k.m[key]; ok {
		return v, nil
	}
	return nil, errors.New("missing")
}

func (k *memKeys) Set(key string, v []byte) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.m == nil {
		k.m = map[string][]byte{}
	}
	k.m[key] = v
	return nil
}

func TestCipherRoundTrip(t *testing.T) {
	ks := &memKeys{}
	c1, err := NewKeychainCipher(ks)
	if err != nil {
		t.Fatal(err)
	}
	sealed, _ := c1.Seal([]byte("203.0.113.41"))
	if bytes.Contains(sealed, []byte("203.0.113")) {
		t.Fatal("ciphertext holds plaintext")
	}
	c2, _ := NewKeychainCipher(ks) // second instance reads the same key
	if got, err := c2.Open(sealed); err != nil || string(got) != "203.0.113.41" {
		t.Fatalf("%q %v", got, err)
	}
	sealed[len(sealed)-1] ^= 1
	if _, err := c2.Open(sealed); err == nil {
		t.Error("tampered ciphertext accepted")
	}
	if _, err := c2.Open([]byte{1}); err == nil {
		t.Error("short ciphertext accepted")
	}
	ks.m[redactKeyName] = []byte("garbage")
	if _, err := NewKeychainCipher(ks); err == nil {
		t.Error("corrupt key accepted")
	}
}

func TestAuditTrailAndHistory(t *testing.T) {
	ctx := context.Background()
	fx := loadFixture(t)
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for _, s := range fx.Servers { // job_run rows reference real servers
		if err := st.SaveServer(ctx, store.Server{ID: s.ID, Alias: s.Alias, Host: s.IP, Username: "u", AuthType: "agent"}); err != nil {
			t.Fatal(err)
		}
	}
	ex := newFakeExec(fx, &scenario{Exec: struct {
		Commands []struct {
			Server   string `json:"server"`
			Contains string `json:"contains"`
			ExitCode int    `json:"exit_code"`
			Output   string `json:"output"`
		} `json:"commands"`
	}{}})
	call := llm.ToolCall{ID: "c0", Type: "function"}
	call.Function.Name, call.Function.Arguments = "run_command",
		`{"servers":["fra-db-01"],"command":"systemctl restart app --host ‹fra-db-01.ip›","reason":"重启"}`
	model := &fakeModel{t: t, steps: []modelStep{{calls: []llm.ToolCall{call}}, {text: "好了"}}}
	cipher, _ := NewKeychainCipher(&memKeys{})
	s, err := New(ctx, Config{Scope: Scope{Kind: ScopeServer, IDs: []string{"fra-db"}}, Model: model, Executor: ex, Store: st, ProviderID: "", Cipher: cipher})
	if err != nil {
		t.Fatal(err)
	}
	for ev := range s.Turn(ctx, "重启 203.0.113.41 上的服务，密码 hunter2-Pr0d!") {
		if ev.Kind == EvConfirm {
			s.Approve(ev.ConfirmID, true)
		}
		if ev.Kind == EvError {
			t.Fatal(ev.Err)
		}
	}
	msgs, err := st.ChatMessages(ctx, s.ID())
	if err != nil {
		t.Fatal(err)
	}
	var roles []string
	var all strings.Builder
	for _, m := range msgs {
		roles = append(roles, m.Role)
		all.WriteString(m.Content + m.ToolJSON)
	}
	if got := strings.Join(roles, ","); got != "system,user,assistant,tool,tool,assistant" {
		t.Errorf("roles %s", got)
	}
	if strings.Contains(all.String(), "203.0.113.41") || strings.Contains(all.String(), "hunter2") {
		t.Errorf("real values in the audit trail:\n%s", all.String())
	}
	if !strings.Contains(all.String(), "approved c1") || !strings.Contains(msgs[1].Content, "‹fra-db-01.ip›") {
		t.Errorf("approval or redacted user message missing:\n%s", all.String())
	}
	// Every audited message is exactly what was sent to the model.
	sent := s.Sent()
	if len(sent) != 5 || sent[1].Content != msgs[1].Content || sent[1].Redacted != 2 || s.RedactedCount() < 2 {
		t.Errorf("sent %+v", sent)
	}

	// redact_map: encrypted, and no secret placeholders.
	entries, _ := st.RedactEntries(ctx, s.ID())
	if len(entries) == 0 {
		t.Fatal("no redact_map rows")
	}
	for ph, enc := range entries {
		if strings.HasSuffix(ph, ".password›") || strings.HasPrefix(ph, "‹SECRET_") {
			t.Errorf("secret placeholder persisted: %s", ph)
		}
		if bytes.Contains(enc, []byte("203.0.113")) {
			t.Errorf("%s stored in clear", ph)
		}
	}
	if enc, ok := entries["‹fra-db-01.ip›"]; !ok {
		t.Error("ip mapping not stored")
	} else if v, err := cipher.Open(enc); err != nil || string(v) != "203.0.113.41" {
		t.Errorf("decrypt %q %v", v, err)
	}

	// The run shows up in the execution history as an assistant job.
	jobs, _ := st.ListJobs(ctx, 10, 0)
	if len(jobs) != 1 || jobs[0].Source != "assistant" || jobs[0].OK != 1 || jobs[0].Command != "systemctl restart app --host 203.0.113.41" {
		t.Fatalf("history %+v", jobs)
	}
}
