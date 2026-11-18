package nettest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"

	"github.com/vpsmaster/app-mygo/internal/remote"
)

// KindCarrierPing is the result kind of the ping from a server to a carrier's test target (test_result.kind): the
// reply time and loss the host cards show for the three networks.
const KindCarrierPing = "carrier_ping"

// keepCarrierPing is how many results of that kind are kept per server: an hourly run is one per carrier, so this is
// about three days of the trend line.
const keepCarrierPing = 200

// DefaultPingCount is how many echo requests one run sends.
const DefaultPingCount = 10

// ErrNoPing is returned when the server has no ping program.
var ErrNoPing = errors.New("服务器上没有 ping 命令")

// CarrierPing is one run of ping from a server to a route target.
type CarrierPing struct {
	Carrier string  `json:"carrier,omitempty"` // ct | cu | cm
	Name    string  `json:"name,omitempty"`    // 上海电信
	Target  string  `json:"target"`
	Sent    int     `json:"sent"`
	Recv    int     `json:"recv"`
	LossPct float64 `json:"loss_pct"`
	Min     float64 `json:"min"` // ms; all three are 0 when nothing came back
	Avg     float64 `json:"avg"`
	Max     float64 `json:"max"`
}

var (
	// iputils / busybox: "10 packets transmitted, 10 received, 0% packet loss" (busybox: "10 packets received")
	pingLossRe = regexp.MustCompile(`(\d+) packets transmitted, (\d+)(?: packets)? received.*?(\d+(?:\.\d+)?)% packet loss`)
	pingRTTRe  = regexp.MustCompile(`(?:rtt|round-trip) min/avg/max(?:/[a-z]+)? = (\d+(?:\.\d+)?)/(\d+(?:\.\d+)?)/(\d+(?:\.\d+)?)`)
	// Windows, any language: "Sent = 10, Received = 10, Lost = 0 (0% loss)" / "已发送 = 10，已接收 = 10，丢失 = 0 (0% 丢失)"
	winLossRe = regexp.MustCompile(`= (\d+)[,，]\s*[^=]*?= (\d+)[,，]\s*[^=]*?= (\d+)\s*\((\d+)%`)
	// "Minimum = 160ms, Maximum = 165ms, Average = 162ms" / "最短 = 160ms，最长 = 165ms，平均 = 162ms": min, max, avg
	winRTTRe = regexp.MustCompile(`= (\d+)ms[,，][^=]*= (\d+)ms[,，][^=]*= (\d+)ms`)
)

// ParsePing reads the summary of ping (Linux iputils or busybox, Windows in English or Chinese).
func ParsePing(raw string) (CarrierPing, error) {
	num := func(s string) float64 { v, _ := strconv.ParseFloat(s, 64); return v }
	var p CarrierPing
	if m := pingLossRe.FindStringSubmatch(raw); m != nil {
		p.Sent, p.Recv, p.LossPct = int(num(m[1])), int(num(m[2])), num(m[3])
		if r := pingRTTRe.FindStringSubmatch(raw); r != nil {
			p.Min, p.Avg, p.Max = round1(num(r[1])), round1(num(r[2])), round1(num(r[3]))
		}
		return p, nil
	}
	if m := winLossRe.FindStringSubmatch(raw); m != nil {
		p.Sent, p.Recv, p.LossPct = int(num(m[1])), int(num(m[2])), num(m[4])
		if r := winRTTRe.FindStringSubmatch(raw); r != nil {
			p.Min, p.Max, p.Avg = num(r[1]), num(r[2]), num(r[3])
		}
		return p, nil
	}
	return p, fmt.Errorf("ping: no summary in the output")
}

// RunPing sends count echo requests (DefaultPingCount when 0) from the server to target.
func RunPing(ctx context.Context, run remote.Runner, fam remote.Family, target string, count int) (CarrierPing, error) {
	if !ValidTarget(target) {
		return CarrierPing{}, fmt.Errorf("invalid ping target %q", target)
	}
	if count <= 0 {
		count = DefaultPingCount
	}
	sc, err := remote.SharedArgs("ping", fam, remote.Arg{Var: "TARGET", Val: target}, remote.Arg{Var: "COUNT", Val: strconv.Itoa(count)})
	if err != nil {
		return CarrierPing{}, err
	}
	out, _, err := run(ctx, sc, nil)
	if err != nil {
		return CarrierPing{}, err
	}
	raw, err := remote.Result(out)
	if err != nil {
		return CarrierPing{}, err
	}
	var r struct {
		Tool string `json:"tool"`
		Raw  string `json:"raw"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return CarrierPing{}, fmt.Errorf("ping result: %w", err)
	}
	switch r.Tool {
	case "none":
		return CarrierPing{}, ErrNoPing
	case "error":
		return CarrierPing{}, fmt.Errorf("ping script rejected target %q", target)
	}
	p, err := ParsePing(r.Raw)
	p.Target = target
	return p, err
}

// Ping sends the echo requests and stores the result, for the carrier and display name given (e.g. cu, 上海联通).
func (t *Tester) Ping(ctx context.Context, serverID string, run remote.Runner, fam remote.Family, carrier, name, target string, count int) (CarrierPing, error) {
	p, err := RunPing(ctx, run, fam, target, count)
	if err != nil {
		if ctx.Err() != nil {
			return p, ErrCancelled
		}
		return p, err
	}
	p.Carrier, p.Name = carrier, name
	_, err = t.save(ctx, serverID, KindCarrierPing, p)
	return p, err
}
