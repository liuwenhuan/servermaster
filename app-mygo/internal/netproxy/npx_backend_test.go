package netproxy

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// newBackend is an HTTP server that answers every request with body; it returns its address.
func newBackend(t *testing.T, body string) string {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, body) }))
	t.Cleanup(s.Close)
	return s.Listener.Addr().String()
}
