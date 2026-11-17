package actions

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/core"
)

func TestServerCredentialStatus(t *testing.T) {
	e, _, sec := testEnv(t)
	const pw = "never-in-the-result"
	if err := sec.Set(core.SecretKey("web-1", "password"), []byte(pw)); err != nil {
		t.Fatal(err)
	}
	r := mustCall(t, e, "server.credential_status", `{}`)
	b, _ := json.Marshal(r)
	if strings.Contains(string(b), pw) {
		t.Fatalf("a credential in the result: %s", b)
	}
	d := r.Data.(map[string]any)
	if d["missing"] != 1 || d["unknown"] != 0 {
		t.Fatalf("data %v", d)
	}
	one := mustCall(t, e, "server.credential_status", `{"alias":"db-1"}`).Data.(map[string]any)["servers"].([]map[string]any)
	if len(one) != 1 || one[0]["state"] != core.CredMissing || one[0]["missing"] != "password" {
		t.Fatalf("db-1: %v", one)
	}
}
