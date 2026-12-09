package server

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"mdpub/internal/auth"
	"mdpub/internal/db"
)

// UnlockTTL is how long a reader stays unlocked after entering an article's
// password. Changing the password signs everyone out at once.
const UnlockTTL = 7 * 24 * time.Hour

const (
	unlockSecretKey    = "unlock_secret" // meta key
	unlockCookiePrefix = "mdpub_unlock_"
	maxUnlockForm      = 4 << 10
)

// The password form posts back to the page itself, so it needs form-action.
const protectedCSP = "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"

// loadUnlockSecret returns the HMAC key for unlock cookies, creating it on
// first use. It lives in the database so it survives restarts and backups.
func loadUnlockSecret(ctx context.Context, d *db.DB) ([]byte, error) {
	v, err := d.GetMeta(ctx, unlockSecretKey)
	if err != nil {
		return nil, err
	}
	if b, err := hex.DecodeString(v); err == nil && len(b) == 32 {
		return b, nil
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	if err := d.SetMeta(ctx, unlockSecretKey, hex.EncodeToString(b)); err != nil {
		return nil, err
	}
	return b, nil
}

func unlockCookieName(a *db.Article) string {
	return unlockCookiePrefix + strconv.FormatInt(a.ID, 10)
}

// unlockMAC binds the cookie to the article and its current password hash,
// so a new password invalidates every existing cookie.
func (s *Server) unlockMAC(a *db.Article, exp int64) string {
	m := hmac.New(sha256.New, s.unlockSecret)
	m.Write([]byte("mdpub-unlock\x00" + strconv.FormatInt(a.ID, 10) + "\x00" + a.PasswordHash + "\x00" + strconv.FormatInt(exp, 10)))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

func (s *Server) unlocked(r *http.Request, a *db.Article) bool {
	c, err := r.Cookie(unlockCookieName(a))
	if err != nil {
		return false
	}
	expStr, mac, ok := strings.Cut(c.Value, ".")
	if !ok {
		return false
	}
	exp, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil || s.now().Unix() >= exp {
		return false
	}
	return hmac.Equal([]byte(mac), []byte(s.unlockMAC(a, exp)))
}

func (s *Server) setUnlockCookie(w http.ResponseWriter, a *db.Article) {
	exp := s.now().Add(UnlockTTL).Unix()
	http.SetCookie(w, &http.Cookie{
		Name:     unlockCookieName(a),
		Value:    strconv.FormatInt(exp, 10) + "." + s.unlockMAC(a, exp),
		Path:     "/", // by article id, so it survives slug changes
		MaxAge:   int(UnlockTTL / time.Second),
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
	})
}

// protectedArticle returns the published, password-protected article at sl.
func (s *Server) protectedArticle(r *http.Request, sl string) (*db.Article, bool) {
	a, err := s.db.GetArticleBySlug(r.Context(), sl)
	if err != nil {
		if !errors.Is(err, db.ErrNotFound) {
			s.log.Error("load article", "err", err, "slug", sl)
		}
		return nil, false
	}
	return a, a.IsProtected()
}

func privatePageHeaders(w http.ResponseWriter, csp string) {
	setCommonSecurityHeaders(w, csp)
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
}

// serveProtected shows the article if the reader has unlocked it, otherwise
// the password form.
func (s *Server) serveProtected(w http.ResponseWriter, r *http.Request, a *db.Article) {
	if !s.unlocked(r, a) {
		s.renderUnlockForm(w, r, a, http.StatusOK, "")
		return
	}
	b, err := s.site.RenderArticle(a)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	privatePageHeaders(w, publicCSP)
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		w.Write(b)
	}
}

func (s *Server) renderUnlockForm(w http.ResponseWriter, r *http.Request, a *db.Article, status int, msg string) {
	b, err := s.site.RenderProtected(a, msg)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	privatePageHeaders(w, protectedCSP)
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		w.Write(b)
	}
}

// handleUnlock checks the password posted to a protected article's URL.
func (s *Server) handleUnlock(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	sl := strings.TrimSuffix(strings.TrimPrefix(p, "/"), "/")
	a, ok := s.protectedArticle(r, sl)
	if !ok || !strings.HasSuffix(p, "/") {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	ip := auth.ClientIP(r, s.cfg.TrustedProxies)
	if ok, wait := s.unlockLimiter.Allowed(ip); !ok {
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		mins := int(wait.Minutes()) + 1
		s.renderUnlockForm(w, r, a, http.StatusTooManyRequests, "試行回数が多すぎます。"+strconv.Itoa(mins)+"分ほど待ってから再度お試しください。")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxUnlockForm)
	if err := r.ParseForm(); err != nil {
		s.renderUnlockForm(w, r, a, http.StatusBadRequest, "フォームを読み取れません")
		return
	}
	valid, err := auth.VerifyPassword(a.PasswordHash, r.PostFormValue("password"))
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if !valid {
		s.unlockLimiter.Fail(ip)
		s.log.Warn("wrong article password", "id", a.ID, "ip", ip)
		s.renderUnlockForm(w, r, a, http.StatusForbidden, "パスワードが違います")
		return
	}
	s.unlockLimiter.Reset(ip)
	s.setUnlockCookie(w, a)
	http.Redirect(w, r, "/"+a.Slug+"/", http.StatusSeeOther)
}
