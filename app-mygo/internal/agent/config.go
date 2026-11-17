package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/vpsmaster/app-mygo/internal/i18n"
)

// Default is the configuration a host gets when nothing was set. Windows checks less often (PowerShell is heavier to
// start than a shell script).
func Default(windows bool) Config {
	c := Config{
		InternetTargets:  []string{"1.1.1.1", "8.8.8.8", "223.5.5.5"},
		RouteTargets:     []string{"1.1.1.1", "223.5.5.5"},
		NetIntervalS:     60,
		SysIntervalS:     300,
		RouteIntervalMin: 720, // every 12 hours
		ThCPU:            85, ThMem: 90, ThDisk: 90, ThLoad: 2, ThMinutes: 5,
	}
	if windows {
		c.NetIntervalS = 120
	}
	return c
}

// Limits of the configuration (the contract, section 2).
const (
	MaxInternetTargets = 10
	MaxCustomTargets   = 20
	MaxRouteTargets    = 5
	maxTargetLen       = 253
)

// targetRe is what a target may look like: a domain name, an IPv4 or an IPv6 address. It cannot start with "-" (it
// would be taken for an option by ping or traceroute).
var targetRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.:_-]*$`)

// WithDefaults fills what is unset: a nil target list and a zero number are replaced by the default of the OS. An
// empty (non-nil) list stays empty: it switches that check off.
func (c Config) WithDefaults(windows bool) Config {
	d := Default(windows)
	if c.InternetTargets == nil {
		c.InternetTargets = d.InternetTargets
	}
	if c.RouteTargets == nil {
		c.RouteTargets = d.RouteTargets
	}
	if c.NetIntervalS == 0 {
		c.NetIntervalS = d.NetIntervalS
	}
	if c.SysIntervalS == 0 {
		c.SysIntervalS = d.SysIntervalS
	}
	if c.RouteIntervalMin == 0 {
		c.RouteIntervalMin = d.RouteIntervalMin
	}
	if c.ThCPU == 0 {
		c.ThCPU = d.ThCPU
	}
	if c.ThMem == 0 {
		c.ThMem = d.ThMem
	}
	if c.ThDisk == 0 {
		c.ThDisk = d.ThDisk
	}
	if c.ThLoad == 0 {
		c.ThLoad = d.ThLoad
	}
	if c.ThMinutes == 0 {
		c.ThMinutes = d.ThMinutes
	}
	return c
}

// Normalize trims the targets and drops empty ones and duplicates (a nil list stays nil, an empty one empty).
func (c Config) Normalize() Config {
	c.InternetTargets = tidy(c.InternetTargets)
	c.CustomTargets = tidy(c.CustomTargets)
	c.RouteTargets = tidy(c.RouteTargets)
	return c
}

func tidy(l []string) []string {
	if l == nil {
		return nil
	}
	out := make([]string, 0, len(l))
	seen := map[string]bool{}
	for _, s := range l {
		for _, w := range strings.Fields(s) {
			if !seen[w] {
				seen[w] = true
				out = append(out, w)
			}
		}
	}
	return out
}

// Validate checks a complete configuration (zero values are not defaults here: use WithDefaults first).
func (c Config) Validate() error {
	lists := []struct {
		name string
		l    []string
		max  int
	}{
		{"internet_targets", c.InternetTargets, MaxInternetTargets},
		{"custom_targets", c.CustomTargets, MaxCustomTargets},
		{"route_targets", c.RouteTargets, MaxRouteTargets},
	}
	for _, x := range lists {
		if len(x.l) > x.max {
			return fmt.Errorf(i18n.Tr("%s 最多 %d 个目标"), x.name, x.max)
		}
		for _, t := range x.l {
			if len(t) > maxTargetLen || !targetRe.MatchString(t) {
				return fmt.Errorf(i18n.Tr("%s 里的“%s”不是有效的域名或 IP"), x.name, t)
			}
		}
	}
	switch c.NetIntervalS {
	case 60, 120, 300:
	default:
		return errors.New(i18n.Tr("联网检查间隔只能是 60、120 或 300 秒"))
	}
	rng := func(name string, v, lo, hi float64) error {
		if v < lo || v > hi {
			return fmt.Errorf(i18n.Tr("%s 应在 %g 到 %g 之间"), name, lo, hi)
		}
		return nil
	}
	for _, e := range []error{
		rng("sys_interval_s", float64(c.SysIntervalS), 60, 3600),
		rng("route_interval_min", float64(c.RouteIntervalMin), 10, 10080),
		rng("th_cpu", c.ThCPU, 1, 100),
		rng("th_mem", c.ThMem, 1, 100),
		rng("th_disk", c.ThDisk, 1, 100),
		rng("th_load", c.ThLoad, 0.1, 1000),
		rng("th_minutes", float64(c.ThMinutes), 1, 1440),
	} {
		if e != nil {
			return e
		}
	}
	return nil
}

// Render writes the text of agent.conf for the host (the unset values replaced by the Linux defaults), after
// checking it. The header lines are comments the script skips; the file is what the script reads line by line.
func (c Config) Render() (string, error) {
	c = c.WithDefaults(false).Normalize()
	if err := c.Validate(); err != nil {
		return "", err
	}
	num := func(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }
	var b strings.Builder
	b.WriteString("# ServerMaster 主机监控服务 · 配置 / host agent configuration\n")
	b.WriteString("# 由 ServerMaster 应用下发，请在应用里修改。Written by the ServerMaster app: change it there.\n")
	fmt.Fprintf(&b, "internet_targets=%s\n", strings.Join(c.InternetTargets, " "))
	fmt.Fprintf(&b, "custom_targets=%s\n", strings.Join(c.CustomTargets, " "))
	fmt.Fprintf(&b, "route_targets=%s\n", strings.Join(c.RouteTargets, " "))
	fmt.Fprintf(&b, "net_interval_s=%d\n", c.NetIntervalS)
	fmt.Fprintf(&b, "sys_interval_s=%d\n", c.SysIntervalS)
	fmt.Fprintf(&b, "route_interval_min=%d\n", c.RouteIntervalMin)
	fmt.Fprintf(&b, "th_cpu=%s\n", num(c.ThCPU))
	fmt.Fprintf(&b, "th_mem=%s\n", num(c.ThMem))
	fmt.Fprintf(&b, "th_disk=%s\n", num(c.ThDisk))
	fmt.Fprintf(&b, "th_load=%s\n", num(c.ThLoad))
	fmt.Fprintf(&b, "th_minutes=%d\n", c.ThMinutes)
	return b.String(), nil
}

// Parse reads the text of an agent.conf: the reverse of Render. Comments, blank lines and unknown keys are skipped, a
// missing key takes its default, a value that is not valid is an error.
func Parse(text string) (Config, error) {
	c := Default(false)
	c.CustomTargets = nil
	for n, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		bad := func(err error) error { return fmt.Errorf(i18n.Tr("第 %d 行 %s：%v"), n+1, k, err) }
		list := func() []string { return append([]string{}, strings.Fields(v)...) }
		atoi := func(dst *int) error {
			x, err := strconv.Atoi(v)
			if err != nil {
				return bad(errors.New(i18n.Tr("不是整数")))
			}
			*dst = x
			return nil
		}
		atof := func(dst *float64) error {
			x, err := strconv.ParseFloat(v, 64)
			if err != nil {
				return bad(errors.New(i18n.Tr("不是数字")))
			}
			*dst = x
			return nil
		}
		var err error
		switch k {
		case "internet_targets":
			c.InternetTargets = list()
		case "custom_targets":
			c.CustomTargets = list()
		case "route_targets":
			c.RouteTargets = list()
		case "net_interval_s":
			err = atoi(&c.NetIntervalS)
		case "sys_interval_s":
			err = atoi(&c.SysIntervalS)
		case "route_interval_min":
			err = atoi(&c.RouteIntervalMin)
		case "th_cpu":
			err = atof(&c.ThCPU)
		case "th_mem":
			err = atof(&c.ThMem)
		case "th_disk":
			err = atof(&c.ThDisk)
		case "th_load":
			err = atof(&c.ThLoad)
		case "th_minutes":
			err = atoi(&c.ThMinutes)
		}
		if err != nil {
			return Config{}, err
		}
	}
	if err := c.Validate(); err != nil {
		return Config{}, err
	}
	return c, nil
}

// Hash identifies a configuration (the rendered text): the app remembers the hash of what it last gave a host and
// compares it with the configuration that should apply now.
func (c Config) Hash() (string, error) {
	t, err := c.Render()
	if err != nil {
		return "", err
	}
	return HashText(t), nil
}

// HashText is the hash of a rendered configuration.
func HashText(text string) string {
	h := sha256.Sum256([]byte(text))
	return hex.EncodeToString(h[:8])
}
