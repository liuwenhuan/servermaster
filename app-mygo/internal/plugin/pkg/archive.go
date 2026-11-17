package pkg

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/vpsmaster/app-mygo/internal/i18n"
)

const (
	MaxPlain   = 5 << 20  // 声明式插件：压缩包与解压后总量上限
	MaxDanger  = 50 << 20 // 含可执行文件的插件放宽到 50MB
	MaxFiles   = 200
	maxPathLen = 240
)

// rawFile 是内存里的一个包内文件。
type rawFile struct {
	Path string // 正斜杠、相对、已清理
	Data []byte
	Mode fs.FileMode
}

// budget 限制解压总量（防压缩炸弹）。
type budget struct{ left int64 }

func (b *budget) take(n int64) error {
	b.left -= n
	if b.left < 0 {
		return fmt.Errorf(i18n.Tr("解压后超过 %d MB"), MaxDanger>>20)
	}
	return nil
}

// cleanPath 校验并规范化包内路径：拒绝绝对路径、.. 、盘符、反斜杠穿越、控制字符。
func cleanPath(name string) (string, error) {
	bad := func() (string, error) { return "", fmt.Errorf(i18n.Tr("不安全的文件路径：%q"), name) }
	if name == "" || strings.ContainsRune(name, 0) || !utf8.ValidString(name) {
		return bad()
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return bad()
		}
	}
	n := strings.ReplaceAll(name, `\`, "/")
	if strings.HasPrefix(n, "/") || (len(n) >= 2 && n[1] == ':') {
		return bad()
	}
	n = strings.TrimSuffix(n, "/")
	for _, seg := range strings.Split(n, "/") {
		if seg == ".." {
			return bad()
		}
	}
	c := path.Clean(n)
	if c == "." || c == ".." || strings.HasPrefix(c, "../") || strings.HasPrefix(c, "/") {
		return bad()
	}
	if len(c) > maxPathLen {
		return bad()
	}
	return c, nil
}

func ignorable(p string) bool {
	segs := strings.Split(p, "/")
	for _, s := range segs {
		if s == ".git" || s == "__MACOSX" {
			return true
		}
	}
	base := segs[len(segs)-1]
	return base == ".DS_Store" || base == "Thumbs.db" || strings.HasPrefix(base, "._")
}

// ReadArchive 按魔数识别 zip / tar.gz 并读出全部文件（已做路径、类型、数量与大小检查）。
func ReadArchive(data []byte) ([]rawFile, error) {
	switch {
	case bytes.HasPrefix(data, []byte("PK\x03\x04")) || bytes.HasPrefix(data, []byte("PK\x05\x06")):
		return readZip(data)
	case bytes.HasPrefix(data, []byte{0x1f, 0x8b}):
		return readTarGz(data)
	}
	return nil, errors.New(i18n.Tr("只支持 .zip 与 .tar.gz 压缩包"))
}

type collector struct {
	files []rawFile
	seen  map[string]bool
	bud   budget
}

func newCollector() *collector {
	return &collector{seen: map[string]bool{}, bud: budget{left: MaxDanger}}
}

func (c *collector) add(name string, mode fs.FileMode, r io.Reader, size int64) error {
	p, err := cleanPath(name)
	if err != nil {
		return err
	}
	if ignorable(p) {
		return nil
	}
	key := strings.ToLower(p)
	if c.seen[key] {
		return fmt.Errorf(i18n.Tr("重复的文件路径：%s"), p)
	}
	c.seen[key] = true
	if len(c.files) >= MaxFiles {
		return fmt.Errorf(i18n.Tr("文件数超过 %d"), MaxFiles)
	}
	if size > MaxDanger {
		return fmt.Errorf(i18n.Tr("文件 %s 太大"), p)
	}
	// 读取时按剩余额度截断，不信任头部声明的大小。
	buf, err := io.ReadAll(io.LimitReader(r, c.bud.left+1))
	if err != nil {
		return err
	}
	if err := c.bud.take(int64(len(buf))); err != nil {
		return err
	}
	c.files = append(c.files, rawFile{Path: p, Data: buf, Mode: mode})
	return nil
}

func readZip(data []byte) ([]rawFile, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf(i18n.Tr("无法读取 zip：%v"), err)
	}
	if len(zr.File) > 10*MaxFiles {
		return nil, fmt.Errorf(i18n.Tr("文件数超过 %d"), MaxFiles)
	}
	c := newCollector()
	for _, f := range zr.File {
		m := f.Mode()
		if m&fs.ModeSymlink != 0 || m&(fs.ModeDevice|fs.ModeNamedPipe|fs.ModeSocket|fs.ModeIrregular) != 0 {
			return nil, fmt.Errorf(i18n.Tr("不允许符号链接或特殊文件：%s"), f.Name)
		}
		if f.FileInfo().IsDir() {
			if _, err := cleanPath(f.Name); err != nil {
				return nil, err
			}
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		err = c.add(f.Name, m.Perm(), rc, int64(f.UncompressedSize64))
		rc.Close()
		if err != nil {
			return nil, err
		}
	}
	return c.files, nil
}

func readTarGz(data []byte) ([]rawFile, error) {
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf(i18n.Tr("无法读取 tar.gz：%v"), err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	c := newCollector()
	n := 0
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf(i18n.Tr("无法读取 tar.gz：%v"), err)
		}
		if n++; n > 10*MaxFiles {
			return nil, fmt.Errorf(i18n.Tr("文件数超过 %d"), MaxFiles)
		}
		switch h.Typeflag {
		case tar.TypeReg, tar.TypeRegA:
			if err := c.add(h.Name, fs.FileMode(h.Mode).Perm(), tr, h.Size); err != nil {
				return nil, err
			}
		case tar.TypeDir:
			if _, err := cleanPath(h.Name); err != nil {
				return nil, err
			}
		case tar.TypeXGlobalHeader, tar.TypeXHeader:
		default: // 符号链接、硬链接、设备、管道…
			return nil, fmt.Errorf(i18n.Tr("不允许符号链接或特殊文件：%s"), h.Name)
		}
	}
	return c.files, nil
}

// readDir 读一个目录（git 克隆结果、Pack 的源目录）；符号链接与特殊文件一律拒绝，跳过 .git。
func readDir(dir string) ([]rawFile, error) {
	c := newCollector()
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		if rel == "." {
			return nil
		}
		if d.Name() == ".git" {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		fi, err := os.Lstat(p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if fi.Mode()&fs.ModeSymlink != 0 || (!fi.IsDir() && !fi.Mode().IsRegular()) {
			return fmt.Errorf(i18n.Tr("不允许符号链接或特殊文件：%s"), rel)
		}
		if fi.IsDir() {
			return nil
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		return c.add(rel, fi.Mode().Perm(), f, fi.Size())
	})
	if err != nil {
		return nil, err
	}
	return c.files, nil
}

// normalize 找到清单位置：根或唯一顶层目录。返回去掉顶层目录后的文件，按路径排序。
func normalize(files []rawFile) ([]rawFile, error) {
	if len(files) == 0 {
		return nil, errors.New(i18n.Tr("压缩包是空的"))
	}
	has := func(fs []rawFile, p string) bool {
		for _, f := range fs {
			if f.Path == p {
				return true
			}
		}
		return false
	}
	out := files
	if !has(files, "plugin.yaml") {
		tops := map[string]bool{}
		for _, f := range files {
			i := strings.IndexByte(f.Path, '/')
			if i < 0 {
				tops[""] = true
				continue
			}
			tops[f.Path[:i]] = true
		}
		if len(tops) != 1 || tops[""] {
			return nil, errors.New(i18n.Tr("找不到 plugin.yaml：它必须在包的根目录或唯一的顶层目录下"))
		}
		var top string
		for k := range tops {
			top = k
		}
		if !has(files, top+"/plugin.yaml") {
			return nil, errors.New(i18n.Tr("找不到 plugin.yaml：它必须在包的根目录或唯一的顶层目录下"))
		}
		out = make([]rawFile, 0, len(files))
		for _, f := range files {
			f.Path = strings.TrimPrefix(f.Path, top+"/")
			out = append(out, f)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}
