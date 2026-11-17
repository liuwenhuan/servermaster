package pkg

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/plugin/proc"
)

// Store 管理 <UserConfigDir>/servermaster/plugins 下已安装的插件包。
//
//	<Root>/<id>/            当前版本（解压后的插件目录，只含插件本体）
//	<Root>/<id>.prev/       上一版（回滚用）
//	<Root>/.meta/<id>.json  安装记录（来源、哈希、确认情况）；<id>.prev.json 是上一版的
//
// 目录名含 "." 或以 "." 开头的都不是插件，列目录的一方应跳过。
type Store struct {
	Root string // 空则 <ConfigRoot>/plugins
	// Builtin 判断 id 是否内置（含根包 ReservedIDs）；内置 id 不能被导入覆盖。
	Builtin func(id string) bool
	// Clone 取 git 仓库到 dest，返回提交 SHA；nil 用系统 git（见 git.go）。
	Clone CloneFunc
	// AllowFileGitForTests 仅测试：允许 file:// 与本地路径克隆。
	AllowFileGitForTests bool
	// DataRoot 插件数据根（卸载时删除数据用）；空则 proc 默认。
	DataRoot string
	// Now 测试可注入。
	Now func() time.Time
}

func (s *Store) root() string {
	if s.Root != "" {
		return s.Root
	}
	return filepath.Join(proc.ConfigRoot(), "plugins")
}

func (s *Store) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Store) isBuiltin(id string) bool { return s.Builtin != nil && s.Builtin(id) }

// Dir 返回已安装插件的目录。
func (s *Store) Dir(id string) string { return filepath.Join(s.root(), id) }

func (s *Store) metaPath(name string) string { return filepath.Join(s.root(), ".meta", name+".json") }

// Installed 是安装记录。
type Installed struct {
	ID              string     `json:"id"`
	Version         string     `json:"version"`
	Dir             string     `json:"dir"`
	Origin          Origin     `json:"origin"`
	Hash            string     `json:"hash"`
	Files           []FileInfo `json:"files"`
	Danger          bool       `json:"danger"`
	DangerConfirmed bool       `json:"danger_confirmed"`
	InstalledAt     time.Time  `json:"installed_at"`
	HasPrev         bool       `json:"has_prev"`
	PrevVersion     string     `json:"prev_version,omitempty"`
}

var (
	// ErrNeedDangerConfirm：危险插件必须经用户勾选风险确认。
	ErrNeedDangerConfirm = errors.New("dangerous plugin requires explicit confirmation")
	// ErrNeedReconfirm：更新扩大了权限，必须重新确认。
	ErrNeedReconfirm = errors.New("permission increase requires reconfirmation")
	ErrNotInstalled  = errors.New("plugin not installed")
	ErrNoPrev        = errors.New("no previous version to roll back to")
)

// Confirm 是用户在确认窗口里的选择。
type Confirm struct {
	Danger             bool // 已勾选“我已了解风险并信任这个来源”
	PermissionIncrease bool // 已确认权限变大
}

func readMeta(p string) (*Installed, error) {
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	var in Installed
	if err := json.Unmarshal(b, &in); err != nil {
		return nil, err
	}
	return &in, nil
}

func writeMeta(p string, in *Installed) error {
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(in, "", "  ")
	return os.WriteFile(p, b, 0o644)
}

// Info 读取已安装插件的记录。
func (s *Store) Info(id string) (*Installed, error) {
	if !ValidID(id) {
		return nil, ErrNotInstalled
	}
	in, err := readMeta(s.metaPath(id))
	if err != nil {
		if os.IsNotExist(err) {
			if _, e := os.Stat(s.Dir(id)); e == nil { // 没有记录的手工放入目录
				return s.synthInfo(id)
			}
			return nil, ErrNotInstalled
		}
		return nil, err
	}
	in.Dir = s.Dir(id)
	if p, err := readMeta(s.metaPath(id + ".prev")); err == nil {
		in.HasPrev, in.PrevVersion = true, p.Version
	} else {
		in.HasPrev, in.PrevVersion = false, ""
	}
	return in, nil
}

func (s *Store) synthInfo(id string) (*Installed, error) {
	files, err := readDir(s.Dir(id))
	if err != nil {
		return nil, err
	}
	var fis []FileInfo
	var ver string
	for _, f := range files {
		fi := FileInfo{Path: f.Path, Size: int64(len(f.Data)), SHA256: sum(f.Data)}
		if k, ok := detectExec(f.Path, f.Data, f.Mode); ok {
			fi.Exec = k
		}
		if f.Path == "plugin.yaml" {
			if m, err := parseManifestLoose(f.Data); err == nil {
				ver = m.Version
			}
		}
		fis = append(fis, fi)
	}
	sort.Slice(fis, func(i, j int) bool { return fis[i].Path < fis[j].Path })
	return &Installed{ID: id, Version: ver, Dir: s.Dir(id), Files: fis, Hash: hashFiles(fis),
		Origin: Origin{Kind: OriginDir, Note: i18n.Tr("没有安装记录")}}, nil
}

// List 列出全部已安装插件。
func (s *Store) List() ([]*Installed, error) {
	ents, err := os.ReadDir(s.root())
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []*Installed
	for _, e := range ents {
		if !e.IsDir() || !ValidID(e.Name()) {
			continue
		}
		if in, err := s.Info(e.Name()); err == nil {
			out = append(out, in)
		}
	}
	return out, nil
}

func (s *Store) loadInstalledManifest(id string) (*Manifest, []FileInfo, error) {
	b, err := os.ReadFile(filepath.Join(s.Dir(id), "plugin.yaml"))
	if err != nil {
		return nil, nil, err
	}
	m, err := parseManifestLoose(b)
	if err != nil {
		return nil, nil, err
	}
	in, err := s.Info(id)
	if err != nil {
		return m, nil, nil
	}
	return m, in.Files, nil
}

// Verify 重新计算已安装文件的哈希，与安装记录对比，返回被改动/缺失/多出的文件。
func (s *Store) Verify(id string) ([]string, error) {
	in, err := readMeta(s.metaPath(id))
	if err != nil {
		return nil, ErrNotInstalled
	}
	files, err := readDir(s.Dir(id))
	if err != nil {
		return nil, err
	}
	have := map[string]string{}
	for _, f := range files {
		have[f.Path] = sum(f.Data)
	}
	var bad []string
	for _, f := range in.Files {
		h, ok := have[f.Path]
		switch {
		case !ok:
			bad = append(bad, f.Path+" (missing)")
		case h != f.SHA256:
			bad = append(bad, f.Path+" (modified)")
		}
		delete(have, f.Path)
	}
	for p := range have {
		bad = append(bad, p+" (extra)")
	}
	sort.Strings(bad)
	return bad, nil
}

// Install 把候选包原子安装到 <Root>/<id>/，旧版移到 <id>.prev。
func (s *Store) Install(c *Candidate, cf Confirm) (*Installed, error) {
	if c == nil || c.Dir == "" {
		return nil, errors.New("candidate closed")
	}
	id := c.Manifest.ID
	if s.isBuiltin(id) {
		return nil, fmt.Errorf("%w: %s", ErrBuiltin, id)
	}
	if c.Review.Danger && !cf.Danger {
		return nil, ErrNeedDangerConfirm
	}
	if c.Review.Diff.NeedsReconfirm() && !cf.PermissionIncrease {
		return nil, ErrNeedReconfirm
	}
	root := s.root()
	if err := os.MkdirAll(filepath.Join(root, ".meta"), 0o755); err != nil {
		return nil, err
	}
	stage, err := os.MkdirTemp(root, ".staging-"+id+"-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(stage)
	if err := copyTree(c.Dir, stage); err != nil {
		return nil, err
	}
	cur, prev := s.Dir(id), s.Dir(id)+".prev"
	hadCur := false
	if _, err := os.Lstat(cur); err == nil {
		hadCur = true
		os.RemoveAll(prev)
		if err := os.Rename(cur, prev); err != nil {
			return nil, err
		}
	}
	if err := os.Rename(stage, cur); err != nil {
		if hadCur {
			_ = os.Rename(prev, cur) // 还原
		}
		return nil, err
	}
	in := &Installed{ID: id, Version: c.Manifest.Version, Dir: cur, Origin: c.Origin, Hash: c.Hash, Files: c.Files,
		Danger: c.Review.Danger, DangerConfirmed: cf.Danger && c.Review.Danger, InstalledAt: s.now()}
	// 记录：当前 → 上一版
	if hadCur {
		if old, err := readMeta(s.metaPath(id)); err == nil {
			_ = writeMeta(s.metaPath(id+".prev"), old)
		} else {
			os.Remove(s.metaPath(id + ".prev"))
		}
	} else {
		os.Remove(s.metaPath(id + ".prev"))
		os.RemoveAll(prev)
	}
	if err := writeMeta(s.metaPath(id), in); err != nil {
		return nil, err
	}
	return s.Info(id)
}

// Rollback 把当前版与 .prev 对调（再调用一次即“重做”）。
func (s *Store) Rollback(id string) (*Installed, error) {
	if !ValidID(id) {
		return nil, ErrNotInstalled
	}
	cur, prev := s.Dir(id), s.Dir(id)+".prev"
	if _, err := os.Stat(prev); err != nil {
		return nil, ErrNoPrev
	}
	tmp := cur + ".swap"
	os.RemoveAll(tmp)
	hadCur := false
	if _, err := os.Lstat(cur); err == nil {
		hadCur = true
		if err := os.Rename(cur, tmp); err != nil {
			return nil, err
		}
	}
	if err := os.Rename(prev, cur); err != nil {
		if hadCur {
			_ = os.Rename(tmp, cur)
		}
		return nil, err
	}
	if hadCur {
		_ = os.Rename(tmp, prev)
	}
	// 记录对调
	a, errA := readMeta(s.metaPath(id))
	b, errB := readMeta(s.metaPath(id + ".prev"))
	if errB == nil {
		_ = writeMeta(s.metaPath(id), b)
	}
	if errA == nil {
		_ = writeMeta(s.metaPath(id+".prev"), a)
	} else {
		os.Remove(s.metaPath(id + ".prev"))
	}
	return s.Info(id)
}

// Uninstall 删除插件（含 .prev 与安装记录）；deleteData 同时删除数据目录。
// 配置档、密钥由管理器清理（本包不碰钥匙串）。
func (s *Store) Uninstall(id string, deleteData bool) error {
	if !ValidID(id) {
		return ErrNotInstalled
	}
	if s.isBuiltin(id) {
		return fmt.Errorf("%w: %s", ErrBuiltin, id)
	}
	if _, err := os.Lstat(s.Dir(id)); err != nil {
		if _, e2 := os.Lstat(s.Dir(id) + ".prev"); e2 != nil {
			return ErrNotInstalled
		}
	}
	for _, p := range []string{s.Dir(id), s.Dir(id) + ".prev", s.Dir(id) + ".swap"} {
		if err := os.RemoveAll(p); err != nil {
			return err
		}
	}
	os.Remove(s.metaPath(id))
	os.Remove(s.metaPath(id + ".prev"))
	if deleteData {
		d := proc.DataPath(id)
		if s.DataRoot != "" {
			d = filepath.Join(s.DataRoot, id)
		}
		return os.RemoveAll(d)
	}
	return nil
}

func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		t := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(t, 0o755)
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		if !fi.Mode().IsRegular() {
			return fmt.Errorf("unexpected file type: %s", rel)
		}
		in, err := os.Open(p)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(t, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, fi.Mode().Perm())
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, in); err != nil {
			out.Close()
			return err
		}
		return out.Close()
	})
}

// ---- 导入入口 ----

// FromArchive 校验一个压缩包（zip / tar.gz）。name 是原文件名（只用于展示）。
func (s *Store) FromArchive(name string, data []byte) (*Candidate, error) {
	if len(data) > MaxDanger {
		return nil, fmt.Errorf(i18n.Tr("压缩包超过 %d MB"), MaxDanger>>20)
	}
	files, err := ReadArchive(data)
	if err != nil {
		return nil, err
	}
	return s.prepare(files, Origin{Kind: OriginArchive, FileName: filepath.Base(name), ArchiveSHA256: sum(data), ArchiveSize: int64(len(data))})
}

// FromArchiveFile 读文件后调用 FromArchive。
func (s *Store) FromArchiveFile(path string) (*Candidate, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if fi.Size() > MaxDanger {
		return nil, fmt.Errorf(i18n.Tr("压缩包超过 %d MB"), MaxDanger>>20)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return s.FromArchive(path, b)
}

// FromDir 校验一个本机目录（CLI / 开发用）；符号链接拒绝。
func (s *Store) FromDir(dir string) (*Candidate, error) {
	files, err := readDir(dir)
	if err != nil {
		return nil, err
	}
	return s.prepare(files, Origin{Kind: OriginDir, FileName: dir})
}

// FromDraft 校验内存里的草稿（AI 助手 plugin.submit）。files 的键是包内相对路径。
func (s *Store) FromDraft(files map[string][]byte, origin Origin) (*Candidate, error) {
	c := newCollector()
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		b := files[n]
		if err := c.add(n, 0o644, strings.NewReader(string(b)), int64(len(b))); err != nil {
			return nil, err
		}
	}
	if origin.Kind == "" {
		origin.Kind = OriginDraft
	}
	return s.prepare(c.files, origin)
}

// FromGit 浅克隆 https 仓库并校验（见 git.go）。
func (s *Store) FromGit(ctx context.Context, url, ref string) (*Candidate, error) {
	return s.fromGit(ctx, url, ref)
}
