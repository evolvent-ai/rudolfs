package login

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestPortalPolicyPreservesFormOriginAndOAuthPrivacy(t *testing.T) {
	s := tokenApp(t, "http://127.0.0.1:1")
	cookie := addSession(s, User{ID: "fixture", Name: "Browser fixture"})
	for path, want := range map[string]string{"/tokens": "same-origin", "/login": "same-origin", "/api/v1/tokens": "same-origin", "/api/v1/auth/login": "no-referrer", "/api/v1/auth/callback": "no-referrer"} {
		t.Run(path, func(t *testing.T) {
			w := call(s, "GET", path, cookie)
			if got := w.Header().Get("Referrer-Policy"); got != want {
				t.Fatalf("policy=%q, want %q", got, want)
			}
		})
	}
	for _, origin := range []string{"null", "", "https://evil.test"} {
		w := requestToken(s, cookie, "POST", "/api/v1/tokens", `{"name":"denied"}`, "application/json", origin)
		if w.Code != 403 {
			t.Fatalf("unsafe origin accepted: %q status=%d", origin, w.Code)
		}
	}
	rows, err := s.tokens.list("fixture")
	if err != nil || len(rows) != 0 {
		t.Fatal("rejected forms created Tokens")
	}
}

// The real browser computes Origin from the page's response policy. Handwritten
// HTTP tests that supply a correct Origin cannot detect this class of regression.
func TestBrowserTokenForms(t *testing.T) {
	module := os.Getenv("RUDOLFS_TEST_PLAYWRIGHT")
	if module == "" {
		t.Skip("set RUDOLFS_TEST_PLAYWRIGHT to the Playwright module for real-browser form tests")
	}
	p := newProvider(t)
	web := httptest.NewUnstartedServer(nil)
	public := "https://" + web.Listener.Addr().String()
	p.redirectURL = public + "/api/v1/auth/callback"
	app, err := New(context.Background(), Config{PublicURL: public, Issuer: p.server.URL, ClientID: "test-client", ClientSecret: "test-only-secret", Organization: "evolvent", AllowLocalHTTP: true, TokenDBPath: filepath.Join(t.TempDir(), "tokens.db"), LFSUpstreamURL: p.server.URL})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	web.Config.Handler = app.Handler()
	web.StartTLS()
	defer web.Close()
	state, tx := beginFor(t, app, p)
	result := call(app, "GET", callbackPath(state), tx)
	if result.Code != 303 {
		t.Fatalf("fixture callback status=%d", result.Code)
	}
	var sessionCookieName, sessionCookieValue string
	for _, c := range result.Result().Cookies() {
		if c.Name == app.cookieName("session") {
			sessionCookieName = c.Name
			sessionCookieValue = c.Value
		}
	}
	if sessionCookieValue == "" {
		t.Fatal("fixture login did not establish a session")
	}
	file := filepath.Join(t.TempDir(), "browser.json")
	config := map[string]string{"baseURL": public, "cookieName": sessionCookieName, "cookieValue": sessionCookieValue}
	data, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "../../test/browser_forms.mjs", file)
	cmd.Env = append(os.Environ(), "RUDOLFS_TEST_PLAYWRIGHT="+module)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("real-browser form regression: %v\n%s", err, output)
	}
	t.Log(string(output))
}
