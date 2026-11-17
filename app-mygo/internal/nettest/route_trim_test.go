package nettest

import "testing"

func TestTrimNoReplyTail(t *testing.T) {
	ok := func(n int) Hop { return Hop{N: n, IP: "203.0.113.1", RTTms: float64(n)} }
	star := func(n int) Hop { return Hop{N: n, LossPct: 100} }
	cases := []struct {
		name          string
		in            []Hop
		kept, omitted int
	}{
		{"empty", nil, 0, 0},
		{"no timeouts", []Hop{ok(1), ok(2)}, 2, 0},
		{"tail cut, middle kept", []Hop{ok(1), star(2), ok(3), star(4), star(5), star(6)}, 3, 3},
		{"all timeouts", []Hop{star(1), star(2)}, 0, 2},
		{"timeout only in middle", []Hop{ok(1), star(2), ok(3)}, 3, 0},
	}
	for _, c := range cases {
		kept, omitted := TrimHops(c.in)
		if len(kept) != c.kept || omitted != c.omitted {
			t.Errorf("%s: kept %d omitted %d, want %d / %d", c.name, len(kept), omitted, c.kept, c.omitted)
		}
		if len(kept) > 0 && kept[len(kept)-1].NoReply() {
			t.Errorf("%s: last kept hop is a timeout", c.name)
		}
	}
	// A hop with a reply time but no address (some tools print only the time) is not a timeout.
	if (Hop{RTTms: 3}).NoReply() {
		t.Error("a hop with a reply time counts as no reply")
	}
	r := RouteResult{Hops: []Hop{ok(1), star(2), ok(3), star(4), star(5)}, Raw: "raw"}.Trimmed()
	if len(r.Hops) != 3 || r.HopsOmitted != 2 || r.Raw != "raw" || !r.Hops[1].NoReply() {
		t.Errorf("Trimmed: %+v", r)
	}
}
