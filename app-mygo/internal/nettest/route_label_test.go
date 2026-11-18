package nettest

import "testing"

func h(ip, asn string, rtt float64) Hop { return Hop{IP: ip, ASN: asn, RTTms: rtt} }

// Three traces from a Bandwagon DC1 host (nexttrace), as they were stored: the labels people expect for each carrier.
func TestRouteLabelOfRealTraces(t *testing.T) {
	provider := []Hop{h("45.78.0.200", "AS25820", 17), h("45.78.0.228", "AS25820", 1.8), h("", "", 0), h("", "", 0)}
	telecom := append(append([]Hop{}, provider...),
		h("218.30.48.142", "AS4134", 0.81), h("218.30.48.141", "AS4134", 1.42), // China Telecom's edge in Los Angeles
		h("59.43.246.113", "", 130.16), h("59.43.39.189", "", 128.9), h("59.43.159.97", "", 133.17), // CN2: no AS printed
		h("101.95.88.222", "AS4812", 130.59), h("202.96.209.133", "AS4812", 130.17))
	mobile := append(append([]Hop{}, provider...),
		h("218.30.48.142", "AS4134", 1.34), h("218.30.48.141", "AS4134", 1.09),
		h("59.43.184.157", "", 130.42), h("59.43.39.117", "", 127.87), h("59.43.22.5", "", 133.28), h("59.43.80.141", "", 129.82),
		h("221.183.123.101", "AS9808", 137.4), h("221.183.46.178", "AS9808", 151.91), h("211.136.112.50", "AS24400", 154.41))
	unicom := []Hop{h("45.78.0.200", "AS25820", 15.39), h("142.0.32.72", "AS25820", 0.93), h("", "", 0),
		h("162.219.85.1", "AS10099", 128.71), h("210.14.165.41", "", 135.99), h("218.105.2.150", "AS9929", 138.23),
		h("219.158.11.245", "AS4837", 131.75), h("112.64.250.202", "AS17621", 130.76)}
	for _, c := range []struct {
		name, carrier string
		hops          []Hop
		want          string
	}{
		{"telecom: CN2 carries the ocean", "ct", telecom, "CN2 GIA"},
		{"mobile reached over CN2", "cm", mobile, "经 CN2"},
		{"unicom: 10099 carries the ocean", "cu", unicom, "10099"},
	} {
		if got := RouteLabel(c.carrier, c.hops); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestRouteLabelByTheCrossingNetwork(t *testing.T) {
	cross := func(rtt float64) []Hop { return []Hop{h("1.1.1.1", "AS25820", 1), h("2.2.2.2", "", rtt)} }
	cases := []struct {
		name, carrier string
		hops          []Hop
		want          string
	}{
		{"GT: CN2 over the ocean, 163 inside China", "ct", append(cross(0), h("59.43.2.2", "", 150), h("202.97.1.1", "AS4134", 152), h("1.2.3.4", "AS4812", 153)), "CN2 GT"},
		{"163 over the ocean, CN2 inside China", "ct", append(cross(0), h("202.97.1.1", "AS4134", 150), h("59.43.2.2", "", 152), h("1.2.3.4", "AS4812", 153)), "163→CN2"},
		{"plain 163", "ct", append(cross(0), h("202.97.1.1", "AS4134", 150), h("1.2.3.4", "AS4812", 153)), "163"},
		{"CTGNet", "ct", append(cross(0), h("1.2.3.4", "AS23764", 140)), "CTGNet"},
		{"9929 over the ocean", "cu", append(cross(0), h("218.105.1.1", "AS9929", 140), h("219.158.1.1", "AS4837", 141)), "9929"},
		{"169 only", "cu", append(cross(0), h("219.158.1.1", "AS4837", 160)), "169"},
		{"CMIN2", "cm", append(cross(0), h("223.120.1.1", "AS58807", 150)), "CMIN2"},
		{"CMI", "cm", append(cross(0), h("223.118.1.1", "AS58453", 150)), "CMI"},
		{"mobile over 163", "cm", append(cross(0), h("202.97.1.1", "AS4134", 150), h("221.183.1.1", "AS9808", 151)), "经 163"},
		{"nothing known", "ct", cross(0), ""},
		{"no hops", "ct", nil, ""},
		{"private hops are ignored", "ct", []Hop{{IP: "10.0.0.1", Tag: TagPrivate, RTTms: 0.3}, h("59.43.1.1", "", 140)}, "CN2 GIA"},
	}
	for _, c := range cases {
		if got := RouteLabel(c.carrier, c.hops); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// Without reply times there is no crossing to look for: the first backbone names the line, as in the verdict.
func TestRouteLabelWithoutTimes(t *testing.T) {
	if got := RouteLabel("ct", []Hop{h("45.78.0.1", "AS25820", 0), h("59.43.1.1", "", 0), h("1.2.3.4", "AS4812", 0)}); got != "CN2 GIA" {
		t.Errorf("CN2 only: %q", got)
	}
	if got := RouteLabel("ct", []Hop{h("45.78.0.1", "AS25820", 0), h("202.97.1.1", "AS4134", 0), h("59.43.1.1", "", 0)}); got != "163→CN2" {
		t.Errorf("163 first: %q", got)
	}
}

func TestHopASNFromKnownPrefix(t *testing.T) {
	for _, c := range []struct {
		h    Hop
		want int
	}{
		{h("59.43.246.113", "", 1), 4809},
		{h("59.43.246.113", "AS4134", 1), 4134}, // what the tool printed wins
		{h("59.44.1.1", "", 1), 0},
		{h("", "", 1), 0},
		{h("not-an-ip", "", 1), 0},
		{h("1.2.3.4", "AS4812", 1), 4812},
	} {
		if got := hopASN(c.h); got != c.want {
			t.Errorf("hopASN(%+v) = %d, want %d", c.h, got, c.want)
		}
	}
}
