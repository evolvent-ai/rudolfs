package login

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Exercise discovery, PKCE exchange, signed ID tokens and browser-bound sessions
// through real HTTP handlers. No company credentials are needed.
type provider struct {
	server                *httptest.Server
	key                   *rsa.PrivateKey
	claims                map[string]any
	challenge, nonce      string
	exchanges             atomic.Int32
	badSignature, noToken bool
	redirectURL           string
}

func newProvider(t *testing.T) *provider {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	p := &provider{key: key, redirectURL: "https://lfs.example.test/api/v1/auth/callback"}
	p.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			json.NewEncoder(w).Encode(map[string]any{"issuer": p.server.URL, "authorization_endpoint": p.server.URL + "/authorize", "token_endpoint": p.server.URL + "/token", "jwks_uri": p.server.URL + "/jwks", "id_token_signing_alg_values_supported": []string{"RS256"}, "response_types_supported": []string{"code"}, "subject_types_supported": []string{"public"}})
		case "/jwks":
			json.NewEncoder(w).Encode(map[string]any{"keys": []any{map[string]any{"kty": "RSA", "kid": "test", "use": "sig", "alg": "RS256", "n": b64(key.N.Bytes()), "e": b64(big.NewInt(int64(key.E)).Bytes())}}})
		case "/token":
			p.exchanges.Add(1)
			if err := r.ParseForm(); err != nil {
				t.Error(err)
			}
			digest := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
			if r.Form.Get("client_id") != "test-client" || r.Form.Get("client_secret") != "test-only-secret" || r.Form.Get("redirect_uri") != p.redirectURL || r.Form.Get("code") != "test-code" || b64(digest[:]) != p.challenge {
				t.Error("invalid code exchange or PKCE")
				http.Error(w, "invalid request", 400)
				return
			}
			claims := map[string]any{"iss": p.server.URL, "aud": "test-client", "sub": "stable-user-1", "exp": time.Now().Add(time.Minute).Unix(), "iat": time.Now().Unix(), "nonce": p.nonce, "owner": "evolvent", "name": "<script>alert(1)</script>"}
			for k, v := range p.claims {
				claims[k] = v
			}
			header, _ := json.Marshal(map[string]string{"alg": "RS256", "kid": "test"})
			payload, _ := json.Marshal(claims)
			signing := b64(header) + "." + b64(payload)
			digest = sha256.Sum256([]byte(signing))
			sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
			if err != nil {
				t.Error(err)
			}
			if p.badSignature {
				sig[0] ^= 1
			}
			response := map[string]any{"access_token": "mock-access", "token_type": "Bearer", "expires_in": 60}
			if !p.noToken {
				response["id_token"] = signing + "." + b64(sig)
			}
			json.NewEncoder(w).Encode(response)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(p.server.Close)
	return p
}
func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }
func appFor(t *testing.T, p *provider) *Server {
	t.Helper()
	s, e := New(context.Background(), Config{PublicURL: "https://lfs.example.test", Issuer: p.server.URL, ClientID: "test-client", ClientSecret: "test-only-secret", Organization: "evolvent", AllowLocalHTTP: true, TokenDBPath: filepath.Join(t.TempDir(), "tokens.db"), LFSUpstreamURL: p.server.URL})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}
func call(s *Server, method, path string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "https://lfs.example.test"+path, nil)
	for _, c := range cookies {
		r.AddCookie(c)
	}
	if method == "POST" {
		r.Header.Set("Origin", s.cfg.PublicURL)
	}
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	return w
}
func beginFor(t *testing.T, s *Server, p *provider) (string, *http.Cookie) {
	t.Helper()
	w := call(s, "GET", "/api/v1/auth/login")
	if w.Code != 302 {
		t.Fatalf("begin: %d", w.Code)
	}
	u, e := url.Parse(w.Header().Get("Location"))
	if e != nil {
		t.Fatal(e)
	}
	q := u.Query()
	p.nonce = q.Get("nonce")
	p.challenge = q.Get("code_challenge")
	if q.Get("code_challenge_method") != "S256" || p.nonce == "" || p.challenge == "" {
		t.Fatal("missing PKCE or nonce")
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatal("transaction cookie missing")
	}
	return q.Get("state"), cookies[0]
}
func callbackPath(state string) string {
	return "/api/v1/auth/callback?code=test-code&state=" + url.QueryEscape(state)
}
func TestLoginSessionLogout(t *testing.T) {
	p := newProvider(t)
	s := appFor(t, p)
	state, tx := beginFor(t, s, p)
	if !tx.Secure || !tx.HttpOnly || tx.SameSite != http.SameSiteLaxMode || tx.Path != "/" || !strings.HasPrefix(tx.Name, "__Host-") {
		t.Fatal("unsafe transaction cookie")
	}
	w := call(s, "GET", callbackPath(state), tx)
	if w.Code != 303 {
		t.Fatalf("callback %d: %s", w.Code, w.Body.String())
	}
	var sessionCookie *http.Cookie
	for _, c := range w.Result().Cookies() {
		if strings.Contains(c.Name, "session") {
			sessionCookie = c
		}
	}
	if sessionCookie == nil || !sessionCookie.Secure || !sessionCookie.HttpOnly {
		t.Fatal("missing secure session")
	}
	me := call(s, "GET", "/api/v1/me", sessionCookie)
	var user User
	if json.Unmarshal(me.Body.Bytes(), &user) != nil || me.Code != 200 || len(user.ID) != 64 {
		t.Fatalf("invalid identity: %s", me.Body.String())
	}
	page := call(s, "GET", "/tokens", sessionCookie)
	if strings.Contains(page.Body.String(), "<script>alert") || !strings.Contains(page.Body.String(), "&lt;script&gt;") {
		t.Fatal("user name not escaped")
	}
	if w = call(s, "GET", callbackPath(state), tx); w.Code != 400 || p.exchanges.Load() != 1 {
		t.Fatal("callback replay accepted")
	}
	badLogout := httptest.NewRequest("POST", "https://lfs.example.test/api/v1/auth/logout", nil)
	badLogout.AddCookie(sessionCookie)
	badLogout.Header.Set("Origin", "https://attacker.test")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, badLogout)
	if rec.Code != 403 {
		t.Fatal("cross-site logout accepted")
	}
	if w = call(s, "POST", "/api/v1/auth/logout", sessionCookie); w.Code != 303 {
		t.Fatal("logout failed")
	}
	if call(s, "GET", "/api/v1/me", sessionCookie).Code != 401 {
		t.Fatal("revoked session accepted")
	}
}
func TestCallbackBinding(t *testing.T) {
	for _, variant := range []string{"missing-cookie", "wrong-state", "duplicate-state", "expired", "provider-error"} {
		t.Run(variant, func(t *testing.T) {
			p := newProvider(t)
			s := appFor(t, p)
			state, c := beginFor(t, s, p)
			path := callbackPath(state)
			cookies := []*http.Cookie{c}
			want := 400
			switch variant {
			case "missing-cookie":
				cookies = nil
			case "wrong-state":
				path = callbackPath("wrong")
			case "duplicate-state":
				path += "&state=" + state
			case "expired":
				s.now = func() time.Time { return time.Now().Add(transactionTTL + time.Second) }
			case "provider-error":
				path = "/api/v1/auth/callback?error=access_denied&state=" + state
				want = 401
			}
			if w := call(s, "GET", path, cookies...); w.Code != want {
				t.Fatalf("got %d want %d", w.Code, want)
			}
			if p.exchanges.Load() != 0 {
				t.Fatal("invalid callback exchanged code")
			}
		})
	}
}
func TestInvalidIdentity(t *testing.T) {
	cases := []struct {
		name, key string
		value     any
		status    int
	}{{"issuer", "iss", "https://other.test", 401}, {"audience", "aud", "another-client", 401}, {"expiry", "exp", time.Now().Add(-time.Hour).Unix(), 401}, {"nonce", "nonce", "other-nonce", 401}, {"subject", "sub", "", 401}, {"organization", "owner", "another-org", 403}, {"forbidden", "isForbidden", true, 403}, {"deleted", "isDeleted", true, 403}, {"signature", "", nil, 401}, {"missing-id-token", "", nil, 401}}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := newProvider(t)
			p.claims = map[string]any{tc.key: tc.value}
			p.badSignature = tc.name == "signature"
			p.noToken = tc.name == "missing-id-token"
			s := appFor(t, p)
			state, c := beginFor(t, s, p)
			if w := call(s, "GET", callbackPath(state), c); w.Code != tc.status {
				t.Fatalf("got %d want %d", w.Code, tc.status)
			}
			if call(s, "GET", "/api/v1/me").Code != 401 {
				t.Fatal("invalid user authenticated")
			}
		})
	}
}
func TestSessionExpiry(t *testing.T) {
	p := newProvider(t)
	s := appFor(t, p)
	state, c := beginFor(t, s, p)
	w := call(s, "GET", callbackPath(state), c)
	s.now = func() time.Time { return time.Now().Add(sessionTTL + time.Second) }
	if call(s, "GET", "/api/v1/me", w.Result().Cookies()...).Code != 401 {
		t.Fatal("expired session accepted")
	}
}
func TestUnconfigured(t *testing.T) {
	s, e := New(context.Background(), Config{PublicURL: "https://lfs.example.test", Issuer: "https://sso.example.test", Organization: "evolvent"})
	if e != nil {
		t.Fatal(e)
	}
	for path, status := range map[string]int{"/login": 200, "/api/v1/auth/login": 503, "/api/v1/auth/callback": 503, "/api/v1/me": 401, "/readyz": 503, "/healthz": 200} {
		t.Run(path, func(t *testing.T) {
			w := call(s, "GET", path)
			if w.Code != status {
				t.Fatal(fmt.Sprintf("got %d want %d", w.Code, status))
			}
			if strings.Contains(w.Body.String(), "test-only-secret") {
				t.Fatal("secret leaked")
			}
		})
	}
}

func TestConcurrentCallbackIsConsumedOnce(t *testing.T) {
	p := newProvider(t)
	s := appFor(t, p)
	state, c := beginFor(t, s, p)
	results := make(chan int, 2)
	for range 2 {
		go func() { results <- call(s, "GET", callbackPath(state), c).Code }()
	}
	a, b := <-results, <-results
	if !((a == 303 && b == 400) || (a == 400 && b == 303)) || p.exchanges.Load() != 1 {
		t.Fatalf("callbacks returned %d/%d; exchanges=%d", a, b, p.exchanges.Load())
	}
}
