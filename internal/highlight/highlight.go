package highlight

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html"
	"path"
	"strings"
	"sync"

	"github.com/alecthomas/chroma/v2"
	chromahtml "github.com/alecthomas/chroma/v2/formatters/html"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/alecthomas/chroma/v2/styles"
)

// CodeFileJSON is the JSON payload returned by HighlightCodeFile for the code viewer.
type CodeFileJSON struct {
	Path     string   `json:"path"`
	Language string   `json:"language"`
	Lines    []string `json:"lines"`
	Binary   bool     `json:"binary"`
}

var (
	chromaCSSOnce sync.Once
	chromaCSSVal  string
	chromaCSSErr  error

	blockHTMLFormatter = chromahtml.New(chromahtml.WithClasses(true))
	lineHTMLFormatter  = chromahtml.New(
		chromahtml.WithClasses(true),
		chromahtml.PreventSurroundingPre(true),
	)
)

// GenerateChromaCSS emits both dark (github-dark) and light (github) Chroma token CSS
// scoped under .dark and .light selectors.
func GenerateChromaCSS() (string, error) {
	chromaCSSOnce.Do(func() {
		darkStyle := styles.Get("github-dark")
		if darkStyle == nil {
			darkStyle = styles.Fallback
		}
		var darkBuf bytes.Buffer
		if err := blockHTMLFormatter.WriteCSS(&darkBuf, darkStyle); err != nil {
			chromaCSSErr = fmt.Errorf("write dark chroma css: %w", err)
			return
		}

		lightStyle := styles.Get("github")
		if lightStyle == nil {
			lightStyle = styles.Fallback
		}
		var lightBuf bytes.Buffer
		if err := blockHTMLFormatter.WriteCSS(&lightBuf, lightStyle); err != nil {
			chromaCSSErr = fmt.Errorf("write light chroma css: %w", err)
			return
		}

		var out strings.Builder
		out.WriteString("/* Chroma syntax highlighting: github-dark (.dark) and github (.light) */\n")
		out.WriteString(scopeChromaCSS(darkBuf.String(), ".dark"))
		out.WriteByte('\n')
		out.WriteString(scopeChromaCSS(lightBuf.String(), ".light"))
		out.WriteString("\n.dark .chroma { background-color: var(--code-bg); color: var(--fg); }\n")
		out.WriteString(".light .chroma { background-color: var(--code-bg); color: var(--fg); }\n")
		chromaCSSVal = out.String()
	})
	return chromaCSSVal, chromaCSSErr
}

func scopeChromaCSS(raw, prefix string) string {
	var b strings.Builder
	for _, line := range strings.Split(raw, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		rest := trimmed
		if strings.HasPrefix(rest, "/*") {
			if idx := strings.Index(rest, "*/"); idx != -1 {
				rest = strings.TrimSpace(rest[idx+2:])
			}
		}
		braceIdx := strings.IndexByte(rest, '{')
		if braceIdx == -1 {
			b.WriteString(trimmed)
			b.WriteByte('\n')
			continue
		}
		selectors := strings.Split(rest[:braceIdx], ",")
		for i, sel := range selectors {
			selectors[i] = prefix + " " + strings.TrimSpace(sel)
		}
		b.WriteString(strings.Join(selectors, ", "))
		b.WriteByte(' ')
		b.WriteString(rest[braceIdx:])
		b.WriteByte('\n')
	}
	return b.String()
}

// CodeBlock syntax-highlights a fenced code block using Chroma CSS classes.
func CodeBlock(code, lang string) (string, string) {
	lexer := cachedLexerByName(lang)

	langName := ""
	if cfg := lexer.Config(); cfg != nil {
		langName = cfg.Name
	}

	iter, err := lexer.Tokenise(nil, code)
	if err != nil {
		return "<pre class=\"chroma\"><code>" + html.EscapeString(code) + "</code></pre>", langName
	}
	var buf bytes.Buffer
	buf.Grow(len(code) * 2)
	if err := blockHTMLFormatter.Format(&buf, styles.Fallback, iter); err != nil {
		return "<pre class=\"chroma\"><code>" + html.EscapeString(code) + "</code></pre>", langName
	}
	return buf.String(), langName
}

var (
	lexerIndexOnce sync.Once
	lexerIndex     fastLexerIndex
)

type lexerCandidate struct {
	lexer chroma.Lexer
	prio  float32
}

type globCandidate struct {
	pattern string
	prefix  string
	suffix  string
	simple  bool // true when pattern == prefix + "*" + suffix with no other wildcards
	lexer   chroma.Lexer
	prio    float32
}

type fastLexerIndex struct {
	byName       map[string]chroma.Lexer
	byAlias      map[string]chroma.Lexer
	fallback     chroma.Lexer
	primaryExact map[string]lexerCandidate
	primaryExt   map[string]lexerCandidate
	primaryGlobs []globCandidate
	aliasExact   map[string]lexerCandidate
	aliasExt     map[string]lexerCandidate
	aliasGlobs   []globCandidate
}

func initLexerIndex() {
	lexerIndexOnce.Do(func() {
		idx := fastLexerIndex{
			byName:       make(map[string]chroma.Lexer, 512),
			byAlias:      make(map[string]chroma.Lexer, 1024),
			fallback:     chroma.Coalesce(lexers.Fallback),
			primaryExact: make(map[string]lexerCandidate, 128),
			primaryExt:   make(map[string]lexerCandidate, 512),
			aliasExact:   make(map[string]lexerCandidate, 64),
			aliasExt:     make(map[string]lexerCandidate, 128),
		}
		addPattern := func(pat string, l chroma.Lexer, prio float32, exactMap, extMap map[string]lexerCandidate, globs *[]globCandidate) {
			lower := strings.ToLower(pat)
			if strings.HasPrefix(lower, "*.") && !strings.ContainsAny(lower[2:], "*?[\\/") {
				ext := lower[1:] // includes leading dot
				if cur, ok := extMap[ext]; !ok || prio > cur.prio {
					extMap[ext] = lexerCandidate{lexer: l, prio: prio}
				}
				return
			}
			if !strings.ContainsAny(lower, "*?[\\/") {
				if cur, ok := exactMap[lower]; !ok || prio > cur.prio {
					exactMap[lower] = lexerCandidate{lexer: l, prio: prio}
				}
				return
			}
			cand := globCandidate{pattern: lower, lexer: l, prio: prio}
			if !strings.ContainsAny(lower, "?[\\/") && strings.Count(lower, "*") == 1 {
				star := strings.IndexByte(lower, '*')
				cand.prefix = lower[:star]
				cand.suffix = lower[star+1:]
				cand.simple = true
			}
			*globs = append(*globs, cand)
		}
		for _, rawLexer := range lexers.GlobalLexerRegistry.Lexers {
			cfg := rawLexer.Config()
			if cfg == nil {
				continue
			}
			prio := cfg.Priority
			if prio == 0 {
				prio = 1
			}
			coalesced := chroma.Coalesce(rawLexer)
			if cfg.Name != "" {
				nameKey := strings.ToLower(cfg.Name)
				if _, exists := idx.byName[nameKey]; !exists {
					idx.byName[nameKey] = coalesced
				}
			}
			for _, alias := range cfg.Aliases {
				aliasKey := strings.ToLower(alias)
				if _, exists := idx.byAlias[aliasKey]; !exists {
					idx.byAlias[aliasKey] = coalesced
				}
			}
			for _, pat := range cfg.Filenames {
				addPattern(pat, coalesced, prio, idx.primaryExact, idx.primaryExt, &idx.primaryGlobs)
			}
			for _, pat := range cfg.AliasFilenames {
				addPattern(pat, coalesced, prio, idx.aliasExact, idx.aliasExt, &idx.aliasGlobs)
			}
		}
		lexerIndex = idx
	})
}

func cachedLexerByName(lang string) chroma.Lexer {
	initLexerIndex()
	key := strings.ToLower(strings.TrimSpace(lang))
	if key == "" {
		return lexerIndex.fallback
	}
	if l, ok := lexerIndex.byName[key]; ok {
		return l
	}
	if l, ok := lexerIndex.byAlias[key]; ok {
		return l
	}
	if l := cachedMatchLexer(key); l != nil {
		return l
	}
	return lexerIndex.fallback
}

func matchGlobCandidates(base string, globs []globCandidate) chroma.Lexer {
	var best chroma.Lexer
	var bestPrio float32 = -1
	for _, g := range globs {
		if g.prio <= bestPrio {
			continue
		}
		var matched bool
		if g.simple {
			matched = len(base) >= len(g.prefix)+len(g.suffix) &&
				strings.HasPrefix(base, g.prefix) &&
				strings.HasSuffix(base, g.suffix)
		} else {
			matched, _ = path.Match(g.pattern, base)
		}
		if matched {
			best = g.lexer
			bestPrio = g.prio
		}
	}
	return best
}

func cachedMatchLexer(filePath string) chroma.Lexer {
	initLexerIndex()
	base := strings.ToLower(path.Base(filePath))
	if c, ok := lexerIndex.primaryExact[base]; ok {
		return c.lexer
	}
	ext := path.Ext(base)
	if ext != "" {
		if c, ok := lexerIndex.primaryExt[ext]; ok {
			return c.lexer
		}
	}
	if l := matchGlobCandidates(base, lexerIndex.primaryGlobs); l != nil {
		return l
	}
	if c, ok := lexerIndex.aliasExact[base]; ok {
		return c.lexer
	}
	if ext != "" {
		if c, ok := lexerIndex.aliasExt[ext]; ok {
			return c.lexer
		}
	}
	return matchGlobCandidates(base, lexerIndex.aliasGlobs)
}

// LanguageForPath returns the display language name for a file path using the
// cached extension/basename lexer lookup, without reading file contents.
func LanguageForPath(filePath string) string {
	lexer := cachedMatchLexer(filePath)
	if lexer != nil {
		if cfg := lexer.Config(); cfg != nil && cfg.Name != "" {
			return cfg.Name
		}
	}
	return "Plain Text"
}

// CodeFile highlights raw source bytes into a JSON-encoded CodeFileJSON payload.
func CodeFile(relPath string, raw []byte) ([]byte, error) {
	isBin := isBinaryContent(raw)
	payload := CodeFileJSON{
		Path:   relPath,
		Binary: isBin,
	}
	if isBin {
		payload.Language = "Binary"
	} else {
		langName, lines := highlightFileLines(relPath, string(raw))
		payload.Language = langName
		payload.Lines = lines
	}
	return json.Marshal(payload)
}

func isBinaryContent(data []byte) bool {
	n := len(data)
	if n > 8192 {
		n = 8192
	}
	return bytes.IndexByte(data[:n], 0) != -1
}

func highlightFileLines(filePath, content string) (langName string, lines []string) {
	lexer := cachedMatchLexer(filePath)
	if lexer == nil {
		lexer = lexers.Analyse(content)
		if lexer != nil {
			lexer = chroma.Coalesce(lexer)
		}
	}
	if lexer == nil {
		lexer = lexerIndex.fallback
	}
	if cfg := lexer.Config(); cfg != nil && cfg.Name != "" {
		langName = cfg.Name
	} else {
		langName = "Plain Text"
	}

	// Avoid excessive tokenization cost on very large files.
	const maxHighlightBytes = 512 * 1024
	if len(content) > maxHighlightBytes {
		return langName, escapePlainLines(content)
	}

	iter, err := lexer.Tokenise(nil, content)
	if err != nil {
		return langName, escapePlainLines(content)
	}

	tokens := iter.Tokens()
	lineTokens := splitTokensByLine(tokens)

	out := make([]string, len(lineTokens))
	var buf bytes.Buffer
	for i, lt := range lineTokens {
		if len(lt) == 0 {
			out[i] = ""
			continue
		}
		buf.Reset()
		if err := lineHTMLFormatter.Format(&buf, styles.Fallback, chroma.Literator(lt...)); err != nil {
			var plain strings.Builder
			for _, t := range lt {
				plain.WriteString(t.Value)
			}
			out[i] = html.EscapeString(plain.String())
			continue
		}
		out[i] = buf.String()
	}
	return langName, out
}

func escapePlainLines(content string) []string {
	rawLines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	out := make([]string, len(rawLines))
	for i, l := range rawLines {
		out[i] = html.EscapeString(l)
	}
	return out
}

func splitTokensByLine(tokens []chroma.Token) [][]chroma.Token {
	var lines [][]chroma.Token
	var current []chroma.Token
	for _, tok := range tokens {
		val := strings.ReplaceAll(tok.Value, "\r\n", "\n")
		if !strings.Contains(val, "\n") {
			if val != "" {
				current = append(current, chroma.Token{Type: tok.Type, Value: val})
			}
			continue
		}
		parts := strings.Split(val, "\n")
		for i, part := range parts {
			if part != "" {
				current = append(current, chroma.Token{Type: tok.Type, Value: part})
			}
			if i < len(parts)-1 {
				lines = append(lines, current)
				current = nil
			}
		}
	}
	if len(current) > 0 || len(lines) == 0 {
		lines = append(lines, current)
	}
	return lines
}
