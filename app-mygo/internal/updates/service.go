package updates

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/vpsmaster/app-mygo/internal/i18n"
)

// Settings-table keys. auto_check and auto_install are settings of the actions (internal/actions/update.go); the
// other two are the updater's own state.
const (
	KeyAutoCheck   = "update.auto_check"   // "true" (default) / "false": check once a day in the background
	KeyAutoInstall = "update.auto_install" // "false" (default) / "true": install what a background check finds
	KeySkipped     = "update.skipped"      // the version the user chose to skip: background checks do not offer it
	KeyLastCheck   = "update.last_check"   // unix seconds of the last successful check
)

// Why a build cannot update itself (Status.Reason).
const (
	ReasonNotConfigured = "not_configured" // the build has no update channel (mygo.json without updates)
	ReasonDev           = "dev"            // a development build (go run, mygo dev)
	ReasonPackage       = "package"        // installed by a package manager (the .deb in /opt): it updates the app
	ReasonReadOnly      = "read_only"      // the app's folder cannot be written by this user
)

// Phases of the service (Status.Phase).
const (
	PhaseIdle        = ""
	PhaseChecking    = "checking"
	PhaseDownloading = "downloading"
	PhaseReady       = "ready" // installed; runs after a restart
	PhaseFailed      = "failed"
)

// KV is the settings table (*store.Store).
type KV interface {
	Setting(ctx context.Context, key, def string) string
	SetSetting(ctx context.Context, key, value string) error
}

// Found is a newer version a check found.
type Found struct {
	Version string
	Notes   string // Markdown, the version's section of CHANGELOG.md
	Date    time.Time
	// Install downloads, verifies and installs it in place of the running app (mygo.Update.Install); nil when this
	// build cannot update itself.
	Install func(ctx context.Context, progress func(done, total int64)) error
}

// Self is the running app's own updater: mygo.Updater (mygoSelf), or a fake in tests.
type Self interface {
	// Enabled says whether the app can replace itself.
	Enabled() bool
	// Check returns the newer version, nil when up to date. Only called when Enabled.
	Check(ctx context.Context) (*Found, error)
}

// Status is what the settings page, the update window and the app.update_check action show.
type Status struct {
	Current       string    `json:"current"`
	Latest        string    `json:"latest,omitempty"` // the newest version published, when a check found one newer than Current
	Notes         string    `json:"notes,omitempty"`
	Date          time.Time `json:"date,omitzero"`
	CanSelfUpdate bool      `json:"can_self_update"`
	Reason        string    `json:"reason,omitempty"`   // why not (Reason… constants)
	Download      string    `json:"download,omitempty"` // the package of Latest to install by hand, when the app cannot update itself
	Skipped       string    `json:"skipped,omitempty"`
	CheckedAt     time.Time `json:"checked_at,omitzero"`
	Phase         string    `json:"phase,omitempty"`
	Done, Total   int64     `json:"-"`               // download progress
	Ready         string    `json:"ready,omitempty"` // the version installed, which runs after a restart
	Error         string    `json:"error,omitempty"` // of the last check or install
}

// Available says a newer version than the running one was found.
func (s Status) Available() bool { return s.Latest != "" }

// ReasonText is Reason in the interface language.
func (s Status) ReasonText() string {
	switch s.Reason {
	case ReasonNotConfigured:
		return i18n.Tr("这个版本没有配置更新通道（开发版本或自行编译）。")
	case ReasonDev:
		return i18n.Tr("开发版本不会自动更新。")
	case ReasonPackage:
		return i18n.Tr("你通过系统软件包安装了 ServerMaster，由软件包管理器负责更新：请下载新版安装包安装。")
	case ReasonReadOnly:
		return i18n.Tr("ServerMaster 所在的文件夹不可写，无法自动替换：请下载新版安装包安装。")
	}
	return ""
}

// Service checks for and installs updates. Use Default; every method is safe from any goroutine.
type Service struct {
	mu       sync.Mutex
	build    Build
	current  string
	self     Self
	src      Source
	kv       KV
	dev      func() bool
	exe      func() string // the running executable, for ReasonPackage
	relaunch func()
	now      func() time.Time
	goos     string
	goarch   string

	st      Status
	found   *Found
	busy    bool  // a check or an install is running
	ranOnce bool  // the background loop checked since launch
	selfOK  *bool // Self.Enabled, asked once: it probes the app's folder on disk
	changes []func()
	started bool
	wake    chan struct{}
}

// Default is the app's service; main configures it.
var Default = &Service{now: time.Now, goos: runtime.GOOS, goarch: runtime.GOARCH}

// Options configure a Service.
type Options struct {
	Build    Build
	Current  string // the running version ("" = Build.Version)
	Self     Self
	Clients  Clients
	KV       KV
	Dev      func() bool   // nil: false
	Exe      func() string // nil: no executable path (ReasonPackage is never given)
	Relaunch func()
}

// Configure sets the service up. It does no I/O.
func (s *Service) Configure(o Options) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.build = o.Build
	s.current = o.Current
	if s.current == "" {
		s.current = o.Build.Version
	}
	s.self, s.kv, s.dev, s.exe, s.relaunch = o.Self, o.KV, o.Dev, o.Exe, o.Relaunch
	s.src = Source{Base: o.Build.FeedURL, Clients: o.Clients}
	if s.now == nil {
		s.now = time.Now
	}
	if s.goos == "" {
		s.goos, s.goarch = runtime.GOOS, runtime.GOARCH
	}
	s.st = Status{Current: s.current}
	s.found, s.selfOK = nil, nil
}

// SetKV attaches the settings table (the store opens after the service is configured).
func (s *Service) SetKV(kv KV) {
	s.mu.Lock()
	s.kv = kv
	s.mu.Unlock()
}

// Source is the proxy-aware channel, for mygo.Updater.SetSource.
func (s *Service) Source() Source {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.src
}

// OnChange calls fn (from any goroutine) whenever the status changed.
func (s *Service) OnChange(fn func()) {
	s.mu.Lock()
	s.changes = append(s.changes, fn)
	s.mu.Unlock()
}

func (s *Service) changed() {
	s.mu.Lock()
	fns := append([]func(){}, s.changes...)
	s.mu.Unlock()
	for _, f := range fns {
		f()
	}
}

// can says whether the build updates itself, and why not.
func (s *Service) can() (bool, string) {
	switch {
	case s.build.FeedURL == "":
		return false, ReasonNotConfigured
	case s.dev != nil && s.dev():
		return false, ReasonDev
	case s.selfEnabled():
		return true, ""
	}
	if s.exe != nil && s.goos == "linux" {
		if p := s.exe(); strings.HasPrefix(p, "/opt/") || strings.HasPrefix(p, "/usr/") {
			return false, ReasonPackage
		}
	}
	return false, ReasonReadOnly
}

// selfEnabled is Self.Enabled, cached (the settings page asks every frame). Called with s.mu held.
func (s *Service) selfEnabled() bool {
	if s.self == nil {
		return false
	}
	if s.selfOK == nil {
		ok := s.self.Enabled()
		s.selfOK = &ok
	}
	return *s.selfOK
}

// Status is the current state.
func (s *Service) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.statusLocked(context.Background())
}

func (s *Service) statusLocked(ctx context.Context) Status {
	st := s.st
	st.Current = s.current
	st.CanSelfUpdate, st.Reason = s.can()
	if s.kv != nil {
		st.Skipped = s.kv.Setting(ctx, KeySkipped, "")
		if sec, err := strconv.ParseInt(s.kv.Setting(ctx, KeyLastCheck, ""), 10, 64); err == nil && sec > 0 {
			st.CheckedAt = time.Unix(sec, 0)
		}
	}
	if st.Latest != "" && !st.CanSelfUpdate {
		st.Download = s.build.PackageURL(s.goos, s.goarch, st.Latest)
	}
	return st
}

// Configured says whether the build has an update channel at all (and is not a development build).
func (s *Service) Configured() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, why := s.can()
	return why != ReasonNotConfigured && why != ReasonDev
}

// AutoCheck and AutoInstall read the settings.
func (s *Service) AutoCheck(ctx context.Context) bool {
	return s.setting(ctx, KeyAutoCheck, "true") != "false"
}
func (s *Service) AutoInstall(ctx context.Context) bool {
	return s.setting(ctx, KeyAutoInstall, "false") == "true"
}

func (s *Service) setting(ctx context.Context, key, def string) string {
	s.mu.Lock()
	kv := s.kv
	s.mu.Unlock()
	if kv == nil {
		return def
	}
	return kv.Setting(ctx, key, def)
}

// errBusy is returned while another check or install runs.
func errBusy() error { return errors.New(i18n.Tr("正在检查或安装更新，请稍候")) }

// Check asks the channel for a newer version. A build without a channel or a development build answers at once,
// without a request. The result is also kept for Status.
func (s *Service) Check(ctx context.Context) (Status, error) {
	s.mu.Lock()
	if s.busy {
		st := s.statusLocked(ctx)
		s.mu.Unlock()
		return st, errBusy()
	}
	can, why := s.can()
	if why == ReasonNotConfigured || why == ReasonDev {
		st := s.statusLocked(ctx)
		s.mu.Unlock()
		return st, nil
	}
	if s.st.Phase == PhaseReady { // installed already: nothing newer to do until the restart
		st := s.statusLocked(ctx)
		s.mu.Unlock()
		return st, nil
	}
	s.busy = true
	s.st.Phase, s.st.Error = PhaseChecking, ""
	self, src, current, kv := s.self, s.src, s.current, s.kv
	s.mu.Unlock()
	s.changed()

	var f *Found
	var err error
	if can {
		f, err = self.Check(ctx)
	} else {
		f, err = readManifest(ctx, src, current)
	}

	s.mu.Lock()
	s.busy = false
	s.st.Phase = PhaseIdle
	if err != nil {
		s.st.Error = fmt.Sprintf(i18n.Tr("检查更新失败：%v"), err)
	} else {
		s.found = f
		s.st.Latest, s.st.Notes, s.st.Date = "", "", time.Time{}
		if f != nil {
			s.st.Latest, s.st.Notes, s.st.Date = f.Version, f.Notes, f.Date
		}
		if kv != nil {
			kv.SetSetting(ctx, KeyLastCheck, strconv.FormatInt(s.now().Unix(), 10))
		}
	}
	st := s.statusLocked(ctx)
	s.mu.Unlock()
	s.changed()
	if err != nil {
		return st, errors.New(st.Error)
	}
	return st, nil
}

// readManifest reads the manifest of a build that cannot update itself, for its version and notes.
func readManifest(ctx context.Context, src Source, current string) (*Found, error) {
	rc, err := src.Manifest(ctx, false)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	var m struct {
		Version string `json:"version"`
		Notes   string `json:"notes"`
		Date    string `json:"date"`
	}
	if err := json.NewDecoder(io.LimitReader(rc, 1<<20)).Decode(&m); err != nil {
		return nil, fmt.Errorf("damaged manifest: %w", err)
	}
	if m.Version == "" {
		return nil, errors.New("incomplete manifest")
	}
	if Compare(m.Version, current) <= 0 {
		return nil, nil
	}
	f := &Found{Version: m.Version, Notes: m.Notes}
	f.Date, _ = time.Parse(time.RFC3339, m.Date)
	return f, nil
}

// Install installs the version the last check found. version, when not empty, must be that version (the user
// approved that one). It does not restart: see Relaunch.
func (s *Service) Install(ctx context.Context, version string) (Status, error) {
	s.mu.Lock()
	f := s.found
	can, _ := s.can()
	switch {
	case s.busy:
		st := s.statusLocked(ctx)
		s.mu.Unlock()
		return st, errBusy()
	case !can:
		st := s.statusLocked(ctx)
		s.mu.Unlock()
		msg := st.ReasonText()
		if st.Download != "" {
			msg += " " + st.Download
		}
		return st, errors.New(strings.TrimSpace(msg))
	case s.st.Phase == PhaseReady && (version == "" || version == s.st.Ready):
		st := s.statusLocked(ctx)
		s.mu.Unlock()
		return st, nil
	case f == nil || f.Install == nil:
		st := s.statusLocked(ctx)
		s.mu.Unlock()
		return st, errors.New(i18n.Tr("没有可安装的新版本：请先检查更新"))
	case version != "" && version != f.Version:
		st := s.statusLocked(ctx)
		s.mu.Unlock()
		return st, fmt.Errorf(i18n.Tr("可安装的版本是 %s，不是 %s：请先检查更新"), f.Version, version)
	}
	s.busy = true
	s.st.Phase, s.st.Error, s.st.Done, s.st.Total = PhaseDownloading, "", 0, 0
	s.mu.Unlock()
	s.changed()

	last := time.Time{}
	err := f.Install(ctx, func(done, total int64) {
		s.mu.Lock()
		s.st.Done, s.st.Total = done, total
		now := s.now()
		tick := now.Sub(last) >= 100*time.Millisecond || done == total
		if tick {
			last = now
		}
		s.mu.Unlock()
		if tick {
			s.changed()
		}
	})

	s.mu.Lock()
	s.busy = false
	if err != nil {
		s.st.Phase, s.st.Error = PhaseFailed, fmt.Sprintf(i18n.Tr("安装更新失败：%v"), err)
	} else {
		s.st.Phase, s.st.Ready = PhaseReady, f.Version
	}
	st := s.statusLocked(ctx)
	s.mu.Unlock()
	s.changed()
	if err != nil {
		return st, errors.New(st.Error)
	}
	return st, nil
}

// Skip makes background checks stop offering version (a user's check still shows it).
func (s *Service) Skip(ctx context.Context, version string) error {
	s.mu.Lock()
	kv := s.kv
	s.mu.Unlock()
	if kv == nil {
		return nil
	}
	err := kv.SetSetting(ctx, KeySkipped, version)
	s.changed()
	return err
}

// Relaunch restarts the app into the installed version.
func (s *Service) Relaunch() {
	s.mu.Lock()
	r := s.relaunch
	s.mu.Unlock()
	if r != nil {
		r()
	}
}

// Prompt is what the background loop asks the interface to show: a newer version (Ready set when it was installed
// in the background already).
type Prompt func(st Status)

// firstWait is how long after launch the first background check waits; checkEvery how often it checks.
var (
	firstWait  = 10 * time.Second
	checkEvery = 24 * time.Hour
	retryAfter = time.Hour
)

// Start runs the background checks until ctx ends: soon after launch, then once a day, while update.auto_check is
// on. A version found that is not skipped is installed when update.auto_install is on and the build can (it runs at
// the next launch), and is shown with prompt either way. Builds without a channel and development builds never check.
func (s *Service) Start(ctx context.Context, prompt Prompt) {
	s.mu.Lock()
	if s.started {
		s.mu.Unlock()
		return
	}
	s.started = true
	s.wake = make(chan struct{}, 1)
	wake := s.wake
	s.mu.Unlock()
	go func() {
		wait := firstWait
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			case <-wake:
			}
			wait = s.background(ctx, prompt)
		}
	}()
}

// Wake makes the background loop look again now (after update.auto_check was turned on).
func (s *Service) Wake() {
	s.mu.Lock()
	w := s.wake
	s.mu.Unlock()
	if w != nil {
		select {
		case w <- struct{}{}:
		default:
		}
	}
}

// background is one turn of the loop; it returns how long to wait for the next.
func (s *Service) background(ctx context.Context, prompt Prompt) time.Duration {
	if !s.Configured() || !s.AutoCheck(ctx) {
		return time.Hour
	}
	st := s.Status()
	if !st.CheckedAt.IsZero() && s.now().Sub(st.CheckedAt) < checkEvery && st.Phase != PhaseFailed && s.launchChecked() {
		return checkEvery - s.now().Sub(st.CheckedAt)
	}
	s.markLaunchChecked()
	st, err := s.Check(ctx)
	if err != nil {
		return retryAfter
	}
	if !st.Available() || st.Latest == st.Skipped {
		return checkEvery
	}
	if st.CanSelfUpdate && s.AutoInstall(ctx) {
		if st2, err := s.Install(ctx, st.Latest); err == nil {
			st = st2
		}
	}
	if prompt != nil {
		prompt(st)
	}
	return checkEvery
}

// launchChecked says the loop checked since launch; the first turn always checks, however recent the last check of
// an earlier run, so a version that came out since then shows when the app opens.
func (s *Service) launchChecked() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ranOnce
}

func (s *Service) markLaunchChecked() {
	s.mu.Lock()
	s.ranOnce = true
	s.mu.Unlock()
}
