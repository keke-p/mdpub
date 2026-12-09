package markdown

import (
	"bytes"
	"fmt"

	"github.com/alecthomas/chroma/v2"
	chromahtml "github.com/alecthomas/chroma/v2/formatters/html"
	"github.com/alecthomas/chroma/v2/styles"
)

// HighlightCSS returns the stylesheet for chroma's CSS classes: a light
// theme, and a dark theme under prefers-color-scheme: dark.
func HighlightCSS() ([]byte, error) {
	f := chromahtml.New(chromahtml.WithClasses(true))
	var buf bytes.Buffer
	write := func(name string) error {
		st := styles.Get(name)
		if st == nil {
			return fmt.Errorf("chroma style %q not found", name)
		}
		return f.WriteCSS(&buf, withoutBackground(st))
	}
	buf.WriteString("/* Generated from chroma styles github / github-dark */\n")
	if err := write("github"); err != nil {
		return nil, err
	}
	buf.WriteString("@media (prefers-color-scheme: dark) {\n")
	if err := write("github-dark"); err != nil {
		return nil, err
	}
	buf.WriteString("}\n")
	return buf.Bytes(), nil
}

// withoutBackground drops the style's background so the page's own code
// block background (which follows the colour scheme) is used.
func withoutBackground(st *chroma.Style) *chroma.Style {
	b := st.Builder()
	bg := b.Get(chroma.Background)
	bg.Background = 0
	b.AddEntry(chroma.Background, bg)
	out, err := b.Build()
	if err != nil {
		return st
	}
	return out
}
