package actions

import (
	"context"
	"fmt"
	"strings"

	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/risk"
)

func init() { register(carrierActions) }

func carrierActions() []Action {
	return []Action{{
		Domain: "nettest", Op: "carrier",
		Summary: "Test now, from a server, the three Chinese carriers (China Telecom, Unicom, Mobile): one ping sample (ten pings 0.25 s apart, reply time and packet loss; three on a Windows host) and/or the return-route backbone, to the first route target of each carrier. Read-only network probes made on the server. Besides, from this machine, one sample of ten TCP connects to the server's SSH port (never through a jump host or proxy), the 本机 strip of the card. The ping samples are stored as one point per carrier of the host card's latency and loss strips, the route traces in the test history (kind `route`). `what` is all (default), ping or route. The ping sample takes a few seconds, the route trace up to a minute.",
		Params: []Param{
			{Name: "server", Type: String, Required: true, Desc: "Server alias."},
			{Name: "what", Type: Enum, Enum: []string{"all", "ping", "route"}, Default: "all", Desc: "Which tests to run."},
		},
		Risk: risk.Low,
		Describe: func(a Args) string {
			return fmt.Sprintf(i18n.Tr("在 %s 上测试到三网的回程线路、延迟和丢包（只读探测）"), serverText([]string{a.Str("server")}))
		},
		Covers: []string{"CarrierTest"},
		Run:    nettestCarrier,
	}}
}

func nettestCarrier(ctx context.Context, e *Env, a Args) (Result, error) {
	what := strings.ToLower(strings.TrimSpace(a.Str("what")))
	switch what {
	case "":
		what = "all"
	case "all", "ping", "route":
	default:
		return Result{}, fail("bad_args", ErrBadArgs, "what must be all, ping or route")
	}
	targets, err := opsServers(ctx, e, []string{a.Str("server")}, false)
	if err != nil {
		return Result{}, err
	}
	t := targets[0]
	run, err := e.Core.CarrierTest(ctx, t.ID, what != "ping", what != "route")
	if err != nil {
		return Result{}, err
	}
	sum := fmt.Sprintf(i18n.Tr("延迟 %d 项 · 回程 %d 项"), run.Pings+run.Local, run.Routes)
	if n := len(run.Errors); n > 0 {
		sum += fmt.Sprintf(i18n.Tr("，%d 项失败"), n)
	}
	return Result{Summary: sum, Data: map[string]any{"server": t.Alias, "pings": run.Pings, "local": run.Local, "routes": run.Routes, "errors": run.Errors}}, nil
}
