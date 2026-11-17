// Package proc 是插件「进程运行时」（runtime: process）。
//
// 每次调用起一个子进程：stdin 写一份 JSON 请求，stdout 读一份 JSON 响应，
// stderr 只收集到有上限的日志。它是「尽力而为」的约束，不是沙箱（Linux 有
// bwrap 且清单要求 sandbox: strict 时除外，见 Result.Isolated）。
//
// 协议（api: 1）：
//
//	请求（stdin，一行或多行 JSON，随后关闭 stdin）：
//	  {"api":1,"plugin":"id","action":"name","profile":"default",
//	   "params":{...},"settings":{...非密钥...},"secrets":{...仅清单声明的...}}
//	响应（stdout，恰好一份 JSON，其余内容视为错误）：
//	  {"ok":true,"result":<任意 JSON>,"preview":<可选，变更类动作的预览>}
//	  {"ok":false,"error":"给用户看的错误"}
package proc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/vpsmaster/app-mygo/internal/appdir"
	"github.com/vpsmaster/app-mygo/internal/i18n"
)

// APIVersion 是进程协议版本。
const APIVersion = 1

const (
	DefaultTimeout = 60 * time.Second
	MaxTimeout     = 600 * time.Second
	MaxStdout      = 4 << 20 // 响应上限 4MB
	MaxStderr      = 64 << 10
	MaxStdin       = 4 << 20
)

// Request 是写给插件进程 stdin 的请求。
type Request struct {
	API      int               `json:"api"`
	Plugin   string            `json:"plugin"`
	Action   string            `json:"action"`
	Profile  string            `json:"profile"`
	Params   map[string]any    `json:"params"`
	Settings map[string]any    `json:"settings"` // 仅非密钥设置
	Secrets  map[string]string `json:"secrets"`  // 仅清单声明的密钥
}

// Response 是插件进程写到 stdout 的响应。
type Response struct {
	OK      bool            `json:"ok"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   string          `json:"error,omitempty"`
	Preview json.RawMessage `json:"preview,omitempty"`
}

// Spec 描述要运行的插件进程。
type Spec struct {
	PluginID string
	Dir      string   // 插件目录（工作目录）
	DataDir  string   // 数据目录；空则用 DataPath(PluginID)
	Command  []string // 已按平台选好的命令；第一项可为相对插件目录的可执行文件、解释器或脚本
	Timeout  time.Duration

	// AllowedSecrets：清单声明的密钥名。请求里不在其中的密钥会被丢弃。
	AllowedSecrets []string
	// Sandbox 为 "strict" 时在 Linux 上尽量用 bwrap 隔离网络与文件系统。
	Sandbox string
	// RequireIsolation 为 true 且无法隔离时直接拒绝运行。
	RequireIsolation bool
	// ExtraRedact 额外要从日志与错误里擦除的字符串（例如设置里的敏感值）。
	ExtraRedact []string
}

// Result 是一次调用的结果。
type Result struct {
	Response
	Stderr    string        // 已擦除、已截断
	Truncated bool          // stderr 被截断
	Duration  time.Duration //
	Isolated  bool          // 是否在 bwrap 沙箱中运行
	Notes     []string      // 给管理器/用户看的提示（如「未隔离」）
	ExitCode  int
}

// Kind 是运行时错误类别。
type Kind string

const (
	KindStart    Kind = "start"    // 起不来
	KindTimeout  Kind = "timeout"  // 超时被杀
	KindCanceled Kind = "canceled" // 取消/停用被杀
	KindTooLarge Kind = "too_large"
	KindProtocol Kind = "protocol" // 输出不是合法响应
	KindExit     Kind = "exit"     // 非零退出且没给出响应
	KindDenied   Kind = "denied"   // 拒绝运行（如要求隔离却做不到）
)

// Error 是运行时错误；Msg 已擦除密钥。
type Error struct {
	Kind   Kind
	Msg    string
	Stderr string
}

func (e *Error) Error() string { return string(e.Kind) + ": " + e.Msg }

// Runner 运行插件进程。零值可用。
type Runner struct {
	// DataRoot 是插件数据根目录；空则 <UserConfigDir>/servermaster/plugin-data。
	DataRoot string
	// Extra 是传给子进程的额外变量（测试用）；一般为空。
	Extra map[string]string
	// SandboxFor 返回某插件的沙箱设置（"strict" 或 ""）以及是否「做不到隔离就拒绝运行」。nil = 都不隔离。
	SandboxFor func(pluginID string) (sandbox string, require bool)
	// OnResult 在每次调用后回调（含失败），管理器用它记录 Isolated、stderr 日志。res 可能带 err。
	OnResult func(pluginID string, res *Result, err error)
}

var idRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

// ValidID 判断插件 id 是否合法（也用于防止路径穿越）。
func ValidID(id string) bool { return idRe.MatchString(id) }

// ConfigRoot 返回 <UserConfigDir>/servermaster。
func ConfigRoot() string {
	if d := os.Getenv("VPSM_CONFIG_DIR"); d != "" {
		return d
	}
	if d := appdir.ConfigDir(); d != "" {
		return d
	}
	return filepath.Join(os.TempDir(), "servermaster-config", appdir.Name)
}

// DataPath 返回插件数据目录 <ConfigRoot>/plugin-data/<id>。
func DataPath(id string) string { return filepath.Join(ConfigRoot(), "plugin-data", id) }

func (r *Runner) dataDir(s *Spec) string {
	if s.DataDir != "" {
		return s.DataDir
	}
	if r != nil && r.DataRoot != "" {
		return filepath.Join(r.DataRoot, s.PluginID)
	}
	return DataPath(s.PluginID)
}

// ClampTimeout 把超时限制在 (0, MaxTimeout]，0 取默认值。
func ClampTimeout(d time.Duration) time.Duration {
	if d <= 0 {
		return DefaultTimeout
	}
	if d > MaxTimeout {
		return MaxTimeout
	}
	return d
}

// PickCommand 按平台从清单的 command 表里选命令。键可为
// "linux-amd64"、"linux"、"unix"（非 windows）、"default"，越具体越优先。
func PickCommand(cmds map[string][]string, goos, goarch string) []string {
	keys := []string{goos + "-" + goarch, goos}
	if goos != "windows" {
		keys = append(keys, "unix")
	}
	keys = append(keys, "default")
	for _, k := range keys {
		if c, ok := cmds[k]; ok && len(c) > 0 {
			return c
		}
	}
	return nil
}

// resolveProgram 解析命令第一项：带路径分隔符的相对路径按插件目录解析且不得越出；
// 不带分隔符时，插件目录里有同名文件则用它，否则当作解释器到 PATH 找。
func resolveProgram(dir, prog, path string) (string, error) {
	if prog == "" {
		return "", errors.New(i18n.Tr("命令为空"))
	}
	if filepath.IsAbs(prog) {
		return prog, nil
	}
	if strings.ContainsAny(prog, `/\`) {
		full := filepath.Join(dir, filepath.FromSlash(prog))
		if !within(dir, full) {
			return "", errors.New(i18n.Tr("命令路径越出插件目录"))
		}
		return full, nil
	}
	if fi, err := os.Stat(filepath.Join(dir, prog)); err == nil && fi.Mode().IsRegular() {
		return filepath.Join(dir, prog), nil
	}
	return lookPath(prog, path)
}

func within(dir, p string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func lookPath(prog, path string) (string, error) {
	for _, d := range filepath.SplitList(path) {
		if d == "" {
			continue
		}
		p := filepath.Join(d, prog)
		if runtime.GOOS == "windows" {
			if q, err := exec.LookPath(p); err == nil {
				return q, nil
			}
			continue
		}
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() && fi.Mode().Perm()&0o111 != 0 {
			return p, nil
		}
	}
	return "", fmt.Errorf(i18n.Tr("找不到解释器 %s"), prog)
}

func defaultPath() string {
	if runtime.GOOS == "windows" {
		if p := os.Getenv("PATH"); p != "" {
			return p
		}
		return os.Getenv("SystemRoot") + `\System32`
	}
	// 保留应用的 PATH 里「能找到解释器」的价值，同时补上标准目录。
	p := os.Getenv("PATH")
	if p == "" {
		p = "/usr/local/bin:/usr/bin:/bin"
	}
	return p
}

func (r *Runner) env(s *Spec, data string) []string {
	env := []string{
		"PATH=" + defaultPath(),
		"HOME=" + data,
		"TMPDIR=" + filepath.Join(data, "tmp"),
		"LANG=C.UTF-8",
		"VPSM_PLUGIN_ID=" + s.PluginID,
		fmt.Sprintf("VPSM_PLUGIN_API=%d", APIVersion),
	}
	if runtime.GOOS == "windows" {
		env = append(env, "SystemRoot="+os.Getenv("SystemRoot"), "USERPROFILE="+data,
			"TEMP="+filepath.Join(data, "tmp"), "TMP="+filepath.Join(data, "tmp"))
	}
	if r != nil {
		for k, v := range r.Extra {
			env = append(env, k+"="+v)
		}
	}
	return env
}

// Run 运行一次插件动作。插件自己返回 {ok:false} 不算错误（Result.OK=false，Result.Error 有内容）。
func (r *Runner) Run(ctx context.Context, s Spec, req Request) (*Result, error) {
	start := time.Now()
	res := &Result{}
	if !ValidID(s.PluginID) {
		return nil, &Error{Kind: KindStart, Msg: i18n.Tr("插件 id 不合法")}
	}
	if len(s.Command) == 0 {
		return nil, &Error{Kind: KindStart, Msg: i18n.Tr("当前平台没有可用的命令")}
	}
	dir, err := filepath.Abs(s.Dir)
	if err != nil {
		return nil, &Error{Kind: KindStart, Msg: err.Error()}
	}
	data := r.dataDir(&s)
	if err := os.MkdirAll(filepath.Join(data, "tmp"), 0o700); err != nil {
		return nil, &Error{Kind: KindStart, Msg: err.Error()}
	}

	// 请求整理：只带声明过的密钥。
	allowed := map[string]bool{}
	for _, k := range s.AllowedSecrets {
		allowed[k] = true
	}
	secrets := map[string]string{}
	for k, v := range req.Secrets {
		if allowed[k] {
			secrets[k] = v
		}
	}
	req.Secrets = secrets
	req.API = APIVersion
	req.Plugin = s.PluginID
	if req.Params == nil {
		req.Params = map[string]any{}
	}
	if req.Settings == nil {
		req.Settings = map[string]any{}
	}
	red := newRedactor(secrets, s.ExtraRedact)
	body, err := json.Marshal(req)
	if err != nil {
		return nil, &Error{Kind: KindStart, Msg: err.Error()}
	}
	if len(body) > MaxStdin {
		return nil, &Error{Kind: KindTooLarge, Msg: i18n.Tr("请求太大")}
	}

	env := r.env(&s, data)
	prog, err := resolveProgram(dir, s.Command[0], defaultPath())
	if err != nil {
		return nil, &Error{Kind: KindStart, Msg: red.String(err.Error())}
	}
	argv := append([]string{prog}, s.Command[1:]...)

	if s.Sandbox == "strict" {
		wrapped, ok, note := sandboxWrap(argv, dir, data)
		res.Notes = append(res.Notes, note)
		if ok {
			argv = wrapped
			res.Isolated = true
		} else if s.RequireIsolation {
			return nil, &Error{Kind: KindDenied, Msg: note}
		}
	}

	timeout := ClampTimeout(s.Timeout)
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = dir
	cmd.Env = env
	cmd.Stdin = bytes.NewReader(body)
	var stdout limitBuf
	var stderr limitBuf
	stdout.max = MaxStdout
	stderr.max = MaxStderr
	stderr.discard = true // stderr 超限只截断，不杀进程
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	cmd.WaitDelay = 2 * time.Second
	setProcAttr(cmd)

	var killOnce sync.Once
	kill := func() { killOnce.Do(func() { killTree(cmd) }) }
	stdout.onOverflow = kill // 必须在 Start 之前设置：写入协程会读它
	if err := cmd.Start(); err != nil {
		return nil, &Error{Kind: KindStart, Msg: red.String(err.Error())}
	}

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	timer := time.NewTimer(timeout)
	defer timer.Stop()

	var waitErr error
	var kind Kind
	select {
	case waitErr = <-done:
	case <-timer.C:
		kind = KindTimeout
		kill()
		waitErr = <-done
	case <-ctx.Done():
		kind = KindCanceled
		kill()
		waitErr = <-done
	}
	// 正常结束后也清理可能遗留的子孙进程（后台孩子）。
	killTree(cmd)

	res.Duration = time.Since(start)
	res.Stderr, res.Truncated = red.String(stderr.String()), stderr.Over()
	if cmd.ProcessState != nil {
		res.ExitCode = cmd.ProcessState.ExitCode()
	}
	fail := func(k Kind, msg string) (*Result, error) {
		return res, &Error{Kind: k, Msg: red.String(msg), Stderr: res.Stderr}
	}
	switch {
	case kind == KindTimeout:
		return fail(KindTimeout, fmt.Sprintf(i18n.Tr("超过 %s 未完成，已终止"), timeout))
	case kind == KindCanceled:
		return fail(KindCanceled, i18n.Tr("已取消，进程已终止"))
	case stdout.Over():
		return fail(KindTooLarge, fmt.Sprintf(i18n.Tr("输出超过 %d MB，已终止"), MaxStdout>>20))
	}

	out := bytes.TrimSpace(stdout.Bytes())
	var resp Response
	if len(out) > 0 {
		dec := json.NewDecoder(bytes.NewReader(out))
		if err := dec.Decode(&resp); err != nil || dec.More() {
			if waitErr != nil {
				return fail(KindExit, exitMsg(waitErr, res.Stderr))
			}
			return fail(KindProtocol, i18n.Tr("插件输出不是一份合法的 JSON 响应"))
		}
		if !resp.OK && resp.Error == "" {
			resp.Error = i18n.Tr("插件返回失败但没有说明原因")
		}
	} else {
		if waitErr != nil {
			return fail(KindExit, exitMsg(waitErr, res.Stderr))
		}
		return fail(KindProtocol, i18n.Tr("插件没有输出任何响应"))
	}
	if waitErr != nil && resp.OK {
		return fail(KindExit, exitMsg(waitErr, res.Stderr))
	}
	resp.Error = red.String(resp.Error)
	if len(resp.Result) > 0 {
		resp.Result = json.RawMessage(red.Bytes(resp.Result))
	}
	if len(resp.Preview) > 0 {
		resp.Preview = json.RawMessage(red.Bytes(resp.Preview))
	}
	res.Response = resp
	return res, nil
}

func exitMsg(err error, stderr string) string {
	m := fmt.Sprintf(i18n.Tr("插件异常退出：%v"), err)
	if t := strings.TrimSpace(stderr); t != "" {
		if len(t) > 400 {
			t = t[len(t)-400:]
		}
		m += "\n" + t
	}
	return m
}

// limitBuf 是有上限的缓冲。discard=true 时超限只丢弃；否则超限触发 onOverflow（杀进程）。
type limitBuf struct {
	mu         sync.Mutex
	buf        bytes.Buffer
	max        int
	over       bool
	discard    bool
	onOverflow func()
}

func (b *limitBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	room := b.max - b.buf.Len()
	if len(p) > room {
		b.over = true
		if room > 0 {
			b.buf.Write(p[:room])
		}
		if !b.discard && b.onOverflow != nil {
			go b.onOverflow()
		}
		return len(p), nil
	}
	b.buf.Write(p)
	return len(p), nil
}
func (b *limitBuf) Over() bool     { b.mu.Lock(); defer b.mu.Unlock(); return b.over }
func (b *limitBuf) Bytes() []byte  { b.mu.Lock(); defer b.mu.Unlock(); return b.buf.Bytes() }
func (b *limitBuf) String() string { b.mu.Lock(); defer b.mu.Unlock(); return b.buf.String() }
