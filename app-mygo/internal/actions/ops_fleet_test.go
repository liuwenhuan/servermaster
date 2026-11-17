package actions

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/core"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// TestOpsFleet runs a command and a template for real on the alpine container of the dev fleet; it skips when the
// fleet is not there.
func TestOpsFleet(t *testing.T) {
	key, err := filepath.Abs(filepath.Join("..", "..", "..", "dev", "keys", "id_ed25519"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := filepath.EvalSymlinks(key); err != nil {
		t.Skip("dev fleet key not found")
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "f.db"))
	if err != nil {
		t.Fatal(err)
	}
	c := core.New(core.Options{Store: st, Secrets: &core.MemSecrets{}, Background: time.Hour})
	t.Cleanup(func() { c.Close(); st.Close() })
	if err := st.SaveServer(context.Background(), store.Server{ID: "alpine", Alias: "alpine", Host: "127.0.0.1", Port: 2204, Username: "root", AuthType: "key", KeyPath: key}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}
	r := Default(&Env{Core: c, Host: &fakeHost{}})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	res, err := r.Call(ctx, approveAll(new(int)), "ops.run_command", json.RawMessage(`{"servers":["alpine"],"command":"echo hello-ops; exit 3"}`))
	if err != nil {
		if strings.Contains(err.Error(), "connect") || strings.Contains(err.Error(), "refused") {
			t.Skip("fleet not reachable")
		}
		t.Fatal(err)
	}
	b, _ := json.Marshal(res.Data)
	var got struct {
		Results []opsEntry `json:"results"`
	}
	_ = json.Unmarshal(b, &got)
	if len(got.Results) != 1 {
		t.Fatalf("%s", b)
	}
	e := got.Results[0]
	if e.Status == "failed" && e.ExitCode == nil {
		t.Skipf("fleet not reachable: %s", e.Error)
	}
	if e.ExitCode == nil || *e.ExitCode != 3 || !strings.Contains(e.Output, "hello-ops") {
		t.Errorf("unexpected result %s", b)
	}
}
