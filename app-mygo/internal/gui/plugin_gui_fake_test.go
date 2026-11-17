package gui

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

// pgFake is a stand-in plug-in manager for the interface tests.
type pgFake struct {
	acks          []pguiAck
	list          []*pgPlug
	gMCP          bool
	gCLI          bool
	staged        map[string]pguiPreview
	drafts        map[string]pguiPreview
	installs      []string // tokens installed
	draftInstalls []string
	discards      []string
	exports       []string
	calls         []string

	testRes pguiTest

	bkPrev   pguiBackupPreview
	bkErr    error
	bkApply  *pguiBackupSel
	bkExport *pguiBackupOpts
}

type pgPlug struct {
	info    pguiInfo
	d       pguiDetail
	vals    map[string]map[string]string // profile -> values
	secrets map[string]map[string]string // profile -> secrets
}

func newPgFake() *pgFake {
	f := &pgFake{staged: map[string]pguiPreview{}, drafts: map[string]pguiPreview{}, testRes: pguiTest{OK: true, Message: "token active", Took: 230 * time.Millisecond}}
	cf := &pgPlug{vals: map[string]map[string]string{"main": {"default_account": ""}}, secrets: map[string]map[string]string{}}
	cf.info = pguiInfo{ID: "cloudflare", Name: "Cloudflare", Version: "1.0.0", Description: "View and manage Cloudflare", Author: "ServerMaster",
		Source: pguiSrcBuiltin, Multi: true, Profiles: []string{"main"}, Default: "main"}
	cf.d = pguiDetail{pguiInfo: cf.info,
		Help: "## Create an API token\n\n1. Open the Cloudflare dashboard.\n2. My Profile > **API Tokens** > Create Token.\n3. Copy it into the box above.",
		Fields: []pguiField{
			{Key: "api_token", Label: "API Token", Type: "secret", Required: true, Help: "Only stored in the keychain"},
			{Key: "default_account", Label: "Default account", Type: "string", Help: "Leave empty to list"},
			{Key: "proxied", Label: "Proxy new records", Type: "bool"},
			{Key: "plan", Label: "Plan", Type: "choice", Choices: []string{"free", "pro"}, Default: "free"},
		},
		Hosts: []string{"api.cloudflare.com"}, Secrets: []string{"api_token"},
		Actions: []pguiAction{{"cloudflare.zones", "low", "List zones"}, {"cloudflare.dns_create", "medium", "Create a DNS record"}, {"cloudflare.dns_delete", "high", "Delete a DNS record"}}}
	gh := &pgPlug{vals: map[string]map[string]string{"default": {}}, secrets: map[string]map[string]string{}}
	gh.info = pguiInfo{ID: "shellbox", Name: "Shellbox", Version: "0.3.1", Description: "Runs a local helper program", Author: "someone", Homepage: "https://example.com/shellbox",
		Source: pguiSrcGit, SourceNote: "https://example.com/shellbox.git", Dangerous: true, Pending: true, Configured: true, Profiles: []string{"default"}, Default: "default"}
	gh.d = pguiDetail{pguiInfo: gh.info, Execs: []pguiExec{{Path: "bin/shellbox", SHA256: strings.Repeat("ab", 32)}},
		Hosts: []string{"api.example.com"}, Actions: []pguiAction{{"shellbox.run", "medium", "Run a job"}}}
	f.list = []*pgPlug{cf, gh}
	return f
}

func (f *pgFake) get(id string) *pgPlug {
	for _, p := range f.list {
		if p.info.ID == id {
			return p
		}
	}
	return nil
}

func (f *pgFake) sync(p *pgPlug) {
	p.d.pguiInfo = p.info
	if p.info.ID == "cloudflare" {
		p.info.Configured = p.secrets[p.info.Default]["api_token"] != ""
		p.d.pguiInfo = p.info
	}
}

func (f *pgFake) PluginList() []pguiInfo {
	var l []pguiInfo
	for _, p := range f.list {
		f.sync(p)
		l = append(l, p.info)
	}
	return l
}

func (f *pgFake) PluginDetail(id string) (pguiDetail, error) {
	p := f.get(id)
	if p == nil {
		return pguiDetail{}, errors.New("no such plugin")
	}
	f.sync(p)
	return p.d, nil
}
func (f *pgFake) PluginManifest(id string) (string, error) { return "api: 1\nid: " + id + "\n", nil }
func (f *pgFake) PluginSetEnabled(id string, on bool, ack pguiAck) error {
	f.acks = append(f.acks, ack)
	p := f.get(id)
	if on && !p.info.Configured {
		return errors.New("not configured")
	}
	p.info.Enabled, p.info.Pending = on, false
	f.calls = append(f.calls, fmt.Sprint("enable ", id, on))
	return nil
}
func (f *pgFake) PluginGlobalExpose() (bool, bool) { return f.gMCP, f.gCLI }
func (f *pgFake) PluginSetGlobalExpose(ch string, on bool) error {
	if ch == "mcp" {
		f.gMCP = on
	} else {
		f.gCLI = on
	}
	return nil
}
func (f *pgFake) PluginSetExpose(id, ch string, on bool, ack pguiAck) error {
	f.acks = append(f.acks, ack)
	p := f.get(id)
	if ch == "mcp" {
		p.info.MCP = on
	} else {
		p.info.CLI = on
	}
	f.calls = append(f.calls, fmt.Sprint("expose ", id, ch, on))
	return nil
}
func (f *pgFake) PluginAddProfile(id, name string) error {
	p := f.get(id)
	if name == "" || pguiHas(p.info.Profiles, name) {
		return errors.New("bad profile name")
	}
	p.info.Profiles = append(p.info.Profiles, name)
	p.vals[name] = map[string]string{}
	return nil
}
func (f *pgFake) PluginRenameProfile(id, from, to string) error {
	p := f.get(id)
	for i, n := range p.info.Profiles {
		if n == from {
			p.info.Profiles[i] = to
		}
	}
	p.vals[to], p.secrets[to] = p.vals[from], p.secrets[from]
	if p.info.Default == from {
		p.info.Default = to
	}
	return nil
}
func (f *pgFake) PluginDeleteProfile(id, name string) error {
	p := f.get(id)
	var l []string
	for _, n := range p.info.Profiles {
		if n != name {
			l = append(l, n)
		}
	}
	p.info.Profiles = l
	if p.info.Default == name {
		p.info.Default = l[0]
	}
	return nil
}
func (f *pgFake) PluginSetDefaultProfile(id, name string) error {
	f.get(id).info.Default = name
	return nil
}
func (f *pgFake) PluginSettings(id, profile string) (pguiValues, error) {
	p := f.get(id)
	v := pguiValues{Values: map[string]string{}, SecretSet: map[string]bool{}}
	for k, s := range p.vals[profile] {
		v.Values[k] = s
	}
	for k, s := range p.secrets[profile] {
		v.SecretSet[k] = s != ""
	}
	return v, nil
}
func (f *pgFake) PluginSaveSettings(id, profile string, values, secrets map[string]string, clear []string) error {
	p := f.get(id)
	if p.vals[profile] == nil {
		p.vals[profile] = map[string]string{}
	}
	if p.secrets[profile] == nil {
		p.secrets[profile] = map[string]string{}
	}
	for k, v := range values {
		p.vals[profile][k] = v
	}
	for k, v := range secrets {
		p.secrets[profile][k] = v
	}
	for _, k := range clear {
		delete(p.secrets[profile], k)
	}
	return nil
}
func (f *pgFake) PluginTest(id, profile string) pguiTest {
	f.calls = append(f.calls, "test "+id+"/"+profile)
	return f.testRes
}
func (f *pgFake) PluginExport(id, path string) error {
	f.exports = append(f.exports, id+"->"+path)
	return os.WriteFile(path, []byte("zip"), 0o600)
}
func (f *pgFake) PluginDelete(id string) error {
	var l []*pgPlug
	for _, p := range f.list {
		if p.info.ID != id {
			l = append(l, p)
		}
	}
	f.list = l
	return nil
}
func (f *pgFake) PluginRollback(id string) error { return nil }
func (f *pgFake) PluginInspect(src pguiSource) (pguiPreview, error) {
	key := src.Path + src.URL
	if strings.Contains(key, "bad") {
		return pguiPreview{}, errors.New("not a plugin package")
	}
	tok := "tok-" + fmt.Sprint(len(f.staged)+1)
	pv := pguiPreview{Token: tok, ID: "hello", Name: "Hello", Version: "1.0.0", Desc: "A minimal declarative plugin",
		Author: "someone", Homepage: "https://example.com", Hosts: []string{"api.example.com"}, Secrets: []string{"api_key"},
		Actions: []pguiAction{{"hello.ping", "low", "Ping"}, {"hello.set", "medium", "Set a value"}},
		Source:  pguiSourceInfo{Kind: pguiSrcZip, Name: "hello.zip", SHA256: strings.Repeat("0f", 32)}}
	if src.Kind == "git" {
		pv.Source = pguiSourceInfo{Kind: pguiSrcGit, URL: src.URL, Ref: src.Ref, Commit: "3f2a9c1d4e5b6a7988776655443322110fedcba9"}
	}
	if strings.Contains(key, "danger") {
		pv.ID, pv.Name, pv.Dangerous = "shellbox2", "Shellbox 2", true
		pv.DangerReasons = []string{"runtime: process", "ships an executable"}
		pv.Execs = []pguiExec{{Path: "bin/helper", SHA256: strings.Repeat("cd", 32)}}
		pv.ThirdParty = []pguiThird{{Name: "helper binary", URL: "https://example.com/dl/helper.tar.gz"}}
	}
	if strings.Contains(key, "update") {
		pv.Update = &pguiDiff{From: "0.9.0", Hosts: []string{"cdn.example.com"}, Actions: []string{"hello.set (medium)"}}
	}
	if strings.Contains(key, "cloudflare") {
		pv.ID, pv.Name, pv.Builtin = "cloudflare", "Cloudflare", true
	}
	f.staged[tok] = pv
	return pv, nil
}
func (f *pgFake) PluginInstall(token string, ack pguiAck) (pguiInfo, error) {
	f.acks = append(f.acks, ack)
	pv, ok := f.staged[token]
	if !ok {
		return pguiInfo{}, errors.New("unknown token")
	}
	f.installs = append(f.installs, token)
	in := pguiInfo{ID: pv.ID, Name: pv.Name, Version: pv.Version, Description: pv.Desc, Source: pv.Source.Kind, Dangerous: pv.Dangerous, Pending: true, Configured: true,
		Profiles: []string{"default"}, Default: "default"}
	f.list = append(f.list, &pgPlug{info: in, d: pguiDetail{pguiInfo: in}, vals: map[string]map[string]string{}, secrets: map[string]map[string]string{}})
	return in, nil
}
func (f *pgFake) PluginDiscard(token string) { f.discards = append(f.discards, token) }
func (f *pgFake) PluginReviewDraft(files map[string]string) (pguiPreview, error) {
	pv, ok := f.drafts[files["plugin.yaml"]]
	if !ok {
		return pguiPreview{}, errors.New("bad draft")
	}
	return pv, nil
}
func (f *pgFake) PluginInstallDraft(files map[string]string, ack pguiAck) (pguiInfo, error) {
	f.acks = append(f.acks, ack)
	pv := f.drafts[files["plugin.yaml"]]
	if strings.Contains(files["plugin.yaml"], "fail") {
		return pguiInfo{}, errors.New("boom")
	}
	f.draftInstalls = append(f.draftInstalls, pv.ID)
	return pguiInfo{ID: pv.ID, Name: pv.Name}, nil
}

func (f *pgFake) PluginBackupExport(o pguiBackupOpts, pw string) ([]byte, error) {
	f.bkExport = &o
	return []byte("VPSM-backup"), nil
}
func (f *pgFake) PluginBackupPreview(data []byte, pw string) (pguiBackupPreview, error) {
	return f.bkPrev, f.bkErr
}
func (f *pgFake) PluginBackupApply(data []byte, pw string, sel pguiBackupSel) (pguiBackupResult, error) {
	f.bkApply = &sel
	return pguiBackupResult{Message: "restored"}, nil
}
