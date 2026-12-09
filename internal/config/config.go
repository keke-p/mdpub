// Package config loads mdpub settings from environment variables.
package config

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Config holds runtime settings.
type Config struct {
	BaseURL           string // without trailing slash, e.g. https://p.example.com
	ListenAddr        string
	DataDir           string
	AdminUser         string
	AdminPasswordHash string
	SiteTitle         string
	MaxUploadBytes    int64
	ImageMaxEdge      int
	AllowRawHTML      bool
	TrustedProxies    []netip.Prefix
}

// DBPath returns the SQLite database path.
func (c *Config) DBPath() string { return filepath.Join(c.DataDir, "mdpub.db") }

// PublicDir returns the directory of generated static files.
func (c *Config) PublicDir() string { return filepath.Join(c.DataDir, "public") }

// Mode selects which settings are mandatory.
type Mode int

const (
	// ModeServe requires every mandatory setting, including credentials.
	ModeServe Mode = iota
	// ModeCLI does not require admin credentials (e.g. `mdpub rebuild`).
	ModeCLI
)

// Load reads the configuration from the environment.
func Load(mode Mode) (*Config, error) {
	return load(os.Getenv, mode)
}

func load(getenv func(string) string, mode Mode) (*Config, error) {
	var errs []error
	get := func(key, def string) string {
		if v := strings.TrimSpace(getenv(key)); v != "" {
			return v
		}
		return def
	}
	c := &Config{
		ListenAddr:        get("LISTEN_ADDR", ":8080"),
		DataDir:           get("DATA_DIR", "/data"),
		AdminUser:         get("ADMIN_USER", ""),
		AdminPasswordHash: get("ADMIN_PASSWORD_HASH", ""),
		SiteTitle:         get("SITE_TITLE", "mdpub"),
	}

	base := get("BASE_URL", "")
	if base == "" {
		errs = append(errs, errors.New("BASE_URL is required"))
	} else {
		u, err := url.Parse(base)
		switch {
		case err != nil:
			errs = append(errs, fmt.Errorf("BASE_URL: %w", err))
		case (u.Scheme != "http" && u.Scheme != "https") || u.Host == "":
			errs = append(errs, errors.New("BASE_URL must be an absolute http(s) URL"))
		case u.Path != "" && u.Path != "/":
			errs = append(errs, errors.New("BASE_URL must not contain a path (mdpub must be served at the root of its host)"))
		case u.RawQuery != "" || u.Fragment != "":
			errs = append(errs, errors.New("BASE_URL must not contain a query or fragment"))
		default:
			c.BaseURL = u.Scheme + "://" + u.Host
		}
	}

	if mode == ModeServe {
		if c.AdminUser == "" {
			errs = append(errs, errors.New("ADMIN_USER is required"))
		}
		if c.AdminPasswordHash == "" {
			errs = append(errs, errors.New("ADMIN_PASSWORD_HASH is required (create one with `mdpub hash-password`)"))
		} else if !strings.HasPrefix(c.AdminPasswordHash, "$argon2id$") {
			errs = append(errs, errors.New("ADMIN_PASSWORD_HASH must be an argon2id hash (create one with `mdpub hash-password`)"))
		}
	}

	positive := func(key string, def int) int {
		s := get(key, "")
		if s == "" {
			return def
		}
		n, err := strconv.Atoi(s)
		if err != nil || n <= 0 {
			errs = append(errs, fmt.Errorf("%s must be a positive integer", key))
			return def
		}
		return n
	}
	c.MaxUploadBytes = int64(positive("MAX_UPLOAD_MB", 20)) << 20
	c.ImageMaxEdge = positive("IMAGE_MAX_EDGE", 2000)

	if s := get("ALLOW_RAW_HTML", ""); s != "" {
		b, err := strconv.ParseBool(s)
		if err != nil {
			errs = append(errs, errors.New("ALLOW_RAW_HTML must be true or false"))
		}
		c.AllowRawHTML = b
	}

	for _, f := range strings.FieldsFunc(get("TRUSTED_PROXIES", ""), func(r rune) bool { return r == ',' || r == ' ' }) {
		p, err := netip.ParsePrefix(f)
		if err != nil {
			a, aerr := netip.ParseAddr(f)
			if aerr != nil {
				errs = append(errs, fmt.Errorf("TRUSTED_PROXIES: invalid CIDR %q", f))
				continue
			}
			p = netip.PrefixFrom(a, a.BitLen())
		}
		c.TrustedProxies = append(c.TrustedProxies, p.Masked())
	}

	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return c, nil
}
