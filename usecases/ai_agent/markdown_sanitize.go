package ai_agent

import (
	"io"
	"strings"

	"github.com/gomarkdown/markdown"
	"github.com/gomarkdown/markdown/ast"
	"github.com/gomarkdown/markdown/md"
	"github.com/gomarkdown/markdown/parser"
)

// sanitizeRenderer wraps the markdown renderer: image nodes are replaced by
// their alt text and raw HTML nodes are dropped (the frontend disables raw
// HTML anyway), so the output markdown contains no image syntax and no raw
// HTML tags. Everything else renders as normalized markdown that parses to
// the same HTML as the input.
type sanitizeRenderer struct {
	*md.Renderer
}

func (r *sanitizeRenderer) RenderNode(w io.Writer, node ast.Node, entering bool) ast.WalkStatus {
	switch n := node.(type) {
	case *ast.Image:
		// Replace the image with its alt text; swallow both the enter and the
		// exit visit so the md renderer does not emit the ![...](...) syntax.
		// The alt text itself is sanitized recursively: per CommonMark, nested
		// image syntax inside an alt is literal text that would re-parse as an
		// image once written out.
		if entering {
			_, _ = io.WriteString(w, strings.TrimSpace(SanitizeLLMMarkdown(altText(n))))
		}
		return ast.SkipChildren
	case *ast.HTMLBlock, *ast.HTMLSpan:
		// Drop raw HTML tags entirely (e.g. <img src=...>).
		return ast.SkipChildren
	}
	return r.Renderer.RenderNode(w, node, entering)
}

// altText concatenates the literal text of an image node's children,
// recursing into nested images so their alt text is kept too.
func altText(img *ast.Image) string {
	var b []byte
	for _, c := range img.GetChildren() {
		switch child := c.(type) {
		case *ast.Text:
			b = append(b, child.Literal...)
		case *ast.Image:
			b = append(b, altText(child)...)
		}
	}
	return string(b)
}

// SanitizeLLMMarkdown removes markdown images (replaced by their alt text) and
// raw HTML tags from LLM-generated markdown before it is stored and rendered.
// It parses with a real CommonMark parser and edits the AST, so there are no
// regex edge cases around nested or reference-style images. Images in the UI
// are never loaded from remote URLs (see the Markdown component), so this is
// defense in depth at the storage boundary. Ordinary links are preserved.
func SanitizeLLMMarkdown(s string) string {
	p := parser.NewWithExtensions(parser.CommonExtensions | parser.NoEmptyLineBeforeBlock)
	doc := p.Parse([]byte(s))
	r := &sanitizeRenderer{Renderer: md.NewRenderer()}
	return string(markdown.Render(doc, r))
}
