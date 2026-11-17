package actions

// The nettest domain: probes that need a server's exit IP. nettest.media asks, from the server, which streaming, music,
// AI and other services its IP can use. Everything is a read-only GET made by curl on the server; see
// spec/design/ip-quality.md.

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/nettest"
	"github.com/vpsmaster/app-mygo/internal/risk"
)

// mediaRunner is the seam to the server: tests replace it so that no SSH connection is needed.
var mediaRunner = struct {
	Media func(ctx context.Context, e *Env, id string, opt nettest.MediaOptions) (nettest.MediaResult, error)
}{
	Media: func(ctx context.Context, e *Env, id string, opt nettest.MediaOptions) (nettest.MediaResult, error) {
		return e.Core.TestMediaWith(ctx, id, opt)
	},
}

func init() { register(nettestActions) }

func nettestActions() []Action {
	return []Action{{
		Domain: "nettest", Op: "media",
		Summary: "Check from a server which streaming, music, AI and other services its exit IP can use: Netflix, Disney+, Prime Video, HBO Max, Hulu, Paramount+, Peacock, YouTube Premium, Bilibili (HK/MO/TW), Spotify, ChatGPT, Gemini, Claude, TikTok, Steam, Google search captcha, Wikipedia editing. Read-only: a few GET requests per service made with curl on the server, nothing is logged in or submitted. Each item is unlocked / partial (own productions or part of the features) / blocked / failed (probe did not work, not a verdict) / skipped, with the detected region and a short detail; `checked` is the day the rule was last verified. Results are stored in the test history (kind `media`). Give one `server` or several `servers` by alias.",
		Params: []Param{
			{Name: "server", Type: String, Desc: "Server alias."},
			{Name: "servers", Type: Strings, Desc: "More server aliases (probed two at a time)."},
			{Name: "ids", Type: Strings, Desc: "Only these services (ids: " + strings.Join(nettest.MediaIDs(), ", ") + "); omit for all."},
			{Name: "ipv", Type: Enum, Enum: []string{"4", "6"}, Default: "4", Desc: "Which IP version of the server to test."},
		},
		Risk: risk.Low,
		Describe: func(a Args) string {
			v := a.Str("ipv")
			if v == "" {
				v = "4"
			}
			return fmt.Sprintf(i18n.Tr("在 %s 上探测流媒体与 AI 服务的解锁情况（IPv%s，只读请求）"), serverText(mediaServers(a)), v)
		},
		Covers: []string{"TestMedia", "TestMediaWith"},
		Run:    nettestMedia,
	}}
}

func mediaServers(a Args) []string {
	var out []string
	if s := strings.TrimSpace(a.Str("server")); s != "" {
		out = append(out, s)
	}
	return append(out, a.Strings("servers")...)
}

// mediaStatusText is the one line shown next to a finished service: "完整解锁 · US".
func mediaStatusText(it nettest.MediaItem) string {
	label := map[nettest.MediaStatus]string{
		nettest.MediaUnlocked: i18n.Tr("解锁"), nettest.MediaPartial: i18n.Tr("部分解锁"), nettest.MediaBlocked: i18n.Tr("不可用"),
		nettest.MediaFailed: i18n.Tr("探测失败"), nettest.MediaSkipped: i18n.Tr("已跳过"),
	}[it.Status]
	if it.Region != "" {
		label += " · " + it.Region
	}
	return label
}

type mediaItemOut struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Group   string `json:"group"`
	Status  string `json:"status"`
	Region  string `json:"region,omitempty"`
	Detail  string `json:"detail"`
	Ms      int    `json:"ms"`
	Checked string `json:"checked"`
}

func mediaOut(r nettest.MediaResult) map[string]any {
	items := make([]mediaItemOut, 0, len(r.Items))
	for _, it := range r.Items {
		items = append(items, mediaItemOut{it.ID, it.Name, it.Group, string(it.Status), it.Region, it.Detail, it.Ms, it.Checked})
	}
	return map[string]any{"ip": r.IP, "ip_version": r.Version, "time": r.At.Format("2006-01-02 15:04:05"), "items": items,
		"summary": map[string]int{"unlocked": r.Summary.Unlocked, "partial": r.Summary.Partial, "blocked": r.Summary.Blocked, "failed": r.Summary.Failed},
		"notes":   r.Notes}
}

func nettestMedia(ctx context.Context, e *Env, a Args) (Result, error) {
	ipv := 4
	switch a.Str("ipv") {
	case "", "4":
	case "6":
		ipv = 6
	default:
		return Result{}, fail("bad_args", ErrBadArgs, "ipv must be 4 or 6")
	}
	valid := map[string]bool{}
	for _, id := range nettest.MediaIDs() {
		valid[id] = true
	}
	ids := a.Strings("ids")
	for _, id := range ids {
		if !valid[strings.ToLower(strings.TrimSpace(id))] {
			return Result{}, fail("bad_args", ErrBadArgs, "unknown service id %q (valid: %s)", id, strings.Join(nettest.MediaIDs(), ", "))
		}
	}
	targets, err := opsServers(ctx, e, mediaServers(a), false)
	if err != nil {
		return Result{}, err
	}
	// progress: one event when a server starts, one per finished service (Data is its nettest.MediaItem, Diag included)
	progress := StepProgressFrom(ctx)
	perServer := len(ids)
	if perServer == 0 {
		perServer = len(nettest.MediaIDs())
	}
	total := perServer * len(targets)
	var finished int
	var pmu sync.Mutex // the count and the event of a finished service go out together, so Done never goes back
	out := make([]nettest.MediaResult, len(targets))
	errs := make([]error, len(targets))
	done := make(chan int, len(targets))
	sem := make(chan struct{}, 2)
	for i, t := range targets {
		go func() {
			sem <- struct{}{}
			defer func() { <-sem; done <- i }()
			label := func(name string) string {
				if len(targets) > 1 {
					return t.Alias + " · " + name
				}
				return name
			}
			pmu.Lock()
			progress(StepProgress{Done: finished, Total: total, Item: t.Alias, Detail: i18n.Tr("探测中…")})
			pmu.Unlock()
			opt := nettest.MediaOptions{IDs: ids, IPVersion: ipv, OnItem: func(it nettest.MediaItem, _, _ int) {
				pmu.Lock()
				defer pmu.Unlock()
				finished++
				p := StepProgress{Done: finished, Total: total, Item: label(it.Name), Detail: mediaStatusText(it), Data: it}
				if it.Status == nettest.MediaFailed {
					p.Err = it.Detail
				}
				progress(p)
			}}
			out[i], errs[i] = mediaRunner.Media(ctx, e, t.ID, opt)
		}()
	}
	for range targets {
		<-done
	}
	data := map[string]any{}
	fails := 0
	var u, p, b int
	for i, t := range targets {
		if errs[i] != nil {
			data[t.Alias] = map[string]any{"error": errs[i].Error()}
			fails++
			continue
		}
		data[t.Alias] = mediaOut(out[i])
		u, p, b = u+out[i].Summary.Unlocked, p+out[i].Summary.Partial, b+out[i].Summary.Blocked
	}
	sum := fmt.Sprintf(i18n.Tr("%d 台"), len(targets))
	if len(targets) == 1 && fails == 0 {
		sum = fmt.Sprintf(i18n.Tr("解锁 %d · 部分 %d · 不可用 %d"), u, p, b)
	}
	if fails > 0 {
		sum += fmt.Sprintf(i18n.Tr("，%d 台失败"), fails)
	}
	return Result{Summary: sum, Data: data}, nil
}
