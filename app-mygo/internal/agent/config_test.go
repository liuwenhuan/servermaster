package agent

import (
	"reflect"
	"strings"
	"testing"
)

func TestRenderParseRoundTrip(t *testing.T) {
	for name, c := range map[string]Config{
		"linux default":   Default(false),
		"windows default": Default(true),
		"custom": {InternetTargets: []string{"9.9.9.9"}, CustomTargets: []string{"db.example.com", "10.0.0.1", "fe80::1"}, RouteTargets: []string{"1.1.1.1"},
			NetIntervalS: 300, SysIntervalS: 60, RouteIntervalMin: 10, ThCPU: 70.5, ThMem: 80, ThDisk: 95, ThLoad: 0.5, ThMinutes: 15},
		"checks off": {InternetTargets: []string{}, RouteTargets: []string{}, NetIntervalS: 60, SysIntervalS: 300, RouteIntervalMin: 720,
			ThCPU: 85, ThMem: 90, ThDisk: 90, ThLoad: 2, ThMinutes: 5},
	} {
		text, err := c.Render()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		back, err := Parse(text)
		if err != nil {
			t.Fatalf("%s: parse: %v\n%s", name, err, text)
		}
		want := c.WithDefaults(false).Normalize()
		norm := func(c Config) Config { // nil and empty lists mean the same after the round trip for the optional ones
			if len(c.CustomTargets) == 0 {
				c.CustomTargets = nil
			}
			return c
		}
		if !reflect.DeepEqual(norm(back), norm(want)) {
			t.Errorf("%s: round trip\n got %+v\nwant %+v\n%s", name, back, want, text)
		}
		again, _ := back.Render()
		if again != text {
			t.Errorf("%s: render is not stable:\n%s\n%s", name, text, again)
		}
	}
}

func TestRenderFormat(t *testing.T) {
	text, err := Config{}.Render() // all unset: the defaults
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"internet_targets=1.1.1.1 8.8.8.8 223.5.5.5\n", "custom_targets=\n", "route_targets=1.1.1.1 223.5.5.5\n",
		"net_interval_s=60\n", "sys_interval_s=300\n", "route_interval_min=720\n", "th_cpu=85\n", "th_load=2\n", "th_minutes=5\n"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in\n%s", want, text)
		}
	}
	for _, l := range strings.Split(strings.TrimSpace(text), "\n") {
		if !strings.HasPrefix(l, "#") && !strings.Contains(l, "=") {
			t.Errorf("not a comment or a key=value line: %q", l)
		}
		if strings.Contains(l, "#") && !strings.HasPrefix(l, "#") {
			t.Errorf("an inline comment would make the host ignore the line: %q", l)
		}
	}
}

func TestParseTolerantAndStrict(t *testing.T) {
	c, err := Parse("# comment\n\nunknown_key=whatever\nth_cpu=70\r\nnonsense line\ncustom_targets=a.example.com  b.example.com\n")
	if err != nil {
		t.Fatal(err)
	}
	if c.ThCPU != 70 || !reflect.DeepEqual(c.CustomTargets, []string{"a.example.com", "b.example.com"}) || c.NetIntervalS != 60 {
		t.Errorf("parsed %+v", c)
	}
	for _, bad := range []string{"th_cpu=abc\n", "net_interval_s=45\n", "th_cpu=0\n", "th_cpu=101\n", "internet_targets=a;b\n", "sys_interval_s=5\n", "net_interval_s=1.5\n"} {
		if _, err := Parse(bad); err == nil {
			t.Errorf("Parse(%q) should fail", bad)
		}
	}
}

func TestValidateRejects(t *testing.T) {
	ok := Default(false)
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	cases := map[string]func(*Config){
		"space inside":     func(c *Config) { c.CustomTargets = []string{"a b"} },
		"shell metachar":   func(c *Config) { c.CustomTargets = []string{"a;rm -rf /"} },
		"dollar":           func(c *Config) { c.InternetTargets = []string{"$(id)"} },
		"quote":            func(c *Config) { c.RouteTargets = []string{"a'b"} },
		"option injection": func(c *Config) { c.CustomTargets = []string{"-f"} },
		"leading dot":      func(c *Config) { c.CustomTargets = []string{".hidden"} },
		"empty target":     func(c *Config) { c.CustomTargets = []string{""} },
		"newline":          func(c *Config) { c.CustomTargets = []string{"a\nb"} },
		"too long":         func(c *Config) { c.CustomTargets = []string{strings.Repeat("a", 254)} },
		"too many route": func(c *Config) {
			c.RouteTargets = []string{"1.1.1.1", "1.1.1.2", "1.1.1.3", "1.1.1.4", "1.1.1.5", "1.1.1.6"}
		},
		"too many internet": func(c *Config) {
			c.InternetTargets = strings.Fields("1.1.1.1 1.1.1.2 1.1.1.3 1.1.1.4 1.1.1.5 1.1.1.6 1.1.1.7 1.1.1.8 1.1.1.9 1.1.1.10 1.1.1.11")
		},
		"net interval":       func(c *Config) { c.NetIntervalS = 90 },
		"sys interval low":   func(c *Config) { c.SysIntervalS = 59 },
		"sys interval high":  func(c *Config) { c.SysIntervalS = 3601 },
		"route interval low": func(c *Config) { c.RouteIntervalMin = 9 },
		"route interval big": func(c *Config) { c.RouteIntervalMin = 10081 },
		"cpu zero":           func(c *Config) { c.ThCPU = 0 },
		"mem over":           func(c *Config) { c.ThMem = 101 },
		"disk negative":      func(c *Config) { c.ThDisk = -1 },
		"load zero":          func(c *Config) { c.ThLoad = 0 },
		"minutes zero":       func(c *Config) { c.ThMinutes = 0 },
		"minutes big":        func(c *Config) { c.ThMinutes = 1441 },
	}
	for name, mut := range cases {
		c := Default(false)
		mut(&c)
		if err := c.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
		// Render tidies the lists first (words split at spaces, empty ones dropped), so only what is still wrong then fails
		tidy := map[string]bool{"space inside": true, "empty target": true, "newline": true, "cpu zero": true, "load zero": true, "minutes zero": true}
		if _, err := c.Render(); err == nil && !tidy[name] {
			t.Errorf("%s: rendered", name)
		}
	}
	// IPv6 and underscores are fine
	c := Default(false)
	c.CustomTargets = []string{"2001:db8::1", "my_host.local"}
	if err := c.Validate(); err != nil {
		t.Errorf("valid targets rejected: %v", err)
	}
}

func TestWithDefaultsAndNormalize(t *testing.T) {
	c := Config{CustomTargets: []string{" a.example.com ", "a.example.com", "b.example.com"}, InternetTargets: []string{}}
	d := c.WithDefaults(true).Normalize()
	if d.NetIntervalS != 120 || len(d.InternetTargets) != 0 || len(d.RouteTargets) != 2 || !reflect.DeepEqual(d.CustomTargets, []string{"a.example.com", "b.example.com"}) {
		t.Errorf("defaults/normalize: %+v", d)
	}
	if Default(false).NetIntervalS != 60 || Default(true).NetIntervalS != 120 {
		t.Error("net interval defaults")
	}
}

func TestHashChangesWithConfig(t *testing.T) {
	a, _ := Default(false).Hash()
	b, _ := Default(false).Hash()
	w, _ := Default(true).Hash()
	c := Default(false)
	c.ThCPU = 50
	d, _ := c.Hash()
	if a != b || a == w || a == d || a == "" {
		t.Errorf("hashes: %s %s %s %s", a, b, w, d)
	}
}
