// ServerMaster, mygo edition: desktop multi-server monitoring and management.
package main

import (
	"context"
	_ "embed"
	"errors"
	"flag"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"syscall"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/appdir"
	"github.com/vpsmaster/app-mygo/internal/billing"
	"github.com/vpsmaster/app-mygo/internal/brand"
	"github.com/vpsmaster/app-mygo/internal/cli"
	"github.com/vpsmaster/app-mygo/internal/core"
	"github.com/vpsmaster/app-mygo/internal/gui"
	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/netproxy"
	"github.com/vpsmaster/app-mygo/internal/store"
	"github.com/vpsmaster/app-mygo/internal/updates"
)

// mygoJSON is the build configuration: the updater reads its update channel (updates.url) and the app's slug from
// it, so the channel is named in one place. A release build may have updates injected by scripts/release.sh.
//
//go:embed mygo.json
var mygoJSON []byte

func main() {
	// Data of the former name (VPSMaster) moves to the new directories before anything opens them.
	appdir.Migrate(log.Printf)
	dbPath := flag.String("db", "", "SQLite database (default: the user data directory)")
	seed := flag.String("seed-dev", "", "add the local dev fleet using this private key (dev/keys/id_ed25519)")
	interval := flag.Duration("interval", 30*time.Second, "poll interval for servers not in focus")
	focus := flag.Duration("focus", 5*time.Second, "poll interval for the server whose detail is open")
	cpuProfile := flag.String("cpuprofile", "", "write a CPU profile to this file (diagnostics)")
	check := flag.Bool("check-desktop", false, "check keychain, notifications and tray on this desktop, then exit")
	langTemplate := flag.String("i18n-template", "", "print an empty language file for the language `code` (e.g. ja) to translate, then exit")
	langName := flag.String("i18n-name", "", "the language's own name for -i18n-template, e.g. 日本語")
	// `servermaster mcp|actions|call|tokens …`: the command line besides the window (see internal/cli).
	if len(os.Args) > 1 && cli.IsCommand(os.Args[1]) {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		code := cli.Run(ctx, os.Args[1:], cli.DefaultEnv())
		stop()
		os.Exit(code)
	}
	flag.Parse()

	if *langTemplate != "" {
		name := *langName
		if name == "" {
			name = *langTemplate
		}
		b, err := i18n.Template(*langTemplate, name)
		if err != nil {
			log.Fatal(err)
		}
		os.Stdout.Write(append(b, '\n'))
		return
	}
	// Language files of the user: they add languages to the ones built in, or override single strings.
	for _, err := range func() []error { _, errs := i18n.LoadDir(i18n.UserDir()); return errs }() {
		log.Printf("language file: %v", err)
	}

	if *check {
		checkDesktop()
		return
	}

	if *cpuProfile != "" {
		f, err := os.Create(*cpuProfile)
		if err != nil {
			log.Fatal(err)
		}
		if err := pprof.StartCPUProfile(f); err != nil {
			log.Fatal(err)
		}
		mygo.App.OnWillQuit(func(*mygo.QuitEvent) { pprof.StopCPUProfile(); f.Close() })
	}

	if !mygo.App.RequestSingleInstanceLock() {
		return
	}

	path := *dbPath
	if path == "" {
		path = store.DefaultPath()
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		log.Fatal(err)
	}
	st, err := store.Open(path)
	if err != nil {
		log.Fatalf("open %s: %v", path, err)
	}
	defer st.Close()
	if *seed != "" {
		if err := seedDev(st, *seed); err != nil {
			log.Fatalf("seed dev fleet: %v", err)
		}
	}

	setupUpdates(st)

	keychains := newKeychain()
	app := gui.New(nil)
	app.EnablePlugins() // the plugin manager is built with the action registry
	c := core.New(core.Options{Store: st, Secrets: keychains, Background: *interval, Focus: *focus, OnUpdate: app.Push})
	app.Core = c
	c.Billing.FxSources = billing.DefaultFxSources // the real rate services; a Core without them never fetches rates
	app.Secrets = keychains
	defer c.Close()
	defer app.EndKeptTerminals(3 * time.Second) // before c.Close: the tmux sessions of tabs still open (设置 › 终端)
	defer app.StopControl()                     // removes the control socket

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	mygo.App.WhenReady(func() {
		if err := app.Load(ctx); err != nil {
			log.Printf("load servers: %v", err)
		}
		// Renewal reminders, traffic thresholds and the hourly vnstat read; also checks once now.
		// c.Close (deferred above) stops it. Notifications click through to the renewal page or the detail.
		c.OnBillingChanged = app.BillingChanged // fresh exchange rates: re-read the totals
		c.StartScheduler(app.Notify)
		app.Win = mygo.NewWindow(mygo.WindowOptions{
			Title: "ServerMaster", Width: 1100, Height: 720, MinWidth: gui.MinWindowWidth, MinHeight: 480,
			TitleBarStyle: mygo.TitleBarHidden, HideWindowButtons: true, StateKey: "main",
			Content: ui.View(app.View),
		})
		gui.SetWindowIcon(app.Win) // the taskbar button and the title of a window with no .desktop file behind it
		mygo.App.OnSecondInstance(func([]string, string) { app.Win.Restore(); app.Win.Show(); app.Win.Focus() })
		go app.Pump(ctx, 250*time.Millisecond)
		app.StartUpdates(ctx) // background checks for a new version (internal/updates)
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, syscall.SIGTERM, os.Interrupt)
		go func() { <-sig; mygo.App.Quit() }()
		setupTray(app)
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}

// setupUpdates configures the updater: the channel of mygo.json, reached through the app's proxy setting (also for
// mygo.Updater, which otherwise follows only the system proxy), and the settings table for the user's choices.
func setupUpdates(st *store.Store) {
	exe, _ := os.Executable()
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	updates.Default.Configure(updates.Options{
		Build:    updates.ParseBuild(mygoJSON),
		Current:  mygo.App.Version(),
		Self:     updates.MygoSelf{},
		Clients:  netproxy.Default,
		KV:       st,
		Dev:      mygo.IsDev,
		Exe:      func() string { return exe },
		Relaunch: func() { mygo.App.Relaunch() },
	})
	if src := updates.Default.Source(); src.Base != "" {
		mygo.Updater.SetSource(src)
	}
}

func setupTray(app *gui.App) {
	_, err := mygo.NewTray(mygo.TrayOptions{ID: "main", Icon: trayIcon(), ToolTip: "ServerMaster",
		Menu: mygo.NewMenu([]*mygo.MenuItem{
			{Label: "显示 ServerMaster", Click: func(*mygo.MenuItem, *mygo.Window) { app.Win.Show(); app.Win.Focus() }},
			mygo.Separator(),
			{Role: mygo.RoleQuit, Label: "退出"},
		})})
	if err != nil {
		log.Printf("tray: %v", err)
	}
}

// keychainService is the keychain service name of ServerMaster. Before the rename the service was the app
// identifier (dev.vpsmaster.mygo, or dev.vpsmaster.mygo.dev under `mygo dev`); those are still read as a fallback.
const keychainService = "servermaster"

var legacyKeychainServices = []string{"dev.vpsmaster.mygo", "dev.vpsmaster.mygo.dev", "vpsmaster"}

// keychain stores credentials in the OS keychain (Secret Service, Keychain, Credential Manager) under the
// service keychainService and falls back to the old service names when a key is not found.
type keychain struct{ svc mygo.SecretsModule }

func (k keychain) Get(key string) ([]byte, error) {
	b, err := k.svc.Get(key)
	if errors.Is(err, mygo.ErrSecretNotFound) {
		return nil, core.ErrNoSecret
	}
	return b, err
}
func (k keychain) Set(key string, v []byte) error { return k.svc.Set(key, v) }
func (k keychain) Delete(key string) error        { return k.svc.Delete(key) }

// newKeychain is the keychain used by the app: the new service with the old ones as read fallbacks.
func newKeychain() core.Secrets {
	// The Windows Credential Manager takes 2560 bytes per entry; a larger private key is stored in parts.
	var primary core.Secrets = keychain{mygo.Secrets.Service(keychainService)}
	if runtime.GOOS == "windows" {
		primary = core.ChunkedSecrets{Inner: primary, Max: 2048}
	}
	f := core.FallbackSecrets{Primary: primary}
	for _, s := range legacyKeychainServices {
		f.Legacy = append(f.Legacy, keychain{mygo.Secrets.Service(s)})
	}
	return f
}

// seedDev adds the docker dev fleet (dev/fleet) with key authentication.
func seedDev(st *store.Store, keyPath string) error {
	abs, err := filepath.Abs(keyPath)
	if err != nil {
		return err
	}
	if _, err := os.Stat(abs); err != nil {
		return err
	}
	ctx := context.Background()
	fleet := []struct {
		id, alias, city string
		port            int
	}{
		{"dev-debian", "debian-12", "本机 Docker", 2201},
		{"dev-ubuntu", "ubuntu-2404", "本机 Docker", 2202},
		{"dev-rocky", "rocky-9", "本机 Docker", 2203},
		{"dev-alpine", "alpine-320", "本机 Docker", 2204},
	}
	for i, f := range fleet {
		sv := store.Server{ID: f.id, Alias: f.alias, Group: "开发测试", Host: "127.0.0.1", Port: f.port, Username: "root",
			AuthType: "key", KeyPath: abs, Country: "LO", City: f.city, Provider: "dev fleet", Sort: i}
		if old, err := st.Server(ctx, f.id); err == nil {
			sv.HostKeyFP = old.HostKeyFP
		}
		if err := st.SaveServer(ctx, sv); err != nil {
			return err
		}
	}
	return nil
}

func trayIcon() []byte { return brand.Icon(64, true) }

// checkDesktop exercises the desktop integrations M0 has to prove (task 0.5) and prints the results.
func checkDesktop() {
	mygo.App.WhenReady(func() {
		go func() {
			defer mygo.App.Quit()
			report := func(name string, err error) {
				if err != nil {
					log.Printf("FAIL %-13s %v", name, err)
				} else {
					log.Printf("ok   %s", name)
				}
			}
			const k = "servermaster:self-check"
			err := mygo.Secrets.Service(keychainService).Set(k, []byte("s3cret-✓"))
			if err == nil {
				var b []byte
				if b, err = mygo.Secrets.Service(keychainService).Get(k); err == nil && string(b) != "s3cret-✓" {
					err = errors.New("read back a different value")
				}
				if err == nil {
					err = mygo.Secrets.Service(keychainService).Delete(k)
				}
				if err == nil {
					if _, gerr := mygo.Secrets.Service(keychainService).Get(k); !errors.Is(gerr, mygo.ErrSecretNotFound) {
						err = errors.New("value still present after Delete")
					}
				}
			}
			report("keychain", err)
			if !mygo.NotificationsSupported() {
				report("notification", errors.New("not supported"))
			} else {
				report("notification", mygo.NewNotification(mygo.NotificationOptions{ID: "self-check", Title: "ServerMaster 自检", Body: "通知可用"}).Show())
			}
			_, err = mygo.NewTray(mygo.TrayOptions{ID: "check", Icon: trayIcon(), ToolTip: "ServerMaster"})
			report("tray", err)
			time.Sleep(time.Second)
		}()
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
