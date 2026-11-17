//go:build !linux

package proc

import "github.com/vpsmaster/app-mygo/internal/i18n"

// BwrapAvailable 在非 Linux 上恒为 false。
func BwrapAvailable() bool { return false }

func sandboxWrap(argv []string, dir, data string) ([]string, bool, string) {
	return argv, false, i18n.Tr("未隔离：此平台不支持沙箱，插件可访问网络和你的文件")
}
