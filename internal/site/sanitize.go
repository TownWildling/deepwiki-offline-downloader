package site

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"

	"github.com/microcosm-cc/bluemonday"
)

var (
	openAttrPattern      = regexp.MustCompile(`(?i)^(?:|open)$`)
	articleLinkClassRe   = regexp.MustCompile(`^dw-article-link$`)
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
	p.AllowAttrs("href", "title").OnElements("a")
	p.AllowAttrs("class").Matching(articleLinkClassRe).OnElements("a")
	p.AllowAttrs("id").OnElements("h1", "h2", "h3", "h4", "h5", "h6")
	p.AllowAttrs("title").OnElements("abbr")
	p.AllowAttrs("open").Matching(openAttrPattern).OnElements("details")
	p.AllowAttrs("src", "alt", "title", "width", "height").OnElements("img")
	p.AllowAttrs("start").OnElements("ol")
	p.AllowAttrs("colspan", "rowspan", "align").OnElements("td", "th")
	p.AllowStyles("text-align").MatchingEnum("left", "center", "right").OnElements("td", "th")
	return p
}

// trustedSlots holds trusted HTML fragments (Chroma code blocks, Mermaid
// containers, and citation links) behind unforgeable per-render placeholders so
// bluemonday can sanitize the full rendered article HTML without stripping them.
type trustedSlots struct {
	nonce string
	items []string
}

func (s *trustedSlots) reset() error {
	var raw [12]byte
	if _, err := io.ReadFull(rand.Reader, raw[:]); err != nil {
		s.nonce = ""
		s.items = s.items[:0]
		return fmt.Errorf("generate sanitizer nonce: %w", err)
	}
	s.nonce = "DWTRUSTED" + hex.EncodeToString(raw[:])
	s.items = s.items[:0]
	return nil
}

func (s *trustedSlots) add(fragment string) string {
	idx := len(s.items)
	s.items = append(s.items, fragment)
	return s.nonce + "I" + strconv.Itoa(idx) + "E"
}

func (s *trustedSlots) restore(sanitized string) string {
	if len(s.items) == 0 {
		return sanitized
	}
	pairs := make([]string, 0, len(s.items)*2)
	for i, frag := range s.items {
		pairs = append(pairs, s.nonce+"I"+strconv.Itoa(i)+"E", frag)
	}
	return strings.NewReplacer(pairs...).Replace(sanitized)
}
