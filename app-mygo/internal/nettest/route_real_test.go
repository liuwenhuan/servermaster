package nettest

import "testing"

// Real nexttrace v1.7.6 output (HK VPS -> 210.22.97.1, 2026-11-14; own addresses replaced, map URL removed).
// Since 1.7 the RTTs are on the line after the hop, the reverse-DNS name may precede them, and lost probes are "* ms".
const nexttraceReal176 = `NextTrace v1.7.6 2026-11-02T15:55:57Z c93eabd
[NextTrace API] preferred API IP - 103.117.102.27 - 180.56ms - DMIT.NRT
IP Geo Data Provider: NextTrace-API
203.0.113.74 -> 210.22.97.1, 30 hops max, 28 byte packets, ICMP mode
1   203.0.113.1    AS6134                    美国 加利福尼亚州 洛杉矶  xn.net 
                                              0.54 ms / 0.37 ms / 0.30 ms
2   91.217.135.78   AS932                     中国 香港   xn.net 
                                              0.75 ms / 0.87 ms / 1.08 ms
3   199.245.24.200  AS2914   [NTT-EDGE]       美国 科罗拉多州州 恩格尔伍德  gin.ntt.net 
                                              0.92 ms / 1.08 ms / 0.86 ms
4   *
5   129.250.2.149   AS2914   [NTT-BACKBONE]   中国 香港   gin.ntt.net 
    ae-18.a00.chwahk03.hk.bb.gin.ntt.net      2.23 ms / 1.67 ms / 1.94 ms
6   203.131.241.221 AS2914   [NTT-GLOBAL]     中国 香港   gin.ntt.net 
                                              3.03 ms / * ms / * ms
7   103.239.176.121 AS10099                   中国 香港   chinaunicomglobal.com 
                                              7.68 ms / 6.10 ms / 6.03 ms
8   219.158.6.105   AS4837   [CU169-BACKBONE] 中国 广东 广州  chinaunicom.cn 
                                              6.11 ms / * ms / * ms
9   219.158.115.125 AS4837   [CU169-BACKBONE] 中国 上海   chinaunicom.cn  联通
                                              36.61 ms / 33.67 ms / 33.55 ms
10  219.158.30.77   AS4837   [CU169-BACKBONE] 中国 北京市   chinaunicom.cn  联通
                                              32.37 ms / 32.54 ms / 32.51 ms
11  *
12  139.226.194.130 AS17621  [UNICOM-SH]      中国 上海   chinaunicom.cn  联通
                                              32.98 ms / * ms / * ms
13  112.64.250.202  AS17621  [APNIC-AP]       中国 上海   chinaunicom.cn  联通
                                              54.88 ms / 32.98 ms / 43.14 ms
14  210.22.97.1     AS17621  [CNCNET-SH]      中国 上海  闵行区 chinaunicom.cn  联通
                                              35.50 ms / 35.48 ms / 35.52 ms
Trace Stopped: Destination Reached at Hop 14 (ICMP Echo Reply from 210.22.97.1)
`

func TestParseNexttraceRealV176(t *testing.T) {
	hops, err := ParseRoute("nexttrace", nexttraceReal176)
	if err != nil {
		t.Fatal(err)
	}
	if len(hops) != 14 {
		t.Fatalf("hops %d: %+v", len(hops), hops)
	}
	h := hops[0]
	if h.IP != "203.0.113.1" || h.ASN != "AS6134" || h.RTTms != 0.40 {
		t.Errorf("hop1 %+v", h)
	}
	if h := hops[3]; h.IP != "" || h.LossPct != 100 || h.RTTms != 0 {
		t.Errorf("hop4 %+v", h)
	}
	if h := hops[4]; h.RTTms != 1.95 || h.LossPct != 0 { // hostname on the RTT line
		t.Errorf("hop5 %+v", h)
	}
	if h := hops[5]; h.RTTms != 3.03 || h.LossPct != 66.7 { // 1 of 3 answered
		t.Errorf("hop6 %+v", h)
	}
	if h := hops[13]; h.IP != "210.22.97.1" || h.ASN != "AS17621" || h.RTTms != 35.5 {
		t.Errorf("last %+v", h)
	}
	for i, h := range hops {
		if h.IP != "" && h.RTTms == 0 {
			t.Errorf("hop %d has no RTT: %+v", i+1, h)
		}
	}
	if v := Verdict(hops); v == "" {
		t.Error("empty verdict")
	}
	t.Log(Verdict(hops))
}
