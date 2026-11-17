package pkg

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const plrtHTTPManifest = `api: 1
id: hello
name: Hello
version: 1.0.0
description: demo
author: tester
permissions:
  network: [api.example.com]
  secrets: [token]
settings:
  - key: token
    label: Token
    type: secret
    required: true
auth:
  - host: api.example.com
    header: Authorization
    value: "Bearer {{secret.token}}"
actions:
  - name: ping
    summary: Ping the service.
    describe: 探测服务
    risk: low
    steps:
      - id: p
        request: { method: GET, url: "https://api.example.com/ping" }
`

const plrtProcManifest = `api: 1
id: procdemo
name: Proc Demo
version: 1.0.0
description: demo
runtime: process
permissions:
  process: true
  secrets: [token]
settings:
  - key: token
    label: Token
    type: secret
    required: true
actions:
  - name: run
    summary: Run it.
    describe: 运行
    run: process
    risk: medium
    process:
      command:
        default: ["sh", "run.sh"]
      timeout_s: 30
      secrets: [token]
`

var plrtPNG = append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 16)...)

func plrtStore(t *testing.T) *Store {
	t.Helper()
	return &Store{Root: filepath.Join(t.TempDir(), "plugins"), DataRoot: t.TempDir(), Builtin: func(id string) bool { return id == "cloudflare" }}
}

func plrtZip(t *testing.T, files map[string]string, modes map[string]os.FileMode) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for n, c := range files {
		h := &zip.FileHeader{Name: n, Method: zip.Deflate}
		if m, ok := modes[n]; ok {
			h.SetMode(m)
		}
		w, _ := zw.CreateHeader(h)
		w.Write([]byte(c))
	}
	zw.Close()
	return buf.Bytes()
}

func plrtTarGz(t *testing.T, entries []tar.Header, bodies map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, h := range entries {
		h := h
		b := bodies[h.Name]
		if h.Typeflag == tar.TypeReg {
			h.Size = int64(len(b))
		}
		tw.WriteHeader(&h)
		if h.Typeflag == tar.TypeReg {
			tw.Write([]byte(b))
		}
	}
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

func plrtMustFail(t *testing.T, s *Store, data []byte, want string) {
	t.Helper()
	c, err := s.FromArchive("x.zip", data)
	if err == nil {
		c.Close()
		t.Fatalf("应当被拒绝: %s", want)
	}
	if want != "" && !strings.Contains(err.Error(), want) {
		t.Fatalf("错误 %q 不含 %q", err, want)
	}
}

func TestPlrtDeclarativeZip(t *testing.T) {
	s := plrtStore(t)
	data := plrtZip(t, map[string]string{"plugin.yaml": plrtHTTPManifest, "README.md": "hi", "icon.png": string(plrtPNG), "tests/a.yaml": "x: 1"}, nil)
	c, err := s.FromArchive("hello.zip", data)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if c.Review.Danger || len(c.Review.Executables) != 0 {
		t.Fatalf("声明式插件不应危险: %+v", c.Review)
	}
	if c.Origin.Kind != OriginArchive || c.Origin.ArchiveSHA256 != sum(data) || c.Origin.FileName != "hello.zip" {
		t.Fatalf("origin=%+v", c.Origin)
	}
	if len(c.Review.Hosts) != 1 || len(c.Review.Secrets) != 1 || len(c.Review.Actions) != 1 || c.Review.Actions[0].Risk != "low" {
		t.Fatalf("review=%+v", c.Review)
	}
	if len(c.Files) != 4 || c.Hash == "" {
		t.Fatalf("files=%d", len(c.Files))
	}
	for _, f := range c.Files {
		if len(f.SHA256) != 64 {
			t.Fatal("每个文件应有 SHA-256")
		}
	}
}

func TestPlrtTopLevelDir(t *testing.T) {
	s := plrtStore(t)
	data := plrtZip(t, map[string]string{"hello/plugin.yaml": plrtHTTPManifest, "hello/README.md": "x"}, nil)
	c, err := s.FromArchive("h.zip", data)
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	// 清单不在根也不在唯一顶层
	plrtMustFail(t, s, plrtZip(t, map[string]string{"a/plugin.yaml": plrtHTTPManifest, "b/x.md": "x"}, nil), "plugin.yaml")
	plrtMustFail(t, s, plrtZip(t, map[string]string{"a/b/plugin.yaml": plrtHTTPManifest}, nil), "plugin.yaml")
	plrtMustFail(t, s, plrtZip(t, map[string]string{"README.md": "x"}, nil), "plugin.yaml")
}

func TestPlrtZipSlip(t *testing.T) {
	s := plrtStore(t)
	for _, name := range []string{"../evil.yaml", "a/../../evil.yaml", "/etc/passwd", `..\evil.yaml`, `C:\x.yaml`, "c:/x.yaml"} {
		plrtMustFail(t, s, plrtZip(t, map[string]string{"plugin.yaml": plrtHTTPManifest, name: "x"}, nil), "")
	}
}

func TestPlrtTarSlipAndLinks(t *testing.T) {
	s := plrtStore(t)
	man := map[string]string{"plugin.yaml": plrtHTTPManifest}
	ok := tar.Header{Name: "plugin.yaml", Typeflag: tar.TypeReg, Mode: 0o644}
	for name, h := range map[string]tar.Header{
		"slip":     {Name: "../x", Typeflag: tar.TypeReg, Mode: 0o644},
		"abs":      {Name: "/x", Typeflag: tar.TypeReg, Mode: 0o644},
		"symlink":  {Name: "l", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"},
		"hardlink": {Name: "h", Typeflag: tar.TypeLink, Linkname: "plugin.yaml"},
		"fifo":     {Name: "f", Typeflag: tar.TypeFifo},
	} {
		data := plrtTarGz(t, []tar.Header{ok, h}, man)
		if c, err := s.FromArchive("x.tar.gz", data); err == nil {
			c.Close()
			t.Errorf("%s 应被拒绝", name)
		}
	}
	// 正常 tar.gz
	c, err := s.FromArchive("x.tar.gz", plrtTarGz(t, []tar.Header{ok}, man))
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
}

func TestPlrtZipSymlinkRejected(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create("plugin.yaml")
	w.Write([]byte(plrtHTTPManifest))
	h := &zip.FileHeader{Name: "link"}
	h.SetMode(os.ModeSymlink | 0o777)
	w, _ = zw.CreateHeader(h)
	w.Write([]byte("/etc/passwd"))
	zw.Close()
	plrtMustFail(t, plrtStore(t), buf.Bytes(), "符号链接")
}

func TestPlrtTooManyFiles(t *testing.T) {
	files := map[string]string{"plugin.yaml": plrtHTTPManifest}
	for i := 0; i < MaxFiles; i++ {
		files[fmt.Sprintf("docs/%d.md", i)] = "x"
	}
	plrtMustFail(t, plrtStore(t), plrtZip(t, files, nil), "文件数")
	// 刚好 200 个可以
	delete(files, "docs/0.md")
	c, err := plrtStore(t).FromArchive("x.zip", plrtZip(t, files, nil))
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
}

func TestPlrtTooLarge(t *testing.T) {
	s := plrtStore(t)
	// 声明式 > 5MB
	big := strings.Repeat("a", 6<<20)
	plrtMustFail(t, s, plrtZip(t, map[string]string{"plugin.yaml": plrtHTTPManifest, "big.md": big}, nil), "5 MB")
	// 压缩炸弹：解压 > 50MB（压缩后很小）
	bomb := strings.Repeat("\x00", 60<<20)
	data := plrtZip(t, map[string]string{"plugin.yaml": plrtHTTPManifest, "bomb.md": bomb}, nil)
	if len(data) > MaxPlain {
		t.Skip("压缩率不够")
	}
	plrtMustFail(t, s, data, "太大")
}

func TestPlrtDisallowedType(t *testing.T) {
	s := plrtStore(t)
	plrtMustFail(t, s, plrtZip(t, map[string]string{"plugin.yaml": plrtHTTPManifest, "data.bin": "abc"}, nil), "yaml/json/md/svg/png")
	plrtMustFail(t, s, plrtZip(t, map[string]string{"plugin.yaml": plrtHTTPManifest, "i.svg": `<svg><script>alert(1)</script></svg>`}, nil), "SVG")
	plrtMustFail(t, s, plrtZip(t, map[string]string{"plugin.yaml": plrtHTTPManifest, "i.png": "not png"}, nil), "PNG")
}

func TestPlrtExecutableDetection(t *testing.T) {
	cases := map[string]struct {
		data string
		mode os.FileMode
		kind ExecKind
	}{
		"a.dat":  {"\x7fELF\x02\x01", 0o644, ExecELF},
		"b.dat":  {"MZ" + strings.Repeat("\x00", 100), 0o644, ExecPE},
		"c.dat":  {"\xcf\xfa\xed\xfe....", 0o644, ExecMachO},
		"d.dat":  {"#!/bin/sh\necho", 0o644, ExecShebang},
		"e.py":   {"print(1)", 0o644, ExecScript},
		"f.dat":  {"plain", 0o755, ExecMode},
		"g.yaml": {"\x7fELF", 0o644, ExecELF}, // 扩展名骗不了魔数
	}
	for p, c := range cases {
		k, ok := detectExec(p, []byte(c.data), c.mode)
		if !ok || k != c.kind {
			t.Errorf("%s: got %v %v want %v", p, k, ok, c.kind)
		}
	}
	// 数据类型带 x 位不算可执行；普通文本不算
	if _, ok := detectExec("a.yaml", []byte("a: 1"), 0o755); ok {
		t.Error("yaml 带 x 位不应算可执行")
	}
	if _, ok := detectExec("README", []byte("hello"), 0o644); ok {
		t.Error("普通文本")
	}
}

func TestPlrtExecutableMakesDanger(t *testing.T) {
	s := plrtStore(t)
	// 声明式清单 + 一个脚本 → 危险插件（不再拒绝）
	data := plrtZip(t, map[string]string{"plugin.yaml": plrtHTTPManifest, "tool.sh": "#!/bin/sh\necho hi\n"}, nil)
	c, err := s.FromArchive("x.zip", data)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if !c.Review.Danger || len(c.Review.Reasons) != 1 || c.Review.Reasons[0] != ReasonExecutable {
		t.Fatalf("review=%+v", c.Review)
	}
	if len(c.Review.Executables) != 1 || c.Review.Executables[0].Path != "tool.sh" || len(c.Review.Executables[0].SHA256) != 64 {
		t.Fatalf("execs=%+v", c.Review.Executables)
	}
	// 没有确认不能安装
	if _, err := s.Install(c, Confirm{}); !errors.Is(err, ErrNeedDangerConfirm) {
		t.Fatalf("err=%v", err)
	}
	in, err := s.Install(c, Confirm{Danger: true})
	if err != nil || !in.Danger || !in.DangerConfirmed {
		t.Fatalf("in=%+v err=%v", in, err)
	}
	fi, _ := os.Stat(filepath.Join(in.Dir, "tool.sh"))
	if fi.Mode()&0o100 == 0 {
		t.Fatal("可执行文件应有 x 位")
	}
}

func plrtProcPkg(t *testing.T, version string) []byte {
	t.Helper()
	man := strings.Replace(plrtProcManifest, "version: 1.0.0", "version: "+version, 1)
	return plrtZip(t, map[string]string{"plugin.yaml": man, "run.sh": "#!/bin/sh\necho '{\"ok\":true}'\n"}, nil)
}

func TestPlrtProcessPluginReview(t *testing.T) {
	s := plrtStore(t)
	c, err := s.FromArchive("p.zip", plrtProcPkg(t, "1.0.0"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	r := c.Review
	if !r.Danger || r.Reasons[0] != ReasonProcess || len(r.Executables) != 1 || !r.Executables[0].Referenced {
		t.Fatalf("review=%+v", r)
	}
	if !r.Actions[0].Process || r.Actions[0].Risk != "medium" {
		t.Fatalf("actions=%+v", r.Actions)
	}
}

func TestPlrtThirdPartyCodeReason(t *testing.T) {
	m := strings.Replace(plrtProcManifest, "runtime: process", "runtime: process\nthird_party_code: true\nthird_party_sources: [\"https://example.com/tool.tgz\"]", 1)
	c, err := plrtStore(t).FromArchive("p.zip", plrtZip(t, map[string]string{"plugin.yaml": m, "run.sh": "#!/bin/sh\n"}, nil))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	got := strings.Join(c.Review.Reasons, ",")
	if got != "process,executable,third_party_code" || len(c.Review.ThirdPartySources) != 1 {
		t.Fatalf("reasons=%s sources=%v", got, c.Review.ThirdPartySources)
	}
}

func TestPlrtLargeProcessPackage(t *testing.T) {
	s := plrtStore(t)
	// 随机数据不可压缩，6MB 的“二进制”：进程插件允许，并标记 Large。
	blob := make([]byte, 6<<20)
	for i := range blob {
		blob[i] = byte(i*7919 + i>>8)
	}
	data := plrtZip(t, map[string]string{"plugin.yaml": plrtProcManifest, "run.sh": "#!/bin/sh\n", "tool.bin": "\x7fELF" + string(blob)}, nil)
	c, err := s.FromArchive("p.zip", data)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if !c.Review.Large {
		t.Fatal("应标记 Large")
	}
}

func TestPlrtBuiltinNotOverridable(t *testing.T) {
	s := plrtStore(t)
	m := strings.Replace(plrtHTTPManifest, "id: hello", "id: cloudflare", 1)
	_, err := s.FromArchive("c.zip", plrtZip(t, map[string]string{"plugin.yaml": m}, nil))
	if !errors.Is(err, ErrBuiltin) {
		t.Fatalf("err=%v", err)
	}
	// 与应用动作域名冲突（根包 ReservedIDs）也被拒绝
	m = strings.Replace(plrtHTTPManifest, "id: hello", "id: server", 1)
	if c, err := s.FromArchive("c.zip", plrtZip(t, map[string]string{"plugin.yaml": m}, nil)); err == nil {
		c.Close()
		t.Fatal("保留 id 应被拒绝")
	}
	if err := s.Uninstall("cloudflare", false); !errors.Is(err, ErrBuiltin) {
		t.Fatalf("err=%v", err)
	}
}

func TestPlrtBadManifest(t *testing.T) {
	s := plrtStore(t)
	plrtMustFail(t, s, plrtZip(t, map[string]string{"plugin.yaml": "id: [broken"}, nil), "")
	var fe *FindingsError
	_, err := s.FromArchive("x.zip", plrtZip(t, map[string]string{"plugin.yaml": strings.Replace(plrtHTTPManifest, "api: 1", "api: 9", 1)}, nil))
	if !errors.As(err, &fe) || len(fe.Problems) == 0 {
		t.Fatalf("err=%v", err)
	}
}

func TestPlrtInstallUpdateRollbackUninstall(t *testing.T) {
	s := plrtStore(t)
	v1 := plrtZip(t, map[string]string{"plugin.yaml": plrtHTTPManifest, "README.md": "v1"}, nil)
	c, err := s.FromArchive("v1.zip", v1)
	if err != nil {
		t.Fatal(err)
	}
	in, err := s.Install(c, Confirm{})
	c.Close()
	if err != nil || in.Version != "1.0.0" || in.HasPrev {
		t.Fatalf("in=%+v err=%v", in, err)
	}
	if bad, err := s.Verify("hello"); err != nil || len(bad) != 0 {
		t.Fatalf("verify=%v %v", bad, err)
	}

	// v2：无权限变化 → 直接更新
	m2 := strings.Replace(plrtHTTPManifest, "version: 1.0.0", "version: 1.1.0", 1)
	c, err = s.FromArchive("v2.zip", plrtZip(t, map[string]string{"plugin.yaml": m2, "README.md": "v2"}, nil))
	if err != nil {
		t.Fatal(err)
	}
	if !c.Review.Installed || c.Review.OldVersion != "1.0.0" || c.Review.Diff.NeedsReconfirm() {
		t.Fatalf("review=%+v", c.Review)
	}
	in, err = s.Install(c, Confirm{})
	c.Close()
	if err != nil || in.Version != "1.1.0" || !in.HasPrev || in.PrevVersion != "1.0.0" {
		t.Fatalf("in=%+v err=%v", in, err)
	}

	// 回滚到 1.0.0
	in, err = s.Rollback("hello")
	if err != nil || in.Version != "1.0.0" || !in.HasPrev || in.PrevVersion != "1.1.0" {
		t.Fatalf("rollback in=%+v err=%v", in, err)
	}
	b, _ := os.ReadFile(filepath.Join(s.Dir("hello"), "README.md"))
	if string(b) != "v1" {
		t.Fatalf("readme=%s", b)
	}
	// 再回滚一次 = 重做
	if in, err = s.Rollback("hello"); err != nil || in.Version != "1.1.0" {
		t.Fatalf("redo in=%+v err=%v", in, err)
	}

	// 篡改被 Verify 发现
	os.WriteFile(filepath.Join(s.Dir("hello"), "README.md"), []byte("evil"), 0o644)
	os.WriteFile(filepath.Join(s.Dir("hello"), "extra.md"), []byte("x"), 0o644)
	bad, _ := s.Verify("hello")
	if len(bad) != 2 {
		t.Fatalf("bad=%v", bad)
	}

	list, _ := s.List()
	if len(list) != 1 || list[0].ID != "hello" {
		t.Fatalf("list=%+v", list)
	}

	// 卸载，带/不带数据
	dd := filepath.Join(s.DataRoot, "hello")
	os.MkdirAll(dd, 0o755)
	os.WriteFile(filepath.Join(dd, "f"), []byte("d"), 0o644)
	if err := s.Uninstall("hello", false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dd); err != nil {
		t.Fatal("不删数据时数据应保留")
	}
	if _, err := s.Info("hello"); !errors.Is(err, ErrNotInstalled) {
		t.Fatalf("err=%v", err)
	}
	if _, err := os.Stat(s.Dir("hello") + ".prev"); err == nil {
		t.Fatal(".prev 应被删")
	}
	c, _ = s.FromArchive("v1.zip", v1)
	s.Install(c, Confirm{})
	c.Close()
	if err := s.Uninstall("hello", true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dd); err == nil {
		t.Fatal("deleteData 应删数据目录")
	}
	if _, err := s.Rollback("hello"); err == nil {
		t.Fatal("已卸载不能回滚")
	}
}

func TestPlrtRollbackWithoutPrev(t *testing.T) {
	s := plrtStore(t)
	c, _ := s.FromArchive("v1.zip", plrtZip(t, map[string]string{"plugin.yaml": plrtHTTPManifest}, nil))
	s.Install(c, Confirm{})
	c.Close()
	if _, err := s.Rollback("hello"); !errors.Is(err, ErrNoPrev) {
		t.Fatalf("err=%v", err)
	}
}

func TestPlrtPermissionDiff(t *testing.T) {
	s := plrtStore(t)
	c, _ := s.FromArchive("v1.zip", plrtZip(t, map[string]string{"plugin.yaml": plrtHTTPManifest}, nil))
	s.Install(c, Confirm{})
	c.Close()

	m2 := strings.Replace(plrtHTTPManifest, "network: [api.example.com]", "network: [api.example.com, evil.example.net]", 1)
	m2 = strings.Replace(m2, "secrets: [token]", "secrets: [token, extra]", 1)
	m2 = strings.Replace(m2, "  - key: token\n", "  - key: extra\n    label: Extra\n    type: secret\n  - key: token\n", 1)
	m2 += `  - name: wipe
    summary: Wipe it.
    describe: 清空
    risk: high
    steps:
      - id: w
        request: { method: DELETE, url: "https://evil.example.net/all" }
`
	m2 = strings.Replace(m2, "version: 1.0.0", "version: 2.0.0", 1)
	c, err := s.FromArchive("v2.zip", plrtZip(t, map[string]string{"plugin.yaml": m2}, nil))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	d := c.Review.Diff
	if len(d.NewHosts) != 1 || d.NewHosts[0] != "evil.example.net" || len(d.NewSecrets) != 1 || d.NewSecrets[0] != "extra" ||
		len(d.NewHighRiskActions) != 1 || d.NewHighRiskActions[0] != "wipe" || !d.NeedsReconfirm() {
		t.Fatalf("diff=%+v", d)
	}
	if _, err := s.Install(c, Confirm{}); !errors.Is(err, ErrNeedReconfirm) {
		t.Fatalf("err=%v", err)
	}
	if _, err := s.Install(c, Confirm{PermissionIncrease: true}); err != nil {
		t.Fatal(err)
	}
}

func TestPlrtPermissionDiffBecameProcess(t *testing.T) {
	s := plrtStore(t)
	// 旧版声明式的 procdemo
	old := strings.Replace(plrtHTTPManifest, "id: hello", "id: procdemo", 1)
	c, err := s.FromArchive("o.zip", plrtZip(t, map[string]string{"plugin.yaml": old}, nil))
	if err != nil {
		t.Fatal(err)
	}
	s.Install(c, Confirm{})
	c.Close()
	c, err = s.FromArchive("n.zip", plrtProcPkg(t, "2.0.0"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if !c.Review.Diff.BecameProcess || len(c.Review.Diff.NewExecutables) == 0 {
		t.Fatalf("diff=%+v", c.Review.Diff)
	}
}

func TestPlrtDraft(t *testing.T) {
	s := plrtStore(t)
	c, err := s.FromDraft(map[string][]byte{"plugin.yaml": []byte(plrtHTTPManifest), "README.md": []byte("x")}, Origin{})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if c.Origin.Kind != OriginDraft || c.Review.Danger {
		t.Fatalf("c=%+v", c.Origin)
	}
	if _, err := s.FromDraft(map[string][]byte{"plugin.yaml": []byte(plrtHTTPManifest), "../x": []byte("x")}, Origin{}); err == nil {
		t.Fatal("草稿里的穿越路径应被拒绝")
	}
	if _, err := s.FromDraft(map[string][]byte{"plugin.yaml": []byte("api: 1")}, Origin{}); err == nil {
		t.Fatal("无效清单应被拒绝")
	}
	// 草稿含脚本 → 危险
	c2, err := s.FromDraft(map[string][]byte{"plugin.yaml": []byte(plrtProcManifest), "run.sh": []byte("#!/bin/sh\n")}, Origin{})
	if err != nil || !c2.Review.Danger {
		t.Fatalf("err=%v", err)
	}
	c2.Close()
}

func TestPlrtExportRoundTrip(t *testing.T) {
	s := plrtStore(t)
	for name, data := range map[string][]byte{
		"decl": plrtZip(t, map[string]string{"plugin.yaml": plrtHTTPManifest, "README.md": "r", "icon.png": string(plrtPNG), "tests/t.yaml": "a: 1"}, nil),
		"proc": plrtProcPkg(t, "1.0.0"),
	} {
		c, err := s.FromArchive(name+".zip", data)
		if err != nil {
			t.Fatal(err)
		}
		id := c.Manifest.ID
		if _, err := s.Install(c, Confirm{Danger: true}); err != nil {
			t.Fatal(err)
		}
		hash := c.Hash
		c.Close()

		z, err := s.Export(id)
		if err != nil {
			t.Fatal(err)
		}
		// 内容：含 EXPORT.txt 与 SHA256SUMS，不含 .meta 之类
		zr, _ := zip.NewReader(bytes.NewReader(z), int64(len(z)))
		names := map[string]bool{}
		for _, f := range zr.File {
			names[f.Name] = true
		}
		if !names["EXPORT.txt"] || !names["SHA256SUMS"] || !names["plugin.yaml"] {
			t.Fatalf("%s: names=%v", name, names)
		}
		for n := range names {
			if strings.Contains(n, ".meta") || strings.HasSuffix(n, ".json") {
				t.Fatalf("导出包不应含 %s", n)
			}
		}
		c2, err := plrtStore(t).FromArchive("re.zip", z)
		if err != nil {
			t.Fatalf("%s: 重新导入失败: %v", name, err)
		}
		if c2.Hash != hash {
			t.Fatalf("%s: 哈希不一致 %s != %s", name, c2.Hash, hash)
		}
		if name == "proc" && !c2.Review.Danger {
			t.Fatal("可执行位应在导出导入后保留（脚本仍应识别）")
		}
		c2.Close()
		// 导出是确定的
		z2, _ := s.Export(id)
		if !bytes.Equal(z, z2) {
			t.Fatal("同一插件两次导出应逐字节相同")
		}
	}
}

func TestPlrtExportTamperDetected(t *testing.T) {
	s := plrtStore(t)
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "plugin.yaml"), []byte(plrtHTTPManifest), 0o644)
	p, err := s.Pack(dir)
	if err != nil {
		t.Fatal(err)
	}
	// 改一个文件但不改 SHA256SUMS
	zr, _ := zip.NewReader(bytes.NewReader(p.Zip), int64(len(p.Zip)))
	files := map[string]string{}
	for _, f := range zr.File {
		rc, _ := f.Open()
		var b bytes.Buffer
		b.ReadFrom(rc)
		rc.Close()
		files[f.Name] = b.String()
	}
	files["plugin.yaml"] = strings.Replace(files["plugin.yaml"], "Hello", "Hacked", 1)
	plrtMustFail(t, s, plrtZip(t, files, nil), "SHA256SUMS")
	// 夹带额外文件
	files = map[string]string{}
	for _, f := range zr.File {
		rc, _ := f.Open()
		var b bytes.Buffer
		b.ReadFrom(rc)
		rc.Close()
		files[f.Name] = b.String()
	}
	files["extra.md"] = "x"
	plrtMustFail(t, s, plrtZip(t, files, nil), "SHA256SUMS")
}

func TestPlrtPackRejectsSymlink(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "plugin.yaml"), []byte(plrtHTTPManifest), 0o644)
	os.Symlink("/etc/passwd", filepath.Join(dir, "link"))
	if _, err := plrtStore(t).Pack(dir); err == nil {
		t.Fatal("符号链接应被拒绝")
	}
	if c, err := plrtStore(t).FromDir(dir); err == nil {
		c.Close()
		t.Fatal("FromDir 也应拒绝")
	}
}

func TestPlrtGitURLValidation(t *testing.T) {
	for _, bad := range []string{
		"http://github.com/a/b", "git://github.com/a/b", "ssh://git@github.com/a/b", "git@github.com:a/b.git",
		"file:///tmp/x", "/tmp/x", "-oProxyCommand=x", "https://", "https://user:pw@github.com/a/b", "https://a b/c", "ftp://x/y", "",
	} {
		if _, err := ValidateGitURL(bad, false); err == nil {
			t.Errorf("%q 应被拒绝", bad)
		}
	}
	if _, err := ValidateGitURL("https://github.com/a/b.git", false); err != nil {
		t.Error(err)
	}
	if _, err := ValidateGitURL("file:///tmp/x", true); err != nil {
		t.Error("测试开关应允许 file://")
	}
	for _, bad := range []string{"-x", "a..b", "a b", "x;rm", "--upload-pack=x", "a.lock"} {
		if ValidateGitRef(bad) == nil {
			t.Errorf("ref %q 应被拒绝", bad)
		}
	}
	for _, ok := range []string{"", "main", "v1.2.3", "feature/x", "0123456789abcdef0123456789abcdef01234567"} {
		if err := ValidateGitRef(ok); err != nil {
			t.Errorf("ref %q: %v", ok, err)
		}
	}
}

func TestPlrtGitInjectedClone(t *testing.T) {
	s := plrtStore(t)
	var gotURL, gotRef string
	s.Clone = func(ctx context.Context, u, ref, dest string) (string, error) {
		gotURL, gotRef = u, ref
		os.WriteFile(filepath.Join(dest, "plugin.yaml"), []byte(plrtHTTPManifest), 0o644)
		os.MkdirAll(filepath.Join(dest, ".git"), 0o755)
		os.WriteFile(filepath.Join(dest, ".git", "config"), []byte("x"), 0o644)
		return "abc123", nil
	}
	if _, err := s.FromGit(context.Background(), "http://x.com/a/b", ""); err == nil {
		t.Fatal("http 应被拒绝（克隆函数不应被调用）")
	}
	if gotURL != "" {
		t.Fatal("非法 URL 不应走到克隆")
	}
	c, err := s.FromGit(context.Background(), "https://example.com/a/b.git", "v1")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if gotURL != "https://example.com/a/b.git" || gotRef != "v1" {
		t.Fatalf("clone args %s %s", gotURL, gotRef)
	}
	o := c.Origin
	if o.Kind != OriginGit || o.URL != gotURL || o.Commit != "abc123" || o.Ref != "v1" {
		t.Fatalf("origin=%+v", o)
	}
	for _, f := range c.Files {
		if strings.HasPrefix(f.Path, ".git") {
			t.Fatal("不应含 .git")
		}
	}
	if _, err := os.Stat(filepath.Join(c.Dir, ".git")); err == nil {
		t.Fatal("临时目录里不应有 .git")
	}
	// 克隆里带符号链接 → 拒绝
	s.Clone = func(ctx context.Context, u, ref, dest string) (string, error) {
		os.WriteFile(filepath.Join(dest, "plugin.yaml"), []byte(plrtHTTPManifest), 0o644)
		os.Symlink("/etc/passwd", filepath.Join(dest, "l"))
		return "x", nil
	}
	if c2, err := s.FromGit(context.Background(), "https://example.com/a/b.git", ""); err == nil {
		c2.Close()
		t.Fatal("符号链接应被拒绝")
	}
	// 克隆失败/没有 git 的错误透传
	s.Clone = func(ctx context.Context, u, ref, dest string) (string, error) { return "", ErrNoGit }
	if _, err := s.FromGit(context.Background(), "https://example.com/a/b.git", ""); !errors.Is(err, ErrNoGit) {
		t.Fatalf("err=%v", err)
	}
}

// 用本机 git 与本地仓库验证真实克隆路径（只在测试开关下允许 file://）。
func TestPlrtGitRealLocalRepo(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("没有 git")
	}
	repo := t.TempDir()
	run := func(args ...string) string {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "-q", "-b", "main")
	os.WriteFile(filepath.Join(repo, "plugin.yaml"), []byte(plrtHTTPManifest), 0o644)
	// 恶意 hook 不应被执行
	os.MkdirAll(filepath.Join(repo, ".githooks"), 0o755)
	run("add", ".")
	run("commit", "-q", "-m", "one")
	c1 := run("rev-parse", "HEAD")
	run("tag", "v1")
	os.WriteFile(filepath.Join(repo, "README.md"), []byte("second"), 0o644)
	run("add", ".")
	run("commit", "-q", "-m", "two")
	c2 := run("rev-parse", "HEAD")

	s := plrtStore(t)
	s.AllowFileGitForTests = true
	u := "file://" + repo
	check := func(ref, wantCommit string, wantReadme bool) {
		t.Helper()
		c, err := s.FromGit(context.Background(), u, ref)
		if err != nil {
			t.Fatalf("ref=%q: %v", ref, err)
		}
		defer c.Close()
		if c.Origin.Commit != wantCommit {
			t.Fatalf("ref=%q commit=%s want %s", ref, c.Origin.Commit, wantCommit)
		}
		_, err = os.Stat(filepath.Join(c.Dir, "README.md"))
		if (err == nil) != wantReadme {
			t.Fatalf("ref=%q README 存在=%v", ref, err == nil)
		}
		if _, err := os.Stat(filepath.Join(c.Dir, ".git")); err == nil {
			t.Fatal("不应留 .git")
		}
	}
	check("", c2, true)
	check("main", c2, true)
	check("v1", c1, false)
	check(c1, c1, false) // 按提交 SHA
	if _, err := s.FromGit(context.Background(), u, "no-such-branch"); err == nil {
		t.Fatal("不存在的分支应报错")
	}
	// 关闭测试开关后 file:// 被拒绝
	s.AllowFileGitForTests = false
	if _, err := s.FromGit(context.Background(), u, ""); err == nil {
		t.Fatal("file:// 在生产配置下必须被拒绝")
	}
}
