package mgr

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/actions"
)

// plmgSubmitHost is a Host that also takes drafts, as the GUI does.
type plmgSubmitHost struct {
	*plmgHost
	drafts []actions.PluginDraft
}

func (h *plmgSubmitHost) PluginDraftSubmitted(_ context.Context, d actions.PluginDraft) error {
	h.drafts = append(h.drafts, d)
	return nil
}

func plmgFiles(manifest string) string {
	b, _ := json.Marshal(map[string]any{"files": map[string]string{"plugin.yaml": manifest}})
	return string(b)
}

func TestPlmgValidateReportsFindingsAndWritesNothing(t *testing.T) {
	r := plmgNew(t)
	good := strings.Replace(plmgManifest, "id: plmgdemo", "id: plmgnew", 1)
	res, err := plmgCall(r, "assistant", "plugin.validate", plmgFiles(good))
	if err != nil {
		t.Fatal(err)
	}
	v := res.Data.(actions.PluginValidation)
	if !v.OK || v.ID != "plmgnew" || v.Dangerous {
		t.Fatalf("good: %+v", v)
	}
	bad := strings.Replace(good, "secrets: [api_token]", "secrets: []", 1)
	bad = strings.Replace(bad, "https://api.plmg.test/who", "http://evil.example/who", 1)
	res, err = plmgCall(r, "assistant", "plugin.validate", plmgFiles(bad))
	if err != nil {
		t.Fatal(err)
	}
	if v = res.Data.(actions.PluginValidation); v.OK || v.Errors == 0 {
		t.Fatalf("bad manifest accepted: %+v", v)
	}
	if _, err := os.Stat(r.M.pk.Dir("plmgnew")); err == nil {
		t.Fatal("validate wrote the plugin")
	}
	if _, err := plmgCall(r, "assistant", "plugin.validate", `{"files":{"README.md":"x"}}`); err == nil {
		t.Fatal("files without plugin.yaml accepted")
	}
}

func TestPlmgSchemaGivesSpecAndExamples(t *testing.T) {
	r := plmgNew(t)
	res, err := plmgCall(r, "assistant", "plugin.schema", `{}`)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(res.Data)
	for _, want := range []string{`"spec"`, `"json_schema"`, `"examples"`, `"guide"`} {
		if !strings.Contains(string(b), want) {
			t.Fatalf("schema lacks %s", want)
		}
	}
}

func TestPlmgSubmitOnlyShowsACardAndInstallsNothing(t *testing.T) {
	r := plmgNew(t)
	host := &plmgSubmitHost{plmgHost: r.Host}
	r.Reg = actions.Default(&actions.Env{Core: r.Core, Host: host, Plugins: r.M})
	good := strings.Replace(plmgManifest, "id: plmgdemo", "id: plmgnew", 1)
	asked := 0
	c := actions.Caller{Source: "assistant", Approve: func(_ context.Context, rq actions.Request) error {
		asked++ // submit is low risk: the card in the chat is the only question
		return nil
	}}
	res, err := r.Reg.Call(plmgCtx, c, "plugin.submit", json.RawMessage(plmgFiles(good)))
	if err != nil {
		t.Fatal(err)
	}
	if asked != 0 || len(host.drafts) != 1 || host.drafts[0].ID != "plmgnew" || host.drafts[0].Dangerous {
		t.Fatalf("asked %d drafts %+v", asked, host.drafts)
	}
	data := res.Data.(map[string]any)
	if data["status"] != "waiting_for_user" {
		t.Fatalf("%v", data)
	}
	if _, err := r.M.Detail(plmgCtx, "plmgnew"); err == nil {
		t.Fatal("submit installed the plugin")
	}
	if _, err := os.Stat(r.M.pk.Dir("plmgnew")); err == nil {
		t.Fatal("submit wrote the plugin to disk")
	}
	// the user's confirmation installs it, not enabled; the assistant has no way to do either
	cand, err := r.M.CandidateFromDraft(host.drafts[0].Files)
	if err != nil {
		t.Fatal(err)
	}
	s, err := r.M.Install(plmgCtx, cand, false)
	if err != nil || s.Enabled || s.Source != SourceAI {
		t.Fatalf("%+v %v", s, err)
	}
	// the audit line does not carry the files
	r.Host.mu.Lock()
	defer r.Host.mu.Unlock()
	for _, e := range r.Host.Events {
		if e.Action == "plugin.submit" && strings.Contains(e.Args, "api.plmg.test") {
			t.Fatalf("the files are in the audit trail: %s", e.Args)
		}
	}
}

func TestPlmgSubmitRefusesBadDraftsAndPlaceholders(t *testing.T) {
	r := plmgNew(t)
	host := &plmgSubmitHost{plmgHost: r.Host}
	r.Reg = actions.Default(&actions.Env{Core: r.Core, Host: host, Plugins: r.M})
	c := actions.Caller{Source: "assistant", Approve: func(context.Context, actions.Request) error { return nil }}
	call := func(files string) error {
		_, err := r.Reg.Call(plmgCtx, c, "plugin.submit", json.RawMessage(files))
		return err
	}
	if err := call(plmgFiles(strings.Replace(plmgManifest, "id: plmgdemo", "id: plmgnew", 1) + "\n# token ‹SECRET_1›\n")); err == nil || !strings.Contains(err.Error(), "secret placeholder") {
		t.Fatalf("placeholder: %v", err)
	}
	if err := call(plmgFiles("api: 1\nid: x\n")); err == nil {
		t.Fatal("an invalid manifest was submitted")
	}
	// an official plugin's id cannot be proposed
	if err := call(plmgFiles(plmgManifest)); err == nil {
		t.Fatal("a draft with the id of an official plugin")
	}
	if len(host.drafts) != 0 {
		t.Fatalf("drafts shown: %d", len(host.drafts))
	}
	// without a window to show the card the action says so
	r2 := plmgNew(t)
	if _, err := plmgCall(r2, "assistant", "plugin.submit", plmgFiles(strings.Replace(plmgManifest, "id: plmgdemo", "id: plmgnew", 1))); err == nil {
		t.Fatal("submit succeeded without anyone to show it to")
	}
}
