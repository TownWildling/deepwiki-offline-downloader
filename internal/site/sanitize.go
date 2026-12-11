package site

import (
	"regexp"

	"github.com/microcosm-cc/bluemonday"
)

var (
	openAttrPattern      = regexp.MustCompile(`(?i)^(?:|open)$`)
	hiddenAttrPattern    = regexp.MustCompile(`(?i)^(?:|hidden)$`)
	checkboxTypePattern  = regexp.MustCompile(`^checkbox$`)
	disabledAttrPattern  = regexp.MustCompile(`(?i)^(?:|disabled)$`)
	checkedAttrPattern   = regexp.MustCompile(`(?i)^(?:|checked)$`)
	buttonTypePattern    = regexp.MustCompile(`^button$`)
	emptyAttrPattern     = regexp.MustCompile(`^$`)
	digitsAttrPattern    = regexp.MustCompile(`^[0-9]+$`)
	diagramIDPattern     = regexp.MustCompile(`^diagram-[0-9]+$`)
	diagramActionPattern = regexp.MustCompile(`^(?:zoom-in|zoom-out|reset)$`)
	articleLinkClassRe   = regexp.MustCompile(`^(?:dw-article-link|dw-cite)$`)
	divClassRe           = regexp.MustCompile(`^(?:dw-codeblock|dw-codeblock-header|dw-diagram|dw-diagram-toolbar|dw-diagram-controls|dw-diagram-viewport|dw-diagram-canvas)$`)
	spanClassRe          = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	preClassRe           = regexp.MustCompile(`^(?:chroma|dw-mermaid-src)$`)
	preTabIndexRe        = regexp.MustCompile(`^0$`)
	buttonClassRe        = regexp.MustCompile(`^(?:dw-copy-btn|dw-diagram-btn)$`)
	articleRawHTMLPolicy = newArticleRawHTMLPolicy()
)

func newArticleRawHTMLPolicy() *bluemonday.Policy {
	p := bluemonday.NewPolicy()
	p.AllowStandardURLs()
	p.RequireNoFollowOnLinks(false)
	p.AllowRelativeURLs(true)
	p.AllowElements(
		"a", "abbr", "b", "blockquote", "br", "code", "dd", "del",
		"details", "div", "dl", "dt", "em",
		"h1", "h2", "h3", "h4", "h5", "h6", "hr", "i",
		"img", "ins", "kbd", "li", "mark", "ol", "p", "pre",
		"s", "small", "span", "strong", "sub", "summary", "sup",
		"table", "tbody", "td", "tfoot", "th", "thead", "tr", "u", "ul",
	)
	p.AllowAttrs("href", "title", "data-path").OnElements("a")
	p.AllowAttrs("class").Matching(articleLinkClassRe).OnElements("a")
	p.AllowAttrs("data-start", "data-end").Matching(digitsAttrPattern).OnElements("a")
	p.AllowAttrs("id").OnElements("h1", "h2", "h3", "h4", "h5", "h6")
	p.AllowAttrs("title").OnElements("abbr")
	p.AllowAttrs("open").Matching(openAttrPattern).OnElements("details")
	p.AllowAttrs("class").Matching(divClassRe).OnElements("div")
	p.AllowAttrs("data-diagram-id").Matching(diagramIDPattern).OnElements("div")
	p.AllowAttrs("class").Matching(spanClassRe).OnElements("span")
	p.AllowAttrs("class").Matching(preClassRe).OnElements("pre")
	p.AllowAttrs("tabindex").Matching(preTabIndexRe).OnElements("pre")
	p.AllowAttrs("hidden").Matching(hiddenAttrPattern).OnElements("pre")
	p.AllowAttrs("type").Matching(buttonTypePattern).OnElements("button")
	p.AllowAttrs("class").Matching(buttonClassRe).OnElements("button")
	p.AllowAttrs("data-copy-code").Matching(emptyAttrPattern).OnElements("button")
	p.AllowAttrs("data-action").Matching(diagramActionPattern).OnElements("button")
	p.AllowAttrs("title", "aria-label").OnElements("button")
	p.AllowAttrs("type").Matching(checkboxTypePattern).OnElements("input")
	p.AllowAttrs("disabled").Matching(disabledAttrPattern).OnElements("input")
	p.AllowAttrs("checked").Matching(checkedAttrPattern).OnElements("input")
	p.AllowAttrs("src", "alt", "title", "width", "height").OnElements("img")
	p.AllowAttrs("start").OnElements("ol")
	p.AllowAttrs("colspan", "rowspan", "align").OnElements("td", "th")
	p.AllowStyles("text-align").MatchingEnum("left", "center", "right").OnElements("td", "th")
	return p
}
