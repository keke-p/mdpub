package server

import (
	"bytes"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"mdpub/internal/db"
	"mdpub/internal/markdown"
	"mdpub/internal/site"
	"mdpub/internal/slug"
)

var mediaName = regexp.MustCompile(`^[0-9a-f]{64}\.(jpg|png|gif|webp)$`)

var mediaTypes = map[string]string{
	"jpg":  "image/jpeg",
	"png":  "image/png",
	"gif":  "image/gif",
	"webp": "image/webp",
}

var startTime = time.Now()

func highlightCSS() ([]byte, error) { return markdown.HighlightCSS() }

func (s *Server) handleAsset(w http.ResponseWriter, r *http.Request) {
	setCommonSecurityHeaders(w, publicCSP)
	if r.URL.Query().Get("v") != "" {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "public, max-age=3600")
	}
	p := r.PathValue("path")
	if p == "chroma.css" {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		http.ServeContent(w, r, "chroma.css", startTime, bytes.NewReader(s.css))
		return
	}
	if p == "" || strings.HasSuffix(p, "/") {
		http.NotFound(w, r) // no directory listings
		return
	}
	r2 := r.Clone(r.Context())
	r2.URL.Path = "/" + p
	s.assets.ServeHTTP(w, r2)
}

func (s *Server) handleMedia(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("file")
	setCommonSecurityHeaders(w, mediaCSP)
	if !mediaName.MatchString(name) {
		s.notFound(w, r)
		return
	}
	f, err := os.Open(filepath.Join(s.cfg.PublicDir(), site.MediaDir, name))
	if err != nil {
		s.notFound(w, r)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		s.notFound(w, r)
		return
	}
	ext := name[strings.LastIndexByte(name, '.')+1:]
	w.Header().Set("Content-Type", mediaTypes[ext])
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	http.ServeContent(w, r, name, st.ModTime(), f)
}

// handlePublic serves the generated pages:
//
//	/             -> public/index.html
//	/feed.xml     -> public/feed.xml
//	/<slug>/      -> public/<slug>/index.html (or 301 to the article's new slug)
//	/<slug>       -> 301 /<slug>/
func (s *Server) handlePublic(w http.ResponseWriter, r *http.Request) {
	setCommonSecurityHeaders(w, publicCSP)
	p := r.URL.Path
	switch p {
	case "/":
		s.serveGenerated(w, r, "index.html", "text/html; charset=utf-8")
		return
	case "/feed.xml":
		s.serveGenerated(w, r, "feed.xml", "application/atom+xml; charset=utf-8")
		return
	}
	trailing := strings.HasSuffix(p, "/")
	sl := strings.TrimSuffix(strings.TrimPrefix(p, "/"), "/")
	if slug.Validate(sl) != nil {
		s.notFound(w, r)
		return
	}
	rel := filepath.Join(filepath.FromSlash(sl), "index.html")
	if _, err := os.Stat(filepath.Join(s.cfg.PublicDir(), rel)); err == nil {
		if !trailing {
			http.Redirect(w, r, "/"+sl+"/", http.StatusMovedPermanently)
			return
		}
		s.serveGenerated(w, r, rel, "text/html; charset=utf-8")
		return
	}
	if a, ok := s.protectedArticle(r, sl); ok {
		if !trailing {
			http.Redirect(w, r, "/"+sl+"/", http.StatusMovedPermanently)
			return
		}
		s.serveProtected(w, r, a)
		return
	}
	newSlug, err := s.db.ResolveRedirect(r.Context(), sl)
	if err == nil && newSlug != sl {
		http.Redirect(w, r, "/"+newSlug+"/", http.StatusMovedPermanently)
		return
	}
	if err != nil && !errors.Is(err, db.ErrNotFound) {
		s.log.Error("resolve redirect", "err", err)
	}
	s.notFound(w, r)
}

func (s *Server) serveGenerated(w http.ResponseWriter, r *http.Request, rel, contentType string) {
	f, err := os.Open(filepath.Join(s.cfg.PublicDir(), rel))
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			s.log.Error("open generated file", "err", err, "file", rel)
		}
		s.notFound(w, r)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		s.notFound(w, r)
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "public, max-age=0, must-revalidate")
	http.ServeContent(w, r, rel, st.ModTime(), f)
}

func (s *Server) notFound(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusNotFound)
	w.Write(s.site.RenderNotFound())
}
