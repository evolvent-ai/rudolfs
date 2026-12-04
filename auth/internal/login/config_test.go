package login

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOriginPolicy(t *testing.T) {
	for _, tc := range []struct {
		raw         string
		local, want bool
	}{{"https://lfs.example.test", false, true}, {"http://lfs.example.test", true, false}, {"http://127.0.0.1:18091", true, true}, {"http://localhost:18091", false, false}, {"https://user:pass@host.test", false, false}, {"https://host.test/path", false, false}, {"https://host.test?query=value", false, false}, {"https://host.test#fragment", false, false}, {"https://", false, false}} {
		if got := validOrigin(tc.raw, tc.local); got != tc.want {
			t.Errorf("%q: got %v", tc.raw, got)
		}
	}
}
func TestCredentialFiles(t *testing.T) {
	const name = "RUDOLFS_AUTH_OIDC_CLIENT_SECRET"
	t.Setenv(name, "")
	t.Setenv(name+"_FILE", "")
	path := filepath.Join(t.TempDir(), "secret")
	if e := os.WriteFile(path, []byte(" test-only-value\n"), 0600); e != nil {
		t.Fatal(e)
	}
	t.Setenv(name+"_FILE", path)
	v, e := credential(name)
	if e != nil || v != "test-only-value" {
		t.Fatal("credential file not loaded")
	}
	t.Setenv(name, "env-value")
	_, e = credential(name)
	if e == nil || strings.Contains(e.Error(), "env-value") {
		t.Fatal("ambiguous credential was accepted or exposed")
	}
	t.Setenv(name, "")
	t.Setenv(name+"_FILE", path+"-missing")
	_, e = credential(name)
	if e == nil || strings.Contains(e.Error(), path) {
		t.Fatal("file failure leaked path")
	}
}
