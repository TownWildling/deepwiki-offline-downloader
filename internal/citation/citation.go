package citation

import (
	"path"
	"sort"
	"strconv"
	"strings"
)

// Kind distinguishes line-range citations from file-level citations.
type Kind string

const (
	KindRange Kind = "range"
	KindFile  Kind = "file"
)

// Citation represents a single parsed code citation in a markdown article.
type Citation struct {
	Raw       string
	Label     string
	Path      string
	StartLine int
	EndLine   int
	Kind      Kind
}

// SnippetKey uniquely identifies a line-range snippet in a repository file.
type SnippetKey struct {
	Path      string
	StartLine int
	EndLine   int
}

// Span marks either a code citation or an internal #section link in markdown.
type Span struct {
	Start     int
	End       int
	Label     string
	SectionID string
	Citations []Citation
}

// Article holds a single-pass parse of a markdown article for both model and site layers.
type Article struct {
	Body         string
	Sources      string
	BodySpans    []Span
	SourcesSpans []Span
	Citations    []Citation
}

// ParseArticle extracts the Relevant source files block and scans all citations
// and internal section links in one pass.
func ParseArticle(raw string) *Article {
	body, sources := ExtractRelevantSourceFiles(raw)
	bodySpans := scanSpans(body)
	var sourcesSpans []Span
	if sources != "" {
		sourcesSpans = scanSpans(sources)
	}
	var cits []Citation
	for _, sp := range bodySpans {
		cits = append(cits, sp.Citations...)
	}
	for _, sp := range sourcesSpans {
		cits = append(cits, sp.Citations...)
	}
	return &Article{
		Body:         body,
		Sources:      sources,
		BodySpans:    bodySpans,
		SourcesSpans: sourcesSpans,
		Citations:    cits,
	}
}

// ParseArticles parses every article in a map once.
func ParseArticles(articles map[string]string) map[string]*Article {
	parsed := make(map[string]*Article, len(articles))
	for slug, raw := range articles {
		parsed[slug] = ParseArticle(raw)
	}
	return parsed
}

// RewriteSpans renders text by replacing matched spans according to fn.
// Returning replaced=false leaves the original span text untouched.
func RewriteSpans(text string, spans []Span, fn func(Span) (string, bool)) string {
	if len(spans) == 0 {
		return text
	}
	var out strings.Builder
	copied := 0
	changed := false
	for _, sp := range spans {
		repl, ok := fn(sp)
		if !ok {
			continue
		}
		if !changed {
			out.Grow(len(text))
			changed = true
		}
		out.WriteString(text[copied:sp.Start])
		out.WriteString(repl)
		copied = sp.End
	}
	if !changed {
		return text
	}
	out.WriteString(text[copied:])
	return out.String()
}

// RewriteSpansDual renders two variants of text in a single pass over spans.
func RewriteSpansDual(text string, spans []Span, fn func(Span) (string, string, bool)) (string, string) {
	if len(spans) == 0 {
		return text, text
	}
	var outA, outB strings.Builder
	copied := 0
	changed := false
	for _, sp := range spans {
		ra, rb, ok := fn(sp)
		if !ok {
			continue
		}
		if !changed {
			outA.Grow(len(text))
			outB.Grow(len(text))
			changed = true
		}
		seg := text[copied:sp.Start]
		outA.WriteString(seg)
		outA.WriteString(ra)
		outB.WriteString(seg)
		outB.WriteString(rb)
		copied = sp.End
	}
	if !changed {
		return text, text
	}
	rest := text[copied:]
	outA.WriteString(rest)
	outB.WriteString(rest)
	return outA.String(), outB.String()
}

func lowerASCIIByte(b byte) byte {
	if b >= 'A' && b <= 'Z' {
		return b + ('a' - 'A')
	}
	return b
}

func hasPrefixFoldASCII(s, lowerPrefix string) bool {
	if len(s) < len(lowerPrefix) {
		return false
	}
	for i := 0; i < len(lowerPrefix); i++ {
		if lowerASCIIByte(s[i]) != lowerPrefix[i] {
			return false
		}
	}
	return true
}

func equalFoldASCII(s, lowerTarget string) bool {
	if len(s) != len(lowerTarget) {
		return false
	}
	for i := 0; i < len(lowerTarget); i++ {
		if lowerASCIIByte(s[i]) != lowerTarget[i] {
			return false
		}
	}
	return true
}

// indexFoldASCII finds the first index of an all-lowercase ASCII needle in s.
func indexFoldASCII(s, lowerNeedle string) int {
	n := len(lowerNeedle)
	if n == 0 {
		return 0
	}
	if n > len(s) {
		return -1
	}
	first := lowerNeedle[0]
	firstUpper := first
	if first >= 'a' && first <= 'z' {
		firstUpper = first - ('a' - 'A')
	}
	limit := len(s) - n
	for i := 0; i <= limit; i++ {
		c := s[i]
		if c != first && c != firstUpper {
			continue
		}
		match := true
		for j := 1; j < n; j++ {
			if lowerASCIIByte(s[i+j]) != lowerNeedle[j] {
				match = false
				break
			}
		}
		if match {
			return i
		}
	}
	return -1
}

// ExtractRelevantSourceFiles removes any DeepWiki "Relevant source files" <details>
// block from md and returns the cleaned markdown body alongside the extracted block(s).
func ExtractRelevantSourceFiles(md string) (body string, sourcesBlock string) {
	firstDetails := indexFoldASCII(md, "<details>")
	if firstDetails == -1 || indexFoldASCII(md[firstDetails:], "relevant source files") == -1 {
		return md, ""
	}

	var (
		cleaned   strings.Builder
		extracted []string
		pos       int
		searchPos = firstDetails
	)
	for searchPos < len(md) {
		var detailsStart int
		if searchPos == firstDetails && len(extracted) == 0 && pos == 0 {
			detailsStart = firstDetails
		} else {
			rel := indexFoldASCII(md[searchPos:], "<details>")
			if rel == -1 {
				break
			}
			detailsStart = searchPos + rel
		}
		closeRel := indexFoldASCII(md[detailsStart:], "</details>")
		if closeRel == -1 {
			break
		}
		detailsEnd := detailsStart + closeRel + len("</details>")

		// Check if this <details> block has <summary>Relevant source files</summary>.
		inner := md[detailsStart+len("<details>") : detailsEnd-len("</details>")]
		trimmedInner := strings.TrimLeft(inner, " \t\r\n")
		if !hasPrefixFoldASCII(trimmedInner, "<summary>") {
			searchPos = detailsEnd
			continue
		}
		afterSummary := trimmedInner[len("<summary>"):]
		sumClose := indexFoldASCII(afterSummary, "</summary>")
		if sumClose == -1 || !equalFoldASCII(strings.TrimSpace(afterSummary[:sumClose]), "relevant source files") {
			searchPos = detailsEnd
			continue
		}

		// Match leading optional newline and trailing whitespace like the previous regex.
		matchStart := detailsStart
		if matchStart > 0 && md[matchStart-1] == '\n' {
			matchStart--
		}
		matchEnd := detailsEnd
		for matchEnd < len(md) && (md[matchEnd] == ' ' || md[matchEnd] == '\t' || md[matchEnd] == '\r' || md[matchEnd] == '\n') {
			matchEnd++
		}

		if len(extracted) == 0 {
			cleaned.Grow(len(md))
		}
		cleaned.WriteString(md[pos:matchStart])
		cleaned.WriteString("\n\n")
		extracted = append(extracted, strings.TrimSpace(md[matchStart:matchEnd]))
		pos = matchEnd
		searchPos = matchEnd
	}

	if len(extracted) == 0 {
		return md, ""
	}
	cleaned.WriteString(md[pos:])
	body = cleaned.String()
	for strings.Contains(body, "\n\n\n") {
		body = strings.ReplaceAll(body, "\n\n\n", "\n\n")
	}
	return strings.TrimLeft(body, "\n"), strings.Join(extracted, "\n\n")
}

// ParseMarkdown extracts all code citations outside fenced code blocks and inline code spans.
// Multi-range citations (such as [file.dart:10-20,30-45]()) expand into individual Citation items.
func ParseMarkdown(md string) []Citation {
	spans := scanSpans(md)
	var out []Citation
	for _, sp := range spans {
		out = append(out, sp.Citations...)
	}
	return out
}

// RewriteMarkdown replaces all code citations outside fenced code blocks and inline code spans.
// Multi-range citations are replaced with each expanded citation's rewritten output joined by a space.
func RewriteMarkdown(md string, fn func(c Citation) string) string {
	spans := scanSpans(md)
	return RewriteSpans(md, spans, func(sp Span) (string, bool) {
		if len(sp.Citations) == 0 {
			return "", false
		}
		if len(sp.Citations) == 1 {
			return fn(sp.Citations[0]), true
		}
		parts := make([]string, len(sp.Citations))
		for i, c := range sp.Citations {
			parts[i] = fn(c)
		}
		return strings.Join(parts, " "), true
	})
}

// CollectCitedFiles returns a sorted, deduplicated list of repo-relative file paths
// cited across all provided articles.
func CollectCitedFiles(articles map[string]string) []string {
	return CollectCitedFilesFromArticles(ParseArticles(articles))
}

// CollectCitedFilesFromArticles returns a sorted, deduplicated list of repo-relative file paths
// cited across pre-parsed articles.
func CollectCitedFilesFromArticles(articles map[string]*Article) []string {
	seen := make(map[string]struct{})
	for _, art := range articles {
		for _, c := range art.Citations {
			seen[c.Path] = struct{}{}
		}
	}
	out := make([]string, 0, len(seen))
	for p := range seen {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// CollectSnippets returns a sorted, deduplicated list of line-range snippets
// cited across all provided articles.
func CollectSnippets(articles map[string]string) []SnippetKey {
	return CollectSnippetsFromArticles(ParseArticles(articles))
}

// CollectSnippetsFromArticles returns a sorted, deduplicated list of line-range snippets
// cited across pre-parsed articles.
func CollectSnippetsFromArticles(articles map[string]*Article) []SnippetKey {
	seen := make(map[SnippetKey]struct{})
	for _, art := range articles {
		for _, c := range art.Citations {
			if c.Kind != KindRange {
				continue
			}
			seen[SnippetKey{
				Path:      c.Path,
				StartLine: c.StartLine,
				EndLine:   c.EndLine,
			}] = struct{}{}
		}
	}
	out := make([]SnippetKey, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Path != out[j].Path {
			return out[i].Path < out[j].Path
		}
		if out[i].StartLine != out[j].StartLine {
			return out[i].StartLine < out[j].StartLine
		}
		return out[i].EndLine < out[j].EndLine
	})
	return out
}

func scanSpans(md string) []Span {
	var spans []Span
	offset := 0
	scanLinesWithContext(md, func(line, nl, contextFile string, inSources, inFence bool) {
		lineOffset := offset
		offset += len(line) + len(nl)
		if inFence {
			return
		}
		if !inSources && strings.IndexByte(line, '[') == -1 && strings.IndexByte(line, ':') == -1 {
			return
		}
		spans = append(spans, scanLineSpans(line, lineOffset, contextFile, inSources, true)...)
	})
	return spans
}

func scanLinesWithContext(md string, visit func(line, nl, contextFile string, inSources, inFence bool)) {
	var fenceChar byte
	var fenceLen int

	if !strings.Contains(md, "Source") {
		i := 0
		for i < len(md) {
			lineEnd := strings.IndexByte(md[i:], '\n')
			var line, nl string
			if lineEnd == -1 {
				line = md[i:]
				i = len(md)
			} else {
				line = md[i : i+lineEnd]
				nl = "\n"
				i += lineEnd + 1
			}
			trimmedCR := strings.TrimSuffix(line, "\r")
			if fenceChar != 0 {
				if isClosingFence(trimmedCR, fenceChar, fenceLen) {
					fenceChar = 0
					fenceLen = 0
				}
				visit(line, nl, "", false, true)
				continue
			}
			if ch, n := openingFence(trimmedCR); n > 0 {
				fenceChar = ch
				fenceLen = n
				visit(line, nl, "", false, true)
				continue
			}
			visit(line, nl, "", false, false)
		}
		return
	}

	rawLines := splitLinesKeepNL(md)
	contexts := computeLineContexts(rawLines)
	for idx, entry := range rawLines {
		line := entry.text
		nl := entry.nl
		trimmedCR := strings.TrimSuffix(line, "\r")
		if fenceChar != 0 {
			if isClosingFence(trimmedCR, fenceChar, fenceLen) {
				fenceChar = 0
				fenceLen = 0
			}
			visit(line, nl, "", false, true)
			continue
		}
		if ch, n := openingFence(trimmedCR); n > 0 {
			fenceChar = ch
			fenceLen = n
			visit(line, nl, "", false, true)
			continue
		}
		visit(line, nl, contexts[idx].contextFile, contexts[idx].inSources, false)
	}
}

type mdLine struct {
	text string
	nl   string
}

type lineContext struct {
	contextFile string
	inSources   bool
}

func splitLinesKeepNL(md string) []mdLine {
	lines := make([]mdLine, 0, strings.Count(md, "\n")+1)
	i := 0
	for i < len(md) {
		lineEnd := strings.IndexByte(md[i:], '\n')
		if lineEnd == -1 {
			lines = append(lines, mdLine{text: md[i:], nl: ""})
			break
		}
		lines = append(lines, mdLine{text: md[i : i+lineEnd], nl: "\n"})
		i += lineEnd + 1
	}
	return lines
}

func stripSourcesPrefix(trimmed string) (rest string, singular bool, ok bool) {
	if strings.HasPrefix(trimmed, "**") {
		s := trimmed[2:]
		for _, p := range []string{"Sources**:", "Sources:**"} {
			if strings.HasPrefix(s, p) {
				return strings.TrimSpace(s[len(p):]), false, true
			}
		}
		for _, p := range []string{"Source**:", "Source:**"} {
			if strings.HasPrefix(s, p) {
				return strings.TrimSpace(s[len(p):]), true, true
			}
		}
		return "", false, false
	}
	if strings.HasPrefix(trimmed, "Sources:") {
		return strings.TrimSpace(trimmed[len("Sources:"):]), false, true
	}
	if strings.HasPrefix(trimmed, "Source:") {
		return strings.TrimSpace(trimmed[len("Source:"):]), true, true
	}
	return "", false, false
}

func isSourcesLine(trimmed string) bool {
	rest, singular, ok := stripSourcesPrefix(trimmed)
	if !ok {
		return false
	}
	if !singular || rest == "" {
		return true
	}
	_, onlyCits := scanCitationOnlyLine(rest)
	return onlyCits
}

func scanCitationOnlyLine(line string) ([]Span, bool) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return nil, false
	}
	if len(trimmed) >= 2 && (trimmed[0] == '-' || trimmed[0] == '*' || trimmed[0] == '+') && (trimmed[1] == ' ' || trimmed[1] == '\t') {
		trimmed = strings.TrimSpace(trimmed[2:])
	}
	spans := scanLineSpans(trimmed, 0, "", true, false)
	if len(spans) == 0 {
		return nil, false
	}
	pos := 0
	for _, sp := range spans {
		if !isCitationListSep(trimmed[pos:sp.Start]) {
			return nil, false
		}
		pos = sp.End
	}
	if !isCitationListSep(trimmed[pos:]) {
		return nil, false
	}
	return spans, true
}

func isCitationListSep(s string) bool {
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case ' ', '\t', ',', ';', '|', '.', '-', '*':
		default:
			return false
		}
	}
	return true
}

// computeLineContexts maps each line to its Sources-block membership and its
// unambiguous source file when the closing Sources: block references exactly one file.
func computeLineContexts(lines []mdLine) []lineContext {
	ctx := make([]lineContext, len(lines))
	var fenceChar byte
	var fenceLen int
	blockStart := 0

	for idx := 0; idx < len(lines); idx++ {
		entry := lines[idx]
		trimmedCR := strings.TrimSuffix(entry.text, "\r")
		if fenceChar != 0 {
			if isClosingFence(trimmedCR, fenceChar, fenceLen) {
				fenceChar = 0
				fenceLen = 0
			}
			continue
		}
		if ch, n := openingFence(trimmedCR); n > 0 {
			fenceChar = ch
			fenceLen = n
			continue
		}

		trimmed := strings.TrimSpace(trimmedCR)
		if isATXHeading(trimmed) {
			blockStart = idx + 1
			continue
		}
		if isSourcesLine(trimmed) {
			ctx[idx].inSources = true
			var paths []string
			seen := make(map[string]struct{})
			addSpans := func(spans []Span) {
				for _, sp := range spans {
					for _, c := range sp.Citations {
						if _, ok := seen[c.Path]; !ok {
							seen[c.Path] = struct{}{}
							paths = append(paths, c.Path)
						}
					}
				}
			}
			addSpans(scanLineSpans(entry.text, 0, "", true, false))

			lastIdx := idx
			for k := idx + 1; k < len(lines); k++ {
				nextCR := strings.TrimSuffix(lines[k].text, "\r")
				nextTrimmed := strings.TrimSpace(nextCR)
				if nextTrimmed == "" || isATXHeading(nextTrimmed) || isSourcesLine(nextTrimmed) {
					break
				}
				if _, n := openingFence(nextCR); n > 0 {
					break
				}
				spans, ok := scanCitationOnlyLine(nextCR)
				if !ok {
					break
				}
				ctx[k].inSources = true
				addSpans(spans)
				lastIdx = k
			}
			if len(paths) == 1 {
				for j := blockStart; j < idx; j++ {
					ctx[j].contextFile = paths[0]
				}
			}
			idx = lastIdx
			blockStart = lastIdx + 1
		}
	}
	return ctx
}

func isATXHeading(trimmed string) bool {
	if !strings.HasPrefix(trimmed, "#") {
		return false
	}
	n := 0
	for n < len(trimmed) && n < 6 && trimmed[n] == '#' {
		n++
	}
	return n > 0 && n < len(trimmed) && (trimmed[n] == ' ' || trimmed[n] == '\t')
}

func openingFence(line string) (byte, int) {
	spaces := 0
	for spaces < len(line) && spaces < 3 && line[spaces] == ' ' {
		spaces++
	}
	rest := line[spaces:]
	if len(rest) < 3 {
		return 0, 0
	}
	ch := rest[0]
	if ch != '`' && ch != '~' {
		return 0, 0
	}
	n := 0
	for n < len(rest) && rest[n] == ch {
		n++
	}
	if n < 3 {
		return 0, 0
	}
	// Per CommonMark, backtick fence info strings cannot contain backticks.
	if ch == '`' && strings.ContainsRune(rest[n:], '`') {
		return 0, 0
	}
	return ch, n
}

func isClosingFence(line string, ch byte, minLen int) bool {
	spaces := 0
	for spaces < len(line) && spaces < 3 && line[spaces] == ' ' {
		spaces++
	}
	rest := line[spaces:]
	n := 0
	for n < len(rest) && rest[n] == ch {
		n++
	}
	if n < minLen {
		return false
	}
	return strings.TrimSpace(rest[n:]) == ""
}

func scanLineSpans(line string, lineOffset int, contextFile string, isSrc, includeSectionLinks bool) []Span {
	var spans []Span
	i := 0
	for i < len(line) {
		// Inline code spans (`...`): match backtick-wrapped path:range citations
		// (and file-only paths on Sources: lines), otherwise skip.
		if line[i] == '`' {
			ticks := 0
			for i+ticks < len(line) && line[i+ticks] == '`' {
				ticks++
			}
			closeIdx := findClosingBackticks(line, i+ticks, ticks)
			if closeIdx != -1 {
				end := closeIdx + ticks
				if ticks == 1 {
					inner := line[i+1 : closeIdx]
					raw := line[i:end]
					if cits := parseInlineTextCitation(raw, inner, isSrc); len(cits) > 0 {
						spans = append(spans, Span{
							Start:     lineOffset + i,
							End:       lineOffset + end,
							Citations: cits,
						})
					}
				}
				i = end
				continue
			}
			i += ticks
			continue
		}

		// Skip image links [url].
		if line[i] == '!' && i+1 < len(line) && line[i+1] == '[' {
			i += 2
			continue
		}

		if line[i] == '[' {
			label, href, end, ok := parseMarkdownLink(line, i)
			if ok {
				raw := line[i:end]
				if cits := parseLinkCitation(raw, label, href, contextFile); len(cits) > 0 {
					spans = append(spans, Span{
						Start:     lineOffset + i,
						End:       lineOffset + end,
						Citations: cits,
					})
					i = end
					continue
				}
				if includeSectionLinks {
					trimmedHref := strings.TrimSpace(href)
					if strings.HasPrefix(trimmedHref, "#") && len(trimmedHref) > 1 {
						spans = append(spans, Span{
							Start:     lineOffset + i,
							End:       lineOffset + end,
							Label:     label,
							SectionID: trimmedHref[1:],
						})
						i = end
						continue
					}
				}
				i = end
				continue
			}
			// Bracketed path:range without parentheses, e.g. [src/a.ts:15-99].
			if inner, end, ok := parseBareBracket(line, i); ok {
				raw := line[i:end]
				if cits := parseInlineTextCitation(raw, inner, false); len(cits) > 0 {
					spans = append(spans, Span{
						Start:     lineOffset + i,
						End:       lineOffset + end,
						Citations: cits,
					})
					i = end
					continue
				}
			}
		}

		// Skip URLs so host:port segments are never matched as plain path:range citations.
		if (i == 0 || isPlainCiteBoundaryBefore(line[i-1])) && isURLPrefix(line[i:]) {
			for i < len(line) && !isURLStopByte(line[i]) {
				i++
			}
			continue
		}

		// Plain-text path:range token (e.g. readme.md:1-1191 on Sources: lines or table cells).
		if (i == 0 || isPlainCiteBoundaryBefore(line[i-1])) && isPlainPathChar(line[i]) {
			if end, cits, ok := scanPlainCitation(line, i); ok {
				spans = append(spans, Span{
					Start:     lineOffset + i,
					End:       lineOffset + end,
					Citations: cits,
				})
				i = end
				continue
			}
			for i < len(line) && isPlainPathChar(line[i]) {
				i++
			}
			continue
		}

		i++
	}
	return spans
}

func scanPlainCitation(line string, start int) (int, []Citation, bool) {
	p := start
	for p < len(line) && isPlainPathChar(line[p]) {
		p++
	}
	if p == start || p >= len(line) || line[p] != ':' {
		return 0, nil, false
	}
	rEnd, ok := scanPlainLineRange(line, p+1)
	if !ok {
		return 0, nil, false
	}
	for rEnd < len(line) && line[rEnd] == ',' {
		nextEnd, ok := scanPlainLineRange(line, rEnd+1)
		if !ok {
			break
		}
		rEnd = nextEnd
	}
	tok := line[start:rEnd]
	cits := parsePlainTextCitation(tok)
	if len(cits) == 0 {
		return 0, nil, false
	}
	return rEnd, cits, true
}

func scanPlainLineRange(line string, pos int) (int, bool) {
	i := pos
	for i < len(line) && line[i] >= '0' && line[i] <= '9' {
		i++
	}
	if i == pos {
		return 0, false
	}
	if i < len(line) && line[i] == '-' {
		dash := i
		i++
		for i < len(line) && line[i] >= '0' && line[i] <= '9' {
			i++
		}
		if i == dash+1 {
			i = dash
		}
	}
	if i < len(line) && !isPlainCiteBoundaryAfter(line[i]) {
		return 0, false
	}
	return i, true
}

func parsePlainTextCitation(tok string) []Citation {
	cits := parseInlineTextCitation(tok, tok, false)
	if len(cits) == 0 {
		return nil
	}
	p := cits[0].Path
	if !strings.Contains(p, "/") {
		if !hasValidPlainFileName(p) {
			return nil
		}
		if len(cits) == 1 && cits[0].StartLine == cits[0].EndLine {
			return nil
		}
	}
	return cits
}

func hasValidPlainFileName(p string) bool {
	if dot := strings.LastIndexByte(p, '.'); dot >= 0 {
		ext := p[dot+1:]
		if ext == "" {
			return false
		}
		c := ext[0]
		return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
	}
	return true
}

func parseBareBracket(line string, start int) (inner string, end int, ok bool) {
	closeBracket := -1
	for j := start + 1; j < len(line); j++ {
		if line[j] == '[' {
			return "", 0, false
		}
		if line[j] == ']' {
			closeBracket = j
			break
		}
	}
	if closeBracket == -1 {
		return "", 0, false
	}
	if closeBracket+1 < len(line) {
		next := line[closeBracket+1]
		if next == '(' || next == '[' || next == ':' {
			return "", 0, false
		}
	}
	return line[start+1 : closeBracket], closeBracket + 1, true
}

func parseInlineTextCitation(raw, text string, allowFileOnly bool) []Citation {
	s := strings.TrimSpace(text)
	if s == "" || isExcludedHref(s) || strings.ContainsAny(s, " \t\r\n[]()") {
		return nil
	}
	if colonIdx := strings.LastIndexByte(s, ':'); colonIdx > 0 {
		pathPart := s[:colonIdx]
		rangePart := s[colonIdx+1:]
		if strings.ContainsRune(pathPart, ':') {
			return nil
		}
		if ranges, ok := parseLineRanges(rangePart); ok {
			cleaned, ok := normalizeRepoPath(pathPart)
			if !ok || !looksLikeRepoFilePath(cleaned) || !hasASCIILetter(cleaned) {
				return nil
			}
			out := make([]Citation, 0, len(ranges))
			for _, r := range ranges {
				itemLabel := cleaned + ":" + strconv.Itoa(r.start)
				if r.end != r.start {
					itemLabel += "-" + strconv.Itoa(r.end)
				}
				out = append(out, Citation{
					Raw:       raw,
					Label:     itemLabel,
					Path:      cleaned,
					StartLine: r.start,
					EndLine:   r.end,
					Kind:      KindRange,
				})
			}
			return out
		}
		return nil
	}
	if !allowFileOnly {
		return nil
	}
	cleaned, ok := normalizeRepoPath(s)
	if !ok || !looksLikeRepoFilePath(cleaned) || !hasASCIILetter(cleaned) {
		return nil
	}
	return []Citation{{
		Raw:   raw,
		Label: cleaned,
		Path:  cleaned,
		Kind:  KindFile,
	}}
}

func hasASCIILetter(s string) bool {
	for i := 0; i < len(s); i++ {
		if (s[i] >= 'a' && s[i] <= 'z') || (s[i] >= 'A' && s[i] <= 'Z') {
			return true
		}
	}
	return false
}

func isPlainCiteBoundaryBefore(b byte) bool {
	switch b {
	case ' ', '\t', '|', '(', ',', ';', '*', '_', '>':
		return true
	}
	return false
}

func isPlainCiteBoundaryAfter(b byte) bool {
	switch b {
	case ' ', '\t', '\r', '\n', ',', '.', ';', ':', ')', ']', '>', '|', '*', '_':
		return true
	}
	return false
}

func isPlainPathChar(b byte) bool {
	if (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') {
		return true
	}
	switch b {
	case '_', '.', '/', '-':
		return true
	}
	return false
}

func isURLPrefix(s string) bool {
	return hasPrefixFoldASCII(s, "http://") ||
		hasPrefixFoldASCII(s, "https://") ||
		hasPrefixFoldASCII(s, "mailto:") ||
		hasPrefixFoldASCII(s, "ftp://")
}

func isURLStopByte(b byte) bool {
	switch b {
	case ' ', '\t', '\r', '\n', ')', ']', '>', '|':
		return true
	}
	return false
}

func findClosingBackticks(s string, start, count int) int {
	i := start
	for i < len(s) {
		if s[i] == '`' {
			run := 0
			for i+run < len(s) && s[i+run] == '`' {
				run++
			}
			if run == count {
				return i
			}
			i += run
			continue
		}
		i++
	}
	return -1
}

func parseMarkdownLink(line string, start int) (label, href string, end int, ok bool) {
	closeBracket := -1
	for j := start + 1; j < len(line); j++ {
		if line[j] == '[' {
			return "", "", 0, false
		}
		if line[j] == ']' {
			closeBracket = j
			break
		}
	}
	if closeBracket == -1 || closeBracket+1 >= len(line) || line[closeBracket+1] != '(' {
		return "", "", 0, false
	}
	// Find matching ')' allowing balanced parentheses inside href.
	depth := 1
	closeParen := -1
	for j := closeBracket + 2; j < len(line); j++ {
		switch line[j] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				closeParen = j
			}
		}
		if closeParen != -1 {
			break
		}
	}
	if closeParen == -1 {
		return "", "", 0, false
	}
	return line[start+1 : closeBracket], line[closeBracket+2 : closeParen], closeParen + 1, true
}

func parseLinkCitation(raw, label, href, contextFile string) []Citation {
	trimmedHref := strings.TrimSpace(href)
	trimmedLabel := strings.TrimSpace(label)

	if trimmedHref == "" {
		return parseEmptyHrefCitation(raw, trimmedLabel, contextFile)
	}
	if isExcludedHref(trimmedHref) {
		return nil
	}

	// Check for #L<start> or #L<start>-L<end> anchor.
	if hashIdx := strings.IndexByte(trimmedHref, '#'); hashIdx != -1 {
		filePart := trimmedHref[:hashIdx]
		frag := trimmedHref[hashIdx+1:]
		startLine, endLine, ok := parseLineAnchor(frag)
		if !ok {
			return nil
		}
		cleaned, ok := normalizeRepoPath(filePart)
		if !ok {
			return nil
		}
		return []Citation{{
			Raw:       raw,
			Label:     trimmedLabel,
			Path:      cleaned,
			StartLine: startLine,
			EndLine:   endLine,
			Kind:      KindRange,
		}}
	}

	// File-level relative link: [label](path/to/file.ext)
	cleaned, ok := normalizeRepoPath(trimmedHref)
	if !ok {
		return nil
	}
	return []Citation{{
		Raw:   raw,
		Label: trimmedLabel,
		Path:  cleaned,
		Kind:  KindFile,
	}}
}

func parseEmptyHrefCitation(raw, label, contextFile string) []Citation {
	if label == "" || isExcludedHref(label) {
		return nil
	}

	// Check for path:ranges suffix (last colon separates path from line spec).
	if colonIdx := strings.LastIndexByte(label, ':'); colonIdx > 0 {
		pathPart := label[:colonIdx]
		rangePart := label[colonIdx+1:]
		if ranges, ok := parseLineRanges(rangePart); ok {
			cleaned, ok := normalizeRepoPath(pathPart)
			if !ok {
				return nil
			}
			out := make([]Citation, 0, len(ranges))
			for _, r := range ranges {
				itemLabel := cleaned + ":" + strconv.Itoa(r.start)
				if r.end != r.start {
					itemLabel += "-" + strconv.Itoa(r.end)
				}
				out = append(out, Citation{
					Raw:       raw,
					Label:     itemLabel,
					Path:      cleaned,
					StartLine: r.start,
					EndLine:   r.end,
					Kind:      KindRange,
				})
			}
			return out
		}
	}

	// Bare line-range citation (e.g. [15]() or [17-18]()) resolved from unambiguous section Sources.
	if contextFile != "" {
		if ranges, ok := parseLineRanges(label); ok {
			out := make([]Citation, 0, len(ranges))
			for _, r := range ranges {
				itemLabel := strconv.Itoa(r.start)
				if r.end != r.start {
					itemLabel += "-" + strconv.Itoa(r.end)
				}
				out = append(out, Citation{
					Raw:       raw,
					Label:     itemLabel,
					Path:      contextFile,
					StartLine: r.start,
					EndLine:   r.end,
					Kind:      KindRange,
				})
			}
			return out
		}
	}

	// File-level empty-href citation: [path/to/file.dart]()
	cleaned, ok := normalizeRepoPath(label)
	if !ok {
		return nil
	}
	if !looksLikeRepoFilePath(cleaned) {
		return nil
	}
	return []Citation{{
		Raw:   raw,
		Label: cleaned,
		Path:  cleaned,
		Kind:  KindFile,
	}}
}

type lineRange struct {
	start int
	end   int
}

func parseLineRanges(spec string) ([]lineRange, bool) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return nil, false
	}
	parts := strings.Split(spec, ",")
	out := make([]lineRange, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			return nil, false
		}
		if dash := strings.IndexByte(p, '-'); dash != -1 {
			start, err1 := strconv.Atoi(strings.TrimSpace(p[:dash]))
			end, err2 := strconv.Atoi(strings.TrimSpace(p[dash+1:]))
			if err1 != nil || err2 != nil || start <= 0 || end < start {
				return nil, false
			}
			out = append(out, lineRange{start: start, end: end})
		} else {
			line, err := strconv.Atoi(p)
			if err != nil || line <= 0 {
				return nil, false
			}
			out = append(out, lineRange{start: line, end: line})
		}
	}
	return out, len(out) > 0
}

func parseLineAnchor(frag string) (int, int, bool) {
	if !strings.HasPrefix(frag, "L") {
		return 0, 0, false
	}
	rest := frag[1:]
	if dash := strings.IndexByte(rest, '-'); dash != -1 {
		startStr := rest[:dash]
		endStr := strings.TrimPrefix(rest[dash+1:], "L")
		start, err1 := strconv.Atoi(startStr)
		end, err2 := strconv.Atoi(endStr)
		if err1 != nil || err2 != nil || start <= 0 || end < start {
			return 0, 0, false
		}
		return start, end, true
	}
	line, err := strconv.Atoi(rest)
	if err != nil || line <= 0 {
		return 0, 0, false
	}
	return line, line, true
}

func isExcludedHref(href string) bool {
	lower := strings.ToLower(strings.TrimSpace(href))
	if strings.HasPrefix(lower, "http://") ||
		strings.HasPrefix(lower, "https://") ||
		strings.HasPrefix(lower, "mailto:") ||
		strings.HasPrefix(lower, "ftp://") ||
		strings.HasPrefix(lower, "tel:") ||
		strings.HasPrefix(lower, "javascript:") ||
		strings.HasPrefix(lower, "vbscript:") ||
		strings.HasPrefix(lower, "data:") ||
		strings.HasPrefix(lower, "file:") ||
		strings.HasPrefix(lower, "//") {
		return true
	}
	if strings.HasPrefix(href, "#") {
		return true
	}
	if strings.HasPrefix(href, "../assets/") || strings.HasPrefix(href, "../") {
		return true
	}
	return false
}

func normalizeRepoPath(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.ContainsAny(s, " \t\r\n") {
		return "", false
	}
	if strings.HasPrefix(s, "/") || strings.HasPrefix(s, "#") {
		return "", false
	}
	s = strings.ReplaceAll(s, "\\", "/")
	cleaned := path.Clean(s)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", false
	}
	return cleaned, true
}

func looksLikeRepoFilePath(p string) bool {
	if strings.Contains(p, "/") || strings.Contains(p, ".") {
		return true
	}
	switch strings.ToLower(p) {
	case "makefile", "dockerfile", "license", "readme", "jenkinsfile", "procfile", "vagrantfile", "gemfile", "rakefile":
		return true
	}
	return false
}
