package citation

import (
	"fmt"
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

func asciiToLower(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			if b.Len() == 0 {
				b.Grow(len(s))
				b.WriteString(s[:i])
			}
			b.WriteByte(c + ('a' - 'A'))
		} else if b.Len() > 0 {
			b.WriteByte(c)
		}
	}
	if b.Len() == 0 {
		return s
	}
	return b.String()
}

// ExtractRelevantSourceFiles removes any DeepWiki "Relevant source files" <details>
// block from md and returns the cleaned markdown body alongside the extracted block(s).
func ExtractRelevantSourceFiles(md string) (body string, sourcesBlock string) {
	lower := asciiToLower(md)
	if !strings.Contains(lower, "relevant source files") || !strings.Contains(lower, "<details>") {
		return md, ""
	}

	var (
		cleaned   strings.Builder
		extracted []string
		pos       int
	)
	for pos < len(md) {
		rel := strings.Index(lower[pos:], "<details>")
		if rel == -1 {
			break
		}
		detailsStart := pos + rel
		closeRel := strings.Index(lower[detailsStart:], "</details>")
		if closeRel == -1 {
			break
		}
		detailsEnd := detailsStart + closeRel + len("</details>")

		// Check if this <details> block has <summary>Relevant source files</summary>.
		inner := lower[detailsStart+len("<details>") : detailsEnd-len("</details>")]
		trimmedInner := strings.TrimLeft(inner, " \t\r\n")
		if !strings.HasPrefix(trimmedInner, "<summary>") {
			pos = detailsEnd
			continue
		}
		afterSummary := trimmedInner[len("<summary>"):]
		sumClose := strings.Index(afterSummary, "</summary>")
		if sumClose == -1 || strings.TrimSpace(afterSummary[:sumClose]) != "relevant source files" {
			pos = detailsEnd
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
	var out []Citation
	scanMarkdown(md, func(cits []Citation) string {
		out = append(out, cits...)
		return ""
	}, false)
	return out
}

// RewriteMarkdown replaces all code citations outside fenced code blocks and inline code spans.
// Multi-range citations are replaced with each expanded citation's rewritten output joined by a space.
func RewriteMarkdown(md string, fn func(c Citation) string) string {
	return scanMarkdown(md, func(cits []Citation) string {
		if len(cits) == 1 {
			return fn(cits[0])
		}
		parts := make([]string, len(cits))
		for i, c := range cits {
			parts[i] = fn(c)
		}
		return strings.Join(parts, " ")
	}, true)
}

// CollectCitedFiles returns a sorted, deduplicated list of repo-relative file paths
// cited across all provided articles.
func CollectCitedFiles(articles map[string]string) []string {
	seen := make(map[string]struct{})
	for _, md := range articles {
		for _, c := range ParseMarkdown(md) {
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
	seen := make(map[SnippetKey]struct{})
	for _, md := range articles {
		for _, c := range ParseMarkdown(md) {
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

func scanMarkdown(md string, onMatch func([]Citation) string, rewrite bool) string {
	var out strings.Builder
	if rewrite {
		out.Grow(len(md))
	}

	rawLines := splitLinesKeepNL(md)
	contextFiles := computeBareLineContextFiles(rawLines)

	var fenceChar byte
	var fenceLen int

	for idx, entry := range rawLines {
		line := entry.text
		nl := entry.nl
		trimmedCR := strings.TrimSuffix(line, "\r")
		if fenceChar != 0 {
			if isClosingFence(trimmedCR, fenceChar, fenceLen) {
				fenceChar = 0
				fenceLen = 0
			}
			if rewrite {
				out.WriteString(line)
				out.WriteString(nl)
			}
			continue
		}

		if ch, n := openingFence(trimmedCR); n > 0 {
			fenceChar = ch
			fenceLen = n
			if rewrite {
				out.WriteString(line)
				out.WriteString(nl)
			}
			continue
		}

		rewrittenLine := scanLine(line, contextFiles[idx], onMatch, rewrite)
		if rewrite {
			out.WriteString(rewrittenLine)
			out.WriteString(nl)
		}
	}

	if rewrite {
		return out.String()
	}
	return ""
}

type mdLine struct {
	text string
	nl   string
}

func splitLinesKeepNL(md string) []mdLine {
	var lines []mdLine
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

// computeBareLineContextFiles maps each line inside a heading/Sources block to its
// unambiguous source file when the closing Sources: line references exactly one file.
func computeBareLineContextFiles(lines []mdLine) []string {
	ctx := make([]string, len(lines))
	var fenceChar byte
	var fenceLen int
	blockStart := 0

	for idx, entry := range lines {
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
		if strings.HasPrefix(trimmed, "Sources:") {
			var paths []string
			seen := make(map[string]struct{})
			scanLine(entry.text, "", func(cits []Citation) string {
				for _, c := range cits {
					if _, ok := seen[c.Path]; !ok {
						seen[c.Path] = struct{}{}
						paths = append(paths, c.Path)
					}
				}
				return ""
			}, false)
			if len(paths) == 1 {
				for j := blockStart; j < idx; j++ {
					ctx[j] = paths[0]
				}
			}
			blockStart = idx + 1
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

func scanLine(line, contextFile string, onMatch func([]Citation) string, rewrite bool) string {
	var out strings.Builder
	if rewrite {
		out.Grow(len(line))
	}

	i := 0
	for i < len(line) {
		// Skip inline code spans (`...`).
		if line[i] == '`' {
			ticks := 0
			for i+ticks < len(line) && line[i+ticks] == '`' {
				ticks++
			}
			closeIdx := findClosingBackticks(line, i+ticks, ticks)
			if closeIdx != -1 {
				end := closeIdx + ticks
				if rewrite {
					out.WriteString(line[i:end])
				}
				i = end
				continue
			}
			if rewrite {
				out.WriteString(line[i : i+ticks])
			}
			i += ticks
			continue
		}

		// Skip image links [url].
		if line[i] == '!' && i+1 < len(line) && line[i+1] == '[' {
			if rewrite {
				out.WriteString("![")
			}
			i += 2
			continue
		}

		if line[i] == '[' {
			label, href, end, ok := parseMarkdownLink(line, i)
			if ok {
				raw := line[i:end]
				if cits := parseLinkCitation(raw, label, href, contextFile); len(cits) > 0 {
					repl := onMatch(cits)
					if rewrite {
						out.WriteString(repl)
					}
					i = end
					continue
				}
			}
		}

		if rewrite {
			out.WriteByte(line[i])
		}
		i++
	}

	if rewrite {
		return out.String()
	}
	return ""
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
				itemLabel := fmt.Sprintf("%s:%d", cleaned, r.start)
				if r.end != r.start {
					itemLabel = fmt.Sprintf("%s:%d-%d", cleaned, r.start, r.end)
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
				itemLabel := fmt.Sprintf("%d", r.start)
				if r.end != r.start {
					itemLabel = fmt.Sprintf("%d-%d", r.start, r.end)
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
	lower := strings.ToLower(href)
	if strings.HasPrefix(lower, "http://") ||
		strings.HasPrefix(lower, "https://") ||
		strings.HasPrefix(lower, "mailto:") ||
		strings.HasPrefix(lower, "ftp://") ||
		strings.HasPrefix(lower, "tel:") ||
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
	switch p {
	case "Makefile", "Dockerfile", "LICENSE", "README", "Jenkinsfile", "Procfile", "Vagrantfile", "Gemfile", "Rakefile":
		return true
	}
	return false
}
