package files

// Key-list files on a server: authorized_keys (and authorized_keys2, administrators_authorized_keys, anything below an
// authorized_keys* folder) and known_hosts*. They are not secrets like a private key, so CheckHardDeny leaves them
// alone and the user's own file manager shows them as usual. But their lines carry comments (user@host), key options
// (command=, from=) and host names of other machines, and the key bodies identify who can log in. For the assistant
// they never go beyond level L1: counts and SHA-256 key fingerprints (what `ssh-keygen -l` prints), never a line.

import (
	"crypto/sha256"
	"encoding/base64"
	"sort"
	"strings"

	"github.com/vpsmaster/app-mygo/internal/risk"
)

// Kinds of key-list files (KeyListKind).
const (
	KeyListAuthorized = "authorized_keys"
	KeyListKnownHosts = "known_hosts"
)

// KeyListKind says whether a path (POSIX or Windows, any case) names a key-list file: the name or any folder of the
// path starts with authorized_keys, or the base name is administrators_authorized_keys, or it starts with known_hosts.
// "" for anything else.
func KeyListKind(p string) string {
	q := strings.ToLower(strings.ReplaceAll(p, `\`, "/"))
	kind := ""
	for _, seg := range strings.Split(q, "/") {
		switch {
		case strings.HasPrefix(seg, "authorized_keys") || strings.HasSuffix(seg, "administrators_authorized_keys"):
			return KeyListAuthorized
		case strings.HasPrefix(seg, "known_hosts"):
			kind = KeyListKnownHosts
		}
	}
	return kind
}

// KeyListCap is the highest level the assistant may read a file at: L1 for a key-list file (any of the paths given
// names one), L4 (no cap) otherwise.
func KeyListCap(paths ...string) (Level, bool) {
	for _, p := range paths {
		if KeyListKind(p) != "" {
			return L1, true
		}
	}
	return L4, false
}

// TargetRisk rates a target that may be reached through a symbolic link: the literal path and the real one are both
// rated and the higher risk wins. real may be "" (not resolved: only the literal path counts).
func TargetRisk(literal, real string, windows, overwrite bool) risk.Level {
	l := PathRisk(literal, windows, overwrite)
	if real != "" {
		l = max(l, PathRisk(real, windows, overwrite))
	}
	return l
}

// KeyListSummary is the L1 view of a key-list file.
type KeyListSummary struct {
	Kind         string
	Lines        int // all lines
	Comments     int // blank lines and "#" lines
	Entries      int // lines with a key
	Unparsed     int // other lines
	WithOptions  int // authorized_keys: entries with options (command=, from=, …)
	Hashed       int // known_hosts: entries whose host is hashed ("|1|…")
	Markers      int // known_hosts: @cert-authority / @revoked
	KeyTypes     map[string]int
	Fingerprints []string // "SHA256:…", sorted and unique
}

var keyTypePrefixes = []string{"ssh-", "ecdsa-sha2-", "sk-ssh-", "sk-ecdsa-"}

func isKeyType(s string) bool {
	for _, p := range keyTypePrefixes {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

// keyFingerprint parses one line: the key type, its fingerprint and the tokens before the key (options, hosts).
func keyFingerprint(line string) (typ, fp string, before []string, ok bool) {
	f := strings.Fields(line)
	for i := 0; i+1 < len(f); i++ {
		if !isKeyType(f[i]) {
			continue
		}
		blob, err := base64.StdEncoding.DecodeString(f[i+1])
		if err != nil || len(blob) == 0 {
			continue
		}
		sum := sha256.Sum256(blob)
		return f[i], "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:]), f[:i], true
	}
	return "", "", nil, false
}

// SummarizeKeyList reads the text of a key-list file and keeps only counts and fingerprints.
func SummarizeKeyList(kind string, raw []byte) KeyListSummary {
	s := KeyListSummary{Kind: kind, KeyTypes: map[string]int{}}
	seen := map[string]bool{}
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	text = strings.TrimSuffix(text, "\n")
	if text == "" {
		return s
	}
	for _, line := range strings.Split(text, "\n") {
		s.Lines++
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") {
			s.Comments++
			continue
		}
		typ, fp, before, ok := keyFingerprint(t)
		if !ok {
			s.Unparsed++
			continue
		}
		s.Entries++
		s.KeyTypes[typ]++
		if kind == KeyListKnownHosts {
			for _, b := range before {
				switch {
				case strings.HasPrefix(b, "@"):
					s.Markers++
				case strings.HasPrefix(b, "|1|"):
					s.Hashed++
				}
			}
		} else if len(before) > 0 {
			s.WithOptions++
		}
		if !seen[fp] {
			seen[fp] = true
			s.Fingerprints = append(s.Fingerprints, fp)
		}
	}
	sort.Strings(s.Fingerprints)
	return s
}

// MaxListedFingerprints is how many fingerprints Data lists.
const MaxListedFingerprints = 50

// Data is the summary as the assistant gets it. No line, comment, option or host name is in it.
func (s KeyListSummary) Data() map[string]any {
	m := map[string]any{"kind": s.Kind, "lines": s.Lines, "entries": s.Entries, "comment_or_blank_lines": s.Comments, "key_types": s.KeyTypes}
	if s.Unparsed > 0 {
		m["unparsed_lines"] = s.Unparsed
	}
	if s.WithOptions > 0 {
		m["entries_with_options"] = s.WithOptions
	}
	if s.Hashed > 0 {
		m["hashed_hosts"] = s.Hashed
	}
	if s.Markers > 0 {
		m["marker_entries"] = s.Markers
	}
	fps := s.Fingerprints
	if len(fps) > MaxListedFingerprints {
		fps = fps[:MaxListedFingerprints]
		m["fingerprints_truncated"] = true
	}
	m["fingerprints"] = fps
	return m
}

// DiffFingerprints compares two key lists by fingerprint: how many keys are only in a, only in b, and in both, and
// the fingerprints of the first few on each side.
func DiffFingerprints(a, b KeyListSummary) map[string]any {
	in := func(list []string) map[string]bool {
		m := map[string]bool{}
		for _, x := range list {
			m[x] = true
		}
		return m
	}
	ma, mb := in(a.Fingerprints), in(b.Fingerprints)
	var onlyA, onlyB []string
	both := 0
	for _, x := range a.Fingerprints {
		if mb[x] {
			both++
		} else {
			onlyA = append(onlyA, x)
		}
	}
	for _, x := range b.Fingerprints {
		if !ma[x] {
			onlyB = append(onlyB, x)
		}
	}
	cut := func(l []string) []string {
		if len(l) > 20 {
			return l[:20]
		}
		return l
	}
	return map[string]any{"keys_in_both": both, "keys_only_local": len(onlyA), "keys_only_remote": len(onlyB),
		"fingerprints_only_local": cut(onlyA), "fingerprints_only_remote": cut(onlyB)}
}
