package site

import (
	"html"
	"strings"
)

type rawAttrRule int

const (
	rawAttrText rawAttrRule = iota
	rawAttrBool
	rawAttrURL
)

// allowedRawHTML defines the structural and formatting HTML tags and attributes
// permitted from raw HTML inside archive markdown.
var allowedRawHTML = map[string]map[string]rawAttrRule{
	"a":          {"href": rawAttrURL, "title": rawAttrText},
	"abbr":       {"title": rawAttrText},
	"b":          nil,
	"blockquote": nil,
	"br":         nil,
	"code":       nil,
	"dd":         nil,
	"del":        nil,
	"details":    {"open": rawAttrBool},
	"div":        nil,
	"dl":         nil,
	"dt":         nil,
	"em":         nil,
	"h1":         nil,
	"h2":         nil,
	"h3":         nil,
	"h4":         nil,
	"h5":         nil,
	"h6":         nil,
	"hr":         nil,
	"i":          nil,
	"img":        {"src": rawAttrURL, "alt": rawAttrText, "title": rawAttrText, "width": rawAttrText, "height": rawAttrText},
	"ins":        nil,
	"kbd":        nil,
	"li":         nil,
	"mark":       nil,
	"ol":         {"start": rawAttrText},
	"p":          nil,
	"pre":        nil,
	"s":          nil,
	"small":      nil,
	"span":       nil,
	"strong":     nil,
	"sub":        nil,
	"summary":    nil,
	"sup":        nil,
	"table":      nil,
	"tbody":      nil,
	"td":         {"colspan": rawAttrText, "rowspan": rawAttrText, "align": rawAttrText},
	"tfoot":      nil,
	"th":         {"colspan": rawAttrText, "rowspan": rawAttrText, "align": rawAttrText},
	"thead":      nil,
	"tr":         nil,
	"u":          nil,
	"ul":         nil,
}

var voidRawTags = map[string]bool{
	"br":  true,
	"hr":  true,
	"img": true,
}

var dropBodyRawTags = map[string]bool{
	"script":   true,
	"style":    true,
	"iframe":   true,
	"object":   true,
	"noscript": true,
	"template": true,
	"textarea": true,
	"title":    true,
	"xmp":      true,
	"svg":      true,
	"math":     true,
}

// isSafeArticleURL reports whether raw is a relative URL or uses http, https, or mailto.
func isSafeArticleURL(raw string) bool {
	decoded := trimControlAndSpace(html.UnescapeString(raw))
	if decoded == "" {
		return false
	}
	var scheme strings.Builder
	for i := 0; i < len(decoded); i++ {
		c := decoded[i]
		if c <= 0x1f || c == 0x7f {
			continue
		}
		switch c {
		case ':':
			s := strings.ToLower(scheme.String())
			return s == "http" || s == "https" || s == "mailto"
		case '/', '?', '#':
			return true
		default:
			scheme.WriteByte(c)
		}
	}
	return true
}

func trimControlAndSpace(s string) string {
	start := 0
	for start < len(s) && (s[start] <= 0x20 || s[start] == 0x7f) {
		start++
	}
	end := len(s)
	for end > start && (s[end-1] <= 0x20 || s[end-1] == 0x7f) {
		end--
	}
	return s[start:end]
}

// sanitizeRawHTML filters raw HTML from archive markdown against allowedRawHTML,
// dropping disallowed elements, event handlers, and unsafe URLs.
func sanitizeRawHTML(raw string) string {
	if raw == "" {
		return ""
	}
	var out strings.Builder
	out.Grow(len(raw))

	dropTag := ""
	i := 0
	for i < len(raw) {
		lt := strings.IndexByte(raw[i:], '<')
		if lt == -1 {
			if dropTag == "" {
				out.WriteString(raw[i:])
			}
			break
		}
		lt += i
		if dropTag == "" && lt > i {
			out.WriteString(raw[i:lt])
		}

		// When skipping a disallowed raw-text container, only look for its closing tag.
		if dropTag != "" {
			if lt+2 < len(raw) && raw[lt+1] == '/' {
				nameStart := lt + 2
				nameEnd := nameStart
				for nameEnd < len(raw) && isTagNameChar(raw[nameEnd]) {
					nameEnd++
				}
				if strings.EqualFold(raw[nameStart:nameEnd], dropTag) {
					if tagEnd := findTagClose(raw, nameEnd); tagEnd != -1 {
						dropTag = ""
						i = tagEnd + 1
						continue
					}
					break
				}
			}
			i = lt + 1
			continue
		}

		// Strip HTML comments.
		if strings.HasPrefix(raw[lt:], "<!--") {
			end := strings.Index(raw[lt+4:], "-->")
			if end == -1 {
				break
			}
			i = lt + 4 + end + 3
			continue
		}

		// Strip declarations and processing instructions (<!...>, <?...>).
		if lt+1 < len(raw) && (raw[lt+1] == '!' || raw[lt+1] == '?') {
			gt := strings.IndexByte(raw[lt+2:], '>')
			if gt == -1 {
				break
			}
			i = lt + 2 + gt + 1
			continue
		}

		isClose := lt+1 < len(raw) && raw[lt+1] == '/'
		nameStart := lt + 1
		if isClose {
			nameStart++
		}
		if nameStart >= len(raw) || !isASCIILetter(raw[nameStart]) {
			out.WriteString("&lt;")
			i = lt + 1
			continue
		}
		nameEnd := nameStart + 1
		for nameEnd < len(raw) && isTagNameChar(raw[nameEnd]) {
			nameEnd++
		}
		tag := strings.ToLower(raw[nameStart:nameEnd])

		tagEnd := findTagClose(raw, nameEnd)
		if tagEnd == -1 {
			break
		}
		attrRegion := raw[nameEnd:tagEnd]
		i = tagEnd + 1

		if isClose {
			if _, ok := allowedRawHTML[tag]; ok && !voidRawTags[tag] {
				out.WriteString("</")
				out.WriteString(tag)
				out.WriteByte('>')
			}
			continue
		}

		if dropBodyRawTags[tag] {
			if !strings.HasSuffix(strings.TrimSpace(attrRegion), "/") {
				dropTag = tag
			}
			continue
		}

		allowedAttrs, ok := allowedRawHTML[tag]
		if !ok {
			continue
		}

		out.WriteByte('<')
		out.WriteString(tag)
		if len(allowedAttrs) > 0 && attrRegion != "" {
			writeSanitizedAttrs(&out, attrRegion, allowedAttrs)
		}
		out.WriteByte('>')
	}
	return out.String()
}

func findTagClose(s string, from int) int {
	var quote byte
	for i := from; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
		case '>':
			return i
		}
	}
	return -1
}

func writeSanitizedAttrs(out *strings.Builder, region string, allowed map[string]rawAttrRule) {
	var seen map[string]bool
	i := 0
	for i < len(region) {
		for i < len(region) && (region[i] <= 0x20 || region[i] == '/') {
			i++
		}
		if i >= len(region) {
			break
		}
		nameStart := i
		for i < len(region) && region[i] > 0x20 && region[i] != '=' && region[i] != '/' {
			i++
		}
		attrName := strings.ToLower(region[nameStart:i])

		for i < len(region) && region[i] <= 0x20 {
			i++
		}
		var val string
		if i < len(region) && region[i] == '=' {
			i++
			for i < len(region) && region[i] <= 0x20 {
				i++
			}
			if i < len(region) {
				if region[i] == '"' || region[i] == '\'' {
					q := region[i]
					i++
					valStart := i
					for i < len(region) && region[i] != q {
						i++
					}
					val = region[valStart:i]
					if i < len(region) {
						i++
					}
				} else {
					valStart := i
					for i < len(region) && region[i] > 0x20 {
						i++
					}
					val = region[valStart:i]
				}
			}
		}

		rule, ok := allowed[attrName]
		if !ok {
			continue
		}
		if seen[attrName] {
			continue
		}
		if seen == nil {
			seen = make(map[string]bool, 2)
		}
		seen[attrName] = true

		switch rule {
		case rawAttrBool:
			out.WriteByte(' ')
			out.WriteString(attrName)
		case rawAttrText:
			decoded := html.UnescapeString(val)
			out.WriteByte(' ')
			out.WriteString(attrName)
			out.WriteString(`="`)
			out.WriteString(html.EscapeString(decoded))
			out.WriteByte('"')
		case rawAttrURL:
			if !isSafeArticleURL(val) {
				continue
			}
			decoded := trimControlAndSpace(html.UnescapeString(val))
			out.WriteByte(' ')
			out.WriteString(attrName)
			out.WriteString(`="`)
			out.WriteString(html.EscapeString(decoded))
			out.WriteByte('"')
		}
	}
}

func isASCIILetter(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func isTagNameChar(b byte) bool {
	return isASCIILetter(b) || (b >= '0' && b <= '9') || b == '-'
}
