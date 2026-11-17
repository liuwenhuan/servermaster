package transfer

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/remote"
	"github.com/vpsmaster/app-mygo/internal/sshx"
)

// End-to-end tests against the dev fleet (dev/fleet/up.sh: ubuntu on 2202, alpine on 2204 ...). They are skipped when
// the fleet is not running. Everything is created under /tmp/ftr-<test> on the server and removed afterwards.

type ftrKeys struct {
	mu  sync.Mutex
	fps map[string]string
}

func (k *ftrKeys) Known(id string) string { k.mu.Lock(); defer k.mu.Unlock(); return k.fps[id] }
func (k *ftrKeys) Trust(id, _, fp string) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.fps[id] = fp
	return true
}

var ftrFleetHosts = []struct{ name, port string }{{"ubuntu", "2202"}, {"alpine", "2204"}}

func ftrDial(t *testing.T, name, port string) (Remote, func()) {
	t.Helper()
	return ftrDialUser(t, name, port, "root")
}

func ftrDialUser(t *testing.T, name, port, user string) (Remote, func()) {
	t.Helper()
	key, err := os.ReadFile(filepath.Join("..", "..", "..", "dev", "keys", "id_ed25519"))
	if err != nil {
		t.Skip("dev fleet key not found; run dev/fleet/up.sh")
	}
	p := 0
	fmt.Sscan(port, &p)
	pool := sshx.NewPool(&ftrKeys{fps: map[string]string{}})
	tg := sshx.Target{ID: name, Host: "127.0.0.1", Port: p, User: user, Auth: sshx.AuthKey, Key: key}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if _, err := pool.Exec(ctx, tg, "true", nil, nil); err != nil {
		pool.Close()
		t.Skipf("fleet %s not reachable: %v", name, err)
	}
	return NewSSH(pool, tg), pool.Close
}

// ftrWorkdir makes /tmp/ftr-<random> on the server and removes it when the test ends.
func ftrWorkdir(t *testing.T, rem Remote) string {
	t.Helper()
	b := make([]byte, 4)
	rand.Read(b)
	dir := fmt.Sprintf("/tmp/ftr-%x", b)
	if r, err := rem.Exec(context.Background(), "mkdir -p "+dir, nil, false); err != nil || r.ExitCode != 0 {
		t.Fatalf("mkdir: %v %v", err, r)
	}
	t.Cleanup(func() { rem.Exec(context.Background(), "rm -rf "+dir, nil, false) })
	return dir
}

func ftrSh(t *testing.T, rem Remote, cmd string) string {
	t.Helper()
	r, err := rem.Exec(context.Background(), cmd, nil, false)
	if err != nil {
		t.Fatalf("%s: %v", cmd, err)
	}
	return strings.TrimSpace(string(r.Stdout))
}

// ftrNoSFTP is a server whose sftp subsystem is disabled.
type ftrNoSFTP struct{ Remote }

func (ftrNoSFTP) OpenSFTP(context.Context) (SFTP, error) { return nil, ErrNoSFTP }

func forFleet(t *testing.T, fn func(t *testing.T, rem Remote, dir string)) {
	for _, h := range ftrFleetHosts {
		t.Run(h.name, func(t *testing.T) {
			rem, closeFn := ftrDial(t, h.name, h.port)
			defer closeFn()
			fn(t, rem, ftrWorkdir(t, rem))
		})
	}
}

func TestFtrFleetUploadVerifyBackupMode(t *testing.T) {
	forFleet(t, func(t *testing.T, rem Remote, dir string) {
		ctx := context.Background()
		dst := dir + "/it's a file.txt" // quoting
		res, err := Put(ctx, rem, BytesSource("f", []byte("one")), dst, PutOptions{Mode: 0o640})
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("method=%s", res.Method)
		if got := ftrSh(t, rem, "cat '"+strings.ReplaceAll(dst, "'", `'\''`)+"'"); got != "one" {
			t.Errorf("content %q", got)
		}
		q := remote.Quote(dst)
		if got := ftrSh(t, rem, "stat -c %a "+q); got != "640" {
			t.Errorf("mode %s", got)
		}
		if _, err := Put(ctx, rem, BytesSource("f", []byte("two")), dst, PutOptions{}); !errors.Is(err, ErrExists) {
			t.Errorf("want ErrExists, got %v", err)
		}
		res, err = Put(ctx, rem, BytesSource("f", []byte("two")), dst, PutOptions{Overwrite: true})
		if err != nil {
			t.Fatal(err)
		}
		if res.BackupPath == "" || !strings.Contains(res.BackupPath, ".vpsm-bak-") {
			t.Fatalf("no backup: %+v", res)
		}
		if ftrSh(t, rem, "cat "+remote.Quote(res.BackupPath)) != "one" || ftrSh(t, rem, "cat "+q) != "two" {
			t.Error("backup or new content wrong")
		}
		if got := ftrSh(t, rem, "stat -c %a "+q); got != "640" {
			t.Errorf("replaced file should keep mode 640, got %s", got)
		}
		if got := ftrSh(t, rem, "ls -A "+dir+" | grep -c vpsm-part"); got != "0" {
			t.Errorf("temporary files left: %s", got)
		}
		// as root (the fleet logs in as root, so this takes the id -u = 0 branch of the sudo channel)
		if _, err := Put(ctx, rem, BytesSource("f", []byte("rooted")), dir+"/r.txt", PutOptions{Root: true}); err != nil {
			t.Fatalf("root put: %v", err)
		}
	})
}

func TestFtrFleetSFTPAndFallback(t *testing.T) {
	forFleet(t, func(t *testing.T, rem Remote, dir string) {
		ctx := context.Background()
		data := make([]byte, 300_000)
		rand.Read(data)
		a, err := Put(ctx, rem, BytesSource("f", data), dir+"/a.bin", PutOptions{})
		if err != nil {
			t.Fatal(err)
		}
		b, err := Put(ctx, rem, BytesSource("f", data), dir+"/b.bin", PutOptions{Uploader: NewUploader(ftrNoSFTP{rem}, false)})
		if err != nil {
			t.Fatal(err)
		}
		if b.Method != "stream" {
			t.Errorf("fallback method %q", b.Method)
		}
		if a.SHA256 != b.SHA256 {
			t.Error("same content, different hash")
		}
		t.Logf("default method on this server: %s", a.Method)
		if got := ftrSh(t, rem, "cmp "+dir+"/a.bin "+dir+"/b.bin && echo same"); got != "same" {
			t.Errorf("uploads differ: %s", got)
		}
	})
}

func TestFtrFleetLargeProgressAndCancel(t *testing.T) {
	forFleet(t, func(t *testing.T, rem Remote, dir string) {
		size := 24 << 20
		data := make([]byte, size)
		rand.Read(data)
		var last Progress
		var calls int
		start := time.Now()
		res, err := Put(context.Background(), rem, BytesSource("big", data), dir+"/big.bin", PutOptions{Progress: func(p Progress) { last = p; calls++ }})
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("%d MiB via %s in %v, %d progress calls, %.1f MB/s", size>>20, res.Method, time.Since(start).Round(time.Millisecond), calls, last.BytesPerSec/1e6)
		if last.Sent != int64(size) || last.Total != int64(size) || calls < 2 || last.BytesPerSec <= 0 {
			t.Errorf("progress %+v after %d calls", last, calls)
		}
		if got := ftrSh(t, rem, "wc -c < "+dir+"/big.bin"); got != fmt.Sprint(size) {
			t.Errorf("size on server %s", got)
		}

		// cancel in the middle, for both transports
		for _, up := range []Uploader{nil, NewUploader(ftrNoSFTP{rem}, false)} {
			ctx, cancel := context.WithCancel(context.Background())
			var once sync.Once
			_, err = Put(ctx, rem, BytesSource("big", data), dir+"/cancelled.bin", PutOptions{Uploader: up, Progress: func(p Progress) {
				if p.Sent > 2<<20 {
					once.Do(cancel)
				}
			}})
			cancel()
			if !errors.Is(err, context.Canceled) {
				t.Errorf("want Canceled, got %v", err)
			}
			if got := ftrSh(t, rem, "ls -A "+dir+" | grep -c cancelled || true"); got != "0" {
				t.Errorf("cancelled upload left files: %s", ftrSh(t, rem, "ls -A "+dir))
			}
		}
	})
}

func TestFtrFleetPutDir(t *testing.T) {
	forFleet(t, func(t *testing.T, rem Remote, dir string) {
		root := ftrTree(t)
		os.Chmod(filepath.Join(root, "css", "a.css"), 0o600)
		plan, err := PutDir(context.Background(), rem, root, dir+"/site", DirOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if got := ftrSh(t, rem, "cd "+dir+"/site && find . -type f | sort | tr '\\n' ' '"); got != "./css/a.css ./index.html ./run.sh" {
			t.Errorf("files on server: %q (plan %+v)", got, plan)
		}
		if got := ftrSh(t, rem, "stat -c '%a %U' "+dir+"/site/run.sh "+dir+"/site/css/a.css | tr '\\n' ' '"); got != "755 root 600 root" {
			t.Errorf("modes/owners: %q", got)
		}
		if _, err := PutDir(context.Background(), rem, root, dir+"/site", DirOptions{}); !errors.Is(err, ErrExists) {
			t.Errorf("want ErrExists, got %v", err)
		}
		if _, err := PutDir(context.Background(), rem, root, dir+"/site", DirOptions{Overwrite: true, Root: true}); err != nil {
			t.Errorf("overwrite as root: %v", err)
		}
	})
}

func TestFtrFleetPipeAndRun(t *testing.T) {
	forFleet(t, func(t *testing.T, rem Remote, dir string) {
		ctx := context.Background()
		res, err := Pipe(ctx, rem, BytesSource("x.sql.gz", gzipBytes(t, "select 1;\nselect 2;\n")), "zcat | wc -l", PipeOptions{})
		if err != nil || strings.TrimSpace(string(res.Stdout)) != "2" || res.ExitCode != 0 {
			t.Errorf("pipe %v %+v %s", err, res, res.Stderr)
		}
		if got := ftrSh(t, rem, "ls -A "+dir+" | wc -l"); got != "0" {
			t.Errorf("Pipe must not write to the server's disk")
		}
		before := ftrSh(t, rem, "ls -d /tmp/vpsm-run.* 2>/dev/null | wc -l")
		run, err := Run(ctx, rem, BytesSource("hello.sh", []byte("echo hi $1; id -un; stat -c %a \"$0\"; exit 7\n")), RunOptions{Interpreter: "sh", Allowed: []string{"sh"}, Args: []string{"there"}})
		if err != nil {
			t.Fatal(err)
		}
		if run.ExitCode != 7 || string(run.Stdout) != "hi there\nroot\n700\n" {
			t.Errorf("%+v", run)
		}
		if after := ftrSh(t, rem, "ls -d /tmp/vpsm-run.* 2>/dev/null | wc -l"); after != before {
			t.Errorf("run dir not cleaned: %s -> %s", before, after)
		}
		// cancel a long-running script
		cctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		defer cancel()
		_, err = Run(cctx, rem, BytesSource("slow.sh", []byte("sleep 60\n")), RunOptions{Interpreter: "sh", Allowed: []string{"sh"}})
		if err == nil {
			t.Error("timeout not reported")
		}
		if after := ftrSh(t, rem, "ls -d /tmp/vpsm-run.* 2>/dev/null | wc -l"); after != before {
			t.Errorf("run dir not cleaned after cancel: %s -> %s", before, after)
		}
		if _, err := Run(ctx, rem, BytesSource("a.pl", []byte("1")), RunOptions{Interpreter: "perl", Allowed: []string{"sh"}}); !errors.Is(err, ErrInterpreterNotAllowed) {
			t.Errorf("%v", err)
		}
	})
}

func gzipBytes(t *testing.T, s string) []byte {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	io.WriteString(zw, s)
	zw.Close()
	return buf.Bytes()
}

func TestFtrFleetDeployAndRollback(t *testing.T) {
	forFleet(t, func(t *testing.T, rem Remote, dir string) {
		ctx := context.Background()
		log := dir + "/reload.log"
		ftrRegister(t, log)
		dst := dir + "/app.conf"
		ftrSh(t, rem, "echo v1 > "+dst+"; chmod 640 "+dst)

		res, err := Deploy(ctx, rem, BytesSource("c", []byte("v2\n")), dst, DeployOptions{Type: "ftr-in"})
		if err != nil || res.Status != "ok" {
			t.Fatalf("%v %+v", err, res)
		}
		if ftrSh(t, rem, "cat "+dst) != "v2" || ftrSh(t, rem, "cat "+res.BackupPath) != "v1" || ftrSh(t, rem, "cat "+log) != "reloaded" {
			t.Error("success path")
		}
		// validation failure on the installed file: rolled back
		res, err = Deploy(ctx, rem, BytesSource("c", []byte("v3 BAD\n")), dst, DeployOptions{Type: "ftr-in"})
		if err != nil || res.Status != "validate_failed" || !res.RolledBack {
			t.Fatalf("%v %+v", err, res)
		}
		if got := ftrSh(t, rem, "(cat "+dst+"; stat -c %a "+dst+") | tr '\\n' ' '"); got != "v2 640" {
			t.Errorf("after rollback: %q", got)
		}
		// reload failure: rolled back and reloaded again
		res, err = Deploy(ctx, rem, BytesSource("c", []byte("v4 RELOADFAIL\n")), dst, DeployOptions{Type: "ftr-pre"})
		if err != nil || res.Status != "reload_failed" || !res.RolledBack {
			t.Fatalf("%v %+v", err, res)
		}
		if ftrSh(t, rem, "cat "+dst) != "v2" || ftrSh(t, rem, "grep -c reloaded "+log) != "2" {
			t.Errorf("after failed reload: %q, log %q", ftrSh(t, rem, "cat "+dst), ftrSh(t, rem, "cat "+log))
		}
		if got := ftrSh(t, rem, "ls -A "+dir+" | grep -c vpsm-part"); got != "0" {
			t.Errorf("temporary files left: %s", got)
		}
		// unknown type: installed, but said so
		res, err = Deploy(ctx, rem, BytesSource("c", []byte("v5\n")), dst, DeployOptions{})
		if err != nil || res.Status != "unvalidated" || res.Validated {
			t.Fatalf("%v %+v", err, res)
		}
	})
}

// The sshd type uses the real sshd -t on the ubuntu container; the reload is a harmless HUP.
func TestFtrFleetDeploySSHD(t *testing.T) {
	rem, closeFn := ftrDial(t, "ubuntu", "2202")
	defer closeFn()
	dir := ftrWorkdir(t, rem)
	ctx := context.Background()
	dst := dir + "/sshd_config"
	good := ftrSh(t, rem, "cat /etc/ssh/sshd_config")
	ftrSh(t, rem, "cp /etc/ssh/sshd_config "+dst)
	// keep the real daemon out of it: no reload for this test, only the validator
	RegisterConfigType(ConfigType{Name: "sshd-check", Validate: "sshd -t -f {file}"})
	res, err := Deploy(ctx, rem, BytesSource("c", []byte(good+"\n# edited\n")), dst, DeployOptions{Type: "sshd-check"})
	if err != nil || res.Status != "ok" {
		t.Fatalf("%v %+v", err, res)
	}
	res, err = Deploy(ctx, rem, BytesSource("c", []byte(good+"\nNoSuchDirective yes\n")), dst, DeployOptions{Type: "sshd-check"})
	if err != nil || res.Status != "validate_failed" || res.Replaced || !strings.Contains(res.ValidateOutput, "NoSuchDirective") {
		t.Fatalf("%v %+v", err, res)
	}
	if !strings.HasSuffix(ftrSh(t, rem, "cat "+dst), "# edited") {
		t.Error("the valid config must still be in place")
	}
}

func TestFtrFleetDownload(t *testing.T) {
	forFleet(t, func(t *testing.T, rem Remote, dir string) {
		data := make([]byte, 3<<20)
		rand.Read(data)
		if _, err := Put(context.Background(), rem, BytesSource("f", data), dir+"/d.bin", PutOptions{}); err != nil {
			t.Fatal(err)
		}
		local := filepath.Join(t.TempDir(), "d.bin")
		res, err := Download(context.Background(), rem, dir+"/d.bin", local, DownloadOptions{MaxBytes: 10 << 20})
		if err != nil {
			t.Fatal(err)
		}
		got, _ := os.ReadFile(local)
		if !bytes.Equal(got, data) || res.Bytes != int64(len(data)) {
			t.Error("downloaded content differs")
		}
		if _, err := Download(context.Background(), rem, dir+"/d.bin", local+"2", DownloadOptions{MaxBytes: 1 << 20}); !errors.Is(err, ErrTooLarge) {
			t.Errorf("want ErrTooLarge, got %v", err)
		}
	})
}

// Needs a login user with passwordless sudo on the ubuntu container; set up once with:
//
//	docker exec vpsm-fleet-ubuntu-1 sh -c 'apt-get install -y sudo; useradd -m ftruser; mkdir -p /home/ftruser/.ssh;
//	  cp /root/.ssh/authorized_keys /home/ftruser/.ssh/; chown -R ftruser: /home/ftruser/.ssh;
//	  echo "ftruser ALL=(ALL) NOPASSWD:ALL" > /etc/sudoers.d/ftruser'
func TestFtrFleetSudoDirectory(t *testing.T) {
	rem, closeFn := ftrDialUser(t, "ubuntu-ftruser", "2202", "ftruser")
	defer closeFn()
	ctx := context.Background()
	if r, _ := rem.Exec(ctx, "id -un", nil, false); strings.TrimSpace(string(r.Stdout)) != "ftruser" {
		t.Skip("login user ftruser is not set up on the ubuntu container (see the comment above this test)")
	}
	if r, _ := rem.Exec(ctx, "sudo -n true", nil, false); r.ExitCode != 0 {
		t.Skip("ftruser has no passwordless sudo")
	}
	rootDir := "/srv/ftr-sudo-test"
	rem.Exec(ctx, "mkdir -p "+rootDir+" && chmod 755 "+rootDir, nil, true)
	defer rem.Exec(ctx, "rm -rf "+rootDir, nil, true)

	if _, err := Put(ctx, rem, BytesSource("f", []byte("x")), rootDir+"/a.conf", PutOptions{}); err == nil {
		t.Fatal("a plain upload into a root-owned directory should fail")
	}
	res, err := Put(ctx, rem, BytesSource("f", []byte("x")), rootDir+"/a.conf", PutOptions{Root: true, Mode: 0o644})
	if err != nil {
		t.Fatal(err)
	}
	if res.Method != "stream" {
		t.Errorf("a root upload must use the stream path, got %s", res.Method)
	}
	if got := ftrSh(t, rem, "stat -c '%U %a' "+rootDir+"/a.conf"); got != "root 644" {
		t.Errorf("owner/mode %q", got)
	}
	// replacing a root-owned file keeps its owner and mode and makes a backup
	ftrSh(t, rem, "sudo chmod 600 "+rootDir+"/a.conf")
	res, err = Put(ctx, rem, BytesSource("f", []byte("y")), rootDir+"/a.conf", PutOptions{Root: true, Overwrite: true})
	if err != nil || res.BackupPath == "" {
		t.Fatalf("%v %+v", err, res)
	}
	if got := ftrSh(t, rem, "stat -c '%U %a' "+rootDir+"/a.conf"); got != "root 600" {
		t.Errorf("owner/mode after overwrite: %q", got)
	}
	// directory upload and deploy as root
	if _, err := PutDir(ctx, rem, ftrTree(t), rootDir+"/site", DirOptions{Root: true}); err != nil {
		t.Fatalf("dir as root: %v", err)
	}
	if got := ftrSh(t, rem, "stat -c %U "+rootDir+"/site/index.html"); got != "root" {
		t.Errorf("extracted files should belong to root, got %s", got)
	}
	ftrRegister(t, rootDir+"/reload.log")
	dres, err := Deploy(ctx, rem, BytesSource("c", []byte("BAD\n")), rootDir+"/a.conf", DeployOptions{Type: "ftr-in", Root: true})
	if err != nil || dres.Status != "validate_failed" || !dres.RolledBack {
		t.Fatalf("%v %+v", err, dres)
	}
	if got := ftrSh(t, rem, "sudo cat "+rootDir+"/a.conf"); got != "y" {
		t.Errorf("rolled-back content %q", got)
	}
	// download of a file the login user cannot read goes through sudo
	out := filepath.Join(t.TempDir(), "got")
	ftrSh(t, rem, "sudo chmod 600 "+rootDir+"/a.conf")
	if _, err := Download(ctx, rem, rootDir+"/a.conf", out, DownloadOptions{Root: true}); err != nil {
		t.Fatalf("download as root: %v", err)
	}
	if b, _ := os.ReadFile(out); string(b) != "y\n" && string(b) != "y" {
		t.Errorf("downloaded %q", b)
	}
	// Run as root
	rr, err := Run(ctx, rem, BytesSource("w.sh", []byte("id -un\n")), RunOptions{Interpreter: "sh", Allowed: []string{"sh"}, Root: true})
	if err != nil || strings.TrimSpace(string(rr.Stdout)) != "root" {
		t.Errorf("run as root: %v %+v", err, rr)
	}
}
