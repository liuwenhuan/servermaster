package files

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/risk"
)

func fcoreWrite(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func fcoreAddOne(t *testing.T, s *Set, p string) Attachment {
	t.Helper()
	got, errs := s.Add(p)
	if len(errs) > 0 || len(got) != 1 {
		t.Fatalf("add %s: %v", p, errs)
	}
	return got[0]
}

func TestFcoreNames(t *testing.T) {
	for in, want := range map[string]string{
		"/home/alice/secret/a.conf": "a.conf",
		`C:\Users\bob\x.txt`:        "x.txt",
		"a\nb":                      `a\nb`,
		"x\x1b[31m.txt":             `x\x1b[31m.txt`,
		"evil\u202egpj.exe":         `evil\u202egpj.exe`,
		"":                          "file",
		"/dir/":                     "file",
		strings.Repeat("长", 300):    strings.Repeat("长", 120) + "…",
	} {
		if got := DisplayName(in); got != want {
			t.Errorf("DisplayName(%q) = %q, want %q", in, got, want)
		}
	}
	for in, want := range map[string]string{
		"a.conf":           "a.conf",
		"/etc/passwd":      "passwd",
		"-rf":              "_-rf",
		".bashrc":          "_.bashrc",
		"a b;rm -rf $x.sh": "a_b_rm_-rf__x.sh",
		"a\nb`id`.txt":     "a_b_id_.txt",
		"..":               "file",
		"  ":               "file",
		"x*?.txt":          "x__.txt",
		"name with 空格.txt": "name_with_空格.txt",
		"a\u202eb.txt":     "a_b.txt",
	} {
		if got := RemoteName(in); got != want {
			t.Errorf("RemoteName(%q) = %q, want %q", in, got, want)
		}
	}
	long := RemoteName(strings.Repeat("长", 100) + ".tar.gz")
	if len(long) > 120 || !strings.HasSuffix(long, ".gz") {
		t.Errorf("long name: %d bytes %q", len(long), long)
	}
}

func TestFcoreAddFileAndIDs(t *testing.T) {
	dir := t.TempDir()
	s := NewSet(Limits{})
	a := fcoreAddOne(t, s, fcoreWrite(t, dir, "sub/nginx.conf", "server {}\n"))
	b := fcoreAddOne(t, s, fcoreWrite(t, dir, "b.log", "x\n"))
	if a.ID != "f1" || b.ID != "f2" {
		t.Errorf("ids %s %s", a.ID, b.ID)
	}
	if a.Name != "nginx.conf" || a.Kind != KindConfig || a.Level != L1 || a.HardDeny || len(a.SHA256) != 64 || a.Short() != a.SHA256[:12] {
		t.Errorf("attachment %+v", a)
	}
	if mv := a.ModelView(); mv["name"] != "nginx.conf" || strings.Contains(mv["name"].(string), dir) {
		t.Errorf("model view %v", mv)
	} else if _, has := mv["path"]; has {
		t.Error("model view has a path")
	}
	// same file again: the same attachment
	again := fcoreAddOne(t, s, a.Path)
	if again.ID != a.ID || len(s.List()) != 2 {
		t.Errorf("duplicate add: %s, %d attachments", again.ID, len(s.List()))
	}
	if !s.Remove("f1") || s.Remove("f1") {
		t.Error("remove")
	}
	c := fcoreAddOne(t, s, fcoreWrite(t, dir, "c.txt", "c"))
	if c.ID != "f3" { // ids are not reused
		t.Errorf("id after remove: %s", c.ID)
	}
	if _, errs := s.Add(filepath.Join(dir, "nope")); len(errs) != 1 || !errors.Is(errs[0], ErrNotExist) {
		t.Errorf("missing: %v", errs)
	}
}

func TestFcoreSymlinkAndSpecial(t *testing.T) {
	dir := t.TempDir()
	real := fcoreWrite(t, dir, "real/data.csv", "a,b\n1,2\n")
	link := filepath.Join(dir, "link.csv")
	if err := os.Symlink(real, link); err != nil {
		t.Skip("no symlinks")
	}
	s := NewSet(Limits{})
	a := fcoreAddOne(t, s, link)
	rp, _ := filepath.EvalSymlinks(real)
	if !a.Linked || a.Path != rp || a.GivenPath != link || a.Name != "data.csv" {
		t.Errorf("link: %+v", a)
	}
	// a device
	if _, errs := s.Add("/dev/null"); len(errs) != 1 || !errors.Is(errs[0], ErrSpecial) {
		t.Errorf("/dev/null: %v", errs)
	}
}

func TestFcoreLimits(t *testing.T) {
	dir := t.TempDir()
	s := NewSet(Limits{MaxFile: 10, MaxTotal: 15})
	if _, errs := s.Add(fcoreWrite(t, dir, "big", strings.Repeat("x", 11))); len(errs) != 1 || !errors.Is(errs[0], ErrTooLarge) {
		t.Errorf("too large: %v", errs)
	}
	fcoreAddOne(t, s, fcoreWrite(t, dir, "a", strings.Repeat("a", 9)))
	if _, errs := s.Add(fcoreWrite(t, dir, "b", strings.Repeat("b", 9))); len(errs) != 1 || !errors.Is(errs[0], ErrTotalTooLarge) {
		t.Errorf("total: %v", errs)
	}
	if s.Total() != 9 {
		t.Errorf("total %d", s.Total())
	}
	// one bad path does not stop the others
	got, errs := s.Add(filepath.Join(dir, "missing"), fcoreWrite(t, dir, "c", "c"))
	if len(got) != 1 || len(errs) != 1 {
		t.Errorf("partial: %v %v", got, errs)
	}
	l := LimitsFrom(func(k string) string {
		return map[string]string{SettingMaxFileMB: "5", SettingMaxTotalMB: "7", SettingMaxDirFiles: "9"}[k]
	})
	if l.MaxFile != 5<<20 || l.MaxTotal != 7<<20 || l.MaxDirFiles != 9 || l.MaxListed != 200 {
		t.Errorf("limits %+v", l)
	}
	if d := LimitsFrom(func(string) string { return "junk" }); d.MaxFile != 200<<20 {
		t.Errorf("default limits %+v", d)
	}
}

func TestFcoreDirectory(t *testing.T) {
	dir := t.TempDir()
	site := filepath.Join(dir, "site")
	fcoreWrite(t, site, "index.html", "<h1>x</h1>")
	fcoreWrite(t, site, "css/a.css", "a{}")
	fcoreWrite(t, site, ".git/config", "x")
	fcoreWrite(t, site, "node_modules/m/i.js", "x")
	fcoreWrite(t, site, "logs/app.log", "x")
	if err := os.Symlink("/etc/passwd", filepath.Join(site, "pw")); err != nil {
		t.Skip("no symlinks")
	}
	s := NewSet(Limits{})
	a := fcoreAddOne(t, s, site)
	if a.Kind != KindDir || a.Dir == nil || a.Dir.FileCount != 2 || a.Dir.Excluded != 3 || a.Dir.Skipped != 1 {
		t.Fatalf("dir %+v %+v", a, a.Dir)
	}
	if a.Dir.Files[0].Rel != "css/a.css" || a.Dir.Files[1].Rel != "index.html" {
		t.Errorf("files %v", a.Dir.Files)
	}
	if a.Size != int64(len("a{}")+len("<h1>x</h1>")) {
		t.Errorf("size %d", a.Size)
	}
	sum, err := s.Inspect(a.ID)
	if err != nil || sum.EntriesTotal != 2 || len(sum.Entries) != 2 {
		t.Errorf("inspect dir: %+v %v", sum, err)
	}
	if err := s.SetLevel(a.ID, L2); !errors.Is(err, ErrLevel) {
		t.Errorf("dir L2: %v", err)
	}
	// a new file in the directory changes the manifest hash
	b, err := s.Bind(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	fcoreWrite(t, site, "new.txt", "n")
	if err := s.Verify(a.ID, b); !errors.Is(err, ErrChanged) {
		t.Errorf("verify dir after change: %v", err)
	}
	if err := s.Recheck(a.ID); !errors.Is(err, ErrStale) {
		t.Errorf("recheck dir: %v", err)
	}
	// too many files, and the listing cut
	s2 := NewSet(Limits{MaxDirFiles: 2})
	if _, errs := s2.Add(site); len(errs) != 1 || !errors.Is(errs[0], ErrTooManyFiles) {
		t.Errorf("too many: %v", errs)
	}
	s3 := NewSet(Limits{MaxListed: 1})
	if d := fcoreAddOne(t, s3, site); !d.Dir.Truncated || len(d.Dir.Files) != 1 || d.Dir.FileCount != 3 {
		t.Errorf("listing %+v", d.Dir)
	}
}

func TestFcoreHardDeny(t *testing.T) {
	dir := t.TempDir()
	s := NewSet(Limits{})
	key := "-----BEGIN OPENSSH PRIVATE KEY-----\nabc\n-----END OPENSSH PRIVATE KEY-----\n"
	cases := map[string]string{
		".env":                           "A=1\n",
		"prod.env":                       "A=1\n",
		"id_rsa":                         "x",
		"id_ed25519.pub":                 "ssh-ed25519 AAAA",
		"vault.kdbx":                     "x",
		"innocent.txt":                   key,
		"deploy.pem":                     "-----BEGIN RSA PRIVATE KEY-----\nx\n",
		"sa.json":                        `{"type":"service_account","private_key":"-----BEGIN PRIVATE KEY-----\nabc"}`,
		"home/u/.aws/credentials":        "[default]\naws_access_key_id=A\n",
		"home/u/.config/gcloud/creds.db": "x",
		"home/u/.ssh/id_custom":          "x",
		"x/credentials":                  "[default]\naws_secret_access_key = abc\n",
		"Login Data":                     "x",
		"terraform.tfstate":              "{}",
	}
	for name, body := range cases {
		a := fcoreAddOne(t, s, fcoreWrite(t, dir, name, body))
		if !a.HardDeny || a.DenyWhy == "" {
			t.Errorf("%s not hard-denied", name)
			continue
		}
		if err := s.SetLevel(a.ID, L2); !errors.Is(err, ErrHardDeny) {
			t.Errorf("%s L2: %v", name, err)
		}
		if err := s.SetLevel(a.ID, L3); !errors.Is(err, ErrHardDeny) {
			t.Errorf("%s L3: %v", name, err)
		}
		if err := s.SetLevel(a.ID, L0); err != nil {
			t.Errorf("%s L0: %v", name, err)
		}
		if _, err := s.Inspect(a.ID); !errors.Is(err, ErrHardDeny) {
			t.Errorf("%s inspect: %v", name, err)
		}
		if _, err := Peek(a, PeekOptions{}); !errors.Is(err, ErrHardDeny) {
			t.Errorf("%s peek: %v", name, err)
		}
	}
	for name, body := range map[string]string{
		"home/u/.ssh/config":      "Host a\n  HostName 1.2.3.4\n",
		"home/u/.ssh/known_hosts": "a ssh-ed25519 AAAA",
		"notes.txt":               "mention of PRIVATE KEY without a header\n",
		"envoy.yaml":              "a: 1\n",
	} {
		if a := fcoreAddOne(t, s, fcoreWrite(t, dir, name, body)); a.HardDeny {
			t.Errorf("%s wrongly hard-denied: %s", name, a.DenyWhy)
		}
	}
	// the private key is typed as a key
	if why, ok := CheckHardDeny("/x/y.txt", []byte(key)); !ok || why == "" {
		t.Error("CheckHardDeny content")
	}
}

func TestFcoreKinds(t *testing.T) {
	for name, want := range map[string]struct {
		head string
		kind Kind
	}{
		"error.log":   {"x", KindLog},
		"error.log.1": {"x", KindLog},
		"a.csv":       {"a,b", KindCSV},
		"a.json":      {"{}", KindJSON},
		"a.yaml":      {"a: 1", KindYAML},
		"cmd.yaml":    {"spec: 2\nid: x\n", KindTemplate},
		"a.tar.gz":    {"\x1f\x8b", KindArchive},
		"a.zip":       {"PK\x03\x04", KindArchive},
		"a.deb":       {"!<arch>", KindPackage},
		"a.rpm":       {"\xed\xab", KindPackage},
		"shot":        {"\x89PNG\r\n", KindImage},
		"doc":         {"%PDF-1.4", KindPDF},
		"run.sh":      {"echo", KindScript},
		"tool":        {"#!/usr/bin/env python3\nprint()", KindScript},
		"nginx.conf":  {"events {}", KindConfig},
		"config":      {"Host a\n  HostName b\n", KindSSHConfig},
		"config.txt":  {"hello", KindText},
		"backup.vpsm": {"VPSM", KindBackup},
		"x.bin":       {"\x00\x01", KindOther},
		"k.txt":       {"-----BEGIN PRIVATE KEY-----", KindKey},
		"notes.md":    {"# hi", KindText},
		"sshd_config": {"Port 22", KindConfig},
	} {
		if got := DetectKind(name, []byte(want.head)); got != want.kind {
			t.Errorf("DetectKind(%q) = %s, want %s", name, got, want.kind)
		}
	}
}

func TestFcoreLevels(t *testing.T) {
	dir := t.TempDir()
	s := NewSet(Limits{})
	txt := fcoreAddOne(t, s, fcoreWrite(t, dir, "a.log", "x\n"))
	img := fcoreAddOne(t, s, fcoreWrite(t, dir, "s.png", "\x89PNG\r\n\x1a\nxx"))
	zp := fcoreAddOne(t, s, fcoreWrite(t, dir, "a.zip", "PK\x03\x04"))
	for _, c := range []struct {
		id string
		l  Level
		ok bool
	}{{txt.ID, L2, true}, {txt.ID, L3, true}, {txt.ID, L4, false}, {txt.ID, L0, true}, {img.ID, L2, false}, {img.ID, L4, true}, {zp.ID, L2, false}, {zp.ID, L1, true}, {"f99", L1, false}} {
		err := s.SetLevel(c.id, c.l)
		if (err == nil) != c.ok {
			t.Errorf("SetLevel(%s,%s) = %v", c.id, c.l, err)
		}
	}
	if g, _ := s.Get(img.ID); g.Level != L4 {
		t.Errorf("level %v", g.Level)
	}
}

func TestFcoreRecheckAndRestore(t *testing.T) {
	dir := t.TempDir()
	s := NewSet(Limits{})
	p := fcoreWrite(t, dir, "a.conf", "one\n")
	a := fcoreAddOne(t, s, p)
	if err := s.Recheck(a.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := s.PathFor(a.ID); err != nil || got != a.Path {
		t.Errorf("PathFor %q %v", got, err)
	}
	gen, err := s.AddGenerated("new.conf", []byte("g\n"))
	if err != nil || !gen.Generated || gen.Path != "" {
		t.Fatalf("generated %+v %v", gen, err)
	}
	if _, err := s.PathFor(gen.ID); !errors.Is(err, ErrNoSuchAttachment) {
		t.Errorf("PathFor generated: %v", err)
	}
	if b, err := s.Content(gen.ID); err != nil || string(b) != "g\n" {
		t.Errorf("content %q %v", b, err)
	}
	metas := s.Metas()
	// same size, different content, later mtime
	os.WriteFile(p, []byte("two\n"), 0o644)
	os.Chtimes(p, time.Now().Add(time.Hour), time.Now().Add(time.Hour))
	if err := s.Recheck(a.ID); !errors.Is(err, ErrStale) {
		t.Errorf("changed: %v", err)
	}
	if g, _ := s.Get(a.ID); !g.Stale {
		t.Error("not marked stale")
	}
	if _, err := s.PathFor(a.ID); !errors.Is(err, ErrStale) {
		t.Errorf("PathFor stale: %v", err)
	}
	// only touched: still valid
	os.WriteFile(p, []byte("one\n"), 0o644)
	os.Chtimes(p, time.Now().Add(2*time.Hour), time.Now().Add(2*time.Hour))
	if err := s.Recheck(a.ID); err != nil {
		t.Errorf("touched only: %v", err)
	}
	// removed
	os.Remove(p)
	if err := s.Recheck(a.ID); !errors.Is(err, ErrStale) {
		t.Errorf("removed: %v", err)
	}
	// a reopened session
	os.WriteFile(p, []byte("one\n"), 0o644)
	s2 := NewSet(Limits{})
	s2.Restore(metas)
	r, ok := s2.Get(a.ID)
	if !ok || r.Stale || r.Path != a.Path || r.Name != "a.conf" {
		t.Errorf("restored %+v", r)
	}
	if g, _ := s2.Get(gen.ID); !g.Stale {
		t.Error("generated attachment should be stale after reopening")
	}
	if n := fcoreAddOne(t, s2, fcoreWrite(t, dir, "z.txt", "z")); n.ID != "f3" {
		t.Errorf("next id %s", n.ID)
	}
	os.WriteFile(p, []byte("changed!"), 0o644)
	s3 := NewSet(Limits{})
	s3.Restore(metas)
	if r, _ := s3.Get(a.ID); !r.Stale {
		t.Error("changed file restored as valid")
	}
}

func TestFcoreBindVerify(t *testing.T) {
	dir := t.TempDir()
	s := NewSet(Limits{})
	p := fcoreWrite(t, dir, "deploy.sh", "echo hi\n")
	a := fcoreAddOne(t, s, p)
	b, err := s.Bind(a.ID)
	if err != nil || b.SHA256 != a.SHA256 || b.Size != 8 {
		t.Fatalf("bind %+v %v", b, err)
	}
	if err := s.Verify(a.ID, b); err != nil {
		t.Errorf("verify unchanged: %v", err)
	}
	os.WriteFile(p, []byte("echo ho\n"), 0o644) // same size, same second
	err = s.Verify(a.ID, b)
	if !errors.Is(err, ErrChanged) || !strings.Contains(err.Error(), "deploy.sh") {
		t.Errorf("verify after edit: %v", err)
	}
	if Message(err) == err.Error() {
		t.Errorf("message not translated: %q", Message(err))
	}
	os.Remove(p)
	if err := s.Verify(a.ID, b); err == nil {
		t.Error("verify after delete")
	}
	g, _ := s.AddGenerated("x.conf", []byte("abc"))
	gb, err := s.Bind(g.ID)
	if err != nil || gb.SHA256 != hashBytes([]byte("abc")) {
		t.Errorf("bind generated: %+v %v", gb, err)
	}
}

func TestFcoreInspectText(t *testing.T) {
	dir := t.TempDir()
	s := NewSet(Limits{})
	csv := fcoreAddOne(t, s, fcoreWrite(t, dir, "hosts.csv", "alias,ip,\"pass,word\"\r\nweb,1.1.1.1,x\r\ndb,2.2.2.2,y\r\n"))
	sum, err := s.Inspect(csv.ID)
	if err != nil || strings.Join(sum.Columns, "|") != "alias|ip|pass,word" || sum.Rows != 2 || sum.Lines != 3 || !sum.CRLF || sum.Encoding != "utf-8" {
		t.Errorf("csv %+v %v", sum, err)
	}
	js := fcoreAddOne(t, s, fcoreWrite(t, dir, "a.json", `{"servers":[1,2],"name":"x","opts":{"a":1}}`))
	if sum, _ = s.Inspect(js.ID); strings.Join(sum.Keys, ",") != "servers,name,opts" {
		t.Errorf("json keys %v", sum.Keys)
	}
	ja := fcoreAddOne(t, s, fcoreWrite(t, dir, "b.json", `[{"a":1},{"a":2},3]`))
	if sum, _ = s.Inspect(ja.ID); sum.Items != 3 {
		t.Errorf("json items %d", sum.Items)
	}
	ym := fcoreAddOne(t, s, fcoreWrite(t, dir, "c.yaml", "version: 3\nservices:\n  web: {}\n"))
	if sum, _ = s.Inspect(ym.ID); strings.Join(sum.Keys, ",") != "version,services" {
		t.Errorf("yaml keys %v", sum.Keys)
	}
	bad := fcoreAddOne(t, s, fcoreWrite(t, dir, "d.json", `{"a":`))
	if sum, err = s.Inspect(bad.ID); err != nil || len(sum.Notes) == 0 {
		t.Errorf("bad json: %+v %v", sum, err)
	}
	txt := fcoreAddOne(t, s, fcoreWrite(t, dir, "e.txt", "a\nb\nc"))
	if sum, _ = s.Inspect(txt.ID); sum.Lines != 3 || sum.CRLF {
		t.Errorf("text %+v", sum)
	}
	bom := fcoreAddOne(t, s, fcoreWrite(t, dir, "f.txt", "\xef\xbb\xbfhello\n"))
	if sum, _ = s.Inspect(bom.ID); sum.Encoding != "utf-8-bom" {
		t.Errorf("bom %q", sum.Encoding)
	}
	gbk := fcoreAddOne(t, s, fcoreWrite(t, dir, "g.txt", "\xc4\xe3\xba\xc3\n"))
	if sum, _ = s.Inspect(gbk.ID); sum.Encoding != "other" || len(sum.Notes) == 0 {
		t.Errorf("gbk %+v", sum)
	}
	img := fcoreAddOne(t, s, fcoreWrite(t, dir, "i.png", "\x89PNG\r\n\x1a\n"))
	if sum, err = s.Inspect(img.ID); err != nil || len(sum.Notes) == 0 {
		t.Errorf("image %+v %v", sum, err)
	}
	// a very long line does not blow up, and is counted once
	long := fcoreAddOne(t, s, fcoreWrite(t, dir, "long.txt", strings.Repeat("x", 300000)+"\nshort\n"))
	if sum, _ = s.Inspect(long.ID); sum.Lines != 2 {
		t.Errorf("long line count %d", sum.Lines)
	}
}

func TestFcoreInspectLog(t *testing.T) {
	dir := t.TempDir()
	s := NewSet(Limits{})
	body := "2026-11-01 10:00:00 INFO start\n2026-11-01 10:05:00 ERROR boom\n2026-11-02T08:00:00Z WARNING slow\n2026-11-02 09:00:00 ERR again\nno time here\n"
	a := fcoreAddOne(t, s, fcoreWrite(t, dir, "app.log", body))
	sum, err := s.Inspect(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if sum.TimeFrom.Format("2006-01-02 15:04") != "2026-11-01 10:00" || sum.TimeTo.Format("2006-01-02 15:04") != "2026-11-02 09:00" {
		t.Errorf("time range %v - %v", sum.TimeFrom, sum.TimeTo)
	}
	if sum.Levels["ERROR"] != 2 || sum.Levels["INFO"] != 1 || sum.Levels["WARN"] != 1 || sum.Lines != 5 {
		t.Errorf("levels %v lines %d", sum.Levels, sum.Lines)
	}
	sl := fcoreAddOne(t, s, fcoreWrite(t, dir, "syslog.log", "Nov 12 03:04:05 host sshd[1]: error: x\n"))
	if sum, _ = s.Inspect(sl.ID); sum.TimeFrom.IsZero() || sum.TimeFrom.Month() != 11 {
		t.Errorf("syslog time %v", sum.TimeFrom)
	}
	ng := fcoreAddOne(t, s, fcoreWrite(t, dir, "access.log", `1.2.3.4 - - [12/Nov/2026:10:11:12 +0000] "GET / HTTP/1.1" 200 1`+"\n"))
	if sum, _ = s.Inspect(ng.ID); sum.TimeFrom.Year() != 2026 || sum.TimeFrom.Day() != 12 {
		t.Errorf("clf time %v", sum.TimeFrom)
	}
}

func fcoreTarGz(t *testing.T, members []tar.Header, bodies map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, h := range members {
		h := h
		body := bodies[h.Name]
		h.Size = int64(len(body))
		if h.Typeflag == tar.TypeSymlink || h.Typeflag == tar.TypeDir {
			h.Size = 0
		}
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if h.Size > 0 {
			tw.Write([]byte(body))
		}
	}
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

func TestFcoreInspectArchives(t *testing.T) {
	dir := t.TempDir()
	s := NewSet(Limits{})
	tgz := fcoreTarGz(t, []tar.Header{
		{Name: "app/", Typeflag: tar.TypeDir, Mode: 0o755},
		{Name: "app/run.sh", Typeflag: tar.TypeReg, Mode: 0o755},
		{Name: "app/bad", Typeflag: tar.TypeSymlink, Linkname: "../../etc/passwd"},
		{Name: "../evil", Typeflag: tar.TypeReg, Mode: 0o644},
		{Name: "/abs", Typeflag: tar.TypeReg, Mode: 0o644},
		{Name: "dev", Typeflag: tar.TypeChar},
	}, map[string]string{"app/run.sh": "echo", "../evil": "e", "/abs": "a"})
	p := filepath.Join(dir, "pkg.tar.gz")
	os.WriteFile(p, tgz, 0o644)
	a := fcoreAddOne(t, s, p)
	sum, err := s.Inspect(a.ID)
	if err != nil || sum.EntriesTotal != 6 || sum.Entries[1].Name != "app/run.sh" || !sum.Entries[0].Dir {
		t.Fatalf("tar %+v %v", sum, err)
	}
	if len(sum.Unsafe) != 4 { // symlink escape, .., absolute, device
		t.Errorf("unsafe %v", sum.Unsafe)
	}
	// zip with a symlink escaping
	var zb bytes.Buffer
	zw := zip.NewWriter(&zb)
	w, _ := zw.Create("a/b.txt")
	w.Write([]byte("hello"))
	fh := &zip.FileHeader{Name: "a/link"}
	fh.SetMode(os.ModeSymlink | 0o777)
	lw, _ := zw.CreateHeader(fh)
	lw.Write([]byte("../../x"))
	zw.Create("../up.txt")
	zw.Close()
	zp := filepath.Join(dir, "s.zip")
	os.WriteFile(zp, zb.Bytes(), 0o644)
	z := fcoreAddOne(t, s, zp)
	zs, err := s.Inspect(z.ID)
	if err != nil || zs.EntriesTotal != 3 || len(zs.Unsafe) != 2 {
		t.Errorf("zip %+v %v", zs, err)
	}
	// a zip bomb: tiny file claiming a huge size is flagged (here: highly compressible data)
	var bomb bytes.Buffer
	bw := zip.NewWriter(&bomb)
	f, _ := bw.Create("zeros")
	f.Write(make([]byte, 20<<20))
	bw.Close()
	bp := filepath.Join(dir, "bomb.zip")
	os.WriteFile(bp, bomb.Bytes(), 0o644)
	b := fcoreAddOne(t, s, bp)
	if bs, _ := s.Inspect(b.ID); len(bs.Notes) == 0 {
		t.Errorf("bomb not flagged: size %d", bomb.Len())
	}
	// a corrupt archive does not fail
	cp := filepath.Join(dir, "broken.tar.gz")
	os.WriteFile(cp, []byte("not gzip"), 0o644)
	c := fcoreAddOne(t, s, cp)
	if cs, err := s.Inspect(c.ID); err != nil || len(cs.Notes) == 0 {
		t.Errorf("broken: %+v %v", cs, err)
	}
	// a long member list is cut at 200 but counted
	var hs []tar.Header
	for i := 0; i < 450; i++ {
		hs = append(hs, tar.Header{Name: "d/" + strings.Repeat("x", i%7) + string(rune('a'+i%26)) + "/" + itoa(i), Typeflag: tar.TypeReg, Mode: 0o644})
	}
	lp := filepath.Join(dir, "many.tar.gz")
	os.WriteFile(lp, fcoreTarGz(t, hs, nil), 0o644)
	l := fcoreAddOne(t, s, lp)
	if ls, _ := s.Inspect(l.ID); ls.EntriesTotal != 450 || len(ls.Entries) != 200 {
		t.Errorf("many: %d %d", ls.EntriesTotal, len(ls.Entries))
	}
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var b []byte
	for ; i > 0; i /= 10 {
		b = append([]byte{byte('0' + i%10)}, b...)
	}
	return string(b)
}

func TestFcoreCheckMember(t *testing.T) {
	for _, c := range []struct {
		name, link string
		ok         bool
	}{
		{"a/b.txt", "", true},
		{"./a/b", "", true},
		{"a/../b", "", false},
		{"../b", "", false},
		{"/etc/passwd", "", false},
		{`C:\x`, "", false},
		{`a\..\b`, "", false},
		{"a\x00b", "", false},
		{"", "", false},
		{"a/l", "b", true},
		{"a/l", "../b", true}, // stays inside: a/../b = b
		{"a/l", "../../b", false},
		{"l", "../b", false},
		{"a/l", "/etc/passwd", false},
		{"l", "a/../..", false},
	} {
		if why, ok := CheckMember(c.name, c.link); ok != c.ok || (!ok && why == "") {
			t.Errorf("CheckMember(%q,%q) = %v %q", c.name, c.link, ok, why)
		}
	}
	if got := CheckMembers([]ArchiveEntry{{Name: "ok"}, {Name: "../x"}, {Name: "/y"}, {Name: "d/h", Link: "../x", HardLink: true}, {Name: "d/s", Link: "../x"}}); len(got) != 3 {
		t.Errorf("CheckMembers %v", got)
	}
}

func TestFcoreRemotePath(t *testing.T) {
	for p, want := range map[string]risk.Level{
		"/tmp/servermaster-upload/a.conf": risk.Medium,
		"/home/u/site/index.html":         risk.Medium,
		"/var/www/html/x":                 risk.Medium,
		"/etc/nginx/nginx.conf":           risk.High,
		"/etc":                            risk.High,
		"/etcetera/x":                     risk.Medium,
		"/usr/local/bin/x":                risk.High,
		"/bin/sh":                         risk.High,
		"/sbin/x":                         risk.High,
		"/lib/x.so":                       risk.High,
		"/lib64/x":                        risk.High,
		"/library/x":                      risk.Medium,
		"/boot/grub/grub.cfg":             risk.High,
		"/sys/x":                          risk.High,
		"/proc/1/x":                       risk.High,
		"/dev/sda":                        risk.High,
		"/root/.ssh/authorized_keys":      risk.High,
		"/home/u/.ssh/authorized_keys":    risk.High,
		"~/.ssh/id_rsa":                   risk.High,
		"~/.ssh":                          risk.High,
		"~/site/x":                        risk.Medium,
		"/tmp/../etc/passwd":              risk.High,
		"/tmp/x/../../etc/shadow":         risk.High,
		"/":                               risk.High,
		"//etc//passwd":                   risk.High,
		"/var/spool/cron/root":            risk.High,
		"relative/x":                      risk.Medium,
		"../x":                            risk.High,
		"/root/x":                         risk.Medium,
	} {
		if got := ClassifyRemotePath(p, false); got != want {
			t.Errorf("ClassifyRemotePath(%q) = %s, want %s", p, got, want)
		}
	}
	for p, want := range map[string]risk.Level{
		`C:\Windows\System32\drivers\etc\hosts`:             risk.High,
		`c:\windows`:                                        risk.High,
		`C:/Windows/x`:                                      risk.High,
		`D:\Windows\x`:                                      risk.High,
		`C:\Program Files\x\a.exe`:                          risk.High,
		`C:\Program Files (x86)\x`:                          risk.High,
		`C:\ProgramData\ssh\sshd_config`:                    risk.High,
		`C:\Users\a\.ssh\authorized_keys`:                   risk.High,
		`%windir%\x`:                                        risk.High,
		`C:\Users\a\Desktop\x.txt`:                          risk.Medium,
		`%TEMP%\servermaster-upload\a.txt`:                  risk.Medium,
		`C:\Windowsx\a`:                                     risk.Medium,
		`C:\Temp\..\Windows\x`:                              risk.High,
		"C:\\Windows. \\x":                                  risk.High,
		`C:\Windows.\System32\x`:                            risk.High,
		`C:\PROGRA~1\x\a.exe`:                               risk.High,
		`C:\WINDOW~1\x`:                                     risk.High,
		`C:\ProgramData\ssh\administrators_authorized_keys`: risk.High,
		`C:\Users\a\file~1.txt.bak`:                         risk.Medium,
		`C:\Users\a\a~b.txt`:                                risk.Medium,
	} {
		if got := ClassifyRemotePath(p, true); got != want {
			t.Errorf("windows ClassifyRemotePath(%q) = %s, want %s", p, got, want)
		}
	}
	if PathRisk("/tmp/x", false, true) != risk.High || PathRisk("/tmp/x", false, false) != risk.Medium {
		t.Error("PathRisk overwrite")
	}
	if DefaultUploadDir(false) != "/tmp/servermaster-upload/" || DefaultUploadDir(true) != `%TEMP%\servermaster-upload\` {
		t.Error("DefaultUploadDir")
	}
}

func TestFcoreScript(t *testing.T) {
	s := SummarizeScript("deploy.sh", []byte("#!/bin/bash\n# comment\nset -e\nls -la\nrm -rf /var/data\nsystemctl restart nginx\n"), nil)
	if s.Lines != 6 || s.Interpreter != "bash" || !s.InterpreterOK || s.CRLF || len(s.Head) != 6 {
		t.Errorf("summary %+v", s)
	}
	if s.Level != risk.High || len(s.Hits) == 0 {
		t.Errorf("risk %s hits %v", s.Level, s.Hits)
	}
	found := false
	for _, h := range s.Hits {
		if h.Line == 5 && strings.Contains(h.Text, "rm -rf") {
			found = true
		}
		if strings.HasPrefix(h.Text, "#") {
			t.Errorf("comment as hit: %+v", h)
		}
	}
	if !found {
		t.Errorf("rm line not among hits: %v", s.Hits)
	}
	if r := SummarizeScript("x.sh", []byte("echo hi\n"), nil); r.Level != risk.Medium || len(r.Hits) != 0 && r.Hits[0].Level < risk.Medium {
		t.Errorf("benign script: %+v", r)
	}
	crlf := SummarizeScript("a.sh", []byte("#!/bin/sh\r\necho x\r\n"), nil)
	if !crlf.CRLF || crlf.Interpreter != "sh" || crlf.Lines != 2 {
		t.Errorf("crlf %+v", crlf)
	}
	for name, c := range map[string]struct {
		body, interp string
		ok           bool
	}{
		"a.py":  {"print(1)", "python3", true},
		"b":     {"#!/usr/bin/env python3.11\nx", "python3.11", true},
		"c":     {"#!/usr/bin/env -S bash -e\nx", "bash", true},
		"d.ps1": {"Get-Date", "pwsh", true},
		"e":     {"#!/usr/bin/php\n", "php", false},
		"f":     {"no shebang", "", false},
		"g.pl":  {"print", "perl", true},
		"h":     {"#!/usr/bin/env FOO=1 sh\n", "sh", true},
		"i.exe": {"MZ", "", false},
		"j":     {"#!/bin/evil;rm\n", "evil;rm", false},
	} {
		got := SummarizeScript(name, []byte(c.body), nil)
		if got.Interpreter != c.interp || got.InterpreterOK != c.ok {
			t.Errorf("%s: interpreter %q ok=%v, want %q ok=%v", name, got.Interpreter, got.InterpreterOK, c.interp, c.ok)
		}
	}
	// from an attachment, and the size cap
	dir := t.TempDir()
	set := NewSet(Limits{})
	a := fcoreAddOne(t, set, fcoreWrite(t, dir, "run.sh", "#!/bin/sh\nid\n"))
	if sum, err := SummarizeScriptFile(a, nil); err != nil || sum.Lines != 2 {
		t.Errorf("file summary %+v %v", sum, err)
	}
	big := fcoreAddOne(t, set, fcoreWrite(t, dir, "big.sh", strings.Repeat("x\n", 1100000)))
	if _, err := SummarizeScriptFile(big, nil); !errors.Is(err, ErrTooLarge) {
		t.Errorf("big script: %v", err)
	}
}

func TestFcorePeek(t *testing.T) {
	dir := t.TempDir()
	var sb strings.Builder
	for i := 1; i <= 100; i++ {
		switch i {
		case 40:
			sb.WriteString("line 40 has an ERROR here\n")
		case 70:
			sb.WriteString("line 70 Timeout waiting\r\n")
		default:
			sb.WriteString("line " + itoa(i) + "\n")
		}
	}
	s := NewSet(Limits{})
	a := fcoreAddOne(t, s, fcoreWrite(t, dir, "a.log", sb.String()))
	if _, err := s.Peek(a.ID, PeekOptions{}); !errors.Is(err, ErrLevel) {
		t.Errorf("L1 peek: %v", err)
	}
	s.SetLevel(a.ID, L2)
	p, err := s.Peek(a.ID, PeekOptions{Head: 2, Tail: 2})
	if err != nil || p.Lines != 4 || !strings.HasPrefix(p.Text, "1: line 1\n2: line 2\n…\n99: line 99\n100: line 100\n") {
		t.Errorf("head/tail %q %v", p.Text, err)
	}
	p, _ = s.Peek(a.ID, PeekOptions{Grep: []string{"error", "TIMEOUT"}, Context: 1})
	if p.Lines != 6 || !strings.Contains(p.Text, "40: line 40 has an ERROR here\n41: line 41") || !strings.Contains(p.Text, "70: line 70 Timeout waiting\n") || strings.Contains(p.Text, "\r") {
		t.Errorf("grep %q (%d lines)", p.Text, p.Lines)
	}
	p, _ = s.Peek(a.ID, PeekOptions{})
	if p.Lines != 40 {
		t.Errorf("default sample %d lines", p.Lines)
	}
	p, _ = s.Peek(a.ID, PeekOptions{Head: 100, MaxBytes: 50})
	if !p.Truncated || p.Bytes > 50 {
		t.Errorf("max bytes: %+v", p)
	}
	p, _ = s.Peek(a.ID, PeekOptions{Grep: []string{"line"}, MaxGrep: 3})
	if p.Lines != 3 {
		t.Errorf("max grep %d", p.Lines)
	}
	if _, err := s.Full(a.ID, 0); !errors.Is(err, ErrLevel) {
		t.Errorf("full at L2: %v", err)
	}
	s.SetLevel(a.ID, L3)
	if _, err := s.Full(a.ID, 100); !errors.Is(err, ErrTooLarge) {
		t.Errorf("full too large: %v", err)
	}
	f, err := s.Full(a.ID, 0)
	if err != nil || f.Lines != 100 || !strings.HasPrefix(f.Text, "line 1\n") {
		t.Errorf("full %d lines %v", f.Lines, err)
	}
	// the file changing makes the attachment stale
	os.WriteFile(a.Path, []byte("different\n"), 0o644)
	if _, err := s.Peek(a.ID, PeekOptions{}); !errors.Is(err, ErrStale) {
		t.Errorf("peek stale: %v", err)
	}
	// generated content
	g, _ := s.AddGenerated("g.conf", []byte("a\nb\nc\n"))
	s.SetLevel(g.ID, L3)
	if f, err := s.Full(g.ID, 0); err != nil || f.Text != "a\nb\nc\n" || f.Lines != 3 {
		t.Errorf("generated full %+v %v", f, err)
	}
	if sum, err := s.Inspect(g.ID); err != nil || sum.Lines != 3 {
		t.Errorf("generated inspect %+v %v", sum, err)
	}
}

func TestFcoreAddGeneratedLimits(t *testing.T) {
	s := NewSet(Limits{MaxFile: 4, MaxTotal: 6})
	if _, err := s.AddGenerated("a", []byte("12345")); !errors.Is(err, ErrTooLarge) {
		t.Errorf("%v", err)
	}
	if _, err := s.AddGenerated("a\nb/../c.txt", []byte("1234")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddGenerated("b", []byte("123")); !errors.Is(err, ErrTotalTooLarge) {
		t.Errorf("%v", err)
	}
	if g, _ := s.Get("f1"); g.Name != "c.txt" {
		t.Errorf("name %q", g.Name)
	}
}

// Remote Windows paths are judged by their last part too (they used to pass as one long name on Linux).
func TestHardDenyWindowsPaths(t *testing.T) {
	for _, p := range []string{`C:\Users\a\.ssh\id_ed25519`, `C:\Users\a\.aws\credentials`, `D:\app\.env`, `C:\Users\a\key.ppk`, `C:/Users/a/.ssh/id_rsa`} {
		if _, bad := CheckHardDeny(p, nil); !bad {
			t.Errorf("%s not denied", p)
		}
	}
	if _, bad := CheckHardDeny(`C:\Users\a\notes.txt`, nil); bad {
		t.Error("a plain file denied")
	}
}
