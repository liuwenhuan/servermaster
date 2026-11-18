// Package updates finds and installs new versions of ServerMaster.
//
// Releases are what `mygo build -upload` publishes to the bucket of mygo.json's updates.s3, served at updates.url:
// a signed archive and a manifest (update-<os>-<arch>.json) per platform, with the installers (.deb, Windows setup)
// next to them. A build that can replace itself (installed by install.sh in the user's home, the Windows installer's
// per-user folder, an extracted archive) checks and installs through mygo.Updater, which verifies the Ed25519
// signature of every download against the public key built into the app. A build that cannot (the Debian package in
// /opt, a development build) still reads the manifest, so it can say that a new version is out and where its package
// is.
//
// Every request goes through the app's proxy setting (netproxy), not only the system's: see Source.
//
// The user's choices (check automatically, install automatically, the skipped version, the time of the last check)
// live in the settings table, so the settings page, the assistant's settings actions and the background checks read
// one state. Design: spec/design/auto-update.md.
package updates

import (
	"encoding/json"
	"strings"
	"unicode"
)

// Build is what the app knows about its own release channel, read from mygo.json, which main embeds.
type Build struct {
	Version string // mygo.json version; the running version is mygo.App.Version() when set
	Slug    string // file names of the packages: servermaster_0.2.0_amd64.deb
	// FeedURL is updates.url, the HTTPS directory holding the manifests, archives and packages. Empty: the build
	// has no update channel (updates not configured yet).
	FeedURL string
}

// ParseBuild reads the fields of mygo.json that the updater needs. A damaged file gives an empty Build (no
// channel), never an error: the app runs without updates rather than not at all.
func ParseBuild(mygoJSON []byte) Build {
	var raw struct {
		Name    string `json:"name"`
		Slug    string `json:"slug"`
		Version string `json:"version"`
		Updates *struct {
			URL string `json:"url"`
		} `json:"updates"`
	}
	if json.Unmarshal(mygoJSON, &raw) != nil {
		return Build{}
	}
	b := Build{Version: raw.Version, Slug: raw.Slug}
	if b.Slug == "" {
		b.Slug = slugify(raw.Name)
	}
	if raw.Updates != nil {
		b.FeedURL = strings.TrimRight(strings.TrimSpace(raw.Updates.URL), "/")
	}
	return b
}

// slugify is a plain fallback of mygo's slug for ASCII names: lower case, hyphens between words.
func slugify(name string) string {
	var sb strings.Builder
	dash := false
	for _, r := range strings.TrimSpace(name) {
		switch {
		case r < unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r)):
			if dash && sb.Len() > 0 {
				sb.WriteByte('-')
			}
			dash = false
			sb.WriteRune(unicode.ToLower(r))
		default:
			dash = true
		}
	}
	return sb.String()
}

// debVersion is the version as the Debian package's file name has it (mygo's debVersion): 1.2.0-beta.1 → 1.2.0~beta.1.
func debVersion(v string) string {
	v = strings.TrimPrefix(v, "v")
	if i := strings.IndexByte(v, '-'); i >= 0 {
		v = v[:i] + "~" + strings.ReplaceAll(v[i+1:], "-", ".")
	}
	return strings.ReplaceAll(v, "+", "~")
}

// fileURL is the URL of a file of the channel.
func (b Build) fileURL(name string) string {
	if b.FeedURL == "" {
		return ""
	}
	return b.FeedURL + "/" + name
}

// PackageURL is where the installer of version for this machine is published: the Debian package on Linux, the
// setup program on Windows. "" when the build has no channel.
func (b Build) PackageURL(goos, goarch, version string) string {
	switch goos {
	case "linux":
		return b.fileURL(b.Slug + "_" + debVersion(version) + "_" + goarch + ".deb")
	case "windows":
		return b.fileURL(b.Slug + "-setup-" + version + "-" + goarch + ".exe")
	}
	return ""
}
