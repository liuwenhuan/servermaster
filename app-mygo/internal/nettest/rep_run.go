package nettest

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"strings"

	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/remote"
)

// egressLinux prints VPSM_IP4=<addr> / VPSM_IP6=<addr> for every family that answers; VPSM_NOFETCH=1 when the host
// has neither curl nor wget.
const egressLinux = `
if command -v curl >/dev/null 2>&1; then F=curl; elif command -v wget >/dev/null 2>&1; then F=wget; else echo VPSM_NOFETCH=1; exit 0; fi
fetch() {
  if [ "$F" = curl ]; then curl -fs -"$1" -m 8 "$2" 2>/dev/null; else wget -qO- -"$1" -T 8 "$2" 2>/dev/null; fi
}
for v in 4 6; do
  if [ "$v" = 4 ]; then urls="https://api.ipify.org https://ipv4.icanhazip.com https://ifconfig.me/ip"; else urls="https://api6.ipify.org https://ipv6.icanhazip.com https://ifconfig.me/ip"; fi
  for u in $urls; do
    r=$(fetch $v "$u" | head -n 1 | tr -d ' \r\n')
    case "$r" in ""|*[!0-9a-fA-F:.]*) continue;; esac
    echo "VPSM_IP$v=$r"
    break
  done
done
exit 0
`

const egressWindows = `
$ProgressPreference = 'SilentlyContinue'
foreach ($v in 4, 6) {
  if ($v -eq 4) { $urls = 'https://api.ipify.org', 'https://ipv4.icanhazip.com', 'https://ifconfig.me/ip' } else { $urls = 'https://api6.ipify.org', 'https://ipv6.icanhazip.com' }
  foreach ($u in $urls) {
    try {
      $r = (Invoke-RestMethod -Uri $u -TimeoutSec 8 -UseBasicParsing).ToString().Trim()
      if ($r -match '^[0-9a-fA-F:.]+$') { Write-Output "VPSM_IP$v=$r"; break }
    } catch {}
  }
}
`

// ErrNoEgressIP means the server did not report a public address.
var ErrNoEgressIP = errors.New("no egress IP")

// EgressIPs asks the server for its outgoing public addresses (IPv4 first, then IPv6 when it has one).
func EgressIPs(ctx context.Context, run remote.Runner, fam remote.Family) ([]netip.Addr, error) {
	sc := remote.Script{Command: "sh -s", Stdin: []byte(egressLinux)}
	if fam == remote.Windows {
		sc.Command, sc.Stdin = remote.PowerShellAuto(egressWindows)
	}
	out, _, err := run(ctx, sc, nil)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ErrCancelled
		}
		return nil, fmt.Errorf(i18n.Tr("无法在服务器上取得出口 IP：%w"), err)
	}
	return parseEgress(out)
}

func parseEgress(out []byte) ([]netip.Addr, error) {
	var got []netip.Addr
	var bad error
	seen := map[netip.Addr]bool{}
	noFetch := false
	scn := bufio.NewScanner(bytes.NewReader(out))
	for scn.Scan() {
		line := strings.TrimSpace(scn.Text())
		if line == "VPSM_NOFETCH=1" {
			noFetch = true
			continue
		}
		if !strings.HasPrefix(line, "VPSM_IP4=") && !strings.HasPrefix(line, "VPSM_IP6=") {
			continue
		}
		a, err := ParsePublicIP(line[len("VPSM_IP4="):])
		if err != nil {
			bad = err
			continue
		}
		if !seen[a] {
			seen[a] = true
			got = append(got, a)
		}
	}
	if len(got) == 0 {
		switch {
		case bad != nil:
			return nil, bad
		case noFetch:
			return nil, fmt.Errorf("%w: %s", ErrNoEgressIP, i18n.Tr("服务器上没有 curl 或 wget，无法取得出口 IP"))
		}
		return nil, fmt.Errorf("%w: %s", ErrNoEgressIP, i18n.Tr("服务器无法访问取 IP 的网站（api.ipify.org 等），可能没有外网；也可以直接填入要测的 IP"))
	}
	// IPv4 first
	if len(got) == 2 && got[0].Is6() {
		got[0], got[1] = got[1], got[0]
	}
	return got, nil
}

// Reputation finds the server's egress addresses, checks each and stores one history row per address (kind
// "reputation"). A cancelled run stores nothing.
func (t *Tester) Reputation(ctx context.Context, serverID string, run remote.Runner, fam remote.Family, env *RepEnv) ([]RepResult, error) {
	ips, err := EgressIPs(ctx, run, fam)
	if err != nil {
		return nil, err
	}
	out := make([]RepResult, len(ips))
	for i, ip := range ips {
		out[i] = env.Check(ctx, ip)
	}
	if ctx.Err() != nil {
		return out, ErrCancelled
	}
	for i := range out {
		out[i].At = t.now()
		if _, err := t.save(ctx, serverID, KindReputation, out[i]); err != nil {
			return out, err
		}
	}
	return out, nil
}

// SummaryRep is the one-line description of a stored reputation result.
func repSummary(js []byte) string {
	var r RepResult
	if json.Unmarshal(js, &r) != nil {
		return ""
	}
	return RepLine(r)
}

// RepLine is the one-line description of a reputation result ("203.0.113.5 · 信誉 82（纯净）· 纯家宽 IP · AS7922 Comcast").
func RepLine(r RepResult) string {
	if r.Score < 0 {
		return r.IP + " · " + i18n.Tr("无有效来源")
	}
	nat := r.NatureLabel
	if nat == "" {
		nat = natureLabel(r.Nature)
	}
	s := fmt.Sprintf(i18n.Tr("%s · 信誉 %d（%s）· %s"), r.IP, r.Score, repLevelText(r.Level), nat)
	if as := strings.TrimSpace(r.Network.ASN + " " + firstNonEmpty(r.Network.Org, r.Org)); as != "" {
		s += " · " + as
	}
	return s
}

func repLevelText(l string) string {
	switch l {
	case "clean":
		return i18n.Tr("纯净")
	case "fair":
		return i18n.Tr("一般")
	case "risky":
		return i18n.Tr("有风险")
	case "bad":
		return i18n.Tr("差")
	}
	return i18n.Tr("未知")
}
