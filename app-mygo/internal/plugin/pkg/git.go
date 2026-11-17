package pkg

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/vpsmaster/app-mygo/internal/i18n"
)

// CloneFunc 把仓库的指定 ref 浅克隆到 dest（一个已存在的空目录），返回提交 SHA。
// 测试可注入；默认实现是 systemGit。
type CloneFunc func(ctx context.Context, repoURL, ref, dest string) (commit string, err error)

// ErrNoGit：系统没有 git。
var ErrNoGit = errors.New("git not found")

const gitTimeout = 3 * time.Minute

var (
	refRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/+@-]{0,199}$`)
	shaRe = regexp.MustCompile(`^[0-9a-fA-F]{7,40}$`)
)

// ValidateGitURL 只接受 https://（测试开关打开时另允许 file://）。拒绝内嵌凭据、空主机、空白、以 - 开头。
func ValidateGitURL(raw string, allowFile bool) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.HasPrefix(raw, "-") || strings.ContainsAny(raw, " \t\r\n\x00") {
		return "", errors.New(i18n.Tr("git 链接不合法"))
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", errors.New(i18n.Tr("git 链接不合法"))
	}
	if allowFile && u.Scheme == "file" {
		return raw, nil
	}
	if u.Scheme != "https" {
		return "", errors.New(i18n.Tr("只支持 https:// 的 git 链接"))
	}
	if u.Host == "" || u.Hostname() == "" {
		return "", errors.New(i18n.Tr("git 链接缺少主机名"))
	}
	if u.User != nil {
		return "", errors.New(i18n.Tr("git 链接不能内嵌用户名或密码"))
	}
	return raw, nil
}

// ValidateGitRef 校验分支/标签/提交名。空表示默认分支。
func ValidateGitRef(ref string) error {
	if ref == "" {
		return nil
	}
	if !refRe.MatchString(ref) || strings.Contains(ref, "..") || strings.HasSuffix(ref, ".lock") {
		return errors.New(i18n.Tr("分支/标签/提交名不合法"))
	}
	return nil
}

func (s *Store) fromGit(ctx context.Context, rawURL, ref string) (*Candidate, error) {
	u, err := ValidateGitURL(rawURL, s.AllowFileGitForTests)
	if err != nil {
		return nil, err
	}
	if err := ValidateGitRef(ref); err != nil {
		return nil, err
	}
	tmp, err := os.MkdirTemp("", "vpsm-git-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	dest := filepath.Join(tmp, "repo")
	if err := os.Mkdir(dest, 0o700); err != nil {
		return nil, err
	}
	clone := s.Clone
	if clone == nil {
		clone = func(ctx context.Context, u, ref, dest string) (string, error) {
			return systemGit(ctx, u, ref, dest, s.AllowFileGitForTests)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	commit, err := clone(ctx, u, ref, dest)
	if err != nil {
		return nil, err
	}
	files, err := readDir(dest) // 跳过 .git；符号链接拒绝；大小与数量限制
	if err != nil {
		return nil, err
	}
	return s.prepare(files, Origin{Kind: OriginGit, URL: u, Ref: ref, Commit: commit})
}

func gitEnv(home string, allowFile bool) []string {
	null := "/dev/null"
	if runtime.GOOS == "windows" {
		null = "NUL"
	}
	proto := "https"
	if allowFile {
		proto = "https:file"
	}
	return []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + home,
		"GIT_TERMINAL_PROMPT=0",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=" + null,
		"GIT_ALLOW_PROTOCOL=" + proto,
		"GIT_ASKPASS=",
		"SSH_ASKPASS=",
		"GIT_LFS_SKIP_SMUDGE=1",
		"LANG=C",
	}
}

// 禁用 hooks / 子模块 / 其他协议的通用选项。
func gitBase(allowFile bool) []string {
	null := "/dev/null"
	if runtime.GOOS == "windows" {
		null = "NUL"
	}
	a := []string{
		"-c", "core.hooksPath=" + null,
		"-c", "protocol.allow=never",
		"-c", "protocol.https.allow=always",
		"-c", "submodule.recurse=false",
		"-c", "core.fsmonitor=false",
		"-c", "credential.helper=",
		"-c", "advice.detachedHead=false",
	}
	if allowFile {
		a = append(a, "-c", "protocol.file.allow=always")
	}
	return a
}

func runGit(ctx context.Context, env []string, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = env
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if len(msg) > 500 {
			msg = msg[len(msg)-500:]
		}
		if ctx.Err() != nil {
			return "", fmt.Errorf(i18n.Tr("git 超时或被取消：%v"), ctx.Err())
		}
		return "", fmt.Errorf(i18n.Tr("git 失败：%s"), msg)
	}
	return strings.TrimSpace(out.String()), nil
}

// systemGit 用系统 git 做浅克隆。分支/标签走 clone --depth 1 --branch；提交 SHA 走 init+fetch --depth 1。
func systemGit(ctx context.Context, repoURL, ref, dest string, allowFile bool) (string, error) {
	if _, err := exec.LookPath("git"); err != nil {
		return "", fmt.Errorf("%w: %s", ErrNoGit, i18n.Tr("没有找到系统 git，请先安装 git 后重试（或改用压缩包导入）"))
	}
	home, err := os.MkdirTemp("", "vpsm-githome-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(home)
	env := gitEnv(home, allowFile)
	base := gitBase(allowFile)
	tmpl := "--template="

	if ref != "" && shaRe.MatchString(ref) {
		for _, a := range [][]string{
			{"init", "-q", tmpl},
			{"remote", "add", "origin", repoURL},
			{"fetch", "-q", "--depth", "1", "--no-tags", "--no-recurse-submodules", "origin", ref},
			{"checkout", "-q", "FETCH_HEAD"},
		} {
			if _, err := runGit(ctx, env, dest, append(append([]string{}, base...), a...)...); err != nil {
				return "", err
			}
		}
	} else {
		args := append([]string{}, base...)
		args = append(args, "clone", "-q", "--depth", "1", "--single-branch", "--no-tags", "--no-recurse-submodules", tmpl)
		if ref != "" {
			args = append(args, "--branch", ref)
		}
		args = append(args, "--", repoURL, ".")
		if _, err := runGit(ctx, env, dest, args...); err != nil {
			return "", err
		}
	}
	return runGit(ctx, env, dest, append(append([]string{}, base...), "rev-parse", "HEAD")...)
}
