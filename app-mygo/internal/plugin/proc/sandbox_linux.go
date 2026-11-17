//go:build linux

package proc

import (
	"os"
	"os/exec"
	"sync"

	"github.com/vpsmaster/app-mygo/internal/i18n"
)

var (
	bwrapOnce sync.Once
	bwrapPath string
	bwrapOK   bool
)

// BwrapAvailable 报告 bwrap 是否存在且能创建用户命名空间（探测一次）。
func BwrapAvailable() bool {
	bwrapOnce.Do(func() {
		p, err := exec.LookPath("bwrap")
		if err != nil {
			return
		}
		bwrapPath = p
		out := exec.Command(p, "--unshare-all", "--ro-bind", "/", "/", "--proc", "/proc", "--dev", "/dev", "true")
		bwrapOK = out.Run() == nil
	})
	return bwrapOK
}

// sandboxWrap 用 bwrap 包住命令：无网络、只读系统目录、只有插件目录（只读）与数据目录（可写）。
func sandboxWrap(argv []string, dir, data string) ([]string, bool, string) {
	if !BwrapAvailable() {
		return argv, false, i18n.Tr("未隔离：没有可用的 bwrap，插件可访问网络和你的文件")
	}
	a := []string{bwrapPath, "--unshare-all", "--die-with-parent",
		"--proc", "/proc", "--dev", "/dev", "--tmpfs", "/tmp"}
	for _, d := range []string{"/usr", "/etc", "/opt"} {
		if _, err := os.Stat(d); err == nil {
			a = append(a, "--ro-bind", d, d)
		}
	}
	for _, d := range []string{"/bin", "/sbin", "/lib", "/lib32", "/lib64"} {
		if fi, err := os.Lstat(d); err == nil && fi.Mode()&os.ModeSymlink != 0 {
			if t, err := os.Readlink(d); err == nil {
				a = append(a, "--symlink", t, d)
			}
		} else if err == nil {
			a = append(a, "--ro-bind", d, d)
		}
	}
	a = append(a, "--ro-bind", dir, dir, "--bind", data, data, "--chdir", dir, "--")
	return append(a, argv...), true, i18n.Tr("已用 bwrap 隔离网络与文件系统")
}
