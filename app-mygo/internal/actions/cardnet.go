package actions

import (
	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/nettest"
)

// KeyCardNet is the setting that shows or hides the 三网 table (回程、延迟、丢包) on the home page's host cards.
const KeyCardNet = nettest.KeyCardNet

func init() {
	f := func(v float64) *float64 { return &v }
	// The switch logs in to every host on a schedule and installs the route tool where it is missing, so only the user may
	// turn it on (the settings page asks first); the assistant can read it. The intervals only say how often.
	RegisterSetting(Setting{Key: KeyCardNet, Label: i18n.Tr("主机卡片显示三网信息"),
		Desc: "Whether the host cards on the home page show the three-carrier table (China Telecom, Unicom and Mobile: return-route backbone, reply time and packet loss). While it is on, the app logs in to every host in the background: it pings about once an hour and traces the return route about once a day, installing the route tool nexttrace for the host's user where it is missing. Off by default; only the user can change it.",
		Type: Bool, Default: "false", AIWritable: false})
	RegisterSetting(Setting{Key: nettest.KeyCardNetRouteHours, Label: i18n.Tr("三网回程测试间隔（小时）"),
		Desc: "How often, in hours, the return route from each host to the three carriers is traced for the host cards (1 to 168, default 24).",
		Type: Int, Min: f(nettest.MinRouteHours), Max: f(nettest.MaxRouteHours), Default: "24", AIWritable: true})
	RegisterSetting(Setting{Key: nettest.KeyCardNetPingMinutes, Label: i18n.Tr("三网延迟测试间隔（分钟）"),
		Desc: "How often, in minutes, the reply time and packet loss from each host to the three carriers are measured for the host cards (5 to 1440, default 60).",
		Type: Int, Min: f(nettest.MinPingMinutes), Max: f(nettest.MaxPingMinutes), Default: "60", AIWritable: true})
}
