package actions

// Stress of the no-SFTP upload path (stdin streaming) and directory upload on the real Linux host, over one pooled
// connection used for many sessions. Needs LIN_HOST and LIN_KEY (path of a private key); see linlive_test.go.

import (
	"context"
	"crypto/rand"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/core"
	"github.com/vpsmaster/app-mygo/internal/store"
	"github.com/vpsmaster/app-mygo/internal/transfer"
)

func linKeyEnv(t *testing.T) *Env {
	t.Helper()
	host, key := os.Getenv("LIN_HOST"), os.Getenv("LIN_KEY")
	if host == "" || key == "" {
		t.Skip("LIN_HOST/LIN_KEY not set")
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "k.db"))
	if err != nil {
		t.Fatal(err)
	}
	c := core.New(core.Options{Store: st, Secrets: &core.MemSecrets{}, Background: time.Hour})
	t.Cleanup(func() { c.Close(); st.Close() })
	sv := store.Server{ID: "lin", Alias: "lin", Host: host, Port: 22, Username: "root", AuthType: "key", KeyPath: key}
	res, err := c.Probe(context.Background(), sv, core.Credentials{})
	if err != nil {
		t.Fatal(err)
	}
	sv.HostKeyFP = res.Fingerprint
	if _, err := c.SaveServer(context.Background(), sv, core.Credentials{}); err != nil {
		t.Fatal(err)
	}
	c.Reload(context.Background())
	return &Env{Core: c, Host: &fakeHost{}}
}

func TestLinLiveStreamStress(t *testing.T) {
	env := linKeyEnv(t)
	rem := noSFTP{linRemote(t, env)}
	base := linOps + "/stream"
	linSh(t, env, "rm -rf "+base+"; mkdir -p "+base)
	t.Cleanup(func() { linSh(t, env, "rm -rf "+linOps) })
	dir := t.TempDir()
	// many ordinary sessions first
	for i := 0; i < 60; i++ {
		linSh(t, env, "true")
	}
	for _, n := range []int{100 << 10, 1 << 20, 10 << 20, 100 << 10, 1 << 20} {
		b := make([]byte, n)
		rand.Read(b)
		p := filepath.Join(dir, "r.bin")
		os.WriteFile(p, b, 0o644)
		src, _ := transfer.FileSource(p)
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		st := time.Now()
		res, err := transfer.Put(ctx, rem, src, base+"/r.bin", transfer.PutOptions{Overwrite: true})
		cancel()
		t.Logf("stream %d bytes: err=%v method=%s in %v", n, err, res.Method, time.Since(st))
		if err != nil || res.SHA256 != sha(b) {
			t.Errorf("stream %d: %v", n, err)
		}
	}
	sd := filepath.Join(dir, "tree")
	os.MkdirAll(filepath.Join(sd, "a", "b"), 0o755)
	for i, n := range []int{100 << 10, 1 << 20, 3 << 20} {
		b := make([]byte, n)
		rand.Read(b)
		os.WriteFile(filepath.Join(sd, "a", "b", string(rune('x'+i))+".bin"), b, 0o644)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	st := time.Now()
	plan, err := transfer.PutDir(ctx, rem, sd, base+"/tree", transfer.DirOptions{})
	t.Logf("putdir: %+v err=%v in %v", plan, err, time.Since(st))
	if err != nil {
		t.Errorf("putdir: %v", err)
	}
	t.Logf("remote: %s", linSh(t, env, "cd "+base+" && find . -type f | sort | xargs sha256sum | cut -c1-12,65-; ls -A"))
}
