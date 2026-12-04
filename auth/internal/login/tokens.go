package login

import (
	_ "embed"
	"encoding/json"
	"errors"
	"html/template"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"
)

//go:embed tokens.html
var tokensHTML string
var tokensTemplate = template.Must(template.New("tokens").Funcs(template.FuncMap{"date": func(t time.Time) string {
	return t.In(time.FixedZone("Asia/Shanghai", 8*60*60)).Format("2006-01-02 15:04")
}}).Parse(tokensHTML))

type tokenRow struct {
	TokenInfo
	Status string
	Active bool
}
type tokenPageData struct {
	Name, Secret, Message, PublicURL string
	Rows                             []tokenRow
}

func (s *Server) tokenUser(w http.ResponseWriter, r *http.Request, mutation bool) (User, bool) {
	u, ok := s.user(r)
	if !ok {
		http.Error(w, "请先登录", 401)
		return User{}, false
	}
	if mutation && r.Header.Get("Origin") != s.cfg.PublicURL {
		http.Error(w, "请求来源无效", 403)
		return User{}, false
	}
	if s.tokens == nil {
		http.Error(w, "Token 服务尚未配置", 503)
		return User{}, false
	}
	return u, true
}
func (s *Server) renderTokens(w http.ResponseWriter, r *http.Request, status int, u User, secret, message string) {
	records, err := s.tokens.list(u.ID)
	if err != nil {
		http.Error(w, "暂时无法读取 Token", 503)
		return
	}
	rows := make([]tokenRow, 0, len(records))
	for _, t := range records {
		state := "有效"
		active := true
		if t.RevokedAt != nil {
			state = "已撤销"
			active = false
		} else if !s.now().Before(t.ExpiresAt) {
			state = "已过期"
			active = false
		}
		rows = append(rows, tokenRow{t, state, active})
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_ = tokensTemplate.Execute(w, tokenPageData{Name: u.Name, Secret: secret, Message: message, PublicURL: s.cfg.PublicURL, Rows: rows})
}
func (s *Server) tokensPage(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.user(r); !ok {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	u, ok := s.tokenUser(w, r, false)
	if !ok {
		return
	}
	s.renderTokens(w, r, 200, u, "", "")
}
func (s *Server) listTokens(w http.ResponseWriter, r *http.Request) {
	u, ok := s.tokenUser(w, r, false)
	if !ok {
		return
	}
	records, err := s.tokens.list(u.ID)
	if err != nil {
		http.Error(w, "暂时无法读取 Token", 503)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(records)
}
func (s *Server) createToken(w http.ResponseWriter, r *http.Request) {
	u, ok := s.tokenUser(w, r, true)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	var input struct {
		Name string `json:"name"`
		Days int    `json:"expires_in_days"`
	}
	if media == "application/json" {
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		if decoder.Decode(&input) != nil {
			http.Error(w, "请求参数无效", 400)
			return
		}
		var extra any
		if decoder.Decode(&extra) != io.EOF {
			http.Error(w, "请求参数无效", 400)
			return
		}
	} else if media == "application/x-www-form-urlencoded" {
		if r.ParseForm() != nil || len(r.PostForm["name"]) != 1 || len(r.PostForm["expires_in_days"]) != 1 {
			http.Error(w, "请求参数无效", 400)
			return
		}
		input.Name = r.PostForm.Get("name")
		days, err := strconv.Atoi(r.PostForm.Get("expires_in_days"))
		if err != nil {
			http.Error(w, "有效期无效", 400)
			return
		}
		input.Days = days
	} else {
		http.Error(w, "请求格式无效", 415)
		return
	}
	if input.Days == 0 {
		input.Days = 30
	}
	if !validTokenName(strings.TrimSpace(input.Name)) || (input.Days != 7 && input.Days != 30 && input.Days != 90) {
		http.Error(w, "请输入 1–80 字的名称，有效期选择 7、30 或 90 天", 400)
		return
	}
	info, raw, err := s.tokens.create(u, input.Name, input.Days, s.now())
	if err != nil {
		status := 503
		if errors.Is(err, errTokenLimit) {
			status = 409
		}
		http.Error(w, "无法创建 Token，请检查数量或稍后重试", status)
		return
	}
	slog.Info("lfs_token_created", "user_id", u.ID, "token_id", info.ID)
	if media == "application/json" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(201)
		_ = json.NewEncoder(w).Encode(struct {
			Token string    `json:"token"`
			Info  TokenInfo `json:"info"`
		}{raw, info})
		return
	}
	s.renderTokens(w, r, 201, u, raw, "")
}
func (s *Server) revokeToken(w http.ResponseWriter, r *http.Request) {
	u, ok := s.tokenUser(w, r, true)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if len(id) != 32 {
		http.NotFound(w, r)
		return
	}
	err := s.tokens.revoke(u.ID, id, s.now())
	if errors.Is(err, errInvalidToken) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "暂时无法撤销 Token", 503)
		return
	}
	slog.Info("lfs_token_revoked", "user_id", u.ID, "token_id", id)
	http.Redirect(w, r, "/tokens", http.StatusSeeOther)
}
