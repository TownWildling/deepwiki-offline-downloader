package site

import (
	"bytes"
	"fmt"
	"html"
	"strings"

	"deepwiki-site/internal/highlight"

	"github.com/yuin/goldmark/ast"
	extast "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/util"
)

// kindCitation is a goldmark AST node for a pre-rendered citation or article link.
var kindCitation = ast.NewNodeKind("DeepWikiCitation")

type citationNode struct {
	ast.BaseInline
	html  string
	label string
}

func (n *citationNode) Kind() ast.NodeKind { return kindCitation }
func (n *citationNode) Dump(source []byte, level int) {
	ast.DumpHelper(n, source, level, nil, nil)
}

// fencedCodeRenderer renders mermaid blocks as interactive SVG diagram containers,
// other fenced code blocks with Chroma syntax highlighting, and citationNode inlines.
type fencedCodeRenderer struct {
	diagramCount int
	trusted      *trustedSlots
}

func (r *fencedCodeRenderer) RegisterFuncs(reg renderer.NodeRendererFuncRegisterer) {
	reg.Register(ast.KindFencedCodeBlock, r.renderFencedCodeBlock)
	reg.Register(kindCitation, r.renderCitation)
	reg.Register(extast.KindTaskCheckBox, r.renderTaskCheckBox)
}

func (r *fencedCodeRenderer) renderTaskCheckBox(w util.BufWriter, _ []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkContinue, nil
	}
	if node.(*extast.TaskCheckBox).IsChecked {
		r.writeTrusted(w, `<input checked="" disabled="" type="checkbox"> `)
	} else {
		r.writeTrusted(w, `<input disabled="" type="checkbox"> `)
	}
	return ast.WalkContinue, nil
}

func (r *fencedCodeRenderer) writeTrusted(w util.BufWriter, fragment string) {
	if r.trusted != nil {
		_, _ = w.WriteString(r.trusted.add(fragment))
		return
	}
	_, _ = w.WriteString(fragment)
}

func (r *fencedCodeRenderer) renderCitation(w util.BufWriter, _ []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if entering {
		r.writeTrusted(w, node.(*citationNode).html)
	}
	return ast.WalkSkipChildren, nil
}

func (r *fencedCodeRenderer) renderFencedCodeBlock(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkContinue, nil
	}
	n := node.(*ast.FencedCodeBlock)
	lang := strings.TrimSpace(string(n.Language(source)))

	var codeBuf bytes.Buffer
	for i := 0; i < n.Lines().Len(); i++ {
		seg := n.Lines().At(i)
		codeBuf.Write(seg.Value(source))
	}
	code := codeBuf.String()

	if strings.EqualFold(lang, "mermaid") {
		r.diagramCount++
		safeSrc := escapeScriptContent(strings.TrimSpace(code))
		frag := fmt.Sprintf(`<div class="dw-diagram" data-diagram-id="diagram-%d">`+
			`<div class="dw-diagram-toolbar">`+
			`<span class="dw-diagram-label">Diagram</span>`+
			`<div class="dw-diagram-controls">`+
			`<button type="button" class="dw-diagram-btn" data-action="zoom-in" title="Zoom in" aria-label="Zoom in">+</button>`+
			`<button type="button" class="dw-diagram-btn" data-action="zoom-out" title="Zoom out" aria-label="Zoom out">&minus;</button>`+
			`<button type="button" class="dw-diagram-btn" data-action="reset" title="Reset view" aria-label="Reset view">Reset</button>`+
			`</div>`+
			`</div>`+
			`<div class="dw-diagram-viewport"><div class="dw-diagram-canvas"></div></div>`+
			`<script type="text/plain" class="dw-mermaid-src">%s</script>`+
			`</div>`+"\n",
			r.diagramCount, safeSrc)
		r.writeTrusted(w, frag)
		return ast.WalkSkipChildren, nil
	}

	highlighted, langName := highlight.CodeBlock(code, lang)
	label := lang
	if label == "" && langName != "" && langName != "fallback" {
		label = langName
	}
	var out strings.Builder
	out.WriteString(`<div class="dw-codeblock">`)
	if label != "" {
		fmt.Fprintf(&out, `<div class="dw-codeblock-header"><span class="dw-codeblock-lang">%s</span><button type="button" class="dw-copy-btn" data-copy-code>Copy</button></div>`, html.EscapeString(label))
	} else {
		out.WriteString(`<div class="dw-codeblock-header"><span class="dw-codeblock-lang">code</span><button type="button" class="dw-copy-btn" data-copy-code>Copy</button></div>`)
	}
	out.WriteString(highlighted)
	out.WriteString("</div>\n")
	r.writeTrusted(w, out.String())
	return ast.WalkSkipChildren, nil
}

func escapeScriptContent(s string) string {
	// Prevent accidental closing of the <script> tag.
	var out strings.Builder
	out.Grow(len(s))
	lower := strings.ToLower(s)
	i := 0
	for i < len(s) {
		idx := strings.Index(lower[i:], "</script")
		if idx == -1 {
			out.WriteString(s[i:])
			break
		}
		out.WriteString(s[i : i+idx])
		out.WriteString("<\\/" + s[i+idx+2:i+idx+8])
		i += idx + 8
	}
	return out.String()
}
