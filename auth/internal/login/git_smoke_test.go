package login

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Set RUDOLFS_TEST_UPSTREAM to an actual disposable/local Rudolfs service.
// The test uses only a local bare Git repository, a mock OIDC issuer, synthetic
// files and short-lived test credentials. It never uses GitHub credentials.
func TestGitLFSSmoke(t *testing.T) {
	upstream := os.Getenv("RUDOLFS_TEST_UPSTREAM")
	if upstream == "" {
		t.Skip("set RUDOLFS_TEST_UPSTREAM for real Git/Rudolfs integration")
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Fatal(err)
	}
	p := newProvider(t)
	web := httptest.NewUnstartedServer(nil)
	public := "http://" + web.Listener.Addr().String()
	p.redirectURL = public + "/api/v1/auth/callback"
	app, err := New(context.Background(), Config{PublicURL: public, Issuer: p.server.URL, ClientID: "test-client", ClientSecret: "test-only-secret", Organization: "evolvent", AllowLocalHTTP: true, TokenDBPath: filepath.Join(t.TempDir(), "tokens.db"), LFSUpstreamURL: upstream})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	web.Config.Handler = app.Handler()
	web.Start()
	defer web.Close()
	state, tx := beginFor(t, app, p)
	result := call(app, "GET", callbackPath(state), tx)
	if result.Code != 303 {
		t.Fatalf("mock SSO callback status: %d", result.Code)
	}
	var cookie *http.Cookie
	for _, c := range result.Result().Cookies() {
		if strings.Contains(c.Name, "session") {
			cookie = c
		}
	}
	if cookie == nil {
		t.Fatal("SSO session missing")
	}
	raw, info := createFor(t, app, cookie)
	folder := t.TempDir()
	origin := filepath.Join(folder, "origin.git")
	writer := filepath.Join(folder, "writer")
	reader := filepath.Join(folder, "reader")
	helper := `!f() { if test "$1" = get; then printf 'username=lfs\npassword=%s\n' "$RUDOLFS_SMOKE_TOKEN"; fi; }; f`
	git := func(dir string, args ...string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		full := append([]string{"-c", "credential.helper=", "-c", "credential.helper=" + helper, "-c", "filter.lfs.process=git-lfs filter-process", "-c", "filter.lfs.required=true", "-c", "filter.lfs.clean=git-lfs clean -- %f", "-c", "filter.lfs.smudge=git-lfs smudge -- %f"}, args...)
		cmd := exec.CommandContext(ctx, "git", full...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "RUDOLFS_SMOKE_TOKEN="+raw, "GIT_TERMINAL_PROMPT=0", "GCM_INTERACTIVE=never", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_TRACE=0", "GIT_TRACE_CURL=0", "GIT_CURL_VERBOSE=0", "GIT_LFS_SKIP_SMUDGE=0")
		output, err := cmd.CombinedOutput()
		if err != nil {
			safe := strings.ReplaceAll(string(output), raw, "[redacted]")
			safe = strings.ReplaceAll(safe, base64.StdEncoding.EncodeToString([]byte("lfs:"+raw)), "[redacted]")
			t.Fatalf("git %s failed: %v\n%s", strings.Join(args, " "), err, safe)
		}
		return strings.TrimSpace(string(output))
	}
	git(folder, "lfs", "version")
	git(folder, "init", "--bare", "--initial-branch=main", origin)
	git(folder, "clone", origin, writer)
	git(writer, "config", "user.name", "LFS Auth Smoke")
	git(writer, "config", "user.email", "lfs-auth-smoke@example.invalid")
	git(writer, "lfs", "install", "--local")
	git(writer, "config", "lfs.locksverify", "false")
	endpoint := fmt.Sprintf("%s/api/token-smoke/t%d", public, time.Now().UnixNano())
	git(writer, "config", "-f", ".lfsconfig", "lfs.url", endpoint)
	git(writer, "lfs", "track", "*.bin")
	expected := map[string][32]byte{}
	for name, size := range map[string]int{"data.bin": 1024 * 1024, "model.bin": 8 * 1024 * 1024} {
		data := make([]byte, size)
		if _, err := rand.Read(data); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(writer, name), data, 0600); err != nil {
			t.Fatal(err)
		}
		expected[name] = sha256.Sum256(data)
	}
	git(writer, "add", ".")
	git(writer, "commit", "-m", "Test external authenticated LFS")
	git(writer, "push", "-u", "origin", "main")
	git(folder, "clone", origin, reader)
	for name, digest := range expected {
		data, err := os.ReadFile(filepath.Join(reader, name))
		if err != nil || sha256.Sum256(data) != digest {
			t.Fatal("fresh clone SHA-256 mismatch:", name)
		}
	}
	for name := range expected {
		pointer := git(origin, "show", "HEAD:"+name)
		if !strings.HasPrefix(pointer, "version https://git-lfs.github.com/spec/v1") || len(pointer) > 200 {
			t.Fatal("Git object is not an LFS pointer")
		}
	}
	if err := app.tokens.revoke("", info.ID, time.Now()); err != errInvalidToken {
		t.Fatal("unowned token revocation accepted")
	}
	owner, _, err := app.tokens.authenticate(raw, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := app.tokens.revoke(owner.ID, info.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	request, _ := http.NewRequest("POST", endpoint+"/objects/batch", strings.NewReader(`{"operation":"download","objects":[]}`))
	request.SetBasicAuth("lfs", raw)
	response, err := web.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != 401 {
		t.Fatal("revoked real Git credential still accepted")
	}
	t.Log("PASS: SSO -> token -> real Git push -> 1/8 MiB LFS upload -> fresh clone -> SHA-256 -> revoke")
}
