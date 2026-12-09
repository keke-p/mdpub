package config

import (
	"strings"
	"testing"
)

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestLoadDefaults(t *testing.T) {
	c, err := load(env(map[string]string{
		"BASE_URL":            "https://p.example.com/",
		"ADMIN_USER":          "me",
		"ADMIN_PASSWORD_HASH": "$argon2id$v=19$m=65536,t=3,p=4$c2FsdA$aGFzaA",
	}), ModeServe)
	if err != nil {
		t.Fatal(err)
	}
	if c.BaseURL != "https://p.example.com" || c.ListenAddr != ":8080" || c.DataDir != "/data" ||
		c.SiteTitle != "mdpub" || c.MaxUploadBytes != 20<<20 || c.ImageMaxEdge != 2000 || c.AllowRawHTML {
		t.Errorf("unexpected defaults: %+v", c)
	}
}

func TestLoadMissingRequired(t *testing.T) {
	_, err := load(env(map[string]string{}), ModeServe)
	if err == nil {
		t.Fatal("expected error")
	}
	for _, k := range []string{"BASE_URL", "ADMIN_USER", "ADMIN_PASSWORD_HASH"} {
		if !strings.Contains(err.Error(), k) {
			t.Errorf("error does not mention %s: %v", k, err)
		}
	}
	// The CLI does not need credentials.
	if _, err := load(env(map[string]string{"BASE_URL": "http://localhost:8080"}), ModeCLI); err != nil {
		t.Errorf("ModeCLI: %v", err)
	}
}

func TestLoadInvalid(t *testing.T) {
	for _, m := range []map[string]string{
		{"BASE_URL": "p.example.com"},
		{"BASE_URL": "https://p.example.com/blog"},
		{"BASE_URL": "https://x", "MAX_UPLOAD_MB": "0"},
		{"BASE_URL": "https://x", "IMAGE_MAX_EDGE": "abc"},
		{"BASE_URL": "https://x", "ALLOW_RAW_HTML": "maybe"},
		{"BASE_URL": "https://x", "TRUSTED_PROXIES": "10.0.0.0/33"},
	} {
		if _, err := load(env(m), ModeCLI); err == nil {
			t.Errorf("load(%v): expected error", m)
		}
	}
}

func TestTrustedProxies(t *testing.T) {
	c, err := load(env(map[string]string{"BASE_URL": "https://x", "TRUSTED_PROXIES": "10.0.0.0/8, 172.16.0.1,fd00::/8"}), ModeCLI)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.TrustedProxies) != 3 || c.TrustedProxies[1].Bits() != 32 {
		t.Errorf("TrustedProxies = %v", c.TrustedProxies)
	}
}
