package login

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestReadinessChecksPrivateBackend(t *testing.T) {
	p := newProvider(t)
	var status atomic.Int32
	status.Store(200)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(int(status.Load())) }))
	defer backend.Close()
	s, err := New(context.Background(), Config{PublicURL: "https://lfs.example.test", Issuer: p.server.URL, ClientID: "test-client", ClientSecret: "test-only-secret", Organization: "evolvent", AllowLocalHTTP: true, TokenDBPath: filepath.Join(t.TempDir(), "tokens.db"), LFSUpstreamURL: backend.URL})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if w := call(s, "GET", "/readyz"); w.Code != 200 {
		t.Fatal("healthy backend not ready")
	}
	status.Store(503)
	if w := call(s, "GET", "/readyz"); w.Code != 503 {
		t.Fatal("unhealthy backend remained ready")
	}
	backend.Close()
	if w := call(s, "GET", "/readyz"); w.Code != 503 {
		t.Fatal("unreachable backend remained ready")
	}
	if w := call(s, "GET", "/healthz"); w.Code != 200 {
		t.Fatal("backend outage made gateway liveness fail")
	}
}
