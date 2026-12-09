// Package server wires the HTTP handlers.
package server

import (
	"context"
	"encoding/json"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"runtime/debug"
	"time"

	"mdpub/internal/auth"
	"mdpub/internal/config"
	"mdpub/internal/db"
	"mdpub/internal/site"
	"mdpub/web"
)

// SessionTTL is the lifetime of an admin session.
const SessionTTL = 30 * 24 * time.Hour

// Content-Security-Policy values. Only bundled assets are allowed. KaTeX
// and Mermaid set inline style attributes, hence 'unsafe-inline' for styles.
const (
	publicCSP = "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"
	adminCSP  = "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; font-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"
	mediaCSP  = "default-src 'none'; img-src 'self'; style-src 'unsafe-inline'; sandbox"
)

// Server holds the application state.
type Server struct {
	cfg     *config.Config
	db      *db.DB
	site    *site.Site
	log     *slog.Logger
	limiter *auth.RateLimiter
	// unlockLimiter limits wrong passwords for protected articles (per IP).
	unlockLimiter *auth.RateLimiter
	unlockSecret  []byte
	admin         map[string]*template.Template
	assets        http.Handler
	css           []byte // generated chroma stylesheet
	now           func() time.Time
}

// New builds the server.
func New(cfg *config.Config, database *db.DB, st *site.Site, log *slog.Logger) (*Server, error) {
	s := &Server{
		cfg:     cfg,
		db:      database,
		site:    st,
		log:     log,
		limiter: auth.NewRateLimiter(5, 15*time.Minute),
		// Readers share links; allow a few more typos than the admin login.
		unlockLimiter: auth.NewRateLimiter(10, 15*time.Minute),
		admin:         map[string]*template.Template{},
		now:           time.Now,
	}
	funcs := template.FuncMap{
		"localtime": func(t time.Time) string { return t.In(time.Local).Format("2006-01-02 15:04") },
		"humanSize": humanSize,
	}
	for _, page := range []string{"login", "list", "edit", "images"} {
		t, err := template.New("layout.html").Funcs(funcs).ParseFS(web.FS, "templates/admin/layout.html", "templates/admin/"+page+".html")
		if err != nil {
			return nil, fmt.Errorf("admin template %s: %w", page, err)
		}
		s.admin[page] = t
	}
	secret, err := loadUnlockSecret(context.Background(), database)
	if err != nil {
		return nil, fmt.Errorf("unlock secret: %w", err)
	}
	s.unlockSecret = secret
	css, err := highlightCSS()
	if err != nil {
		return nil, err
	}
	s.css = css
	s.assets = http.FileServerFS(web.Static())
	return s, nil
}

// Handler returns the root HTTP handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /_health", s.handleHealth)
	mux.HandleFunc("GET /_assets/{path...}", s.handleAsset)
	mux.HandleFunc("GET /_media/{file}", s.handleMedia)

	mux.HandleFunc("GET /_admin", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/_admin/", http.StatusMovedPermanently)
	})
	mux.HandleFunc("GET /_admin/login", s.handleLoginForm)
	mux.HandleFunc("POST /_admin/login", s.handleLogin)
	mux.Handle("POST /_admin/logout", s.requireAuth(s.handleLogout))
	mux.Handle("GET /_admin/{$}", s.requireAuth(s.handleList))
	mux.Handle("GET /_admin/new", s.requireAuth(s.handleNew))
	mux.Handle("POST /_admin/articles", s.requireAuth(s.handleCreate))
	mux.Handle("GET /_admin/articles/{id}", s.requireAuth(s.handleEdit))
	mux.Handle("POST /_admin/articles/{id}", s.requireAuth(s.handleUpdate))
	mux.Handle("POST /_admin/articles/{id}/delete", s.requireAuth(s.handleDelete))
	mux.Handle("POST /_admin/preview", s.requireAuth(s.handlePreview))
	mux.Handle("POST /_admin/upload", s.requireAuth(s.handleUpload))
	mux.Handle("POST /_admin/rebuild", s.requireAuth(s.handleRebuild))
	mux.Handle("GET /_admin/qr", s.requireAuth(s.handleQR))
	mux.Handle("GET /_admin/images", s.requireAuth(s.handleImages))
	mux.Handle("POST /_admin/images/{hash}/delete", s.requireAuth(s.handleImageDelete))
	mux.Handle("POST /_admin/images/delete-unreferenced", s.requireAuth(s.handleImagesDeleteUnreferenced))
	// Anything else under /_admin (including other methods) is not found or
	// not allowed; never fall through to the public handler with a body.
	mux.HandleFunc("/_admin/", s.handleAdminFallback)

	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			s.handleUnlock(w, r) // password form of protected articles; 405 otherwise
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		s.handlePublic(w, r)
	})

	return s.logRequests(s.recoverPanics(mux))
}

// Run serves until ctx is cancelled.
func (s *Server) Run(ctx context.Context) error {
	srv := &http.Server{
		Addr:              s.cfg.ListenAddr,
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       2 * time.Minute,
		WriteTimeout:      2 * time.Minute,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    64 << 10,
		ErrorLog:          slog.NewLogLogger(s.log.Handler(), slog.LevelWarn),
	}
	go s.sessionJanitor(ctx)
	errc := make(chan error, 1)
	go func() {
		s.log.Info("listening", "addr", s.cfg.ListenAddr, "base_url", s.cfg.BaseURL)
		errc <- srv.ListenAndServe()
	}()
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	s.log.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}

func (s *Server) sessionJanitor(ctx context.Context) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		if err := s.db.DeleteExpiredSessions(ctx); err != nil && ctx.Err() == nil {
			s.log.Error("delete expired sessions", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	w.Header().Set("Cache-Control", "no-store")
	if err := s.db.Ping(ctx); err != nil {
		s.log.Error("health check failed", "err", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "error"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// ---- middleware ----

type statusWriter struct {
	http.ResponseWriter
	status int
	bytes  int64
}

func (w *statusWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	n, err := w.ResponseWriter.Write(b)
	w.bytes += int64(n)
	return n, err
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (s *Server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w}
		next.ServeHTTP(sw, r)
		if sw.status == 0 {
			sw.status = http.StatusOK
		}
		if r.URL.Path == "/_health" && sw.status == http.StatusOK {
			return // keep the log readable; health checks run every few seconds
		}
		s.log.Info("access",
			"method", r.Method,
			"path", r.URL.Path,
			"status", sw.status,
			"bytes", sw.bytes,
			"duration_ms", time.Since(start).Milliseconds(),
			"ip", auth.ClientIP(r, s.cfg.TrustedProxies),
			"ua", r.UserAgent(),
		)
	})
}

func (s *Server) recoverPanics(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				if v == http.ErrAbortHandler {
					panic(v)
				}
				s.log.Error("panic", "err", v, "path", r.URL.Path, "stack", string(debug.Stack()))
				http.Error(w, "internal server error", http.StatusInternalServerError)
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func setCommonSecurityHeaders(w http.ResponseWriter, csp string) {
	h := w.Header()
	h.Set("Content-Security-Policy", csp)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func humanSize(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}
