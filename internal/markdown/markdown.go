// Package markdown renders article Markdown to HTML. The same renderer is
// used for the admin preview and for the published pages.
package markdown

import (
	"bytes"
	"strings"

	chromahtml "github.com/alecthomas/chroma/v2/formatters/html"
	"github.com/gohugoio/hugo-goldmark-extensions/passthrough"
	"github.com/yuin/goldmark"
	highlighting "github.com/yuin/goldmark-highlighting/v2"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/renderer/html"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// Version changes whenever the renderer's output changes, so that a new
// binary triggers a full rebuild of the generated pages.
const Version = "1"

// Options configure the renderer.
type Options struct {
	// AllowRawHTML passes raw HTML in Markdown through. Off by default.
	AllowRawHTML bool
}

// Result is a rendered document.
type Result struct {
	HTML       string
	HasMermaid bool   // a ```mermaid block is present
	HasMath    bool   // $...$ or $$...$$ is present
	FirstImage string // destination of the first image, "" if none
}

// Renderer converts Markdown to HTML. It is safe for concurrent use.
type Renderer struct {
	md goldmark.Markdown
}

// New returns a renderer.
func New(opts Options) *Renderer {
	var htmlOpts []renderer.Option
	if opts.AllowRawHTML {
		htmlOpts = append(htmlOpts, html.WithUnsafe())
	}
	md := goldmark.New(
		goldmark.WithExtensions(
			extension.GFM, // tables, strikethrough, task lists, autolinks
			extension.Footnote,
			highlighting.NewHighlighting(
				highlighting.WithFormatOptions(chromahtml.WithClasses(true)),
				highlighting.WithGuessLanguage(false),
			),
			passthrough.New(passthrough.Config{
				InlineDelimiters: []passthrough.Delimiters{{Open: "$", Close: "$"}},
				BlockDelimiters:  []passthrough.Delimiters{{Open: "$$", Close: "$$"}},
			}),
			&extras{},
		),
		goldmark.WithParserOptions(parser.WithAutoHeadingID()),
		goldmark.WithRendererOptions(htmlOpts...),
	)
	return &Renderer{md: md}
}

// Render converts src to HTML.
func (r *Renderer) Render(src string) (*Result, error) {
	source := []byte(src)
	ctx := parser.NewContext(parser.WithIDs(newHeadingIDs()))
	doc := r.md.Parser().Parse(text.NewReader(source), parser.WithContext(ctx))

	res := &Result{}
	err := ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch n.Kind() {
		case KindMermaid:
			res.HasMermaid = true
		case passthrough.KindPassthroughInline, passthrough.KindPassthroughBlock:
			res.HasMath = true
		case ast.KindImage:
			img := n.(*ast.Image)
			if res.FirstImage == "" {
				res.FirstImage = string(img.Destination)
			}
			img.SetAttributeString("loading", []byte("lazy"))
			img.SetAttributeString("decoding", []byte("async"))
		}
		return ast.WalkContinue, nil
	})
	if err != nil {
		return nil, err
	}

	var buf bytes.Buffer
	if err := r.md.Renderer().Render(&buf, source, doc); err != nil {
		return nil, err
	}
	res.HTML = buf.String()
	return res, nil
}

// extras adds mermaid blocks and the math renderers.
type extras struct{}

func (e *extras) Extend(m goldmark.Markdown) {
	m.Parser().AddOptions(parser.WithASTTransformers(util.Prioritized(mermaidTransformer{}, 100)))
	// Higher priority than the passthrough extension's own renderers, so
	// these win for the passthrough node kinds.
	m.Renderer().AddOptions(renderer.WithNodeRenderers(util.Prioritized(&extrasRenderer{}, 1)))
}

// KindMermaid is the node kind of a ```mermaid block.
var KindMermaid = ast.NewNodeKind("Mermaid")

// MermaidBlock is a ```mermaid fenced code block.
type MermaidBlock struct {
	ast.BaseBlock
}

// Kind implements ast.Node.
func (n *MermaidBlock) Kind() ast.NodeKind { return KindMermaid }

// IsRaw implements ast.Node.
func (n *MermaidBlock) IsRaw() bool { return true }

// Dump implements ast.Node.
func (n *MermaidBlock) Dump(source []byte, level int) { ast.DumpHelper(n, source, level, nil, nil) }

type mermaidTransformer struct{}

func (mermaidTransformer) Transform(doc *ast.Document, reader text.Reader, _ parser.Context) {
	var blocks []*ast.FencedCodeBlock
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if fb, ok := n.(*ast.FencedCodeBlock); ok && entering {
			if strings.EqualFold(string(fb.Language(reader.Source())), "mermaid") {
				blocks = append(blocks, fb)
			}
		}
		return ast.WalkContinue, nil
	})
	for _, fb := range blocks {
		mb := &MermaidBlock{}
		mb.SetLines(fb.Lines())
		fb.Parent().ReplaceChild(fb.Parent(), fb, mb)
	}
}

type extrasRenderer struct{}

func (r *extrasRenderer) RegisterFuncs(reg renderer.NodeRendererFuncRegisterer) {
	reg.Register(KindMermaid, r.renderMermaid)
	reg.Register(passthrough.KindPassthroughInline, r.renderMathInline)
	reg.Register(passthrough.KindPassthroughBlock, r.renderMathBlock)
}

func (r *extrasRenderer) renderMermaid(w util.BufWriter, source []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkSkipChildren, nil
	}
	w.WriteString(`<pre class="mermaid">`)
	lines := n.Lines()
	for i := 0; i < lines.Len(); i++ {
		seg := lines.At(i)
		w.Write(util.EscapeHTML(seg.Value(source)))
	}
	w.WriteString("</pre>\n")
	return ast.WalkSkipChildren, nil
}

func stripDelims(s, open, close string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, open) && strings.HasSuffix(s, close) && len(s) >= len(open)+len(close) {
		s = s[len(open) : len(s)-len(close)]
	}
	return strings.TrimSpace(s)
}

func (r *extrasRenderer) renderMathInline(w util.BufWriter, source []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkSkipChildren, nil
	}
	node := n.(*passthrough.PassthroughInline)
	tex := string(node.Segment.Value(source))
	if node.Delimiters != nil {
		tex = stripDelims(tex, node.Delimiters.Open, node.Delimiters.Close)
	}
	w.WriteString(`<span class="math math-inline">`)
	w.Write(util.EscapeHTML([]byte(tex)))
	w.WriteString(`</span>`)
	return ast.WalkSkipChildren, nil
}

func (r *extrasRenderer) renderMathBlock(w util.BufWriter, source []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkSkipChildren, nil
	}
	var sb strings.Builder
	lines := n.Lines()
	for i := 0; i < lines.Len(); i++ {
		seg := lines.At(i)
		sb.Write(seg.Value(source))
	}
	tex := sb.String()
	if d := n.(*passthrough.PassthroughBlock).Delimiters; d != nil {
		tex = stripDelims(tex, d.Open, d.Close)
	}
	w.WriteString(`<div class="math math-display">`)
	w.Write(util.EscapeHTML([]byte(tex)))
	w.WriteString("</div>\n")
	return ast.WalkSkipChildren, nil
}
