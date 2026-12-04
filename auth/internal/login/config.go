package login

import (
	"errors"
	"net"
	"net/url"
	"os"
	"strings"
)

type Config struct {
	Listen, PublicURL, Issuer, ClientID, ClientSecret, Organization string
	TokenDBPath, LFSUpstreamURL                                     string
	AllowLocalHTTP                                                  bool
}

func LoadConfig() (Config, error) {
	c := Config{Listen: env("RUDOLFS_AUTH_LISTEN", "127.0.0.1:18091"), PublicURL: env("RUDOLFS_AUTH_PUBLIC_URL", "https://lfs.evolvent.work"), Issuer: env("RUDOLFS_AUTH_OIDC_ISSUER", "https://sso.evolvent.co"), Organization: env("RUDOLFS_AUTH_ORGANIZATION", "evolvent"), AllowLocalHTTP: os.Getenv("RUDOLFS_AUTH_ALLOW_LOCAL_HTTP") == "true"}
	c.TokenDBPath = os.Getenv("RUDOLFS_AUTH_TOKEN_DB")
	c.LFSUpstreamURL = os.Getenv("RUDOLFS_AUTH_LFS_UPSTREAM")
	var err error
	if c.ClientID, err = credential("RUDOLFS_AUTH_OIDC_CLIENT_ID"); err != nil {
		return c, err
	}
	if c.ClientSecret, err = credential("RUDOLFS_AUTH_OIDC_CLIENT_SECRET"); err != nil {
		return c, err
	}
	return c, c.Validate()
}
func env(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}
func credential(name string) (string, error) {
	v := os.Getenv(name)
	file := os.Getenv(name + "_FILE")
	if v != "" && file != "" {
		return "", errors.New("configure either " + name + " or its _FILE variant")
	}
	if file != "" {
		b, err := os.ReadFile(file)
		if err != nil {
			return "", errors.New("unable to read " + name + "_FILE")
		}
		v = strings.TrimSpace(string(b))
		if v == "" {
			return "", errors.New("empty " + name + "_FILE")
		}
	}
	return v, nil
}
func (c Config) Validate() error {
	for _, raw := range []string{c.PublicURL, c.Issuer} {
		if !validOrigin(raw, c.AllowLocalHTTP) {
			return errors.New("public URL and issuer must be HTTPS origins; HTTP is allowed only for explicit loopback development")
		}
	}
	if (c.ClientID == "") != (c.ClientSecret == "") {
		return errors.New("OIDC client ID and secret must be configured together")
	}
	if (c.TokenDBPath == "") != (c.LFSUpstreamURL == "") {
		return errors.New("token database and LFS upstream must be configured together")
	}
	if c.LFSUpstreamURL != "" {
		u, err := url.Parse(c.LFSUpstreamURL)
		if err != nil || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "http" && u.Scheme != "https") {
			return errors.New("LFS upstream must be an HTTP(S) origin")
		}
	}
	if c.Organization == "" {
		return errors.New("OIDC organization is required")
	}
	return nil
}
func validOrigin(raw string, local bool) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" || u.Opaque != "" {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	ip := net.ParseIP(u.Hostname())
	return local && u.Scheme == "http" && (u.Hostname() == "localhost" || (ip != nil && ip.IsLoopback()))
}
