package server

import (
	"context"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"testing"
)

// reader is a public visitor with its own cookie jar (no admin session).
type reader struct {
	e      *env
	client *http.Client
}

func (e *env) newReader() *reader {
	c := &http.Client{Transport: e.ts.Client().Transport}
	c.Jar, _ = cookiejar.New(nil)
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &reader{e: e, client: c}
}

func (rd *reader) do(method, path string, form url.Values) (*http.Response, string) {
	rd.e.t.Helper()
	var req *http.Request
	if form != nil {
		req, _ = http.NewRequest(method, rd.e.ts.URL+path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		req, _ = http.NewRequest(method, rd.e.ts.URL+path, nil)
	}
	old := rd.e.client
	rd.e.client = rd.client
	defer func() { rd.e.client = old }()
	return rd.e.do(req)
}

func (rd *reader) get(path string) (*http.Response, string) {
	rd.e.t.Helper()
	return rd.do("GET", path, nil)
}

func (rd *reader) unlock(path, password string) *http.Response {
	rd.e.t.Helper()
	resp, _ := rd.do("POST", path, url.Values{"password": {password}})
	return resp
}

func (e *env) createArticle(fields map[string]string) string {
	e.t.Helper()
	resp, body := e.saveArticle("/_admin/articles", fields)
	if resp.StatusCode != http.StatusSeeOther {
		e.t.Fatalf("create: %d %s", resp.StatusCode, body)
	}
	loc := resp.Header.Get("Location")
	return loc[:strings.Index(loc, "?")]
}

func (e *env) mustUpdate(edit string, fields map[string]string) {
	e.t.Helper()
	if resp, body := e.saveArticle(edit, fields); resp.StatusCode != http.StatusSeeOther {
		e.t.Fatalf("update: %d %s", resp.StatusCode, body)
	}
}

const secretBody = "The secret body text"

func TestUnlistedArticle(t *testing.T) {
	e := newEnv(t)
	e.login()
	e.createArticle(map[string]string{"title": "Listed one", "slug": "listed", "status": "published", "body": "x"})
	e.createArticle(map[string]string{"title": "Hidden one", "slug": "hidden", "status": "unlisted", "body": secretBody})

	page, ok := e.publicFile("hidden/index.html")
	if !ok {
		t.Fatal("unlisted article without password must be a static page")
	}
	if !strings.Contains(page, `<meta name="robots" content="noindex, nofollow">`) {
		t.Error("unlisted page lacks noindex")
	}
	if listed, _ := e.publicFile("listed/index.html"); strings.Contains(listed, "noindex") {
		t.Error("listed page has noindex")
	}
	for _, f := range []string{"index.html", "feed.xml"} {
		b, _ := e.publicFile(f)
		if strings.Contains(b, "Hidden one") || strings.Contains(b, "/hidden/") {
			t.Errorf("%s lists the unlisted article", f)
		}
		if !strings.Contains(b, "Listed one") {
			t.Errorf("%s misses the listed article", f)
		}
	}
	rd := e.newReader()
	if resp, body := rd.get("/hidden/"); resp.StatusCode != 200 || !strings.Contains(body, secretBody) {
		t.Errorf("unlisted page: %d", resp.StatusCode)
	}
	// Admin list marks it.
	if _, body := e.get("/_admin/"); !strings.Contains(body, "badge-unlisted") {
		t.Error("admin list lacks the unlisted badge")
	}
}

func TestProtectedArticle(t *testing.T) {
	e := newEnv(t)
	e.login()
	edit := e.createArticle(map[string]string{
		"title": "Secret title", "slug": "notes/secret", "status": "unlisted", "body": secretBody,
		"description": "secret description", "page_password": "open sesame",
	})
	if _, ok := e.publicFile("notes/secret/index.html"); ok {
		t.Fatal("protected article was written to the public directory")
	}
	for _, f := range []string{"index.html", "feed.xml"} {
		if b, _ := e.publicFile(f); strings.Contains(b, "Secret title") {
			t.Errorf("%s lists the protected article", f)
		}
	}

	rd := e.newReader()
	resp, _ := rd.get("/notes/secret")
	if resp.StatusCode != http.StatusMovedPermanently || resp.Header.Get("Location") != "/notes/secret/" {
		t.Errorf("no trailing slash: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	resp, body := rd.get("/notes/secret/")
	if resp.StatusCode != 200 || !strings.Contains(body, `name="password"`) {
		t.Fatalf("form: %d %s", resp.StatusCode, body)
	}
	for _, leak := range []string{"Secret title", "secret description", secretBody} {
		if strings.Contains(body, leak) {
			t.Errorf("password form leaks %q", leak)
		}
	}
	if cc := resp.Header.Get("Cache-Control"); !strings.Contains(cc, "no-store") {
		t.Errorf("form Cache-Control = %q", cc)
	}
	if csp := resp.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "form-action 'self'") {
		t.Errorf("form CSP = %q", csp)
	}
	if xr := resp.Header.Get("X-Robots-Tag"); !strings.Contains(xr, "noindex") {
		t.Errorf("X-Robots-Tag = %q", xr)
	}

	// Wrong password.
	if resp := rd.unlock("/notes/secret/", "nope"); resp.StatusCode != http.StatusForbidden {
		t.Errorf("wrong password: %d", resp.StatusCode)
	}
	if _, body := rd.get("/notes/secret/"); strings.Contains(body, secretBody) {
		t.Error("readable after wrong password")
	}
	// Right password -> cookie -> content.
	resp = rd.unlock("/notes/secret/", "open sesame")
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/notes/secret/" {
		t.Fatalf("unlock: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	var ck *http.Cookie
	for _, c := range resp.Cookies() {
		if strings.HasPrefix(c.Name, unlockCookiePrefix) {
			ck = c
		}
	}
	if ck == nil || !ck.HttpOnly || !ck.Secure || ck.SameSite != http.SameSiteLaxMode || ck.Path != "/" {
		t.Errorf("unlock cookie = %+v", ck)
	}
	resp, body = rd.get("/notes/secret/")
	if resp.StatusCode != 200 || !strings.Contains(body, secretBody) || !strings.Contains(body, "Secret title") {
		t.Fatalf("unlocked page: %d", resp.StatusCode)
	}
	if cc := resp.Header.Get("Cache-Control"); !strings.Contains(cc, "no-store") {
		t.Errorf("unlocked Cache-Control = %q", cc)
	}
	if !strings.Contains(body, "noindex") {
		t.Error("unlocked page lacks noindex")
	}
	// HEAD works and has no body.
	if resp, body := rd.do("HEAD", "/notes/secret/", nil); resp.StatusCode != 200 || body != "" {
		t.Errorf("HEAD: %d %q", resp.StatusCode, body)
	}

	// A tampered cookie does not unlock.
	other := e.newReader()
	u, _ := url.Parse(e.ts.URL)
	other.client.Jar.SetCookies(u, []*http.Cookie{{Name: ck.Name, Value: ck.Value + "x", Path: "/"}})
	if _, body := other.get("/notes/secret/"); strings.Contains(body, secretBody) {
		t.Error("tampered cookie unlocked the page")
	}
	// A cookie copied to another article id does not unlock that one.
	edit2 := e.createArticle(map[string]string{"title": "Other", "slug": "other", "status": "unlisted", "body": "other body", "page_password": "open sesame"})
	_ = edit2
	other = e.newReader()
	other.client.Jar.SetCookies(u, []*http.Cookie{{Name: unlockCookiePrefix + "2", Value: ck.Value, Path: "/"}})
	if _, body := other.get("/other/"); strings.Contains(body, "other body") {
		t.Error("cookie of article 1 unlocked article 2")
	}

	// Rename: the old URL redirects, the cookie (by id) still works.
	e.mustUpdate(edit, map[string]string{"title": "Secret title", "slug": "notes/secret2", "status": "unlisted", "body": secretBody})
	if resp, _ := rd.get("/notes/secret/"); resp.StatusCode != http.StatusMovedPermanently || resp.Header.Get("Location") != "/notes/secret2/" {
		t.Errorf("old slug: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	if _, body := rd.get("/notes/secret2/"); !strings.Contains(body, secretBody) {
		t.Error("unlock lost after rename (password unchanged)")
	}

	// Changing the password locks everyone out again.
	e.mustUpdate(edit, map[string]string{"title": "Secret title", "slug": "notes/secret2", "status": "unlisted", "body": secretBody, "page_password": "new password"})
	if _, body := rd.get("/notes/secret2/"); strings.Contains(body, secretBody) {
		t.Error("old cookie still valid after password change")
	}
	if resp := rd.unlock("/notes/secret2/", "open sesame"); resp.StatusCode != http.StatusForbidden {
		t.Errorf("old password accepted: %d", resp.StatusCode)
	}
	if resp := rd.unlock("/notes/secret2/", "new password"); resp.StatusCode != http.StatusSeeOther {
		t.Errorf("new password: %d", resp.StatusCode)
	}

	// Saving without a password field keeps the password.
	e.mustUpdate(edit, map[string]string{"title": "Secret title 2", "slug": "notes/secret2", "status": "unlisted", "body": secretBody})
	if _, body := e.newReader().get("/notes/secret2/"); strings.Contains(body, secretBody) {
		t.Error("password dropped by a plain save")
	}

	// Full rebuild does not write the protected page.
	if err := e.site.RebuildAll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.publicFile("notes/secret2/index.html"); ok {
		t.Error("rebuild wrote the protected article")
	}

	// Listed: password inactive, page is static and listed.
	e.mustUpdate(edit, map[string]string{"title": "Secret title 2", "slug": "notes/secret2", "status": "published", "body": secretBody})
	if _, ok := e.publicFile("notes/secret2/index.html"); !ok {
		t.Error("listed article not written")
	}
	if b, _ := e.publicFile("index.html"); !strings.Contains(b, "Secret title 2") {
		t.Error("listed article not in index")
	}
	// Back to unlisted: the stored password applies again and the file goes.
	e.mustUpdate(edit, map[string]string{"title": "Secret title 2", "slug": "notes/secret2", "status": "unlisted", "body": secretBody})
	if _, ok := e.publicFile("notes/secret2/index.html"); ok {
		t.Error("static page left behind after re-protecting")
	}
	if b, _ := e.publicFile("index.html"); strings.Contains(b, "Secret title 2") {
		t.Error("unlisted article still in index")
	}
	if _, body := e.newReader().get("/notes/secret2/"); strings.Contains(body, secretBody) {
		t.Error("stored password not re-applied")
	}

	// Clearing the password makes it a plain unlisted static page.
	e.mustUpdate(edit, map[string]string{"title": "Secret title 2", "slug": "notes/secret2", "status": "unlisted", "body": secretBody, "page_password_clear": "1"})
	if _, ok := e.publicFile("notes/secret2/index.html"); !ok {
		t.Error("unprotected unlisted article not written")
	}
	if _, body := e.newReader().get("/notes/secret2/"); !strings.Contains(body, secretBody) {
		t.Error("cleared password still required")
	}
	// No longer protected: POST is not allowed.
	if resp := e.newReader().unlock("/notes/secret2/", "x"); resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("POST to unprotected page: %d", resp.StatusCode)
	}

	// Draft: gone entirely.
	e.mustUpdate(edit, map[string]string{"title": "Secret title 2", "slug": "notes/secret2", "status": "draft", "body": secretBody, "page_password": "again!"})
	if resp, _ := e.newReader().get("/notes/secret2/"); resp.StatusCode != 404 {
		t.Errorf("draft reachable: %d", resp.StatusCode)
	}
	if resp := e.newReader().unlock("/notes/secret2/", "again!"); resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("POST to draft: %d", resp.StatusCode)
	}
}

func TestProtectedPasswordValidation(t *testing.T) {
	e := newEnv(t)
	e.login()
	resp, _ := e.saveArticle("/_admin/articles", map[string]string{"title": "t", "slug": "short", "status": "unlisted", "page_password": "abc"})
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("short password: %d", resp.StatusCode)
	}
	resp, _ = e.saveArticle("/_admin/articles", map[string]string{"title": "t", "slug": "bad", "status": "secret"})
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("bad status: %d", resp.StatusCode)
	}
}

func TestUnlockRateLimit(t *testing.T) {
	e := newEnv(t)
	e.login()
	e.createArticle(map[string]string{"title": "t", "slug": "rl", "status": "unlisted", "body": secretBody, "page_password": "right pass"})
	rd := e.newReader()
	for i := 0; i < 10; i++ {
		if resp := rd.unlock("/rl/", "wrong"); resp.StatusCode != http.StatusForbidden {
			t.Fatalf("attempt %d: %d", i, resp.StatusCode)
		}
	}
	resp := rd.unlock("/rl/", "right pass")
	if resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") == "" {
		t.Errorf("after 10 failures: %d", resp.StatusCode)
	}
	if _, body := rd.get("/rl/"); strings.Contains(body, secretBody) {
		t.Error("unlocked while rate limited")
	}
}

func TestPostToPublicPaths(t *testing.T) {
	e := newEnv(t)
	rd := e.newReader()
	for _, p := range []string{"/", "/feed.xml", "/nope/", "/_media/x", "/_assets/public/style.css"} {
		if resp := rd.unlock(p, "x"); resp.StatusCode != http.StatusMethodNotAllowed {
			t.Errorf("POST %s: %d", p, resp.StatusCode)
		}
	}
}
