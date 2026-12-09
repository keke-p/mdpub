package markdown

import (
	"strings"
	"testing"
)

func render(t *testing.T, opts Options, src string) *Result {
	t.Helper()
	res, err := New(opts).Render(src)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func mustContain(t *testing.T, html string, subs ...string) {
	t.Helper()
	for _, s := range subs {
		if !strings.Contains(html, s) {
			t.Errorf("output does not contain %q:\n%s", s, html)
		}
	}
}

func mustNotContain(t *testing.T, html string, subs ...string) {
	t.Helper()
	for _, s := range subs {
		if strings.Contains(html, s) {
			t.Errorf("output unexpectedly contains %q:\n%s", s, html)
		}
	}
}

func TestMermaid(t *testing.T) {
	res := render(t, Options{}, "```mermaid\ngraph TD\n  A-->B<C\n```\n")
	if !res.HasMermaid {
		t.Error("HasMermaid = false")
	}
	if res.HasMath {
		t.Error("HasMath = true")
	}
	mustContain(t, res.HTML, `<pre class="mermaid">graph TD`, `A--&gt;B&lt;C`)
	mustNotContain(t, res.HTML, "chroma", "<code")
}

func TestNoMermaidNoMath(t *testing.T) {
	res := render(t, Options{}, "# Title\n\nplain text\n")
	if res.HasMermaid || res.HasMath {
		t.Errorf("flags = %v %v, want false", res.HasMermaid, res.HasMath)
	}
}

func TestMath(t *testing.T) {
	src := "Inline $a_1 * b_2 * c$ and more.\n\n$$\n\\sum_{i=1}^{n} x_i^2 < \\infty\n$$\n"
	res := render(t, Options{}, src)
	if !res.HasMath {
		t.Fatal("HasMath = false")
	}
	// Underscores and asterisks must survive (no <em>), and TeX is escaped.
	mustContain(t, res.HTML,
		`<span class="math math-inline">a_1 * b_2 * c</span>`,
		`<div class="math math-display">\sum_{i=1}^{n} x_i^2 &lt; \infty</div>`)
	mustNotContain(t, res.HTML, "<em>", "$")
}

func TestMathInsideCodeIsNotMath(t *testing.T) {
	res := render(t, Options{}, "`$x$`\n\n```\n$$y$$\n```\n")
	if res.HasMath {
		t.Errorf("HasMath = true for code:\n%s", res.HTML)
	}
}

func TestCodeHighlight(t *testing.T) {
	res := render(t, Options{}, "```go\nfunc main() { fmt.Println(\"<hi>\") }\n```\n")
	mustContain(t, res.HTML, `<pre class="chroma">`, `<span class="kd">func</span>`, `&lt;hi&gt;`)
	mustNotContain(t, res.HTML, "style=")
}

func TestUnknownLanguageStillEscaped(t *testing.T) {
	res := render(t, Options{}, "```nosuchlang\n<script>alert(1)</script>\n```\n")
	mustContain(t, res.HTML, "&lt;script&gt;")
	mustNotContain(t, res.HTML, "<script>")
}

func TestGFM(t *testing.T) {
	src := "| a | b |\n|---|---|\n| 1 | 2 |\n\n~~gone~~\n\n- [x] done\n- [ ] todo\n\nhttps://example.com\n\nnote[^1]\n\n[^1]: footnote text\n"
	res := render(t, Options{}, src)
	mustContain(t, res.HTML,
		"<table>", "<td>1</td>",
		"<del>gone</del>",
		`<input checked="" disabled="" type="checkbox">`,
		`<a href="https://example.com">https://example.com</a>`,
		`class="footnote-ref"`, "footnote text")
}

func TestHeadingIDs(t *testing.T) {
	src := "# 日本語の見出し\n\n## Hello, World!\n\n## Hello, World!\n\n### 設定（環境変数）\n\n### !!!\n"
	res := render(t, Options{}, src)
	mustContain(t, res.HTML,
		`<h1 id="日本語の見出し">`,
		`<h2 id="hello-world">`,
		`<h2 id="hello-world-1">`,
		`<h3 id="設定環境変数">`,
		`<h3 id="section">`)
	// Stable across renders.
	if again := render(t, Options{}, src); again.HTML != res.HTML {
		t.Error("rendering is not deterministic")
	}
}

func TestRawHTML(t *testing.T) {
	src := "<script>alert(1)</script>\n\n<b>bold</b> [x](javascript:alert(1))\n"
	res := render(t, Options{}, src)
	mustNotContain(t, res.HTML, "<script>", "<b>", "javascript:")

	res = render(t, Options{AllowRawHTML: true}, src)
	mustContain(t, res.HTML, "<script>alert(1)</script>", "<b>bold</b>")
}

func TestFirstImage(t *testing.T) {
	res := render(t, Options{}, "text\n\n![a](/_media/one.png)\n\n![b](/_media/two.png)\n")
	if res.FirstImage != "/_media/one.png" {
		t.Errorf("FirstImage = %q", res.FirstImage)
	}
	mustContain(t, res.HTML, `loading="lazy"`)
}

func TestHighlightCSS(t *testing.T) {
	css, err := HighlightCSS()
	if err != nil {
		t.Fatal(err)
	}
	s := string(css)
	mustContain(t, s, ".chroma .kd", "@media (prefers-color-scheme: dark)")
}
