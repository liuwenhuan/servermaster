package mgr

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/actions"
)

// data.import with plugins: the model-facing way to restore plugin configuration. Existing tokens are kept unless
// overwrite_plugin_secrets is set; the approval text says so; the password never reaches the audit trail.
func TestPlmgDataImportPluginsAndOverwrite(t *testing.T) {
	src := plmgCFSource(t)
	file := filepath.Join(t.TempDir(), "b.vpsm")
	if err := os.WriteFile(file, plmgSealed(t, src), 0o600); err != nil {
		t.Fatal(err)
	}
	setup := func() *plmgRig {
		dst := plmgCF(t)
		plmgConfigure(t, dst, "cloudflare", "default", "DST-own-token")
		return dst
	}
	tok := func(r *plmgRig, p string) string {
		b, _ := r.Core.Keychain().Get(secretKey("cloudflare", p, "api_token"))
		return string(b)
	}
	run := func(dst *plmgRig, args map[string]any) (actions.Result, string, error) {
		args["path"], args["password"] = file, plmgBackupPW
		raw, _ := json.Marshal(args)
		var described string
		c := actions.Caller{Source: "cli", Approve: func(_ context.Context, rq actions.Request) error { described = rq.Describe; return nil }}
		res, err := dst.Reg.Call(plmgCtx, c, "data.import", raw)
		return res, described, err
	}

	// without the plugins parameter nothing of the plugins comes
	dst := setup()
	if _, _, err := run(dst, map[string]any{}); err != nil {
		t.Fatal(err)
	}
	if tok(dst, "work") != "" || tok(dst, "default") != "DST-own-token" {
		t.Fatal("plugins were restored without being asked for")
	}

	// named: the missing token comes, the existing one is kept
	dst = setup()
	res, described, err := run(dst, map[string]any{"plugins": []string{"cloudflare"}})
	if err != nil {
		t.Fatal(err)
	}
	if tok(dst, "default") != "DST-own-token" || tok(dst, "work") != plmgTok2 {
		t.Fatalf("tokens: %q %q", tok(dst, "default"), tok(dst, "work"))
	}
	if strings.Contains(described, "替换") {
		t.Fatalf("the approval text claims an overwrite: %s", described)
	}
	if d, _ := dst.M.Detail(plmgCtx, "cloudflare"); d.Enabled {
		t.Fatal("restored plugin was enabled")
	}
	b, _ := json.Marshal(res.Data)
	if strings.Contains(string(b), "SEC-cf") || strings.Contains(string(b), "DST-own") {
		t.Fatalf("a token is in the result: %s", b)
	}

	// overwrite: the token of the file replaces the one here, and the approval says so
	dst = setup()
	_, described, err = run(dst, map[string]any{"plugins": []string{"cloudflare"}, "overwrite_plugin_secrets": true})
	if err != nil {
		t.Fatal(err)
	}
	if tok(dst, "default") != plmgTok1 {
		t.Fatalf("overwrite: %q", tok(dst, "default"))
	}
	if !strings.Contains(described, "会替换这些插件现有的令牌") || !strings.Contains(described, "cloudflare") {
		t.Fatalf("approval text: %s", described)
	}
	dst.Host.mu.Lock()
	defer dst.Host.mu.Unlock()
	for _, e := range dst.Host.Events {
		if strings.Contains(e.Args, plmgBackupPW) || strings.Contains(e.Args, "SEC-cf") || strings.Contains(e.Err, plmgBackupPW) {
			t.Fatalf("a secret reached the audit trail: %+v", e)
		}
	}
}
