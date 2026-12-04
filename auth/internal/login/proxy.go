package login

import (
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"
)

func (s *Server) configureProxy() {
	upstream, _ := url.Parse(s.cfg.LFSUpstreamURL)
	public, _ := url.Parse(s.cfg.PublicURL)
	s.proxy = &httputil.ReverseProxy{
		Rewrite: func(p *httputil.ProxyRequest) {
			p.SetURL(upstream)
			p.Out.Host = public.Host
			p.Out.Header.Del("Forwarded")
			p.Out.Header.Del("X-Forwarded-For")
			p.Out.Header.Set("X-Forwarded-Host", public.Host)
			p.Out.Header.Set("X-Forwarded-Proto", public.Scheme)
			p.Out.Header.Del("Cookie")
			p.Out.Header.Del("X-Authenticated-User")
			p.Out.Header.Del("X-Auth-Request-User")
		},
		Transport:     &http.Transport{Proxy: nil, DialContext: (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext, TLSHandshakeTimeout: 10 * time.Second, MaxIdleConns: 100, MaxIdleConnsPerHost: 20, IdleConnTimeout: 90 * time.Second, ResponseHeaderTimeout: 60 * time.Second, ExpectContinueTimeout: time.Second},
		FlushInterval: -1,
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, _ error) {
			slog.Warn("lfs_upstream_unavailable")
			http.Error(w, "LFS 存储暂时不可用", 502)
		},
	}
}
func (s *Server) proxyLFS(w http.ResponseWriter, r *http.Request) {
	if s.tokens == nil || s.proxy == nil {
		http.Error(w, "LFS 服务尚未配置", 503)
		return
	}
	// Browser cookies deliberately cannot authenticate file operations.
	var raw string
	if len(r.Header.Values("Authorization")) == 1 {
		if user, password, ok := r.BasicAuth(); ok && user == "lfs" {
			raw = password
		} else if scheme, value, ok := strings.Cut(r.Header.Get("Authorization"), " "); ok && strings.EqualFold(scheme, "Bearer") {
			raw = value
		}
	}
	u, info, err := s.tokens.authenticate(raw, s.now())
	if err != nil {
		if !errors.Is(err, errInvalidToken) {
			slog.Error("lfs_token_store_unavailable")
			http.Error(w, "凭据服务暂时不可用", 503)
			return
		}
		w.Header().Set("WWW-Authenticate", `Basic realm="Evolvent LFS", charset="UTF-8"`)
		http.Error(w, "需要有效的 LFS Token", 401)
		return
	}
	// Keep Authorization: Rudolfs repeats it in same-origin LFS batch action headers.
	// Pin forwarded origin above so caller-controlled headers cannot redirect credentials.
	slog.Info("lfs_access", "user_id", u.ID, "user_name", u.Name, "token_id", info.ID, "method", r.Method)
	s.proxy.ServeHTTP(w, r)
}
