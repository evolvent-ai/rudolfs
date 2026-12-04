package login

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func tokenApp(t *testing.T, upstream string) *Server {
	t.Helper()
	s, e := New(context.Background(), Config{PublicURL: "https://lfs.example.test", Issuer: "https://sso.example.test", Organization: "evolvent", TokenDBPath: filepath.Join(t.TempDir(), "tokens.db"), LFSUpstreamURL: upstream})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}
func addSession(s *Server, u User) *http.Cookie {
	value, _ := randomToken()
	s.mu.Lock()
	s.sessions[hash(value)] = session{User: u, Expires: time.Now().Add(time.Hour)}
	s.mu.Unlock()
	return &http.Cookie{Name: s.cookieName("session"), Value: value}
}
func requestToken(s *Server, c *http.Cookie, method, path, body, contentType, origin string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "https://lfs.example.test"+path, strings.NewReader(body))
	if c != nil {
		r.AddCookie(c)
	}
	r.Header.Set("Content-Type", contentType)
	r.Header.Set("Origin", origin)
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	return w
}
func createFor(t *testing.T, s *Server, c *http.Cookie) (string, TokenInfo) {
	t.Helper()
	w := requestToken(s, c, "POST", "/api/v1/tokens", `{"name":"test laptop","expires_in_days":7}`, "application/json", s.cfg.PublicURL)
	if w.Code != 201 {
		t.Fatalf("create token status: %d", w.Code)
	}
	var result struct {
		Token string    `json:"token"`
		Info  TokenInfo `json:"info"`
	}
	if json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Token == "" {
		t.Fatal("missing created token")
	}
	return result.Token, result.Info
}
func TestTokenLifecycleAndIsolation(t *testing.T) {
	s := tokenApp(t, "http://127.0.0.1:1")
	alice := User{ID: "alice-id", Name: "Alice"}
	a := addSession(s, alice)
	b := addSession(s, User{ID: "bob-id", Name: "Bob"})
	raw, info := createFor(t, s, a)
	who, _, err := s.tokens.authenticate(raw, time.Now())
	if err != nil || who.ID != alice.ID {
		t.Fatal("token not bound to owner")
	}
	for _, path := range []string{"/tokens", "/api/v1/tokens"} {
		w := call(s, "GET", path, a)
		if w.Code != 200 || strings.Contains(w.Body.String(), raw) || strings.Contains(w.Body.String(), "\"hash\"") {
			t.Fatal("token list exposed credentials or failed")
		}
	}
	listed := call(s, "GET", "/api/v1/tokens", b)
	if strings.Contains(listed.Body.String(), info.ID) || strings.TrimSpace(listed.Body.String()) != "[]" {
		t.Fatal("another user can list token")
	}
	if w := call(s, "POST", "/api/v1/tokens/"+info.ID+"/revoke", b); w.Code != 404 {
		t.Fatal("another user revoked token")
	}
	if _, _, err := s.tokens.authenticate(raw, time.Now()); err != nil {
		t.Fatal("unauthorized revoke modified token")
	}
	if w := call(s, "POST", "/api/v1/tokens/"+info.ID+"/revoke", a); w.Code != 303 {
		t.Fatal("owner cannot revoke token")
	}
	if _, _, err := s.tokens.authenticate(raw, time.Now()); err != errInvalidToken {
		t.Fatal("revoked token accepted")
	}
	if w := call(s, "GET", "/tokens"); w.Code != 303 {
		t.Fatal("anonymous token page allowed")
	}
}
func TestTokenStoreRestartAndExpiry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tokens.db")
	s, err := openTokenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	owner := User{ID: "stable-user", Name: "Member"}
	_, raw, err := s.create(owner, "device", 7, now)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), raw) {
		t.Fatal("raw token persisted")
	}
	if err = s.close(); err != nil {
		t.Fatal(err)
	}
	s, err = openTokenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	if u, _, err := s.authenticate(raw, now.Add(time.Hour)); err != nil || u.ID != owner.ID {
		t.Fatal("token lost on restart")
	}
	if _, _, err := s.authenticate(raw, now.Add(7*24*time.Hour)); err != errInvalidToken {
		t.Fatal("expired token accepted")
	}
	modified := raw[:len(raw)-1] + "x"
	if _, _, err := s.authenticate(modified, now); err != errInvalidToken {
		t.Fatal("modified token accepted")
	}
	if err = s.revoke(owner.ID, strings.Split(raw, "_")[1], now); err != nil {
		t.Fatal(err)
	}
	if err = s.close(); err != nil {
		t.Fatal(err)
	}
	s, err = openTokenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	if _, _, err = s.authenticate(raw, now); err != errInvalidToken {
		t.Fatal("revocation lost on restart")
	}
}
func TestTokenRequestsRejectCSRFAndMalformedInput(t *testing.T) {
	s := tokenApp(t, "http://127.0.0.1:1")
	c := addSession(s, User{ID: "a", Name: "A"})
	cases := []struct {
		name, body, media, origin string
		cookie                    *http.Cookie
		status                    int
	}{
		{"anonymous", `{"name":"laptop"}`, "application/json", s.cfg.PublicURL, nil, 401},
		{"cross-origin", `{"name":"laptop"}`, "application/json", "https://evil.test", c, 403},
		{"missing-origin", `{"name":"laptop"}`, "application/json", "", c, 403},
		{"empty-name", `{"name":""}`, "application/json", s.cfg.PublicURL, c, 400},
		{"long-name", `{"name":"` + strings.Repeat("a", 81) + `"}`, "application/json", s.cfg.PublicURL, c, 400},
		{"control-name", `{"name":"abc\ndef"}`, "application/json", s.cfg.PublicURL, c, 400},
		{"invalid-days", `{"name":"laptop","expires_in_days":365}`, "application/json", s.cfg.PublicURL, c, 400},
		{"unknown-field", `{"name":"laptop","owner":"another"}`, "application/json", s.cfg.PublicURL, c, 400},
		{"extra-json", `{"name":"laptop"}{}`, "application/json", s.cfg.PublicURL, c, 400},
		{"huge-body", strings.Repeat("a", 9000), "application/json", s.cfg.PublicURL, c, 400},
		{"plain-text", "name=device", "text/plain", s.cfg.PublicURL, c, 415},
		{"duplicate-form", "name=a&name=b&expires_in_days=7", "application/x-www-form-urlencoded", s.cfg.PublicURL, c, 400},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := requestToken(s, tc.cookie, "POST", "/api/v1/tokens", tc.body, tc.media, tc.origin)
			if w.Code != tc.status {
				t.Fatalf("got %d want %d", w.Code, tc.status)
			}
		})
	}
	rows, err := s.tokens.list("a")
	if err != nil || len(rows) != 0 {
		t.Fatal("rejected request created a token")
	}
}
func TestTokenHTMLShowsSecretOnlyOnceAndEscapesNames(t *testing.T) {
	s := tokenApp(t, "http://127.0.0.1:1")
	c := addSession(s, User{ID: "a", Name: "<script>A</script>"})
	form := url.Values{"name": {"<script>device</script>"}, "expires_in_days": {"30"}}.Encode()
	w := requestToken(s, c, "POST", "/api/v1/tokens", form, "application/x-www-form-urlencoded", s.cfg.PublicURL)
	if w.Code != 201 || !strings.Contains(w.Body.String(), "rlfs_") || strings.Contains(w.Body.String(), "<script>") {
		t.Fatal("unsafe or missing one-time token page")
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("token page can be cached")
	}
	page := call(s, "GET", "/tokens", c)
	if strings.Contains(page.Body.String(), "rlfs_") || !strings.Contains(page.Body.String(), "&lt;script&gt;") {
		t.Fatal("list exposed token or failed HTML escaping")
	}
}
func TestTokenConcurrentCreate(t *testing.T) {
	s := tokenApp(t, "http://127.0.0.1:1")
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			if _, _, e := s.tokens.create(User{ID: "a"}, "device", 7, time.Now()); e != nil {
				t.Error(e)
			}
		})
	}
	wg.Wait()
	rows, e := s.tokens.list("a")
	if e != nil || len(rows) != 10 {
		t.Fatal("concurrent token creation lost data")
	}
}
func TestLFSProxyAuthenticationAndOrigin(t *testing.T) {
	var count atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count.Add(1)
		if r.Header.Get("X-Forwarded-Host") != "lfs.example.test" || r.Header.Get("X-Forwarded-Proto") != "https" || r.Host != "lfs.example.test" {
			t.Error("untrusted public origin")
		}
		if r.Header.Get("Cookie") != "" || r.Header.Get("X-Authenticated-User") != "" || r.Header.Get("Forwarded") != "" {
			t.Error("private or spoofed headers reached upstream")
		}
		_, _ = io.Copy(w, r.Body)
	}))
	defer upstream.Close()
	s := tokenApp(t, upstream.URL)
	cookie := addSession(s, User{ID: "a", Name: "A"})
	raw, info := createFor(t, s, cookie)
	cases := []struct{ method, path string }{{"POST", "/api/team/demo/objects/batch"}, {"POST", "/api/team/demo/objects/verify"}, {"PUT", "/api/team/demo/object/abc"}, {"GET", "/api/team/demo/object/abc"}}
	for _, tc := range cases {
		r := httptest.NewRequest(tc.method, "https://lfs.example.test"+tc.path, strings.NewReader("stream-data"))
		r.AddCookie(cookie)
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		if w.Code != 401 || w.Header().Get("WWW-Authenticate") == "" {
			t.Fatal("cookie or anonymous request authenticated file operation")
		}
		r = httptest.NewRequest(tc.method, "https://lfs.example.test"+tc.path, strings.NewReader("stream-data"))
		r.SetBasicAuth("lfs", raw)
		r.AddCookie(cookie)
		r.Header.Set("Forwarded", "host=evil.test;proto=http")
		r.Header.Set("X-Forwarded-Host", "evil.test")
		r.Header.Set("X-Forwarded-Proto", "http")
		r.Header.Set("X-Authenticated-User", "other")
		w = httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		if w.Code != 200 || w.Body.String() != "stream-data" {
			t.Fatalf("authenticated streaming failed: %d", w.Code)
		}
	}
	if count.Load() != 4 {
		t.Fatal("denied request reached upstream")
	}
	if e := s.tokens.revoke("a", info.ID, time.Now()); e != nil {
		t.Fatal(e)
	}
	r := httptest.NewRequest("GET", "https://lfs.example.test/api/team/demo/object/abc", nil)
	r.SetBasicAuth("lfs", raw)
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != 401 || count.Load() != 4 {
		t.Fatal("revoked token reached upstream")
	}
	// A token cannot create further tokens or read browser identity.
	r = httptest.NewRequest("GET", "https://lfs.example.test/api/v1/me", nil)
	r.SetBasicAuth("lfs", raw)
	w = httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != 401 {
		t.Fatal("LFS credential authenticated management")
	}
}

func TestTokenStoreRestoresPermissionsAfterVolumeRemount(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tokens.db")
	s, err := openTokenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	_, raw, err := s.create(User{ID: "member"}, "device", 7, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err = s.close(); err != nil {
		t.Fatal(err)
	}
	if err = os.Chmod(path, 0660); err != nil {
		t.Fatal(err)
	}
	s, err = openTokenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("database group permissions were not removed")
	}
	user, _, err := s.authenticate(raw, time.Now())
	if err != nil || user.ID != "member" {
		t.Fatal("permission restoration lost existing tokens")
	}
}
