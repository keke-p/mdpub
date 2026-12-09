package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"mdpub/internal/auth"
	"mdpub/internal/config"
	"mdpub/internal/db"
	"mdpub/internal/markdown"
	"mdpub/internal/site"
)

const (
	testUser = "admin"
	testPass = "correct horse battery staple"
)

var passHash = func() string {
	h, err := auth.HashPassword(testPass)
	if err != nil {
		panic(err)
	}
	return h
}()

type env struct {
	t      *testing.T
	cfg    *config.Config
	db     *db.DB
	site   *site.Site
	srv    *Server
	ts     *httptest.Server
	client *http.Client
	csrf   string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	dir := t.TempDir()
	cfg := &config.Config{
		BaseURL:           "https://p.example.com",
		DataDir:           dir,
		AdminUser:         testUser,
		AdminPasswordHash: passHash,
		SiteTitle:         "Test Site",
		MaxUploadBytes:    1 << 20,
		ImageMaxEdge:      2000,
	}
	ctx := context.Background()
	database, err := db.Open(ctx, cfg.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	st, err := site.New(cfg, database, markdown.New(markdown.Options{}), log)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.RebuildIfNeeded(ctx); err != nil {
		t.Fatal(err)
	}
	srv, err := New(cfg, database, st, log)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewTLSServer(srv.Handler())
	t.Cleanup(ts.Close)
	client := ts.Client()
	client.Jar, _ = cookiejar.New(nil)
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &env{t: t, cfg: cfg, db: database, site: st, srv: srv, ts: ts, client: client}
}

func (e *env) do(req *http.Request) (*http.Response, string) {
	e.t.Helper()
	resp, err := e.client.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

func (e *env) get(path string) (*http.Response, string) {
	e.t.Helper()
	req, _ := http.NewRequest("GET", e.ts.URL+path, nil)
	return e.do(req)
}

func (e *env) postForm(path string, form url.Values) (*http.Response, string) {
	e.t.Helper()
	req, _ := http.NewRequest("POST", e.ts.URL+path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return e.do(req)
}

var hiddenCSRF = regexp.MustCompile(`name="csrf_token" value="([^"]+)"`)

func (e *env) login() {
	e.t.Helper()
	_, body := e.get("/_admin/login")
	m := hiddenCSRF.FindStringSubmatch(body)
	if m == nil {
		e.t.Fatal("no login csrf token")
	}
	resp, body := e.postForm("/_admin/login", url.Values{"csrf_token": {m[1]}, "username": {testUser}, "password": {testPass}})
	if resp.StatusCode != http.StatusSeeOther {
		e.t.Fatalf("login status %d: %s", resp.StatusCode, body)
	}
	_, body = e.get("/_admin/")
	m = hiddenCSRF.FindStringSubmatch(body)
	if m == nil {
		e.t.Fatal("no session csrf token")
	}
	e.csrf = m[1]
}

func (e *env) saveArticle(path string, fields map[string]string) (*http.Response, string) {
	e.t.Helper()
	form := url.Values{"csrf_token": {e.csrf}}
	for k, v := range fields {
		form.Set(k, v)
	}
	return e.postForm(path, form)
}

func (e *env) publicFile(rel string) (string, bool) {
	b, err := os.ReadFile(filepath.Join(e.cfg.PublicDir(), filepath.FromSlash(rel)))
	return string(b), err == nil
}

func TestHealth(t *testing.T) {
	e := newEnv(t)
	resp, body := e.get("/_health")
	if resp.StatusCode != 200 || !strings.Contains(body, `"ok"`) {
		t.Errorf("health: %d %s", resp.StatusCode, body)
	}
}

func TestLoginLogout(t *testing.T) {
	e := newEnv(t)

	resp, _ := e.get("/_admin/")
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/_admin/login" {
		t.Fatalf("unauthenticated admin: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}

	loginToken := func() string {
		_, body := e.get("/_admin/login")
		return hiddenCSRF.FindStringSubmatch(body)[1]
	}

	// Missing login CSRF token.
	resp, _ = e.postForm("/_admin/login", url.Values{"username": {testUser}, "password": {testPass}})
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("login without csrf: %d", resp.StatusCode)
	}
	// Token from a different cookie (e.g. another browser) is refused.
	stale := loginToken()
	loginToken()
	resp, _ = e.postForm("/_admin/login", url.Values{"csrf_token": {stale}, "username": {testUser}, "password": {testPass}})
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("login with stale csrf: %d", resp.StatusCode)
	}
	resp, _ = e.postForm("/_admin/login", url.Values{"csrf_token": {loginToken()}, "username": {testUser}, "password": {"nope"}})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("wrong password: %d", resp.StatusCode)
	}
	resp, _ = e.postForm("/_admin/login", url.Values{"csrf_token": {loginToken()}, "username": {"someone"}, "password": {testPass}})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("wrong user: %d", resp.StatusCode)
	}

	resp, _ = e.postForm("/_admin/login", url.Values{"csrf_token": {loginToken()}, "username": {testUser}, "password": {testPass}})
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("login: %d", resp.StatusCode)
	}
	var sc *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == sessionCookie {
			sc = c
		}
	}
	if sc == nil {
		t.Fatal("no session cookie")
	}
	if !sc.HttpOnly || !sc.Secure || sc.SameSite != http.SameSiteLaxMode || sc.Path != "/_admin" || sc.MaxAge != int(SessionTTL.Seconds()) {
		t.Errorf("bad cookie attributes: %+v", sc)
	}
	// Only the hash of the token is stored.
	if _, err := e.db.GetSession(context.Background(), sc.Value); err == nil {
		t.Error("raw session token found in database")
	}

	_, body := e.get("/_admin/")
	e.csrf = hiddenCSRF.FindStringSubmatch(body)[1]
	resp, _ = e.get("/_admin/")
	if resp.StatusCode != 200 {
		t.Fatalf("admin after login: %d", resp.StatusCode)
	}
	if resp.Header.Get("Content-Security-Policy") == "" || resp.Header.Get("Cache-Control") != "no-store" {
		t.Error("missing admin headers")
	}

	// Logout requires CSRF too.
	resp, _ = e.postForm("/_admin/logout", url.Values{})
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("logout without csrf: %d", resp.StatusCode)
	}
	resp, _ = e.postForm("/_admin/logout", url.Values{"csrf_token": {e.csrf}})
	if resp.StatusCode != http.StatusSeeOther {
		t.Errorf("logout: %d", resp.StatusCode)
	}
	// The old cookie value no longer works even if replayed.
	req, _ := http.NewRequest("GET", e.ts.URL+"/_admin/", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: sc.Value})
	resp, _ = e.do(req)
	if resp.StatusCode != http.StatusSeeOther {
		t.Errorf("session still valid after logout: %d", resp.StatusCode)
	}
}

func TestLoginRateLimit(t *testing.T) {
	e := newEnv(t)
	attempt := func(pass string) int {
		_, body := e.get("/_admin/login")
		token := hiddenCSRF.FindStringSubmatch(body)[1]
		resp, _ := e.postForm("/_admin/login", url.Values{"csrf_token": {token}, "username": {testUser}, "password": {pass}})
		return resp.StatusCode
	}
	for i := 0; i < 5; i++ {
		if got := attempt("wrong"); got != http.StatusUnauthorized {
			t.Fatalf("attempt %d: %d", i, got)
		}
	}
	if got := attempt(testPass); got != http.StatusTooManyRequests {
		t.Errorf("after 5 failures: %d, want 429", got)
	}
}

func TestCSRFRequired(t *testing.T) {
	e := newEnv(t)
	fields := url.Values{"title": {"T"}, "slug": {"t"}, "status": {"draft"}, "body": {"x"}}

	// No session at all.
	resp, _ := e.postForm("/_admin/articles", fields)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("no session: %d", resp.StatusCode)
	}

	e.login()
	for name, tok := range map[string]string{"missing": "", "wrong": "abc"} {
		f := url.Values{}
		for k, v := range fields {
			f[k] = v
		}
		if tok != "" {
			f.Set("csrf_token", tok)
		}
		resp, _ := e.postForm("/_admin/articles", f)
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("%s csrf: %d", name, resp.StatusCode)
		}
	}
	// Header token works (used by fetch requests).
	req, _ := http.NewRequest("POST", e.ts.URL+"/_admin/preview", strings.NewReader("body=hi"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, body := e.do(req)
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(body, "error") {
		t.Errorf("preview without csrf: %d %s", resp.StatusCode, body)
	}
	req, _ = http.NewRequest("POST", e.ts.URL+"/_admin/preview", strings.NewReader("body="+url.QueryEscape("# Hi\n\n$x$")))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("X-CSRF-Token", e.csrf)
	resp, body = e.do(req)
	var pv struct {
		HTML    string `json:"html"`
		HasMath bool   `json:"hasMath"`
	}
	if resp.StatusCode != 200 || json.Unmarshal([]byte(body), &pv) != nil || !strings.Contains(pv.HTML, `<h1 id="hi">Hi</h1>`) || !pv.HasMath {
		t.Errorf("preview: %d %s", resp.StatusCode, body)
	}
	// Unknown admin POST endpoints also require CSRF.
	resp, _ = e.postForm("/_admin/nonexistent", url.Values{})
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("unknown endpoint without csrf: %d", resp.StatusCode)
	}
}

func TestPublishLifecycle(t *testing.T) {
	e := newEnv(t)
	e.login()

	// Draft: nothing is written.
	resp, body := e.saveArticle("/_admin/articles", map[string]string{
		"title": "Hello <World>", "slug": "notes/hello", "status": "draft", "description": "desc & more",
		"body": "# 見出し\n\n![img](/_media/abc.png)\n\n```mermaid\ngraph TD; A-->B\n```\n",
	})
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("create: %d %s", resp.StatusCode, body)
	}
	edit := resp.Header.Get("Location")
	edit = edit[:strings.Index(edit, "?")]
	if _, ok := e.publicFile("notes/hello/index.html"); ok {
		t.Error("draft was published")
	}
	if resp, _ := e.get("/notes/hello/"); resp.StatusCode != 404 {
		t.Errorf("draft visible: %d", resp.StatusCode)
	}

	// Duplicate slug.
	resp, _ = e.saveArticle("/_admin/articles", map[string]string{"title": "x", "slug": "notes/hello", "status": "draft"})
	if resp.StatusCode != http.StatusConflict {
		t.Errorf("duplicate slug: %d", resp.StatusCode)
	}
	// Invalid slug.
	resp, _ = e.saveArticle("/_admin/articles", map[string]string{"title": "x", "slug": "_admin/x", "status": "draft"})
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("invalid slug: %d", resp.StatusCode)
	}

	// Publish.
	fields := map[string]string{
		"title": "Hello <World>", "slug": "notes/hello", "status": "published", "description": "desc & more",
		"body": "# 見出し\n\n![img](/_media/abc.png)\n\n```mermaid\ngraph TD; A-->B\n```\n",
	}
	resp, body = e.saveArticle(edit, fields)
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("publish: %d %s", resp.StatusCode, body)
	}
	page, ok := e.publicFile("notes/hello/index.html")
	if !ok {
		t.Fatal("article not written")
	}
	for _, want := range []string{
		"<title>Hello &lt;World&gt; | Test Site</title>",
		`<meta name="description" content="desc &amp; more">`,
		`<link rel="canonical" href="https://p.example.com/notes/hello/">`,
		`<meta property="og:url" content="https://p.example.com/notes/hello/">`,
		`<meta property="og:image" content="https://p.example.com/_media/abc.png">`,
		`<meta property="og:title" content="Hello &lt;World&gt;">`,
		`<h1 id="見出し">`,
		`<pre class="mermaid">`,
		`/_assets/vendor/mermaid/mermaid.min.js`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("page missing %q", want)
		}
	}
	if strings.Contains(page, "katex") {
		t.Error("KaTeX loaded although the article has no math")
	}

	resp, body = e.get("/notes/hello/")
	if resp.StatusCode != 200 || body != page {
		t.Errorf("GET article: %d", resp.StatusCode)
	}
	for _, h := range []string{"Content-Security-Policy", "X-Content-Type-Options", "Referrer-Policy"} {
		if resp.Header.Get(h) == "" {
			t.Errorf("missing header %s", h)
		}
	}
	if csp := resp.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "script-src 'self'") || strings.Contains(csp, "http") {
		t.Errorf("CSP = %s", csp)
	}
	if resp, _ := e.get("/notes/hello"); resp.StatusCode != 301 || resp.Header.Get("Location") != "/notes/hello/" {
		t.Errorf("no trailing slash: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	_, index := e.get("/")
	if !strings.Contains(index, `href="/notes/hello/"`) || !strings.Contains(index, "desc &amp; more") {
		t.Errorf("index does not list the article:\n%s", index)
	}
	resp, feed := e.get("/feed.xml")
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "application/atom+xml") ||
		!strings.Contains(feed, "<link rel=\"alternate\" type=\"text/html\" href=\"https://p.example.com/notes/hello/\"") ||
		!strings.Contains(feed, "src=&#34;https://p.example.com/_media/abc.png&#34;") {
		t.Errorf("feed:\n%s", feed)
	}

	// Rename: old URL redirects, old file removed.
	fields["slug"] = "notes/hello-renamed"
	if resp, body := e.saveArticle(edit, fields); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("rename: %d %s", resp.StatusCode, body)
	}
	if _, ok := e.publicFile("notes/hello/index.html"); ok {
		t.Error("old page not removed")
	}
	if _, err := os.Stat(filepath.Join(e.cfg.PublicDir(), "notes", "hello")); !os.IsNotExist(err) {
		t.Error("empty directory not pruned")
	}
	if resp, _ := e.get("/notes/hello/"); resp.StatusCode != 301 || resp.Header.Get("Location") != "/notes/hello-renamed/" {
		t.Errorf("redirect: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	// Rename again: the first slug follows to the newest one (no chains).
	fields["slug"] = "final"
	e.saveArticle(edit, fields)
	for _, old := range []string{"/notes/hello/", "/notes/hello-renamed/"} {
		if resp, _ := e.get(old); resp.StatusCode != 301 || resp.Header.Get("Location") != "/final/" {
			t.Errorf("redirect %s: %d %s", old, resp.StatusCode, resp.Header.Get("Location"))
		}
	}
	// A new article may take over an old slug; the redirect then disappears.
	e.saveArticle("/_admin/articles", map[string]string{"title": "Other", "slug": "notes/hello", "status": "published", "body": "other"})
	if resp, _ := e.get("/notes/hello/"); resp.StatusCode != 200 {
		t.Errorf("reused slug: %d", resp.StatusCode)
	}

	// Back to draft: page removed, redirect stops, index updated.
	fields["status"] = "draft"
	e.saveArticle(edit, fields)
	if _, ok := e.publicFile("final/index.html"); ok {
		t.Error("unpublished page still exists")
	}
	if resp, _ := e.get("/notes/hello-renamed/"); resp.StatusCode != 404 {
		t.Errorf("redirect to draft: %d", resp.StatusCode)
	}
	if _, index := e.get("/"); strings.Contains(index, "/final/") {
		t.Error("index still lists the draft")
	}

	// Delete.
	fields["status"] = "published"
	e.saveArticle(edit, fields)
	if _, ok := e.publicFile("final/index.html"); !ok {
		t.Fatal("republish failed")
	}
	resp, _ = e.postForm(edit+"/delete", url.Values{"csrf_token": {e.csrf}})
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("delete: %d", resp.StatusCode)
	}
	if _, ok := e.publicFile("final/index.html"); ok {
		t.Error("deleted page still exists")
	}
	if _, feed := e.get("/feed.xml"); strings.Contains(feed, "/final/") {
		t.Error("feed still lists the deleted article")
	}
	if resp, _ := e.get(edit); resp.StatusCode != 404 {
		t.Errorf("deleted article edit page: %d", resp.StatusCode)
	}
}

func TestSaveJSON(t *testing.T) {
	e := newEnv(t)
	e.login()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range map[string]string{"title": "Math", "slug": "math", "status": "published", "body": "$$\nE=mc^2\n$$\n"} {
		mw.WriteField(k, v)
	}
	mw.Close()
	req, _ := http.NewRequest("POST", e.ts.URL+"/_admin/articles", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-CSRF-Token", e.csrf)
	resp, body := e.do(req)
	var sr saveResponse
	if resp.StatusCode != 200 || json.Unmarshal([]byte(body), &sr) != nil || !sr.Created || sr.PublicURL != "/math/" {
		t.Fatalf("json save: %d %s", resp.StatusCode, body)
	}
	page, _ := e.publicFile("math/index.html")
	if !strings.Contains(page, "katex.min.js") || strings.Contains(page, "mermaid.min.js") {
		t.Error("conditional asset loading is wrong")
	}
}

func upload(e *env, name string, data []byte) (*http.Response, map[string]any) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", name)
	fw.Write(data)
	mw.Close()
	req, _ := http.NewRequest("POST", e.ts.URL+"/_admin/upload", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-CSRF-Token", e.csrf)
	resp, body := e.do(req)
	var m map[string]any
	json.Unmarshal([]byte(body), &m)
	return resp, m
}

func TestUploadAndUnreferencedImages(t *testing.T) {
	e := newEnv(t)
	e.login()
	jpg, err := os.ReadFile("../imageproc/testdata/orientation6.jpg")
	if err != nil {
		t.Fatal(err)
	}
	resp, m := upload(e, "photo.jpg", jpg)
	if resp.StatusCode != 200 {
		t.Fatalf("upload: %d %v", resp.StatusCode, m)
	}
	u, _ := m["url"].(string)
	if !regexp.MustCompile(`^/_media/[0-9a-f]{64}\.jpg$`).MatchString(u) {
		t.Fatalf("url = %q", u)
	}
	// Same image again: same URL, stored once.
	if _, m2 := upload(e, "again.jpg", jpg); m2["url"] != u {
		t.Error("duplicate upload got a different URL")
	}
	imgs, _ := e.db.ListImages(context.Background())
	if len(imgs) != 1 {
		t.Errorf("%d images stored, want 1", len(imgs))
	}

	resp, body := e.get(u)
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "image/jpeg" || strings.Contains(body, "SecretCam") {
		t.Errorf("GET media: %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	if !strings.Contains(resp.Header.Get("Cache-Control"), "immutable") {
		t.Error("media not cacheable")
	}

	// Rejected formats.
	resp, m = upload(e, "x.svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"/>`))
	if resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Errorf("svg upload: %d %v", resp.StatusCode, m)
	}
	resp, _ = upload(e, "big.png", bytes.Repeat([]byte{0}, 2<<20))
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Errorf("oversized upload: %d", resp.StatusCode)
	}

	// Unreferenced -> listed; referenced (even by a draft) -> not listed.
	hash := u[len("/_media/") : len(u)-len(".jpg")]
	if _, page := e.get("/_admin/images"); !strings.Contains(page, hash) {
		t.Error("unreferenced image not listed")
	}
	e.saveArticle("/_admin/articles", map[string]string{"title": "Pic", "slug": "pic", "status": "draft", "body": "![image](" + u + ")"})
	if _, page := e.get("/_admin/images"); strings.Contains(page, hash) {
		t.Error("referenced image listed as unreferenced")
	}
	resp, _ = e.postForm("/_admin/images/"+hash+"/delete", url.Values{"csrf_token": {e.csrf}})
	if resp.StatusCode != http.StatusConflict {
		t.Errorf("deleting referenced image: %d", resp.StatusCode)
	}

	// Remove the reference and delete.
	a, _ := e.db.GetArticleBySlug(context.Background(), "pic")
	e.saveArticle("/_admin/articles/"+itoa(a.ID), map[string]string{"title": "Pic", "slug": "pic", "status": "draft", "body": "no image"})
	resp, _ = e.postForm("/_admin/images/"+hash+"/delete", url.Values{"csrf_token": {e.csrf}})
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("delete image: %d", resp.StatusCode)
	}
	if resp, _ := e.get(u); resp.StatusCode != 404 {
		t.Errorf("deleted image still served: %d", resp.StatusCode)
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func TestRebuild(t *testing.T) {
	e := newEnv(t)
	e.login()
	e.saveArticle("/_admin/articles", map[string]string{"title": "A", "slug": "a", "status": "published", "body": "a"})
	// Simulate lost files and a stray page.
	os.Remove(filepath.Join(e.cfg.PublicDir(), "a", "index.html"))
	os.Remove(filepath.Join(e.cfg.PublicDir(), "feed.xml"))
	stray := filepath.Join(e.cfg.PublicDir(), "stray", "index.html")
	os.MkdirAll(filepath.Dir(stray), 0o755)
	os.WriteFile(stray, []byte("old"), 0o644)

	resp, _ := e.postForm("/_admin/rebuild", url.Values{"csrf_token": {e.csrf}})
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("rebuild: %d", resp.StatusCode)
	}
	if _, ok := e.publicFile("a/index.html"); !ok {
		t.Error("article not regenerated")
	}
	if _, ok := e.publicFile("feed.xml"); !ok {
		t.Error("feed not regenerated")
	}
	if _, ok := e.publicFile("stray/index.html"); ok {
		t.Error("stray page not removed")
	}
	// No leftover temp files.
	filepath.WalkDir(e.cfg.PublicDir(), func(p string, d os.DirEntry, err error) error {
		if strings.HasPrefix(d.Name(), ".tmp-") {
			t.Errorf("temp file left: %s", p)
		}
		return nil
	})
	// Version recorded: no rebuild needed.
	if rebuilt, err := e.site.RebuildIfNeeded(context.Background()); err != nil || rebuilt {
		t.Errorf("RebuildIfNeeded = %v, %v", rebuilt, err)
	}
}

func TestPublicRouting(t *testing.T) {
	e := newEnv(t)
	for _, p := range []string{"/nope/", "/_admin_x/", "/../etc/passwd", "/a/../b/", "/_media/x.png", "/_media/" + strings.Repeat("a", 64) + ".svg"} {
		resp, _ := e.get(p)
		if resp.StatusCode != 404 && resp.StatusCode != 301 && resp.StatusCode != 307 {
			t.Errorf("GET %s: %d", p, resp.StatusCode)
		}
	}
	resp, body := e.get("/")
	if resp.StatusCode != 200 || !strings.Contains(body, "Test Site") {
		t.Errorf("index: %d", resp.StatusCode)
	}
	resp, _ = e.get("/_assets/public/style.css")
	if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/css") {
		t.Errorf("asset: %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	resp, _ = e.get("/_assets/chroma.css?v=1")
	if resp.StatusCode != 200 || !strings.Contains(resp.Header.Get("Cache-Control"), "immutable") {
		t.Errorf("chroma.css: %d", resp.StatusCode)
	}
	resp, _ = e.get("/_assets/vendor/")
	if resp.StatusCode != 404 {
		t.Errorf("directory listing: %d", resp.StatusCode)
	}
}
