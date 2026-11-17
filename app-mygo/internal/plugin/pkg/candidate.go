package pkg

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/vpsmaster/app-mygo/internal/i18n"
)

// OriginKind 是插件包来源类别。
type OriginKind string

const (
	OriginArchive OriginKind = "archive"
	OriginGit     OriginKind = "git"
	OriginDraft   OriginKind = "draft" // AI 助手生成
	OriginDir     OriginKind = "dir"   // 本机目录（CLI / 开发）
	OriginBuiltin OriginKind = "builtin"
)

// Origin 记录包从哪来，导入确认窗口原样展示。
type Origin struct {
	Kind          OriginKind `json:"kind"`
	FileName      string     `json:"file_name,omitempty"`      // 压缩包文件名
	ArchiveSHA256 string     `json:"archive_sha256,omitempty"` // 压缩包整体哈希
	ArchiveSize   int64      `json:"archive_size,omitempty"`
	URL           string     `json:"url,omitempty"`    // git 链接
	Ref           string     `json:"ref,omitempty"`    // 用户指定的分支/标签/提交
	Commit        string     `json:"commit,omitempty"` // 实际提交 SHA
	Note          string     `json:"note,omitempty"`
}

// Describe 是一行人读的来源说明。
func (o Origin) Describe() string {
	switch o.Kind {
	case OriginArchive:
		return fmt.Sprintf(i18n.Tr("压缩包 %s（SHA-256 %s）"), o.FileName, o.ArchiveSHA256)
	case OriginGit:
		s := fmt.Sprintf(i18n.Tr("git %s（提交 %s）"), o.URL, o.Commit)
		if o.Ref != "" {
			s += " ref=" + o.Ref
		}
		return s
	case OriginDraft:
		return i18n.Tr("AI 助手生成")
	case OriginBuiltin:
		return i18n.Tr("官方内置")
	}
	return i18n.Tr("本机目录") + " " + o.FileName
}

// FileInfo 是包内一个文件的信息。
type FileInfo struct {
	Path   string   `json:"path"`
	Size   int64    `json:"size"`
	SHA256 string   `json:"sha256"`
	Exec   ExecKind `json:"exec,omitempty"` // 非空 = 可执行文件/脚本
}

// ExecItem 是将要运行的可执行文件或脚本。
type ExecItem struct {
	Path       string   `json:"path"`
	SHA256     string   `json:"sha256"`
	Size       int64    `json:"size"`
	Kind       ExecKind `json:"kind"`
	Referenced bool     `json:"referenced"` // 被清单的 process.command 引用
}

// ActionReview 是动作风险摘要。
type ActionReview struct {
	Name    string `json:"name"`
	Risk    string `json:"risk"`
	Process bool   `json:"process"`
}

// 危险原因代码。
const (
	ReasonProcess        = "process"
	ReasonExecutable     = "executable"
	ReasonThirdPartyCode = "third_party_code"
)

// PermissionDiff 是与已安装同 id 旧版的权限对比。
type PermissionDiff struct {
	NewHosts           []string `json:"new_hosts,omitempty"`
	NewSecrets         []string `json:"new_secrets,omitempty"`
	NewHighRiskActions []string `json:"new_high_risk_actions,omitempty"`
	NewExecutables     []string `json:"new_executables,omitempty"` // 新增或内容变化的可执行文件
	BecameProcess      bool     `json:"became_process,omitempty"`  // 旧版不是危险插件，新版是
}

// NeedsReconfirm 报告权限是否变大（需要用户重新确认）。
func (d PermissionDiff) NeedsReconfirm() bool {
	return len(d.NewHosts)+len(d.NewSecrets)+len(d.NewHighRiskActions)+len(d.NewExecutables) > 0 || d.BecameProcess
}

// Review 是导入确认窗口要展示的风险摘要。
type Review struct {
	ID, Name, Version string
	Author, Homepage  string // 清单自述，未验证
	Description       string

	Danger  bool     `json:"danger"`
	Reasons []string `json:"reasons,omitempty"` // ReasonProcess / ReasonExecutable / ReasonThirdPartyCode

	Executables       []ExecItem     `json:"executables,omitempty"`
	ThirdPartySources []string       `json:"third_party_sources,omitempty"`
	Hosts             []string       `json:"hosts,omitempty"`
	Secrets           []string       `json:"secrets,omitempty"`
	Actions           []ActionReview `json:"actions,omitempty"`
	Sandbox           string         `json:"sandbox,omitempty"`

	FileCount int   `json:"file_count"`
	TotalSize int64 `json:"total_size"`
	Large     bool  `json:"large"` // 超过 5MB（只有危险插件可以），确认窗口应突出

	Installed  bool           `json:"installed"` // 已安装同 id
	OldVersion string         `json:"old_version,omitempty"`
	Diff       PermissionDiff `json:"diff"`
	Warnings   []string       `json:"warnings,omitempty"`
}

// Candidate 是校验通过、待用户确认安装的插件包。用完调用 Close。
type Candidate struct {
	Dir      string // 解压后的临时目录
	Manifest *Manifest
	Origin   Origin
	Files    []FileInfo
	Hash     string // 整包哈希（内容，不含包装）
	Review   Review

	store *Store
}

// Close 删除临时目录。
func (c *Candidate) Close() {
	if c != nil && c.Dir != "" {
		os.RemoveAll(c.Dir)
		c.Dir = ""
	}
}

// FindingsError 携带清单/包检查的全部问题（给 AI 助手 / CLI 展示）。
type FindingsError struct{ Problems []string }

func (e *FindingsError) Error() string { return strings.Join(e.Problems, "; ") }

// ErrBuiltin：内置插件 id 不可覆盖。
var ErrBuiltin = errors.New("builtin plugin id cannot be overridden")

// hashFiles 计算整包哈希：对按路径排序的 "<sha256>  <path>\n" 再取 SHA-256。
func hashFiles(fis []FileInfo) string {
	var b strings.Builder
	for _, f := range fis {
		b.WriteString(f.SHA256 + "  " + f.Path + "\n")
	}
	h := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(h[:])
}

func sum(data []byte) string {
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}

const (
	exportNote = "EXPORT.txt"
	sumsName   = "SHA256SUMS"
)

// stripMeta 校验并移除导出包附带的 EXPORT.txt / SHA256SUMS。
func stripMeta(files []rawFile) ([]rawFile, error) {
	var sums []byte
	out := files[:0:0]
	for _, f := range files {
		switch f.Path {
		case exportNote:
		case sumsName:
			sums = f.Data
		default:
			out = append(out, f)
		}
	}
	if sums == nil {
		return out, nil
	}
	want := map[string]string{}
	for _, ln := range strings.Split(string(sums), "\n") {
		ln = strings.TrimSpace(ln)
		if ln == "" || strings.HasPrefix(ln, "#") {
			continue
		}
		i := strings.Index(ln, "  ")
		if i < 0 {
			return nil, errors.New(i18n.Tr("SHA256SUMS 格式不正确"))
		}
		want[ln[i+2:]] = ln[:i]
	}
	for _, f := range out {
		w, ok := want[f.Path]
		if !ok {
			return nil, fmt.Errorf(i18n.Tr("文件 %s 不在 SHA256SUMS 里，包可能被改动过"), f.Path)
		}
		if sum(f.Data) != w {
			return nil, fmt.Errorf(i18n.Tr("文件 %s 的哈希与 SHA256SUMS 不一致，包可能被改动过"), f.Path)
		}
		delete(want, f.Path)
	}
	for p := range want {
		return nil, fmt.Errorf(i18n.Tr("SHA256SUMS 列出的文件 %s 不在包里"), p)
	}
	return out, nil
}

// prepare 是三种来源共用的校验与风险摘要入口。
func (s *Store) prepare(files []rawFile, origin Origin) (*Candidate, error) {
	files, err := normalize(files)
	if err != nil {
		return nil, err
	}
	if files, err = stripMeta(files); err != nil {
		return nil, err
	}
	var mdata []byte
	for _, f := range files {
		if f.Path == "plugin.yaml" {
			mdata = f.Data
		}
	}
	if len(mdata) == 0 {
		return nil, errors.New(i18n.Tr("plugin.yaml 是空的"))
	}
	m, problems, err := parseManifest(mdata)
	if err != nil {
		return nil, &FindingsError{Problems: []string{err.Error()}}
	}
	var errs []string
	for _, p := range problems {
		errs = append(errs, "plugin.yaml: "+p)
	}
	if m.ID != "" && s.isBuiltin(m.ID) {
		return nil, fmt.Errorf("%w: %s", ErrBuiltin, m.ID)
	}

	// 逐文件：哈希与可执行识别。
	var fis []FileInfo
	var execs []ExecItem
	var total int64
	disallowed := map[string]string{}
	for _, f := range files {
		fi := FileInfo{Path: f.Path, Size: int64(len(f.Data)), SHA256: sum(f.Data)}
		if k, ok := detectExec(f.Path, f.Data, f.Mode); ok {
			fi.Exec = k
			execs = append(execs, ExecItem{Path: f.Path, SHA256: fi.SHA256, Size: fi.Size, Kind: k})
		} else if why := declarativeOK(f.Path, f.Data); why != "" {
			disallowed[f.Path] = why
		}
		total += fi.Size
		fis = append(fis, fi)
	}

	reasons := []string{}
	if manifestDanger(m) {
		if m.Runtime == "process" || m.Permissions.Process || hasProcessAction(m) {
			reasons = append(reasons, ReasonProcess)
		}
	}
	if len(execs) > 0 {
		reasons = append(reasons, ReasonExecutable)
	}
	if m.ThirdPartyCode {
		reasons = append(reasons, ReasonThirdPartyCode)
	}
	danger := len(reasons) > 0

	if !danger {
		for p, why := range disallowed {
			errs = append(errs, fmt.Sprintf("%s: %s", p, why))
		}
		if total > MaxPlain || origin.ArchiveSize > MaxPlain {
			errs = append(errs, fmt.Sprintf(i18n.Tr("声明式插件不得超过 %d MB"), MaxPlain>>20))
		}
	}
	sort.Strings(errs)
	if len(errs) > 0 {
		return nil, &FindingsError{Problems: errs}
	}
	// 进程插件必须真的带了命令（防「声明 process 却没有代码」的空壳误导确认窗口）已由 Validate 负责。

	// 清单引用的可执行文件标记。
	refs := referencedFiles(m, fis)
	for i := range execs {
		execs[i].Referenced = refs[execs[i].Path]
	}
	for p := range refs { // 被引用但未被识别为脚本的文件（如无扩展名的数据脚本）也列出
		found := false
		for _, e := range execs {
			if e.Path == p {
				found = true
			}
		}
		if !found {
			for _, f := range fis {
				if f.Path == p {
					execs = append(execs, ExecItem{Path: p, SHA256: f.SHA256, Size: f.Size, Kind: ExecScript, Referenced: true})
					for i := range fis {
						if fis[i].Path == p {
							fis[i].Exec = ExecScript
						}
					}
				}
			}
		}
	}
	sort.Slice(execs, func(i, j int) bool { return execs[i].Path < execs[j].Path })

	dir, err := os.MkdirTemp("", "vpsm-plugin-")
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			os.RemoveAll(dir)
		}
	}()
	execSet := map[string]bool{}
	for _, e := range execs {
		execSet[e.Path] = true
	}
	for _, f := range files {
		dst := filepath.Join(dir, filepath.FromSlash(f.Path))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return nil, err
		}
		mode := fs.FileMode(0o644)
		if execSet[f.Path] {
			mode = 0o755
		}
		if err := os.WriteFile(dst, f.Data, mode); err != nil {
			return nil, err
		}
	}

	c := &Candidate{Dir: dir, Manifest: m, Origin: origin, Files: fis, Hash: hashFiles(fis), store: s}
	c.Review = buildReview(m, fis, execs, reasons, total)
	s.compare(c)
	ok = true
	return c, nil
}

func hasProcessAction(m *Manifest) bool {
	for _, a := range m.Actions {
		if isProcessAction(a) {
			return true
		}
	}
	return false
}

// referencedFiles 找出清单 process.command 里指向包内文件的项（可执行文件、脚本参数）。
func referencedFiles(m *Manifest, fis []FileInfo) map[string]bool {
	have := map[string]bool{}
	for _, f := range fis {
		have[f.Path] = true
	}
	out := map[string]bool{}
	for _, a := range m.Actions {
		if a.Process == nil {
			continue
		}
		for _, cmd := range a.Process.Command {
			for _, arg := range cmd {
				p := strings.TrimPrefix(strings.ReplaceAll(arg, `\`, "/"), "./")
				if have[p] {
					out[p] = true
				}
			}
		}
	}
	return out
}

func buildReview(m *Manifest, fis []FileInfo, execs []ExecItem, reasons []string, total int64) Review {
	r := Review{
		ID: m.ID, Name: m.Name, Version: m.Version, Author: m.Author, Homepage: m.Homepage, Description: m.Description,
		Danger: len(reasons) > 0, Reasons: reasons, Executables: execs,
		ThirdPartySources: append([]string(nil), m.ThirdPartySources...),
		Hosts:             append([]string(nil), m.Permissions.Network...),
		Secrets:           append([]string(nil), m.Permissions.Secrets...),
		Sandbox:           m.Sandbox, FileCount: len(fis), TotalSize: total, Large: total > MaxPlain,
	}
	for _, a := range m.Actions {
		r.Actions = append(r.Actions, ActionReview{Name: a.Name, Risk: effectiveRisk(a), Process: isProcessAction(a)})
	}
	if m.ThirdPartyCode && len(m.ThirdPartySources) == 0 {
		r.Warnings = append(r.Warnings, i18n.Tr("声明了运行时下载第三方代码，但没有写明来源"))
	}
	if r.Danger && m.Sandbox != "strict" {
		r.Warnings = append(r.Warnings, i18n.Tr("没有声明沙箱：应用无法限制这个插件的网络和文件访问"))
	}
	return r
}

// compare 与已安装的同 id 旧版对比。
func (s *Store) compare(c *Candidate) {
	old, oldFiles, err := s.loadInstalledManifest(c.Manifest.ID)
	if err != nil || old == nil {
		return
	}
	r := &c.Review
	r.Installed = true
	r.OldVersion = old.Version
	oldHosts := toSet(old.Permissions.Network)
	oldSecrets := toSet(old.Permissions.Secrets)
	oldHigh := map[string]bool{}
	for _, a := range old.Actions {
		if effectiveRisk(a) == "high" {
			oldHigh[a.Name] = true
		}
	}
	for _, h := range c.Manifest.Permissions.Network {
		if !oldHosts[h] {
			r.Diff.NewHosts = append(r.Diff.NewHosts, h)
		}
	}
	for _, k := range c.Manifest.Permissions.Secrets {
		if !oldSecrets[k] {
			r.Diff.NewSecrets = append(r.Diff.NewSecrets, k)
		}
	}
	for _, a := range c.Manifest.Actions {
		if effectiveRisk(a) == "high" && !oldHigh[a.Name] {
			r.Diff.NewHighRiskActions = append(r.Diff.NewHighRiskActions, a.Name)
		}
	}
	oldExec := map[string]string{}
	oldDanger := manifestDanger(old)
	for _, f := range oldFiles {
		if f.Exec != "" {
			oldExec[f.Path] = f.SHA256
			oldDanger = true
		}
	}
	for _, e := range c.Review.Executables {
		if h, ok := oldExec[e.Path]; !ok || h != e.SHA256 {
			r.Diff.NewExecutables = append(r.Diff.NewExecutables, e.Path)
		}
	}
	r.Diff.BecameProcess = r.Danger && !oldDanger
	if r.Diff.NeedsReconfirm() {
		r.Warnings = append(r.Warnings, i18n.Tr("这次更新扩大了权限，需要重新确认"))
	}
}

func toSet(ss []string) map[string]bool {
	m := map[string]bool{}
	for _, s := range ss {
		m[s] = true
	}
	return m
}
