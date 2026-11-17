package nettest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/vpsmaster/app-mygo/internal/remote"
)

// Speed is the result of a download test (test_result kind "speed").
type Speed struct {
	URL     string    `json:"url"`
	Name    string    `json:"name,omitempty"` // display name of the test point
	Bytes   int64     `json:"bytes"`
	Seconds float64   `json:"seconds"`
	Mbps    float64   `json:"mbps"`    // megabits per second (1e6 bits)
	Samples []float64 `json:"samples"` // one value per second
	Error   string    `json:"error,omitempty"`
}

// ProgressPrefix marks the per-second progress lines of speed.sh and bench.sh.
const ProgressPrefix = "__VPSM_PROG__"

// progressLines returns an output handler that turns streamed script output into progress lines.
func progressLines(fn func(payload []byte)) func([]byte) {
	ls := remote.NewLineSplitter(func(line string) {
		if i := strings.Index(line, ProgressPrefix); i >= 0 {
			fn([]byte(line[i+len(ProgressPrefix):]))
		}
	})
	return func(b []byte) { ls.Write(b) }
}

// ValidSpeedURL reports whether u is an http(s) URL the speed script will accept.
func ValidSpeedURL(u string) bool {
	p, err := url.Parse(u)
	return err == nil && (p.Scheme == "http" || p.Scheme == "https") && p.Host != "" && !strings.ContainsAny(u, "\r\n\x00")
}

// RunSpeed downloads url on the server for at most seconds seconds or maxMB megabytes and reports the throughput.
// onProgress receives the megabits per second of every elapsed second while it runs (it drives the gauge). The
// download goes to a temporary directory on the server that the script removes, also when ctx is cancelled.
func RunSpeed(ctx context.Context, run remote.Runner, fam remote.Family, rawURL string, seconds, maxMB int, onProgress func(mbps float64)) (Speed, error) {
	if !ValidSpeedURL(rawURL) {
		return Speed{}, fmt.Errorf("invalid speed test url %q", rawURL)
	}
	if seconds < 1 {
		seconds = 10
	}
	if maxMB < 1 {
		maxMB = 100
	}
	sc, err := remote.SharedArgs("speed", fam, remote.Arg{Var: "URL", Val: rawURL}, remote.Arg{Var: "SECS", Val: strconv.Itoa(seconds)},
		remote.Arg{Var: "MAX_MB", Val: strconv.Itoa(maxMB)})
	if err != nil {
		return Speed{}, err
	}
	var on func([]byte)
	if onProgress != nil {
		on = progressLines(func(p []byte) {
			var v struct {
				T    int     `json:"t"`
				Mbps float64 `json:"mbps"`
			}
			if json.Unmarshal(p, &v) == nil && v.T > 0 {
				onProgress(v.Mbps)
			}
		})
	}
	out, _, err := run(ctx, sc, on)
	if err != nil {
		if ctx.Err() != nil {
			return Speed{}, ErrCancelled
		}
		return Speed{}, err
	}
	raw, err := remote.Result(out)
	if err != nil {
		return Speed{}, err
	}
	var s Speed
	if err := json.Unmarshal(raw, &s); err != nil {
		return Speed{}, fmt.Errorf("speed result: %w", err)
	}
	if s.Error != "" {
		return s, errors.New(s.Error)
	}
	return s, nil
}
