package updates

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"runtime"
	"time"
)

// Clients makes the HTTP clients of the updater; netproxy.Default (the app's proxy setting) is one.
type Clients interface {
	HTTPClient(timeout time.Duration) *http.Client
}

// Source is the update channel of mygo.json's updates.url, reached through the app's proxy setting: SOCKS5, HTTP and
// HTTPS proxies, the system proxy or none, whatever the user chose on the settings page, and a change applies to the
// next request. It is a mygo.UpdateSource (mygo.Updater.SetSource), which otherwise would only follow the system's
// proxy, and it is what builds that cannot update themselves read the manifest with.
//
// It only fetches: mygo.Updater verifies the size and the Ed25519 signature of every archive and delta it downloads
// through Open, so a proxy that alters a file cannot get it installed.
type Source struct {
	Base    string  // updates.url, without the trailing slash
	Clients Clients // nil: http.DefaultClient's transport
	GOOS    string  // "" = runtime.GOOS (tests set another platform)
	GOARCH  string

	// insecure lets tests fetch plain http:// from made-up hosts through a fake proxy.
	insecure bool
}

// headerTimeout bounds the wait for a response's headers; the body of a large archive may then take as long as it
// takes (the request's context still bounds it).
const headerTimeout = 30 * time.Second

// ManifestURL is the URL of the manifest of the platform.
func (s Source) ManifestURL() string {
	goos, goarch := s.GOOS, s.GOARCH
	if goos == "" {
		goos = runtime.GOOS
	}
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	return s.Base + "/update-" + goos + "-" + goarch + ".json"
}

// Manifest returns the manifest of the running platform (mygo.UpdateSource). The channel has no prereleases.
func (s Source) Manifest(ctx context.Context, _ bool) (io.ReadCloser, error) {
	if s.Base == "" {
		return nil, errors.New("no update channel configured")
	}
	return s.Open(ctx, s.ManifestURL())
}

// Open returns the file at rawURL (mygo.UpdateSource).
func (s Source) Open(ctx context.Context, rawURL string) (io.ReadCloser, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && (s.insecure || loopback(u.Hostname()))) {
		return nil, fmt.Errorf("refusing to download %s: updates need HTTPS", rawURL)
	}
	var cl *http.Client
	if s.Clients != nil {
		cl = s.Clients.HTTPClient(0)
	} else {
		cl = &http.Client{}
	}
	// Only the headers have a deadline: the client's own Timeout would cut a slow download of a large archive.
	hctx, cancel := context.WithCancel(ctx)
	timer := time.AfterFunc(headerTimeout, cancel)
	req, err := http.NewRequestWithContext(hctx, http.MethodGet, rawURL, nil)
	if err != nil {
		timer.Stop()
		cancel()
		return nil, err
	}
	req.Header.Set("User-Agent", "servermaster-updater")
	req.Header.Set("Cache-Control", "no-cache") // a CDN in front of the bucket must not serve a stale manifest
	resp, err := cl.Do(req)
	timer.Stop()
	if err != nil {
		cancel()
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		cancel()
		return nil, fmt.Errorf("GET %s: %s", rawURL, resp.Status)
	}
	return &body{ReadCloser: resp.Body, cancel: cancel}, nil
}

type body struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (b *body) Close() error { err := b.ReadCloser.Close(); b.cancel(); return err }

func loopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
