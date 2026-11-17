package pkg

import (
	"bytes"
	"io/fs"
	"path"
	"regexp"
	"strings"

	"github.com/vpsmaster/app-mygo/internal/i18n"
)

// ExecKind 是可执行文件的识别依据。
type ExecKind string

const (
	ExecELF     ExecKind = "elf"
	ExecPE      ExecKind = "pe"
	ExecMachO   ExecKind = "macho"
	ExecShebang ExecKind = "shebang"
	ExecScript  ExecKind = "script" // 按扩展名认定的脚本
	ExecMode    ExecKind = "mode"   // 可执行位
)

var scriptExt = map[string]bool{
	".sh": true, ".bash": true, ".zsh": true, ".fish": true, ".py": true, ".pl": true, ".rb": true,
	".js": true, ".mjs": true, ".cjs": true, ".ts": true, ".php": true, ".lua": true, ".ps1": true,
	".bat": true, ".cmd": true, ".vbs": true, ".wsf": true, ".jar": true, ".exe": true, ".dll": true,
	".so": true, ".dylib": true, ".com": true, ".msi": true, ".scr": true, ".appimage": true,
	".class": true, ".wasm": true,
}

var dataExt = map[string]bool{".yaml": true, ".yml": true, ".json": true, ".md": true, ".svg": true, ".png": true}

// 无扩展名也允许的常见文档名。
var plainNames = map[string]bool{"license": true, "notice": true, "readme": true, "copying": true, "authors": true, "changelog": true}

var machoMagics = [][]byte{
	{0xfe, 0xed, 0xfa, 0xce}, {0xfe, 0xed, 0xfa, 0xcf}, {0xce, 0xfa, 0xed, 0xfe}, {0xcf, 0xfa, 0xed, 0xfe},
	{0xca, 0xfe, 0xba, 0xbe}, // fat binary（与 Java class 共用，同样按可执行处理）
}

// detectExec 判断一个文件是否可执行：先看魔数（ELF/PE/Mach-O），再看 shebang、扩展名、可执行位。
func detectExec(p string, data []byte, mode fs.FileMode) (ExecKind, bool) {
	switch {
	case bytes.HasPrefix(data, []byte("\x7fELF")):
		return ExecELF, true
	case bytes.HasPrefix(data, []byte("MZ")) && len(data) > 0x40:
		return ExecPE, true
	}
	for _, m := range machoMagics {
		if bytes.HasPrefix(data, m) {
			return ExecMachO, true
		}
	}
	if bytes.HasPrefix(data, []byte("#!")) {
		return ExecShebang, true
	}
	if scriptExt[strings.ToLower(path.Ext(p))] {
		return ExecScript, true
	}
	// 数据类型文件带可执行位（常见于某些打包工具把所有文件标 755）不算可执行；魔数已先判断。
	if mode&0o111 != 0 && !dataExt[strings.ToLower(path.Ext(p))] {
		return ExecMode, true
	}
	return "", false
}

var svgBad = regexp.MustCompile(`(?i)<script|javascript:|<foreignobject|\son[a-z]+\s*=`)

// declarativeOK 检查非可执行文件是否属于声明式插件允许的类型；返回不允许的原因（空=允许）。
func declarativeOK(p string, data []byte) string {
	ext := strings.ToLower(path.Ext(p))
	base := strings.ToLower(path.Base(p))
	switch {
	case ext == ".png":
		if !bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")) {
			return i18n.Tr("文件内容不是 PNG")
		}
		return ""
	case ext == ".svg":
		if svgBad.Match(data) {
			return i18n.Tr("SVG 含脚本或事件处理")
		}
		return ""
	case dataExt[ext]:
		return ""
	case ext == ".txt" || (ext == "" && plainNames[base]):
		return ""
	}
	return i18n.Tr("声明式插件只允许 yaml/json/md/svg/png")
}
