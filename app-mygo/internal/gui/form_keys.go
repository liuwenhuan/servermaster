package gui

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/egoist/mygo/ui"
)

// sshDirFn is where private keys are looked for; tests point it at a temporary directory.
var sshDirFn = func() string {
	h, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(h, ".ssh")
}

// sshKeyFiles lists the private key files of ~/.ssh as "~/.ssh/name": the usual id_* names first, then any other file
// that starts like a private key. Public keys, known_hosts, config and the like are left out.
func sshKeyFiles() []string {
	dir := sshDirFn()
	if dir == "" {
		return nil
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	rank := map[string]int{"id_ed25519": 0, "id_rsa": 1, "id_ecdsa": 2, "id_ecdsa_sk": 3, "id_ed25519_sk": 4, "id_dsa": 5}
	var out []string
	for _, e := range ents {
		n := e.Name()
		if e.IsDir() || strings.HasSuffix(n, ".pub") || strings.HasPrefix(n, "known_hosts") || n == "config" || n == "authorized_keys" || strings.HasPrefix(n, ".") {
			continue
		}
		if _, ok := rank[n]; !ok && !looksLikePrivateKey(filepath.Join(dir, n)) {
			continue
		}
		out = append(out, "~/.ssh/"+n)
	}
	sort.Slice(out, func(i, j int) bool {
		ri, iok := rank[strings.TrimPrefix(out[i], "~/.ssh/")]
		rj, jok := rank[strings.TrimPrefix(out[j], "~/.ssh/")]
		switch {
		case iok && jok:
			return ri < rj
		case iok != jok:
			return iok
		}
		return out[i] < out[j]
	})
	return out
}

// looksLikePrivateKey reads the first bytes of a file: an OpenSSH, PEM or PuTTY private key starts with a marker line.
func looksLikePrivateKey(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	buf := make([]byte, 64)
	n, _ := f.Read(buf)
	s := string(buf[:n])
	return strings.HasPrefix(s, "-----BEGIN ") && strings.Contains(s, "PRIVATE KEY") || strings.HasPrefix(s, "PuTTY-User-Key-File")
}

// keyPathField is the private key input: a path typed by hand, or one of the key files of ~/.ssh picked from the
// drop-down at its right.
func (a *App) keyPathField(c *ui.Context, tk *Tokens, f *serverForm) {
	if !f.keysScanned {
		f.keysScanned, f.keyFiles = true, sshKeyFiles()
	}
	ui.Row(c.Key("key-path")).Gap(6).AlignItems(ui.Center).Children(func() {
		kp := ui.TextInput(c, &f.sv.KeyPath).Font(fontMono).FontSize(12.5).Placeholder("~/.ssh/id_ed25519").Grow(1).MinWidth(0)
		if f.focusCred {
			kp.AutoFocus()
			f.focusCred = false
		}
		if len(f.keyFiles) == 0 {
			return
		}
		b := ui.ButtonBase(c.Key("key-pick")).Size(30, 30).Radius(7).Center().Shrink(0).Cursor(ui.CursorPointer).
			Tooltip(tr("从 ~/.ssh 选择私钥")).Label(tr("从 ~/.ssh 选择私钥"))
		if b.Hovered() {
			b.Background(tk.Sunken)
		}
		b.Children(func() { ui.Icon(c, iDown).FontSize(12).TextColor(tk.Muted) })
		b.PopoverMenuButton(func(m *ui.Menu) {
			for _, k := range f.keyFiles {
				if m.Item(k).Checked(k == f.sv.KeyPath).Chosen() {
					f.sv.KeyPath = k
				}
			}
		}, a.menuLook(tk))
	})
}
