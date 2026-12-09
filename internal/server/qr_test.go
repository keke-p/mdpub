package server

import (
	"image/png"
	"net/http"
	"net/url"
	"strings"
	"testing"

	qrcode "github.com/skip2/go-qrcode"
)

func TestQRPNGModulesAreWholePixels(t *testing.T) {
	const text = "https://p.example.com/notes/hello/"
	code, err := qrcode.New(text, qrcode.Medium)
	if err != nil {
		t.Fatal(err)
	}
	bm := code.Bitmap()
	for _, size := range []int{64, 100, 256, 1000} {
		data, err := qrPNG(text, size)
		if err != nil {
			t.Fatal(err)
		}
		img, err := png.Decode(strings.NewReader(string(data)))
		if err != nil {
			t.Fatal(err)
		}
		if b := img.Bounds(); b.Dx() != size || b.Dy() != size {
			t.Fatalf("size %d: got %v", size, b)
		}
		scale := size / len(bm)
		off := (size - len(bm)*scale) / 2
		// Sample every pixel of every module and compare with the bitmap.
		for my, row := range bm {
			for mx, want := range row {
				for dy := 0; dy < scale; dy++ {
					for dx := 0; dx < scale; dx++ {
						r, _, _, _ := img.At(off+mx*scale+dx, off+my*scale+dy).RGBA()
						if got := r == 0; got != want {
							t.Fatalf("size %d: module (%d,%d) pixel (%d,%d) black=%v want %v", size, mx, my, dx, dy, got, want)
						}
					}
				}
			}
		}
	}
}

func TestQRFilename(t *testing.T) {
	for in, want := range map[string]string{
		"/":                    "qr-top-256.png",
		"/notes/hello/":        "qr-notes-hello-256.png",
		"/a_b/c-d/":            "qr-a_b-c-d-256.png",
		`/x"y/`:                "qr-x-y-256.png",
		"/%E6%97%A5%E6%9C%AC/": "qr--E6-97-A5-E6-9C-AC-256.png",
	} {
		if got := qrFilename(in, 256); got != want {
			t.Errorf("qrFilename(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestQREndpoint(t *testing.T) {
	e := newEnv(t)
	// Requires login.
	resp, _ := e.get("/_admin/qr?path=/")
	if resp.StatusCode == 200 {
		t.Fatalf("unauthenticated QR: %d", resp.StatusCode)
	}
	e.login()

	resp, body := e.get("/_admin/qr?path=" + url.QueryEscape("/notes/hello/") + "&size=300")
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "image/png" {
		t.Fatalf("QR: %d %s %s", resp.StatusCode, resp.Header.Get("Content-Type"), body)
	}
	img, err := png.Decode(strings.NewReader(body))
	if err != nil || img.Bounds().Dx() != 300 {
		t.Fatalf("decode: %v %v", err, img)
	}
	if cd := resp.Header.Get("Content-Disposition"); cd != "" {
		t.Errorf("unexpected Content-Disposition %q", cd)
	}
	// Same content as encoding BASE_URL + path directly.
	want, _ := qrPNG("https://p.example.com/notes/hello/", 300)
	if body != string(want) {
		t.Error("QR does not encode BASE_URL + path")
	}

	resp, _ = e.get("/_admin/qr?path=/notes/hello/&download=1")
	if cd := resp.Header.Get("Content-Disposition"); cd != `attachment; filename="qr-notes-hello-256.png"` {
		t.Errorf("Content-Disposition = %q", cd)
	}

	for _, q := range []string{
		"", "path=", "path=notes", "path=//evil.example/", "path=https://evil.example/",
		"path=/&size=10", "path=/&size=5000", "path=/&size=abc", "path=/" + strings.Repeat("a", 2000),
	} {
		resp, _ := e.get("/_admin/qr?" + q)
		if resp.StatusCode != 400 {
			t.Errorf("GET /_admin/qr?%s: %d, want 400", q, resp.StatusCode)
		}
	}
}

func TestPublicArticleQRScript(t *testing.T) {
	e := newEnv(t)
	e.login()
	resp, body := e.saveArticle("/_admin/articles", map[string]string{
		"title": "Links", "slug": "notes/links", "status": "published",
		"body": "See [example](https://example.com/) and <https://example.org/x>.",
	})
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("create: %d %s", resp.StatusCode, body)
	}
	html, ok := e.publicFile("notes/links/index.html")
	if !ok {
		t.Fatal("article not generated")
	}
	if !strings.Contains(html, `<script defer src="/_assets/public/qr.js?v=`) {
		t.Error("article page does not load qr.js")
	}
	// The QR buttons are added client-side, so the stored HTML (and the feed
	// built from the same render) stays free of them.
	if strings.Contains(html, "qr-btn") {
		t.Error("generated HTML contains QR buttons")
	}
	for _, p := range []string{"/_assets/public/qr.js", "/_assets/vendor/qrcode-generator/qrcode.js"} {
		resp, body := e.get(p)
		if resp.StatusCode != 200 || !strings.Contains(resp.Header.Get("Content-Type"), "javascript") || len(body) == 0 {
			t.Errorf("GET %s: %d %s", p, resp.StatusCode, resp.Header.Get("Content-Type"))
		}
	}
}
