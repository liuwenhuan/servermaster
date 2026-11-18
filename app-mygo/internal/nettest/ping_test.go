package nettest

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/remote"
)

func TestParsePing(t *testing.T) {
	cases := []struct {
		name, raw           string
		sent, recv          int
		loss, min, avg, max float64
		wantErr             bool
	}{
		{"iputils", "--- 1.2.3.4 ping statistics ---\n10 packets transmitted, 10 received, 0% packet loss, time 1810ms\nrtt min/avg/max/mdev = 160.123/161.456/165.0/1.2 ms",
			10, 10, 0, 160.1, 161.5, 165, false},
		{"iputils with loss", "10 packets transmitted, 7 received, 30% packet loss, time 9012ms\nrtt min/avg/max/mdev = 10.0/12.5/20.0/3.1 ms",
			10, 7, 30, 10, 12.5, 20, false},
		{"iputils with errors", "10 packets transmitted, 9 received, +1 errors, 10% packet loss, time 9012ms\nrtt min/avg/max/mdev = 1.0/2.0/3.0/0.5 ms",
			10, 9, 10, 1, 2, 3, false},
		{"all lost", "10 packets transmitted, 0 received, 100% packet loss, time 9200ms",
			10, 0, 100, 0, 0, 0, false},
		{"busybox", "--- 1.2.3.4 ping statistics ---\n5 packets transmitted, 5 packets received, 0% packet loss\nround-trip min/avg/max = 171.2/172.8/175.0 ms",
			5, 5, 0, 171.2, 172.8, 175, false},
		{"windows english", "Packets: Sent = 10, Received = 10, Lost = 0 (0% loss),\nApproximate round trip times in milli-seconds:\n    Minimum = 160ms, Maximum = 175ms, Average = 166ms",
			10, 10, 0, 160, 166, 175, false},
		{"windows chinese", "    数据包: 已发送 = 10，已接收 = 9，丢失 = 1 (10% 丢失)，\n往返行程的估计时间(以毫秒为单位):\n    最短 = 160ms，最长 = 175ms，平均 = 166ms",
			10, 9, 10, 160, 166, 175, false},
		{"garbage", "ping: unknown host", 0, 0, 0, 0, 0, 0, true},
		{"empty", "", 0, 0, 0, 0, 0, 0, true},
	}
	for _, c := range cases {
		p, err := ParsePing(c.raw)
		if (err != nil) != c.wantErr {
			t.Errorf("%s: err = %v", c.name, err)
			continue
		}
		if c.wantErr {
			continue
		}
		if p.Sent != c.sent || p.Recv != c.recv || p.LossPct != c.loss || p.Min != c.min || p.Avg != c.avg || p.Max != c.max {
			t.Errorf("%s: %+v, want sent %d recv %d loss %v min %v avg %v max %v", c.name, p, c.sent, c.recv, c.loss, c.min, c.avg, c.max)
		}
	}
}

func fakePing(out string, cmds *[]string) remote.Runner {
	return func(_ context.Context, sc remote.Script, _ func([]byte)) ([]byte, int, error) {
		*cmds = append(*cmds, sc.Command)
		return []byte(out), 0, nil
	}
}

func TestRunPing(t *testing.T) {
	var cmds []string
	ok := `noise
__VPSM__{"v":1,"kind":"ping","tool":"ping","target":"1.2.3.4","raw":"10 packets transmitted, 10 received, 0% packet loss, time 1ms\nrtt min/avg/max/mdev = 160.0/161.0/165.0/1.0 ms"}
`
	p, err := RunPing(context.Background(), fakePing(ok, &cmds), remote.Linux, "1.2.3.4", 0)
	if err != nil || p.Avg != 161 || p.Target != "1.2.3.4" || p.Recv != 10 {
		t.Fatalf("RunPing = %+v, %v", p, err)
	}
	if len(cmds) != 1 || !strings.Contains(cmds[0], "'1.2.3.4' '10'") {
		t.Errorf("the target and the default count go to the script: %v", cmds)
	}
	none := `__VPSM__{"v":1,"kind":"ping","tool":"none","target":"1.2.3.4","raw":""}`
	if _, err := RunPing(context.Background(), fakePing(none, &cmds), remote.Linux, "1.2.3.4", 5); !errors.Is(err, ErrNoPing) {
		t.Errorf("no ping program: %v", err)
	}
	if _, err := RunPing(context.Background(), fakePing(ok, &cmds), remote.Linux, "bad host;", 5); err == nil {
		t.Error("an invalid target is refused before anything runs")
	}
	if _, err := RunPing(context.Background(), fakePing("no marker", &cmds), remote.Linux, "1.2.3.4", 5); err == nil {
		t.Error("an answer without the marker line is an error")
	}
}
