package login

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"html/template"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

//go:embed login.html
var pageHTML string
var page = template.Must(template.New("login").Parse(pageHTML))

const transactionTTL = 5 * time.Minute
const sessionTTL = 24 * time.Hour
const maxEntries = 4096

type User struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}
type transaction struct {
	State, Nonce, Verifier string
	Expires                time.Time
}
type session struct {
	User    User
	Expires time.Time
}
type Server struct {
	cfg      Config
	oauth    oauth2.Config
	verifier *oidc.IDTokenVerifier
	client   *http.Client
	mu       sync.Mutex
	pending  map[[32]byte]transaction
	sessions map[[32]byte]session
	now      func() time.Time
	tokens   *tokenStore
	proxy    *httputil.ReverseProxy
}

func New(ctx context.Context, c Config) (*Server, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	s := &Server{cfg: c, client: &http.Client{Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, pending: make(map[[32]byte]transaction), sessions: make(map[[32]byte]session), now: time.Now}
	if c.TokenDBPath != "" {
		store, err := openTokenStore(c.TokenDBPath)
		if err != nil {
			return nil, err
		}
		s.tokens = store
		s.configureProxy()
	}
	initialized := false
	defer func() {
		if !initialized && s.tokens != nil {
			_ = s.tokens.close()
		}
	}()
	if c.ClientID == "" {
		initialized = true
		return s, nil
	}
	ctx = oidc.ClientContext(ctx, s.client)
	p, err := oidc.NewProvider(ctx, c.Issuer)
	if err != nil {
		return nil, errors.New("OIDC discovery failed; verify issuer and network access")
	}
	endpoint := p.Endpoint()
	var metadata struct {
		JWKSURL string `json:"jwks_uri"`
	}
	if p.Claims(&metadata) != nil {
		return nil, errors.New("OIDC discovery returned invalid metadata")
	}
	for _, raw := range []string{endpoint.AuthURL, endpoint.TokenURL, metadata.JWKSURL} {
		u, err := url.Parse(raw)
		if err != nil || u == nil || !validOrigin(u.Scheme+"://"+u.Host, c.AllowLocalHTTP) || u.User != nil || u.Fragment != "" {
			return nil, errors.New("OIDC discovery returned an unsafe endpoint")
		}
	}
	// Match the ERP Casdoor confidential-client integration.
	endpoint.AuthStyle = oauth2.AuthStyleInParams
	s.oauth = oauth2.Config{ClientID: c.ClientID, ClientSecret: c.ClientSecret, Endpoint: endpoint, Scopes: []string{oidc.ScopeOpenID, "profile"}, RedirectURL: c.PublicURL + "/api/v1/auth/callback"}
	s.verifier = p.VerifierContext(ctx, &oidc.Config{ClientID: c.ClientID})
	initialized = true
	return s, nil
}
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/login", http.StatusSeeOther) })
	mux.HandleFunc("GET /login", s.loginPage)
	mux.HandleFunc("GET /tokens", s.tokensPage)
	mux.HandleFunc("GET /api/v1/tokens", s.listTokens)
	mux.HandleFunc("POST /api/v1/tokens", s.createToken)
	mux.HandleFunc("POST /api/v1/tokens/{id}/revoke", s.revokeToken)
	mux.HandleFunc("/api/", s.proxyLFS)
	mux.HandleFunc("GET /api/v1/auth/login", s.begin)
	mux.HandleFunc("GET /api/v1/auth/callback", s.callback)
	mux.HandleFunc("POST /api/v1/auth/logout", s.logout)
	mux.HandleFunc("GET /api/v1/me", s.me)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("GET /readyz", s.ready)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		// no-referrer makes browsers send Origin: null on native form POSTs.
		// Preserve same-origin management forms without leaking OAuth callback URLs.
		policy := "same-origin"
		if r.URL.Path == "/api/v1/auth/login" || r.URL.Path == "/api/v1/auth/callback" {
			policy = "no-referrer"
		}
		w.Header().Set("Referrer-Policy", policy)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'")
		mux.ServeHTTP(w, r)
	})
}
func randomToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
func hash(v string) [32]byte { return sha256.Sum256([]byte(v)) }
func equal(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }
func (s *Server) cookieName(kind string) string {
	if strings.HasPrefix(s.cfg.PublicURL, "https://") {
		return "__Host-rudolfs_" + kind
	}
	return "rudolfs_" + kind
}
func (s *Server) setCookie(w http.ResponseWriter, kind, value string, age int) {
	http.SetCookie(w, &http.Cookie{Name: s.cookieName(kind), Value: value, Path: "/", Secure: strings.HasPrefix(s.cfg.PublicURL, "https://"), HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: age})
}
func (s *Server) cookie(r *http.Request, kind string) string {
	c, e := r.Cookie(s.cookieName(kind))
	if e != nil {
		return ""
	}
	return c.Value
}
func (s *Server) pruneLocked() {
	now := s.now()
	for k, v := range s.pending {
		if !now.Before(v.Expires) {
			delete(s.pending, k)
		}
	}
	for k, v := range s.sessions {
		if !now.Before(v.Expires) {
			delete(s.sessions, k)
		}
	}
}
func (s *Server) user(r *http.Request) (User, bool) {
	token := s.cookie(r, "session")
	if token == "" {
		return User{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.sessions[hash(token)]
	if !ok || !s.now().Before(entry.Expires) {
		delete(s.sessions, hash(token))
		return User{}, false
	}
	return entry.User, true
}
func (s *Server) render(w http.ResponseWriter, r *http.Request, status int, message string) {
	u, logged := s.user(r)
	data := struct {
		Configured, LoggedIn bool
		Name, Message        string
	}{s.verifier != nil, logged, u.Name, message}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_ = page.Execute(w, data)
}
func (s *Server) loginPage(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.user(r); ok {
		http.Redirect(w, r, "/tokens", http.StatusSeeOther)
		return
	}
	s.render(w, r, 200, "")
}
func (s *Server) begin(w http.ResponseWriter, r *http.Request) {
	if s.verifier == nil {
		s.render(w, r, 503, "登录服务尚未配置，请联系管理员。")
		return
	}
	state, e1 := randomToken()
	nonce, e2 := randomToken()
	binding, e3 := randomToken()
	if e1 != nil || e2 != nil || e3 != nil {
		s.render(w, r, 503, "暂时无法开始登录，请稍后重试。")
		return
	}
	tx := transaction{State: state, Nonce: nonce, Verifier: oauth2.GenerateVerifier(), Expires: s.now().Add(transactionTTL)}
	s.mu.Lock()
	s.pruneLocked()
	if len(s.pending) >= maxEntries {
		s.mu.Unlock()
		s.render(w, r, 503, "登录请求较多，请稍后重试。")
		return
	}
	if old := s.cookie(r, "oidc"); old != "" {
		delete(s.pending, hash(old))
	}
	s.pending[hash(binding)] = tx
	s.mu.Unlock()
	s.setCookie(w, "oidc", binding, int(transactionTTL.Seconds()))
	http.Redirect(w, r, s.oauth.AuthCodeURL(state, oidc.Nonce(nonce), oauth2.S256ChallengeOption(tx.Verifier)), http.StatusFound)
}
func (s *Server) callback(w http.ResponseWriter, r *http.Request) {
	auditStatus := http.StatusInternalServerError
	auditReason := "unconfigured"
	var auditUser User
	defer func() {
		slog.Info("oidc_callback", "status", auditStatus, "reason", auditReason, "user_id", auditUser.ID, "user_name", auditUser.Name)
	}()
	if s.verifier == nil {
		auditStatus = 503
		s.render(w, r, 503, "登录服务尚未配置，请联系管理员。")
		return
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(q["state"]) != 1 || len(q["code"]) > 1 || len(q["error"]) > 1 {
		auditStatus = 400
		auditReason = "invalid_query"
		s.render(w, r, 400, "登录回调无效，请重新登录。")
		return
	}
	binding := s.cookie(r, "oidc")
	state := q.Get("state")
	s.mu.Lock()
	tx, ok := s.pending[hash(binding)]
	valid := binding != "" && ok && s.now().Before(tx.Expires) && equal(state, tx.State)
	if valid {
		delete(s.pending, hash(binding))
	}
	s.mu.Unlock()
	if !valid {
		auditStatus = 400
		auditReason = "invalid_transaction"
		s.render(w, r, 400, "登录流程已失效，请重新登录。")
		return
	}
	s.setCookie(w, "oidc", "", -1)
	if q.Get("error") != "" {
		auditStatus = 401
		auditReason = "provider_denied"
		s.render(w, r, 401, "公司 SSO 未完成授权，请重新登录。")
		return
	}
	code := q.Get("code")
	if code == "" || len(code) > 4096 {
		auditStatus = 400
		auditReason = "missing_code"
		s.render(w, r, 400, "缺少有效授权码，请重新登录。")
		return
	}
	ctx := oidc.ClientContext(r.Context(), s.client)
	token, err := s.oauth.Exchange(ctx, code, oauth2.VerifierOption(tx.Verifier))
	if err != nil {
		auditStatus = 401
		auditReason = "exchange_failed"
		s.render(w, r, 401, "SSO 授权验证失败，请重新登录。")
		return
	}
	raw, _ := token.Extra("id_token").(string)
	verified, err := s.verifier.Verify(ctx, raw)
	if err != nil || verified.Subject == "" || !equal(verified.Nonce, tx.Nonce) {
		auditStatus = 401
		auditReason = "invalid_identity"
		s.render(w, r, 401, "SSO 身份验证失败，请重新登录。")
		return
	}
	var claims struct {
		Name        string `json:"name"`
		DisplayName string `json:"displayName"`
		Owner       string `json:"owner"`
		Forbidden   bool   `json:"isForbidden"`
		Deleted     bool   `json:"isDeleted"`
	}
	if verified.Claims(&claims) != nil || claims.Owner != s.cfg.Organization || claims.Forbidden || claims.Deleted {
		auditStatus = 403
		auditReason = "membership_denied"
		s.render(w, r, 403, "该账号不在允许的公司成员范围内。")
		return
	}
	name := claims.DisplayName
	if name == "" {
		name = claims.Name
	}
	if name == "" {
		name = "公司成员"
	}
	id := hash(verified.Issuer + "\x00" + verified.Subject)
	u := User{ID: hex.EncodeToString(id[:]), Name: name}
	sessionToken, err := randomToken()
	if err != nil {
		auditStatus = 503
		auditReason = "session_failed"
		s.render(w, r, 503, "暂时无法建立会话，请重新登录。")
		return
	}
	s.mu.Lock()
	s.pruneLocked()
	if len(s.sessions) >= maxEntries {
		s.mu.Unlock()
		auditStatus = 503
		auditReason = "session_capacity"
		s.render(w, r, 503, "登录服务繁忙，请稍后重试。")
		return
	}
	if old := s.cookie(r, "session"); old != "" {
		delete(s.sessions, hash(old))
	}
	s.sessions[hash(sessionToken)] = session{User: u, Expires: s.now().Add(sessionTTL)}
	s.mu.Unlock()
	s.setCookie(w, "session", sessionToken, int(sessionTTL.Seconds()))
	auditStatus = 303
	auditReason = "success"
	auditUser = u
	http.Redirect(w, r, "/tokens", http.StatusSeeOther)
}
func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	u, ok := s.user(r)
	w.Header().Set("Content-Type", "application/json")
	if !ok {
		w.WriteHeader(401)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "login_required"})
		return
	}
	_ = json.NewEncoder(w).Encode(u)
}
func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Origin") != s.cfg.PublicURL {
		http.Error(w, "请求来源无效", 403)
		return
	}
	token := s.cookie(r, "session")
	s.mu.Lock()
	delete(s.sessions, hash(token))
	s.mu.Unlock()
	s.setCookie(w, "session", "", -1)
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func (s *Server) Close() error {
	if s.tokens != nil {
		return s.tokens.close()
	}
	return nil
}
