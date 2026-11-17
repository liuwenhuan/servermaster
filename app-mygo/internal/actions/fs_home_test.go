package actions

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/transfer"
)

// transfer.Remove and Rename refuse the login user's home folder and the folders above it on the server itself, also
// when the caller passes no home folder (the action layer checks it too, but only when it knows the home).
func TestTransferRefusesHomeOnTheServer(t *testing.T) {
	env, _, srv := fssEnv(t)
	a := srv["a"]
	tg, err := env.Core.Resolve(context.Background(), "a")
	if err != nil {
		t.Fatal(err)
	}
	rem := transfer.NewSSH(env.Core.Pool, tg)
	fssWrite(t, filepath.Join(a.home, "keep.txt"), "k")
	fssWrite(t, filepath.Join(a.home, "sub", "x.txt"), "x")
	for _, p := range []string{a.home + "/", a.home + "/."} { // refused before anything is sent
		if transfer.Remove(context.Background(), rem, p, false) == nil || transfer.Rename(context.Background(), rem, p, a.home+"-moved", false) == nil {
			t.Errorf("%s accepted", p)
		}
	}
	for _, p := range []string{a.home, filepath.Dir(a.home)} {
		if err := transfer.Remove(context.Background(), rem, p, false); !errors.Is(err, transfer.ErrRefused) {
			t.Errorf("remove %s: %v", p, err)
		}
		if err := transfer.Rename(context.Background(), rem, p, p+"-moved", false); !errors.Is(err, transfer.ErrRefused) {
			t.Errorf("rename %s: %v", p, err)
		}
	}
	if _, err := os.Stat(filepath.Join(a.home, "keep.txt")); err != nil {
		t.Fatalf("home changed: %v", err)
	}
	if err := transfer.Remove(context.Background(), rem, filepath.Join(a.home, "sub"), false); err != nil {
		t.Errorf("a folder inside home: %v", err)
	}
}
