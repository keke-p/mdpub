// Package site generates the static public pages under DATA_DIR/public.
package site

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"mdpub/internal/config"
	"mdpub/internal/db"
	"mdpub/internal/markdown"
	"mdpub/internal/slug"
	"mdpub/web"
)

// FeedLimit is the number of entries in the Atom feed.
const FeedLimit = 20

const metaVersionKey = "site_version"

// MediaDir is the public sub-directory holding uploaded images.
const MediaDir = "_media"

// Site renders and writes the public pages.
type Site struct {
	cfg       *config.Config
	db        *db.DB
	md        *markdown.Renderer
	tmpl      *template.Template
	log       *slog.Logger
	publicDir string
	version   string

	mu sync.Mutex // serialises all writes to publicDir
}

// New prepares the generator.
func New(cfg *config.Config, database *db.DB, md *markdown.Renderer, log *slog.Logger) (*Site, error) {
	tmpl, err := template.ParseFS(web.FS, "templates/public/*.html")
	if err != nil {
		return nil, err
	}
	css, err := markdown.HighlightCSS()
	if err != nil {
		return nil, err
	}
	// Anything that changes the generated output is part of the version.
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%s\x00%s\x00%s\x00%t\x00", web.Digest(), markdown.Version, cfg.BaseURL, cfg.SiteTitle, cfg.AllowRawHTML)
	h.Write(css)
	return &Site{
		cfg:       cfg,
		db:        database,
		md:        md,
		tmpl:      tmpl,
		log:       log,
		publicDir: cfg.PublicDir(),
		version:   hex.EncodeToString(h.Sum(nil)),
	}, nil
}

// Version identifies templates + assets + renderer + output-affecting settings.
func (s *Site) Version() string { return s.version }

// AssetVersion is a short cache-busting token for asset URLs.
func (s *Site) AssetVersion() string { return s.version[:12] }

// ArticleURL returns the absolute public URL of a slug.
func (s *Site) ArticleURL(sl string) string { return s.cfg.BaseURL + "/" + sl + "/" }

// EnsureDirs creates the public directory tree.
func (s *Site) EnsureDirs() error {
	return os.MkdirAll(filepath.Join(s.publicDir, MediaDir), 0o755)
}

// RebuildIfNeeded runs a full rebuild when the version differs from the
// one recorded at the last build.
func (s *Site) RebuildIfNeeded(ctx context.Context) (bool, error) {
	prev, err := s.db.GetMeta(ctx, metaVersionKey)
	if err != nil {
		return false, err
	}
	if prev == s.version {
		return false, nil
	}
	return true, s.RebuildAll(ctx)
}

// hasStaticPage reports whether the article is written to the public
// directory. Password-protected articles never are: the server renders them
// on demand after checking the password, so they cannot be read by anyone
// serving or copying DATA_DIR/public.
func hasStaticPage(a *db.Article) bool { return a != nil && a.IsPublished() && !a.IsProtected() }

// RebuildAll regenerates every published article, the index and the feed,
// and removes pages of articles that are no longer published.
func (s *Site) RebuildAll(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	start := time.Now()
	if err := s.EnsureDirs(); err != nil {
		return err
	}
	articles, err := s.db.ListPublished(ctx)
	if err != nil {
		return err
	}
	keep := map[string]bool{}
	for _, a := range articles {
		if !hasStaticPage(a) {
			continue
		}
		if err := s.writeArticle(a); err != nil {
			return fmt.Errorf("article %q: %w", a.Slug, err)
		}
		keep[a.Slug] = true
	}
	if err := s.removeStale(keep); err != nil {
		return err
	}
	if err := s.writeIndexAndFeed(ctx); err != nil {
		return err
	}
	if err := s.db.SetMeta(ctx, metaVersionKey, s.version); err != nil {
		return err
	}
	s.log.Info("rebuilt site", "articles", len(articles), "duration", time.Since(start).String())
	return nil
}

// ArticleSaved updates the public files after an article was created or
// updated. prev is the state before the change (nil for a new article).
func (s *Site) ArticleSaved(ctx context.Context, prev, cur *db.Article) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	hadPage := hasStaticPage(prev)
	if hadPage && (!hasStaticPage(cur) || prev.Slug != cur.Slug) {
		if err := s.removeArticle(prev.Slug); err != nil {
			return err
		}
	}
	if hasStaticPage(cur) {
		if err := s.writeArticle(cur); err != nil {
			return err
		}
	}
	if (prev != nil && prev.IsListed()) || cur.IsListed() {
		return s.writeIndexAndFeed(ctx)
	}
	return nil
}

// ArticleDeleted removes the public files of a deleted article.
func (s *Site) ArticleDeleted(ctx context.Context, prev *db.Article) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.removeArticle(prev.Slug); err != nil {
		return err
	}
	if prev.IsListed() {
		return s.writeIndexAndFeed(ctx)
	}
	return nil
}

// RenderArticle renders an article page (used to serve protected articles,
// which are not written to disk).
func (s *Site) RenderArticle(a *db.Article) ([]byte, error) { return s.renderArticle(a) }

// RenderProtected renders the password form for a protected article. It
// reveals nothing about the article but its URL.
func (s *Site) RenderProtected(a *db.Article, errMsg string) ([]byte, error) {
	var buf bytes.Buffer
	err := s.tmpl.ExecuteTemplate(&buf, "protected.html", protectedPage{pageData: s.base(s.ArticleURL(a.Slug)), Error: errMsg})
	return buf.Bytes(), err
}

type protectedPage struct {
	pageData
	Error string
}

// Render renders Markdown with the site's renderer (also used for previews).
func (s *Site) Render(body string) (*markdown.Result, error) { return s.md.Render(body) }

type pageData struct {
	SiteTitle    string
	AssetVersion string
	URL          string
}

type articlePage struct {
	pageData
	Title       string
	Description string
	OGImage     string
	Content     template.HTML
	PublishedAt time.Time
	UpdatedAt   time.Time
	ShowUpdated bool
	HasMermaid  bool
	HasMath     bool
	NoIndex     bool // unlisted: keep search engines away
}

func (s *Site) base(url string) pageData {
	return pageData{SiteTitle: s.cfg.SiteTitle, AssetVersion: s.AssetVersion(), URL: url}
}

// absURL turns a root-relative URL into an absolute one using BASE_URL.
func (s *Site) absURL(u string) string {
	switch {
	case strings.HasPrefix(u, "https://"), strings.HasPrefix(u, "http://"):
		return u
	case strings.HasPrefix(u, "/") && !strings.HasPrefix(u, "//"):
		return s.cfg.BaseURL + u
	}
	return ""
}

func (s *Site) renderArticle(a *db.Article) ([]byte, error) {
	res, err := s.md.Render(a.Body)
	if err != nil {
		return nil, err
	}
	local := func(t time.Time) time.Time { return t.In(time.Local) }
	p := articlePage{
		pageData:    s.base(s.ArticleURL(a.Slug)),
		Title:       a.Title,
		Description: a.Description,
		OGImage:     s.absURL(res.FirstImage),
		Content:     template.HTML(res.HTML), // produced by our renderer (raw HTML disabled unless ALLOW_RAW_HTML)
		PublishedAt: local(a.PublishedAt),
		UpdatedAt:   local(a.UpdatedAt),
		ShowUpdated: local(a.UpdatedAt).Format("2006-01-02") != local(a.PublishedAt).Format("2006-01-02"),
		HasMermaid:  res.HasMermaid,
		HasMath:     res.HasMath,
		NoIndex:     a.IsUnlisted(),
	}
	var buf bytes.Buffer
	if err := s.tmpl.ExecuteTemplate(&buf, "article.html", p); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// RenderNotFound renders the 404 page.
func (s *Site) RenderNotFound() []byte {
	var buf bytes.Buffer
	if err := s.tmpl.ExecuteTemplate(&buf, "404.html", s.base(s.cfg.BaseURL+"/")); err != nil {
		return []byte("404 Not Found")
	}
	return buf.Bytes()
}

// articlePath returns DATA_DIR/public/<slug>/index.html, refusing invalid slugs.
func (s *Site) articlePath(sl string) (string, error) {
	if err := slug.Validate(sl); err != nil {
		return "", fmt.Errorf("refusing to write invalid slug %q: %w", sl, err)
	}
	return filepath.Join(s.publicDir, filepath.FromSlash(sl), "index.html"), nil
}

func (s *Site) writeArticle(a *db.Article) error {
	path, err := s.articlePath(a.Slug)
	if err != nil {
		return err
	}
	b, err := s.renderArticle(a)
	if err != nil {
		return err
	}
	return WriteFileAtomic(path, b)
}

func (s *Site) removeArticle(sl string) error {
	path, err := s.articlePath(sl)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	s.pruneEmptyDirs(filepath.Dir(path))
	return nil
}

// pruneEmptyDirs removes empty directories from dir up to (not including) publicDir.
func (s *Site) pruneEmptyDirs(dir string) {
	root := filepath.Clean(s.publicDir)
	for dir = filepath.Clean(dir); dir != root && strings.HasPrefix(dir, root+string(filepath.Separator)); dir = filepath.Dir(dir) {
		if os.Remove(dir) != nil { // fails when not empty
			return
		}
	}
}

// removeStale deletes article pages whose slug is not in keep.
func (s *Site) removeStale(keep map[string]bool) error {
	var stale []string
	err := filepath.WalkDir(s.publicDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(s.publicDir, path)
		if d.IsDir() {
			if rel == MediaDir {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Name() != "index.html" || rel == "index.html" {
			return nil
		}
		sl := filepath.ToSlash(filepath.Dir(rel))
		if !keep[sl] {
			stale = append(stale, sl)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, sl := range stale {
		if slug.Validate(sl) != nil {
			continue // not ours
		}
		s.log.Info("removing stale page", "slug", sl)
		if err := s.removeArticle(sl); err != nil {
			return err
		}
	}
	return nil
}

type indexPage struct {
	pageData
	Articles []*indexEntry
}

type indexEntry struct {
	Slug, Title, Description string
	PublishedAt              time.Time
}

func (s *Site) writeIndexAndFeed(ctx context.Context) error {
	articles, err := s.db.ListListed(ctx, 0)
	if err != nil {
		return err
	}
	p := indexPage{pageData: s.base(s.cfg.BaseURL + "/")}
	for _, a := range articles {
		p.Articles = append(p.Articles, &indexEntry{Slug: a.Slug, Title: a.Title, Description: a.Description, PublishedAt: a.PublishedAt.In(time.Local)})
	}
	var buf bytes.Buffer
	if err := s.tmpl.ExecuteTemplate(&buf, "index.html", p); err != nil {
		return err
	}
	if err := WriteFileAtomic(filepath.Join(s.publicDir, "index.html"), buf.Bytes()); err != nil {
		return err
	}
	if len(articles) > FeedLimit {
		articles = articles[:FeedLimit]
	}
	feed, err := s.buildFeed(articles)
	if err != nil {
		return err
	}
	return WriteFileAtomic(filepath.Join(s.publicDir, "feed.xml"), feed)
}

var rootRelAttr = regexp.MustCompile(`(\s(?:src|href)=")/([^/"])`)

// absolutize rewrites root-relative src/href attributes to absolute URLs
// (feed readers do not know the page's origin).
func (s *Site) absolutize(html string) string {
	return rootRelAttr.ReplaceAllString(html, "${1}"+s.cfg.BaseURL+"/${2}")
}

// WriteFileAtomic writes data to a temporary file in the same directory
// and renames it over path.
func WriteFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	ok := false
	defer func() {
		if !ok {
			os.Remove(tmp)
		}
	}()
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	ok = true
	return nil
}
