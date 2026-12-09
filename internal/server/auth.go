package server

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"net/http"
	"time"

	"mdpub/internal/auth"
	"mdpub/internal/db"
)

const (
	sessionCookie   = "mdpub_session"
	loginCSRFCookie = "mdpub_login_csrf"
	adminPath       = "/_admin"
)

type ctxKey int

const sessionKey ctxKey = 0

func sessionFrom(ctx context.Context) *db.Session {
	s, _ := ctx.Value(sessionKey).(*db.Session)
	return s
}

func (s *Server) setCookie(w http.ResponseWriter, name, value string, maxAge time.Duration) {
	c := &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     adminPath,
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
	}
	if maxAge < 0 {
		c.MaxAge = -1
	} else {
		c.MaxAge = int(maxAge.Seconds())
		c.Expires = s.now().Add(maxAge)
	}
	http.SetCookie(w, c)
}

// currentSession returns the valid session of the request, or nil.
func (s *Server) currentSession(r *http.Request) *db.Session {
	c, err := r.Cookie(sessionCookie)
	if err != nil || c.Value == "" {
		return nil
	}
	sess, err := s.db.GetSession(r.Context(), auth.HashToken(c.Value))
	if err != nil {
		if !errors.Is(err, db.ErrNotFound) {
			s.log.Error("get session", "err", err)
		}
		return nil
	}
	return sess
}

// csrfFromRequest returns the CSRF token sent with the request, from the
// X-CSRF-Token header or the csrf_token form field.
func csrfFromRequest(r *http.Request) string {
	if t := r.Header.Get("X-CSRF-Token"); t != "" {
		return t
	}
	return r.PostFormValue("csrf_token")
}

func isSafeMethod(m string) bool {
	return m == http.MethodGet || m == http.MethodHead || m == http.MethodOptions
}

// requireAuth wraps an admin handler: it sets the admin security headers,
// requires a valid session and, for state-changing methods, a matching
// CSRF token.
func (s *Server) requireAuth(h http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		setCommonSecurityHeaders(w, adminCSP)
		w.Header().Set("Cache-Control", "no-store")
		sess := s.currentSession(r)
		if sess == nil {
			if isSafeMethod(r.Method) {
				http.Redirect(w, r, "/_admin/login", http.StatusSeeOther)
				return
			}
			s.adminError(w, r, http.StatusUnauthorized, "ログインが必要です（セッションが切れた可能性があります）")
			return
		}
		if !isSafeMethod(r.Method) {
			// Multipart bodies are parsed lazily by the upload handler; the
			// header token is mandatory there (see admin.js).
			if !auth.TokensEqual(csrfFromRequestNoMultipart(r), sess.CSRFToken) {
				s.adminError(w, r, http.StatusForbidden, "CSRFトークンが無効です。ページを再読み込みしてください")
				return
			}
		}
		h(w, r.WithContext(context.WithValue(r.Context(), sessionKey, sess)))
	})
}

// csrfFromRequestNoMultipart avoids buffering a large multipart upload
// just to look for a form field: multipart requests must use the header.
func csrfFromRequestNoMultipart(r *http.Request) string {
	if t := r.Header.Get("X-CSRF-Token"); t != "" {
		return t
	}
	if ct := r.Header.Get("Content-Type"); len(ct) >= 19 && ct[:19] == "multipart/form-data" {
		return ""
	}
	return csrfFromRequest(r)
}

func (s *Server) handleAdminFallback(w http.ResponseWriter, r *http.Request) {
	setCommonSecurityHeaders(w, adminCSP)
	if isSafeMethod(r.Method) {
		if s.currentSession(r) == nil {
			http.Redirect(w, r, "/_admin/login", http.StatusSeeOther)
			return
		}
		http.NotFound(w, r)
		return
	}
	// Unknown state-changing request: still enforce auth + CSRF first so
	// the response does not reveal anything.
	sess := s.currentSession(r)
	if sess == nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if !auth.TokensEqual(csrfFromRequestNoMultipart(r), sess.CSRFToken) {
		http.Error(w, "invalid CSRF token", http.StatusForbidden)
		return
	}
	http.NotFound(w, r)
}

func (s *Server) handleLoginForm(w http.ResponseWriter, r *http.Request) {
	setCommonSecurityHeaders(w, adminCSP)
	w.Header().Set("Cache-Control", "no-store")
	if s.currentSession(r) != nil {
		http.Redirect(w, r, "/_admin/", http.StatusSeeOther)
		return
	}
	s.renderLogin(w, r, http.StatusOK, "")
}

func (s *Server) renderLogin(w http.ResponseWriter, r *http.Request, status int, msg string) {
	// Login CSRF: double-submit token bound to a short-lived cookie.
	token := auth.RandomToken()
	s.setCookie(w, loginCSRFCookie, token, time.Hour)
	d := s.pageData(r, "ログイン")
	d.LoginCSRF = token
	d.Error = msg
	s.render(w, status, "login", d)
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	setCommonSecurityHeaders(w, adminCSP)
	w.Header().Set("Cache-Control", "no-store")
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)

	c, err := r.Cookie(loginCSRFCookie)
	if err != nil || !auth.TokensEqual(r.PostFormValue("csrf_token"), c.Value) {
		s.renderLogin(w, r, http.StatusForbidden, "フォームの有効期限が切れました。もう一度ログインしてください")
		return
	}

	ip := auth.ClientIP(r, s.cfg.TrustedProxies)
	if ok, wait := s.limiter.Allowed(ip); !ok {
		s.log.Warn("login rate limited", "ip", ip)
		w.Header().Set("Retry-After", fmt.Sprint(int(wait.Seconds())+1))
		s.renderLogin(w, r, http.StatusTooManyRequests, fmt.Sprintf("ログインの試行回数が多すぎます。%d分後に再試行してください", int(wait.Minutes())+1))
		return
	}

	user := r.PostFormValue("username")
	pass := r.PostFormValue("password")
	// Always verify the password so timing does not reveal the user name.
	passOK, err := auth.VerifyPassword(s.cfg.AdminPasswordHash, pass)
	if err != nil {
		s.log.Error("verify password", "err", err)
	}
	userOK := subtle.ConstantTimeCompare([]byte(user), []byte(s.cfg.AdminUser)) == 1
	if !userOK || !passOK {
		s.limiter.Fail(ip)
		s.log.Warn("login failed", "ip", ip)
		s.renderLogin(w, r, http.StatusUnauthorized, "ユーザー名またはパスワードが違います")
		return
	}
	s.limiter.Reset(ip)

	token := auth.RandomToken()
	now := s.now().UTC()
	sess := &db.Session{
		TokenHash: auth.HashToken(token),
		CSRFToken: auth.RandomToken(),
		CreatedAt: now,
		ExpiresAt: now.Add(SessionTTL),
	}
	if err := s.db.CreateSession(r.Context(), sess); err != nil {
		s.serverError(w, r, err)
		return
	}
	s.setCookie(w, sessionCookie, token, SessionTTL)
	s.setCookie(w, loginCSRFCookie, "", -1)
	s.log.Info("login succeeded", "ip", ip)
	http.Redirect(w, r, "/_admin/", http.StatusSeeOther)
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if sess := sessionFrom(r.Context()); sess != nil {
		if err := s.db.DeleteSession(r.Context(), sess.TokenHash); err != nil {
			s.serverError(w, r, err)
			return
		}
	}
	s.setCookie(w, sessionCookie, "", -1)
	http.Redirect(w, r, "/_admin/login", http.StatusSeeOther)
}
