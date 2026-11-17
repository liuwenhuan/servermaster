package core

// Live tests against a real Windows OpenSSH server. They run only when WIN_HOST (default none) and WIN_PASS are set
// in the environment; the password is never written anywhere. Example:
//
//	WIN_HOST=<host> WIN_USER=<user> WIN_PASS=... go test ./internal/core -run WinLive -v
//
// The test host must only be written below C:\Users\<user>\vpsm-qa-core\.

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/vpsmaster/app-mygo/internal/cmdspec"
	"github.com/vpsmaster/app-mygo/internal/remote"
	"github.com/vpsmaster/app-mygo/internal/store"
	"github.com/vpsmaster/app-mygo/internal/templates"
)

func winLive(t *testing.T) (*Core, store.Server, context.Context) {
	t.Helper()
	host, pass := os.Getenv("WIN_HOST"), os.Getenv("WIN_PASS")
	if host == "" || pass == "" {
		t.Skip("WIN_HOST/WIN_PASS not set")
	}
	user := os.Getenv("WIN_USER")
	if user == "" {
		user = "test"
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "w.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	c := New(Options{Store: st, Secrets: &MemSecrets{}, Background: time.Hour})
	t.Cleanup(c.Close)
	port := 22
	if p := os.Getenv("WIN_PORT"); p != "" {
		fmt.Sscan(p, &port)
	}
	sv := store.Server{ID: "win", Alias: "win", Host: host, Port: port, Username: user, AuthType: "password", OSFamily: "windows"}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	t.Cleanup(cancel)
	if _, err := c.SaveServer(ctx, sv, Credentials{Password: pass}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	s, _ := c.Server("win")
	return c, s, ctx
}

func winRun(t *testing.T, c *Core, ctx context.Context, command string, stdin []byte) (string, string, int, error) {
	t.Helper()
	tg, err := c.Resolve(ctx, "win")
	if err != nil {
		t.Fatal(err)
	}
	r, err := c.Pool.Exec(ctx, tg, command, stdin, nil)
	return string(r.Stdout), string(r.Stderr), r.ExitCode, err
}

func TestWinLiveProbe(t *testing.T) {
	c, sv, ctx := winLive(t)
	pass := os.Getenv("WIN_PASS")
	res, err := c.Probe(ctx, sv, Credentials{Password: pass})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("probe: fp=%s os=%q elapsed=%v", res.Fingerprint, res.OS, res.Elapsed)
	if !strings.HasPrefix(res.Fingerprint, "SHA256:") || !strings.Contains(res.OS, "Windows") {
		t.Fatalf("unexpected probe result %+v", res)
	}
	// Wrong fingerprint pinned: must be rejected as a changed host key.
	bad := sv
	bad.HostKeyFP = "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	if _, err := c.Probe(ctx, bad, Credentials{Password: pass}); err == nil {
		t.Fatal("changed host key was accepted")
	} else {
		t.Logf("changed key error: %v", err)
	}
	// Never test a wrong password against the real host: repeated failures can lock the account.
}

func TestWinLiveRun(t *testing.T) {
	c, _, ctx := winLive(t)
	// 1. raw cmd: exit code, stderr, Chinese output.
	out, errs, code, err := winRun(t, c, ctx, `cmd /c "exit 7"`, nil)
	t.Logf("exit7: code=%d err=%v out=%q err=%q", code, err, out, errs)
	if code != 7 {
		t.Errorf("exit code %d", code)
	}
	out, errs, code, _ = winRun(t, c, ctx, `echo hello 1>&2 & echo out`, nil)
	t.Logf("stderr split: code=%d out=%q err=%q", code, out, errs)
	out, _, _, _ = winRun(t, c, ctx, `echo 中文测试`, nil)
	t.Logf("chinese via cmd raw bytes: %q valid-utf8=%v", out, utf8.ValidString(out))

	// 2. PowerShell wrapper: UTF-8 output? exit code? stderr?
	cmd, in := remote.PowerShellAuto(`Write-Output "中文测试 ok"; [Console]::Error.WriteLine("e1"); exit 3`)
	out, errs, code, err = winRun(t, c, ctx, cmd, in)
	t.Logf("ps: code=%d err=%v out=%q err=%q utf8=%v", code, err, out, errs, utf8.ValidString(out))
	if code != 3 {
		t.Errorf("ps exit code %d", code)
	}

	// 3. special-character password-like strings through the PS wrapper survive intact.
	special := `a$b"c'd;e&f%g^h` + "`" + `i|j<k>l(m)n`
	cmd, in = remote.PowerShellAuto(`$s = @'` + "\n" + special + "\n" + `'@` + "\n" + `Write-Output ("[" + $s + "]")`)
	out, _, _, _ = winRun(t, c, ctx, cmd, in)
	if !strings.Contains(out, "["+special+"]") {
		t.Errorf("special chars mangled: %q", out)
	}

	// 4. Large script through stdin bootstrap.
	big := "$x = 0\n" + strings.Repeat("$x += 1 # padding padding padding padding padding padding\n", 400) + "Write-Output \"x=$x\"\n"
	cmd, in = remote.PowerShellAuto(big)
	if in == nil {
		t.Fatal("expected stdin bootstrap")
	}
	out, _, code, _ = winRun(t, c, ctx, cmd, in)
	if !strings.Contains(out, "x=400") {
		t.Errorf("big script: code=%d out=%q", code, out)
	}

	// 5. Long output (3 MiB) arrives complete.
	cmd, in = remote.PowerShellAuto(`$l = 'x' * 1023; 1..3072 | % { $l }`)
	st := time.Now()
	out, _, _, _ = winRun(t, c, ctx, cmd, in)
	t.Logf("long output: %d bytes in %v", len(out), time.Since(st))
	if len(out) < 3*1024*1024 {
		t.Errorf("long output short: %d", len(out))
	}

	// 6. Timeout: cancelled context returns promptly; does the remote process die?
	tctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd, in = remote.PowerShellAuto(`New-Item -ItemType Directory -Force C:\Users\deepin\vpsm-qa-core | Out-Null; Set-Content -Path C:\Users\deepin\vpsm-qa-core\alive.txt -Value 'started'; Start-Sleep 20; Set-Content -Path C:\Users\deepin\vpsm-qa-core\alive.txt -Value 'survived'`)
	tg, _ := c.Resolve(ctx, "win")
	st = time.Now()
	_, err = c.Pool.Exec(tctx, tg, cmd, in, nil)
	t.Logf("timeout: err=%v after %v", err, time.Since(st))
	time.Sleep(20 * time.Second)
	out, _, _, _ = winRun(t, c, ctx, `type C:\Users\deepin\vpsm-qa-core\alive.txt`, nil)
	t.Logf("remote process after cancel: %q (survived means the process was NOT killed)", strings.TrimSpace(out))

	// 7. Interactive command that waits on stdin with no stdin supplied.
	tctx2, cancel2 := context.WithTimeout(ctx, 4*time.Second)
	defer cancel2()
	st = time.Now()
	_, err = c.Pool.Exec(tctx2, tg, `powershell -NoProfile -Command "Read-Host x"`, nil, nil)
	t.Logf("interactive hang: err=%v after %v", err, time.Since(st))
}

func TestWinLiveMonitor(t *testing.T) {
	c, _, ctx := winLive(t)
	run := c.Runner("win")
	sc, err := remote.Shared("sysinfo", remote.Windows)
	if err != nil {
		t.Fatal(err)
	}
	st := time.Now()
	out, code, err := run(ctx, sc, nil)
	t.Logf("sysinfo: code=%d err=%v dur=%v", code, err, time.Since(st))
	if err != nil {
		t.Fatal(err)
	}
	si, err := remote.ParseSysinfo(out)
	if err != nil {
		t.Fatalf("%v: %q", err, out)
	}
	t.Logf("sysinfo: %+v", si)
	sc, _ = remote.Shared("collect", remote.Windows)
	var cols []remote.Collect
	for i := 0; i < 3; i++ {
		st = time.Now()
		out, code, err = run(ctx, sc, nil)
		t.Logf("collect %d: code=%d err=%v dur=%v", i, code, err, time.Since(st))
		if err != nil {
			t.Fatal(err)
		}
		col, err := remote.ParseCollect(out)
		if err != nil {
			t.Fatalf("%v: %q", err, out)
		}
		cols = append(cols, col)
		time.Sleep(2 * time.Second)
	}
	for i, col := range cols {
		t.Logf("col%d: %+v", i, col)
	}
	r := remote.ComputeRates(&cols[1], cols[2])
	t.Logf("rates: %+v", r)
	if r.MemTotal == 0 || r.DiskTotal == 0 {
		t.Errorf("empty rates %+v", r)
	}
}

func TestWinLiveStability(t *testing.T) {
	c, _, ctx := winLive(t)
	tg, err := c.Resolve(ctx, "win")
	if err != nil {
		t.Fatal(err)
	}
	cmd := `cmd /c echo ok`
	var ds []time.Duration
	for i := 0; i < 50; i++ {
		st := time.Now()
		r, err := c.Pool.Exec(ctx, tg, cmd, nil, nil)
		if err != nil || !bytes.Contains(r.Stdout, []byte("ok")) {
			t.Fatalf("run %d: %v %q", i, err, r.Stdout)
		}
		ds = append(ds, time.Since(st))
	}
	sort.Slice(ds, func(i, j int) bool { return ds[i] < ds[j] })
	t.Logf("50 runs cmd: min=%v p50=%v p90=%v max=%v", ds[0], ds[25], ds[45], ds[49])

	// concurrent 5 PowerShell runs
	var wg sync.WaitGroup
	res := make([]string, 5)
	st := time.Now()
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			cm, in := remote.PowerShellAuto(fmt.Sprintf(`Start-Sleep -Milliseconds 300; Write-Output "job%d"`, i))
			r, err := c.Pool.Exec(ctx, tg, cm, in, nil)
			res[i] = strings.TrimSpace(string(r.Stdout))
			if err != nil {
				res[i] = err.Error()
			}
		}(i)
	}
	wg.Wait()
	t.Logf("5 concurrent ps: %v in %v", res, time.Since(st))
	for i, s := range res {
		if s != fmt.Sprintf("job%d", i) {
			t.Errorf("job %d: %q", i, s)
		}
	}
	// Reconnect: drop the pooled connection, then run again.
	c.Pool.Drop("win")
	r, err := c.Pool.Exec(ctx, tg, cmd, nil, nil)
	if err != nil || !bytes.Contains(r.Stdout, []byte("ok")) {
		t.Fatalf("after drop: %v", err)
	}
}

// TestWinLiveCPU compares the raw CIM counters collect.ps1 uses with the formatted CPU percentage and with the
// Processor Information counter, over one 5 s window.
func TestWinLiveCPU(t *testing.T) {
	c, _, ctx := winLive(t)
	script := `$a=Get-CimInstance Win32_PerfRawData_PerfOS_Processor -Filter "Name='_Total'"
$t0=Get-Date
Start-Sleep 5
$b=Get-CimInstance Win32_PerfRawData_PerfOS_Processor -Filter "Name='_Total'"
$el=((Get-Date)-$t0).TotalSeconds
"elapsed=$el freq=" + $a.Frequency_Sys100NS + " dTs=" + ($b.Timestamp_Sys100NS-$a.Timestamp_Sys100NS) + " dIdle=" + ($b.PercentIdleTime-$a.PercentIdleTime) + " dProc=" + ($b.PercentProcessorTime-$a.PercentProcessorTime)
"formatted=" + (Get-CimInstance Win32_PerfFormattedData_PerfOS_Processor -Filter "Name='_Total'").PercentProcessorTime
"ncpu=" + (Get-CimInstance Win32_ComputerSystem).NumberOfLogicalProcessors
$p=Get-CimInstance Win32_PerfRawData_PerfOS_Processor | ? Name -ne '_Total' | select -First 2
$p | % { $_.Name + " ts=" + $_.Timestamp_Sys100NS + " idle=" + $_.PercentIdleTime }
"total ts=" + $b.Timestamp_Sys100NS + " idle=" + $b.PercentIdleTime`
	cmd, in := remote.PowerShellAuto(script)
	out, errs, code, err := winRun(t, c, ctx, cmd, in)
	t.Logf("code=%d err=%v errs=%q\n%s", code, err, errs, out)
}

// TestWinLiveDialTiming separates the SSH handshake from running sysinfo to see where a slow Probe spends its time.
func TestWinLiveDialTiming(t *testing.T) {
	c, _, ctx := winLive(t)
	tg, err := c.Resolve(ctx, "win")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		c.Pool.Drop("win")
		st := time.Now()
		_, err := c.Pool.Exec(ctx, tg, `cmd /c echo ok`, nil, nil)
		t1 := time.Since(st)
		sc, _ := remote.Shared("sysinfo", remote.Windows)
		st = time.Now()
		_, err2 := c.Pool.Exec(ctx, tg, sc.Command, sc.Stdin, nil)
		t.Logf("round %d: dial+cmd=%v (%v)  sysinfo=%v (%v)", i, t1, err, time.Since(st), err2)
	}
}

// TestWinLiveCPURates checks collect.ps1's CPU percentage on an (almost) idle host and that stderr stays clean.
func TestWinLiveCPURates(t *testing.T) {
	c, _, ctx := winLive(t)
	run := c.Runner("win")
	sc, _ := remote.Shared("collect", remote.Windows)
	var cols []remote.Collect
	for i := 0; i < 3; i++ {
		out, _, err := run(ctx, sc, nil)
		if err != nil {
			t.Fatal(err)
		}
		col, err := remote.ParseCollect(out)
		if err != nil {
			t.Fatal(err)
		}
		cols = append(cols, col)
		time.Sleep(2 * time.Second)
	}
	for i := 1; i < 3; i++ {
		r := remote.ComputeRates(&cols[i-1], cols[i])
		if r.CPU == nil {
			t.Fatalf("no cpu rate %+v", r)
		}
		t.Logf("cpu%% = %.1f", *r.CPU)
		if *r.CPU > 60 {
			t.Errorf("cpu %.1f%% on an idle host", *r.CPU)
		}
	}
	tg, _ := c.Resolve(ctx, "win")
	cmd, in := remote.PowerShellAuto(`Import-Module NetAdapter; Get-NetAdapter | Out-Null; 'x'`)
	r, _ := c.Pool.Exec(ctx, tg, cmd, in, nil)
	if len(r.Stderr) > 0 {
		t.Errorf("stderr noise: %q", r.Stderr)
	}
}

func TestWinLiveStderrVariants(t *testing.T) {
	c, _, ctx := winLive(t)
	for _, v := range []struct{ name, cmd string }{
		{"plain", "powershell -NoProfile -NonInteractive -Command \"'x'\""},
		{"plain-getnetadapter", "powershell -NoProfile -NonInteractive -Command \"Get-NetAdapter | Out-Null\""},
		{"plain-getnetadapter-text", "powershell -NoProfile -NonInteractive -OutputFormat Text -Command \"Get-NetAdapter | Out-Null\""},
		{"plain-getnetadapter-noprog", "powershell -NoProfile -NonInteractive -Command \"$ProgressPreference='SilentlyContinue'; Get-NetAdapter | Out-Null\""},
		{"plain-getnetadapter-none", "powershell -NoProfile -NonInteractive -InputFormat None -Command \"Get-NetAdapter | Out-Null\""},
	} {
		_, errs, _, err := winRun(t, c, ctx, v.cmd, nil)
		t.Logf("%s: err=%v stderr=%d bytes", v.name, err, len(errs))
	}
}

func TestWinLiveStderrEncoded(t *testing.T) {
	c, _, ctx := winLive(t)
	enc := func(flags, src string) string {
		cmd := remote.PowerShell(src)
		i := strings.Index(cmd, "-EncodedCommand")
		return "powershell -NoProfile -NonInteractive " + flags + " " + cmd[i:]
	}
	for _, v := range []struct{ name, flags, src string }{
		{"none-x", "-InputFormat None", "'x'"},
		{"none-stat", "-InputFormat None", "Get-NetAdapterStatistics | Out-Null"},
		{"none-text-stat", "-InputFormat None -OutputFormat Text", "Get-NetAdapterStatistics | Out-Null"},
		{"inputtext-x", "-InputFormat Text", "'x'"},
	} {
		_, errs, _, err := winRun(t, c, ctx, enc(v.flags, v.src), nil)
		t.Logf("%s: err=%v stderr=%d bytes", v.name, err, len(errs))
	}
}

// TestWinLiveStdinEOF checks that a script sent on stdin ends (EOF reaches PowerShell) instead of hanging.
func TestWinLiveStdinEOF(t *testing.T) {
	c, _, ctx := winLive(t)
	tg, err := c.Resolve(ctx, "win")
	if err != nil {
		t.Fatal(err)
	}
	cmd, in := remote.PowerShellAuto("$x=0\n" + strings.Repeat("$x += 1 # padding padding padding padding padding padding padding\n", 200) + "Write-Output \"x=$x\"\n")
	if in == nil {
		t.Fatal("expected stdin bootstrap")
	}
	tctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	st := time.Now()
	r, err := c.Pool.Exec(tctx, tg, cmd, in, nil)
	t.Logf("stdin script: err=%v out=%q stderr=%q after %v", err, r.Stdout, r.Stderr, time.Since(st))
	if err != nil || !strings.Contains(string(r.Stdout), "x=200") {
		t.Fatal("stdin bootstrap did not complete")
	}
}

// TestWinLiveTemplates runs the read-only builtin commands for real, the harmless error path of restart-service, and only
// renders the ones that change the system (install, update, reboot).
func TestWinLiveTemplates(t *testing.T) {
	c, _, ctx := winLive(t)
	all, err := templates.Builtin()
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]templates.Template{}
	for _, tp := range all {
		byID[tp.ID] = tp
	}
	run := func(id string, vals map[string]any) (string, string, int) {
		tp := byID[id]
		_, s, ok := tp.ScriptFor("windows")
		if !ok {
			t.Fatalf("%s has no windows script", id)
		}
		script, err := tp.Render(s, vals, true)
		if err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		cmd, in := remote.PowerShellAuto(script)
		out, errs, code, err := winRun(t, c, ctx, cmd, in)
		if err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		return out, errs, code
	}
	for _, id := range []string{"disk", "top", "ports"} {
		out, errs, code := run(id, nil)
		t.Logf("%s: code=%d stderr=%q\n%s", id, code, errs, firstLines(out, 6))
		if code != 0 || len(strings.TrimSpace(out)) == 0 {
			t.Errorf("%s failed", id)
		}
	}
	out, errs, code := run("restart-service", map[string]any{"服务": "vpsm-qa-no-such-service"})
	t.Logf("restart-service (missing): code=%d out=%q stderr=%q", code, out, errs)
	if code == 0 {
		t.Errorf("restarting a missing service reported success")
	}
	// Render only.
	for id, vals := range map[string]map[string]any{
		"install": {"包名": "a$b 'x' it\u2019s;calc"},
		"reboot":  nil,
		"update":  {"自动重启": true},
	} {
		tp, ok := byID[id]
		if !ok {
			t.Logf("%s: no such template", id)
			continue
		}
		_, s, ok := tp.ScriptFor("windows")
		if !ok {
			t.Logf("%s: no windows script", id)
			continue
		}
		r, err := tp.Render(s, vals, true)
		t.Logf("%s rendered (not run): err=%v %q", id, err, firstLines(r, 3))
	}
	// Result protocol: CRLF, Chinese text, BOM-less UTF-8 through the PowerShell wrapper.
	src := `$r = '{"ok":true,"title":"测试","summary":"中文摘要 ✓","blocks":[{"kind":"kv","pairs":[["键","值"]]}]}'
Write-Output 'noise before'
Write-Output ('__VPSM_RESULT__' + $r)
Write-Output 'noise after'`
	cmd, in := remote.PowerShellAuto(src)
	o, _, _, _ := winRun(t, c, ctx, cmd, in)
	res, ok := cmdspec.Parse([]byte(o), "h", "n")
	t.Logf("result: ok=%v %+v raw=%q", ok, res, o)
	if !ok || res.Title != "测试" || !strings.Contains(res.Summary, "中文摘要") {
		t.Errorf("result protocol failed")
	}
}

func firstLines(s string, n int) string {
	l := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	if len(l) > n {
		l = l[:n]
	}
	return strings.Join(l, "\n")
}

// TestWinLiveCleanup removes what the live tests created (only inside the QA directory and vpsm-* temp folders) and
// lists what is left so the report can state it.
func TestWinLiveCleanup(t *testing.T) {
	c, _, ctx := winLive(t)
	src := `$ErrorActionPreference='Continue'
$qa = Join-Path $env:USERPROFILE 'vpsm-qa-core'
if (Test-Path -LiteralPath $qa) { Remove-Item -LiteralPath $qa -Recurse -Force }
"qa dir exists after cleanup: " + (Test-Path -LiteralPath $qa)
$left = @(Get-ChildItem -LiteralPath $env:TEMP -Filter 'vpsm-*' -ErrorAction SilentlyContinue)
"temp leftovers: " + $left.Count
$left | ForEach-Object { $_.FullName }
Get-ChildItem -LiteralPath $env:TEMP -Filter 'servermaster-*' -ErrorAction SilentlyContinue | ForEach-Object { 'servermaster temp: ' + $_.FullName }`
	cmd, in := remote.PowerShellAuto(src)
	out, errs, code, err := winRun(t, c, ctx, cmd, in)
	t.Logf("cleanup: code=%d err=%v\n%s stderr=%q", code, err, out, errs)
}

// TestWinLiveStdinBoot runs long scripts (sizes around the 4K/8K/64K buffer boundaries, with Chinese text and CRLF)
// through the stdin bootstrap many times and counts hangs and truncations.
func TestWinLiveStdinBoot(t *testing.T) {
	c, _, ctx := winLive(t)
	tg, err := c.Resolve(ctx, "win")
	if err != nil {
		t.Fatal(err)
	}
	runs := 20
	if v := os.Getenv("WIN_RUNS"); v != "" {
		fmt.Sscan(v, &runs)
	}
	sizes := []int{4090, 4100, 8190, 8200, 65530, 65600}
	if v := os.Getenv("WIN_SIZES"); v != "" {
		sizes = nil
		for _, f := range strings.Split(v, ",") {
			var n int
			fmt.Sscan(f, &n)
			sizes = append(sizes, n)
		}
	}
	for _, size := range sizes {
		var sb strings.Builder
		sb.WriteString("$h = 'start 中文'\r\n")
		for sb.Len() < size {
			sb.WriteString("# 填充 padding line with some text to make the script long\r\n")
		}
		sb.WriteString("Write-Output $h; Write-Output 'end-ok'\r\n")
		cmd, in := remote.PowerShellAuto(sb.String())
		if in == nil {
			t.Fatalf("%d: not through stdin", size)
		}
		bad, slow := 0, time.Duration(0)
		for i := 0; i < runs; i++ {
			tctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			st := time.Now()
			r, err := c.Pool.Exec(tctx, tg, cmd, in, nil)
			d := time.Since(st)
			cancel()
			if d > slow {
				slow = d
			}
			if err != nil || !strings.Contains(string(r.Stdout), "start 中文") || !strings.Contains(string(r.Stdout), "end-ok") {
				bad++
				t.Errorf("size %d run %d: err=%v out=%q stderr=%q after %v", size, i, err, r.Stdout, r.Stderr, d)
			}
		}
		t.Logf("size %6d bytes (%d stdin bytes): %d/%d bad, slowest %v", size, len(in), bad, runs, slow.Round(time.Millisecond))
	}
}
