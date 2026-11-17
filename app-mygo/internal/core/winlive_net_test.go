package core

import (
	"context"
	"encoding/json"
	"github.com/vpsmaster/app-mygo/internal/remote"
	"testing"
	"time"
)

func logJSON(t *testing.T, name string, v any, err error, d time.Duration) {
	b, _ := json.Marshal(v)
	if len(b) > 1800 {
		b = append(b[:1800], "..."...)
	}
	t.Logf("%s: err=%v dur=%v %s", name, err, d.Round(time.Millisecond), b)
}

// TestWinLiveNet runs the network tests that apply to a Windows host and logs what comes back. Nothing here is
// asserted beyond "does not hang": the point is to see what the app shows on Windows.
func TestWinLiveNet(t *testing.T) {
	c, _, ctx := winLive(t)
	step := func(name string, d time.Duration, f func(ctx context.Context) (any, error)) {
		sctx, cancel := context.WithTimeout(ctx, d)
		defer cancel()
		st := time.Now()
		v, err := f(sctx)
		logJSON(t, name, v, err, time.Since(st))
	}
	step("latency", 90*time.Second, func(ctx context.Context) (any, error) {
		return c.TestLatency(ctx, "win", nil)
	})
	rt := c.RouteTargets(ctx)
	if len(rt) > 0 {
		step("route "+rt[0].Name, 150*time.Second, func(ctx context.Context) (any, error) {
			r, err := c.TestRoute(ctx, "win", rt[0].Name, rt[0].Host, false)
			r.Raw = firstLines(r.Raw, 40)
			return r, err
		})
	}
	st := c.SpeedTargets(ctx)
	if len(st) > 0 {
		step("speed "+st[0].Name, 120*time.Second, func(ctx context.Context) (any, error) {
			return c.TestSpeed(ctx, "win", st[0].Name, st[0].URL, 6, 20, nil)
		})
	}
	step("bench", 240*time.Second, func(ctx context.Context) (any, error) {
		return c.TestBench(ctx, "win", func(s string) { t.Logf("bench stage %s", s) })
	})
	step("reputation", 120*time.Second, func(ctx context.Context) (any, error) {
		return c.TestReputation(ctx, "win")
	})
	step("media", 60*time.Second, func(ctx context.Context) (any, error) {
		return c.TestMedia(ctx, "win", nil, 4)
	})
}

func TestWinLiveBenchDiag(t *testing.T) {
	c, _, ctx := winLive(t)
	src := `$ErrorActionPreference='Continue'
$dir = Join-Path $env:TEMP ('vpsm-diag-' + [guid]::NewGuid().ToString('N')); New-Item -ItemType Directory -Path $dir | Out-Null
try {
  $fs = New-Object IO.FileStream("$dir\seq", 'Create', 'Write', 'None', 1048576, [IO.FileOptions]::WriteThrough)
  "ctor1 ok"; $fs.Close()
} catch { "ctor1 failed: " + $_.Exception.Message }
try {
  $fs = New-Object IO.FileStream -ArgumentList "$dir\seq", 'Create', 'Write', 'None', 1048576, ([IO.FileOptions]::WriteThrough)
  "ctor2 ok"; $buf = New-Object byte[] 1048576; $fs.Write($buf,0,$buf.Length); $fs.Flush($true); "flush ok"; $fs.Close()
} catch { "ctor2 failed: " + $_.Exception.Message }
Remove-Item -Recurse -Force $dir`
	cmd, in := remote.PowerShellAuto(src)
	out, errs, code, err := winRun(t, c, ctx, cmd, in)
	t.Logf("code=%d err=%v\n%s\nstderr=%q", code, err, out, errs)
}

func TestWinLiveBench(t *testing.T) {
	c, _, ctx := winLive(t)
	b, err := c.TestBench(ctx, "win", nil)
	logJSON(t, "bench", b, err, 0)
	if err != nil || b.SeqWrite == nil {
		t.Errorf("disk bench missing: %v", err)
	}
}
