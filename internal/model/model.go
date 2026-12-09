package model

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"deepwiki-site/internal/citation"
	"deepwiki-site/internal/codecache"
	"deepwiki-site/internal/schema"
)

// Options configures static model-layer generation.
type Options struct {
	Archive *schema.Archive
	Cache   *codecache.Result
	OutDir  string
}

// Summary reports counts and missing citations produced by Build.
type Summary struct {
	ArticleCount     int
	SnippetCount     int
	CachedFileCount  int
	MissingCitations []string
}

// Build generates the complete static model layer under opts.OutDir.
func Build(opts Options) (*Summary, error) {
	if opts.Archive == nil {
		return nil, errors.New("model: archive is nil")
	}
	if err := opts.Archive.Manifest.Validate(); err != nil {
		return nil, fmt.Errorf("model: invalid manifest: %w", err)
	}
	if strings.TrimSpace(opts.OutDir) == "" {
		return nil, errors.New("model: output directory is required")
	}

	outDir, err := schema.ExpandPath(opts.OutDir)
	if err != nil {
		return nil, fmt.Errorf("model: expand output directory: %w", err)
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return nil, fmt.Errorf("model: create output directory: %w", err)
	}

	cacheMode := codecache.ModeNone
	hasCache := false
	if opts.Cache != nil && opts.Cache.Mode != "" && opts.Cache.Mode != codecache.ModeNone {
		if opts.Cache.Mode != codecache.ModeCited && opts.Cache.Mode != codecache.ModeFull {
			return nil, fmt.Errorf("model: unsupported cache mode %q", opts.Cache.Mode)
		}
		if strings.TrimSpace(opts.Cache.CacheDir) == "" {
			return nil, errors.New("model: cache directory is required when code cache is enabled")
		}
		cacheMode = opts.Cache.Mode
		hasCache = true
	}

	manifest := opts.Archive.Manifest
	flatTOC := schema.FlattenTOC(manifest.TOC)
	idToSlug := schema.BuildIDToSlugMap(manifest.TOC)

	tocArticles := make(map[string]string, len(flatTOC))
	for _, node := range flatTOC {
		md, ok := opts.Archive.Articles[node.Slug]
		if !ok {
			return nil, fmt.Errorf("model: missing article content for slug %q", node.Slug)
		}
		tocArticles[node.Slug] = md
	}

	summary := &Summary{
		ArticleCount: len(flatTOC),
	}
	missingSet := make(map[string]struct{})
	if hasCache {
		for _, p := range opts.Cache.MissingCited {
			missingSet[p] = struct{}{}
		}
	}

	if err := writeLLMsTxt(outDir, manifest, cacheMode, hasCache); err != nil {
		return nil, err
	}

	if err := writeArticlesAndFull(outDir, manifest, flatTOC, tocArticles, idToSlug, opts.Cache, hasCache); err != nil {
		return nil, err
	}

	snippets := citation.CollectSnippets(tocArticles)
	summary.SnippetCount = len(snippets)
	if err := writeSnippets(outDir, manifest, snippets, opts.Cache, hasCache, missingSet); err != nil {
		return nil, err
	}

	if hasCache {
		copied, err := copyCachedCodeAndIndex(outDir, opts.Cache, cacheMode)
		if err != nil {
			return nil, err
		}
		summary.CachedFileCount = copied
	}

	if err := copyAssets(outDir, opts.Archive.Assets); err != nil {
		return nil, err
	}

	if len(missingSet) > 0 {
		summary.MissingCitations = make([]string, 0, len(missingSet))
		for p := range missingSet {
			summary.MissingCitations = append(summary.MissingCitations, p)
		}
		sort.Strings(summary.MissingCitations)
	}

	return summary, nil
}

func writeLLMsTxt(outDir string, manifest schema.Manifest, cacheMode codecache.Mode, hasCache bool) error {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n", manifest.Title)
	fmt.Fprintf(&b, "- Commit: `%s`\n", manifest.CommitHash)
	fmt.Fprintf(&b, "- GitHub: %s\n", manifest.GitHubURL)
	fmt.Fprintf(&b, "- DeepWiki: %s\n", manifest.DeepWikiURL)
	fmt.Fprintf(&b, "- Code cache: %s\n", cacheMode)

	b.WriteString("\n## Index\n\n")
	b.WriteString("- [Full documentation](llms-full.txt)\n")
	if hasCache {
		b.WriteString("- [Code index](code-index.txt)\n")
	}

	b.WriteString("\n## Articles\n\n")
	writeTOCList(&b, manifest.TOC, 0)

	return writeFileAtomic(filepath.Join(outDir, "llms.txt"), []byte(b.String()))
}

func writeTOCList(b *strings.Builder, nodes []schema.TocNode, depth int) {
	indent := strings.Repeat("  ", depth)
	for _, node := range nodes {
		fmt.Fprintf(b, "%s- [%s](md/%s.md)\n", indent, node.Title, node.Slug)
		if len(node.Children) > 0 {
			writeTOCList(b, node.Children, depth+1)
		}
	}
}

func writeArticlesAndFull(
	outDir string,
	manifest schema.Manifest,
	flatTOC []schema.TocNode,
	tocArticles map[string]string,
	idToSlug map[string]string,
	cache *codecache.Result,
	hasCache bool,
) error {
	mdDir := filepath.Join(outDir, "md")
	if err := os.MkdirAll(mdDir, 0o755); err != nil {
		return fmt.Errorf("model: create md directory: %w", err)
	}

	var full strings.Builder
	fmt.Fprintf(&full, "# %s\n\n", manifest.Title)
	fmt.Fprintf(&full, "Commit: `%s`\n", manifest.CommitHash)
	fmt.Fprintf(&full, "GitHub: %s\n", manifest.GitHubURL)
	fmt.Fprintf(&full, "DeepWiki: %s\n", manifest.DeepWikiURL)

	for _, node := range flatTOC {
		raw := tocArticles[node.Slug]
		rewrittenMD := rewriteArticle(raw, idToSlug, cache, hasCache, "../", "")
		outPath := filepath.Join(mdDir, node.Slug+".md")
		if err := writeFileAtomic(outPath, []byte(rewrittenMD)); err != nil {
			return fmt.Errorf("model: write article %q: %w", node.Slug, err)
		}

		rewrittenFull := rewriteArticle(raw, idToSlug, cache, hasCache, "", "md/")
		fmt.Fprintf(&full, "\n================================================================================\n")
		fmt.Fprintf(&full, "Article %s: %s (md/%s.md)\n", node.ID, node.Title, node.Slug)
		fmt.Fprintf(&full, "================================================================================\n\n")
		full.WriteString(strings.TrimRight(rewrittenFull, "\n"))
		full.WriteString("\n")
	}

	if err := writeFileAtomic(filepath.Join(outDir, "llms-full.txt"), []byte(full.String())); err != nil {
		return fmt.Errorf("model: write llms-full.txt: %w", err)
	}
	return nil
}

func rewriteArticle(
	md string,
	idToSlug map[string]string,
	cache *codecache.Result,
	hasCache bool,
	rootPrefix string,
	articlePrefix string,
) string {
	md, _ = citation.ExtractRelevantSourceFiles(md)
	rewritten := citation.RewriteMarkdown(md, func(c citation.Citation) string {
		switch c.Kind {
		case citation.KindRange:
			base := path.Base(c.Path)
			var label string
			if c.StartLine == c.EndLine {
				label = fmt.Sprintf("%s L%d", base, c.StartLine)
			} else {
				label = fmt.Sprintf("%s L%d-%d", base, c.StartLine, c.EndLine)
			}
			target := fmt.Sprintf("%ssnippets/%s/L%d-L%d.md", rootPrefix, c.Path, c.StartLine, c.EndLine)
			return fmt.Sprintf("[%s](%s)", label, target)
		case citation.KindFile:
			label := c.Label
			if label == "" {
				label = c.Path
			}
			if hasCache && cache != nil && cache.CitedFiles[c.Path] {
				return fmt.Sprintf("[%s](%scode/%s)", label, rootPrefix, c.Path)
			}
			return fmt.Sprintf("[%s](%s)", label, c.Path)
		default:
			return c.Raw
		}
	})
	return rewriteSectionLinks(rewritten, idToSlug, articlePrefix)
}

func rewriteSectionLinks(md string, idToSlug map[string]string, articlePrefix string) string {
	if len(idToSlug) == 0 {
		return md
	}
	var out strings.Builder
	out.Grow(len(md))

	var fenceChar byte
	var fenceLen int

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
			out.WriteString(line)
			out.WriteString(nl)
			continue
		}

		if ch, n := openingFence(trimmedCR); n > 0 {
			fenceChar = ch
			fenceLen = n
			out.WriteString(line)
			out.WriteString(nl)
			continue
		}

		out.WriteString(rewriteSectionLinksLine(line, idToSlug, articlePrefix))
		out.WriteString(nl)
	}
	return out.String()
}

func rewriteSectionLinksLine(line string, idToSlug map[string]string, articlePrefix string) string {
	var out strings.Builder
	out.Grow(len(line))

	i := 0
	for i < len(line) {
		if line[i] == '`' {
			ticks := 0
			for i+ticks < len(line) && line[i+ticks] == '`' {
				ticks++
			}
			closeIdx := findClosingBackticks(line, i+ticks, ticks)
			if closeIdx != -1 {
				end := closeIdx + ticks
				out.WriteString(line[i:end])
				i = end
				continue
			}
			out.WriteString(line[i : i+ticks])
			i += ticks
			continue
		}

		if line[i] == '!' && i+1 < len(line) && line[i+1] == '[' {
			out.WriteString("![")
			i += 2
			continue
		}

		if line[i] == '[' {
			label, href, end, ok := parseMarkdownLink(line, i)
			if ok {
				trimmedHref := strings.TrimSpace(href)
				if strings.HasPrefix(trimmedHref, "#") {
					id := strings.TrimPrefix(trimmedHref, "#")
					if slug, found := idToSlug[id]; found {
						fmt.Fprintf(&out, "[%s](%s%s.md)", label, articlePrefix, slug)
						i = end
						continue
					}
				}
			}
		}

		out.WriteByte(line[i])
		i++
	}
	return out.String()
}

func writeSnippets(
	outDir string,
	manifest schema.Manifest,
	snippets []citation.SnippetKey,
	cache *codecache.Result,
	hasCache bool,
	missingSet map[string]struct{},
) error {
	// Cache split source lines per file so multi-snippet files are read once.
	type cachedLines struct {
		lines   []string
		missing bool
	}
	fileCache := make(map[string]cachedLines)
	madeDirs := make(map[string]bool)

	for _, s := range snippets {
		var content string
		if !hasCache {
			content = renderSnippetWithoutCache(manifest, s)
		} else {
			entry, ok := fileCache[s.Path]
			if !ok {
				srcPath := filepath.Join(cache.CacheDir, filepath.FromSlash(s.Path))
				data, err := os.ReadFile(srcPath)
				if err != nil {
					if errors.Is(err, os.ErrNotExist) {
						entry = cachedLines{missing: true}
					} else {
						return fmt.Errorf("model: read cached file %q: %w", s.Path, err)
					}
				} else {
					entry = cachedLines{lines: splitSourceLines(string(data))}
				}
				fileCache[s.Path] = entry
			}
			if entry.missing {
				missingSet[s.Path] = struct{}{}
				content = renderSnippetMissing(manifest, s)
			} else {
				content = renderSnippetFromLines(manifest, s, entry.lines)
			}
		}

		outPath := filepath.Join(outDir, "snippets", filepath.FromSlash(s.Path), fmt.Sprintf("L%d-L%d.md", s.StartLine, s.EndLine))
		if err := writeFileWithDirCache(outPath, []byte(content), madeDirs); err != nil {
			return fmt.Errorf("model: write snippet %s L%d-L%d: %w", s.Path, s.StartLine, s.EndLine, err)
		}
	}
	return nil
}

func formatLineRange(start, end int) string {
	if start == end {
		return fmt.Sprintf("L%d", start)
	}
	return fmt.Sprintf("L%d-L%d", start, end)
}

func renderSnippetFromLines(manifest schema.Manifest, s citation.SnippetKey, lines []string) string {
	extracted := sliceLines(lines, s.StartLine, s.EndLine)
	lang := langFromPath(s.Path)
	fence := safeFence(extracted)

	var b strings.Builder
	fmt.Fprintf(&b, "# %s (%s)\n\n", s.Path, formatLineRange(s.StartLine, s.EndLine))
	fmt.Fprintf(&b, "- File: `%s`\n", s.Path)
	fmt.Fprintf(&b, "- Lines: %d-%d\n", s.StartLine, s.EndLine)
	fmt.Fprintf(&b, "- Commit: `%s`\n\n", manifest.CommitHash)
	fmt.Fprintf(&b, "%s%s\n", fence, lang)
	if extracted != "" {
		b.WriteString(extracted)
		if !strings.HasSuffix(extracted, "\n") {
			b.WriteByte('\n')
		}
	}
	fmt.Fprintf(&b, "%s\n", fence)
	return b.String()
}

func renderSnippetMissing(manifest schema.Manifest, s citation.SnippetKey) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s (%s)\n\n", s.Path, formatLineRange(s.StartLine, s.EndLine))
	fmt.Fprintf(&b, "- File: `%s`\n", s.Path)
	fmt.Fprintf(&b, "- Lines: %d-%d\n", s.StartLine, s.EndLine)
	fmt.Fprintf(&b, "- Commit: `%s`\n\n", manifest.CommitHash)
	fmt.Fprintf(&b, "The cited file `%s` was not found at commit `%s`.\n", s.Path, manifest.CommitHash)
	return b.String()
}

func renderSnippetWithoutCache(manifest schema.Manifest, s citation.SnippetKey) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s (%s)\n\n", s.Path, formatLineRange(s.StartLine, s.EndLine))
	fmt.Fprintf(&b, "- File: `%s`\n", s.Path)
	fmt.Fprintf(&b, "- Lines: %d-%d\n", s.StartLine, s.EndLine)
	fmt.Fprintf(&b, "- Commit: `%s`\n\n", manifest.CommitHash)
	b.WriteString("Local code cache is absent for this build. Fetch these lines with the GitHub CLI:\n\n")
	b.WriteString("```bash\n")
	fmt.Fprintf(&b, "gh api repos/%s/%s/contents/%s?ref=%s --jq .content | base64 -d | sed -n '%d,%dp'\n",
		manifest.Owner, manifest.Repo, s.Path, manifest.CommitHash, s.StartLine, s.EndLine)
	b.WriteString("```\n")
	return b.String()
}

func splitSourceLines(source string) []string {
	normalized := strings.ReplaceAll(source, "\r\n", "\n")
	normalized = strings.TrimSuffix(normalized, "\n")
	if normalized == "" {
		return nil
	}
	return strings.Split(normalized, "\n")
}

func sliceLines(lines []string, startLine, endLine int) string {
	if len(lines) == 0 {
		return ""
	}
	if startLine < 1 {
		startLine = 1
	}
	if startLine > len(lines) || endLine < startLine {
		return ""
	}
	if endLine > len(lines) {
		endLine = len(lines)
	}
	return strings.Join(lines[startLine-1:endLine], "\n")
}

func safeFence(content string) string {
	maxRun := 0
	cur := 0
	for i := 0; i < len(content); i++ {
		if content[i] == '`' {
			cur++
			if cur > maxRun {
				maxRun = cur
			}
		} else {
			cur = 0
		}
	}
	fenceLen := 3
	if maxRun >= fenceLen {
		fenceLen = maxRun + 1
	}
	return strings.Repeat("`", fenceLen)
}

func copyCachedCodeAndIndex(outDir string, cache *codecache.Result, mode codecache.Mode) (int, error) {
	var files []string
	switch mode {
	case codecache.ModeCited:
		for f, ok := range cache.CitedFiles {
			if ok {
				files = append(files, f)
			}
		}
		sort.Strings(files)
	case codecache.ModeFull:
		seen := make(map[string]struct{}, len(cache.AllFiles))
		for _, f := range cache.AllFiles {
			if _, ok := seen[f]; ok {
				continue
			}
			seen[f] = struct{}{}
			files = append(files, f)
		}
		sort.Strings(files)
	}

	madeDirs := make(map[string]bool)
	copied := make([]string, 0, len(files))
	for _, rel := range files {
		cleaned, err := cleanRelPath(rel)
		if err != nil {
			return 0, fmt.Errorf("model: invalid cached file path %q: %w", rel, err)
		}
		src := filepath.Join(cache.CacheDir, filepath.FromSlash(cleaned))
		dst := filepath.Join(outDir, "code", filepath.FromSlash(cleaned))
		if err := copyFileWithDirCache(src, dst, madeDirs); err != nil {
			return 0, fmt.Errorf("model: copy cached file %q: %w", cleaned, err)
		}
		copied = append(copied, cleaned)
	}

	var idx strings.Builder
	for _, rel := range copied {
		if mode == codecache.ModeFull && cache.CitedFiles[rel] {
			fmt.Fprintf(&idx, "code/%s [cited]\n", rel)
		} else {
			fmt.Fprintf(&idx, "code/%s\n", rel)
		}
	}
	if err := writeFileAtomic(filepath.Join(outDir, "code-index.txt"), []byte(idx.String())); err != nil {
		return 0, fmt.Errorf("model: write code-index.txt: %w", err)
	}

	return len(copied), nil
}

func copyAssets(outDir string, assets map[string][]byte) error {
	if len(assets) == 0 {
		return nil
	}
	keys := make([]string, 0, len(assets))
	for k := range assets {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, rel := range keys {
		cleaned, err := cleanRelPath(rel)
		if err != nil {
			return fmt.Errorf("model: invalid asset path %q: %w", rel, err)
		}
		dst := filepath.Join(outDir, filepath.FromSlash(cleaned))
		if err := writeFileAtomic(dst, assets[rel]); err != nil {
			return fmt.Errorf("model: write asset %q: %w", cleaned, err)
		}
	}
	return nil
}

func ensureDirCached(dir string, madeDirs map[string]bool) error {
	if madeDirs[dir] {
		return nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	madeDirs[dir] = true
	return nil
}

func copyFileWithDirCache(src, dst string, madeDirs map[string]bool) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	if err := ensureDirCached(filepath.Dir(dst), madeDirs); err != nil {
		return err
	}
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func writeFileWithDirCache(dst string, data []byte, madeDirs map[string]bool) error {
	if err := ensureDirCached(filepath.Dir(dst), madeDirs); err != nil {
		return err
	}
	return os.WriteFile(dst, data, 0o644)
}

func writeFileAtomic(dst string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	return os.WriteFile(dst, data, 0o644)
}

func cleanRelPath(raw string) (string, error) {
	s := strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/")
	if s == "" {
		return "", errors.New("empty path")
	}
	if strings.HasPrefix(s, "/") {
		return "", errors.New("path must be relative")
	}
	cleaned := path.Clean(s)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", errors.New("path escapes root")
	}
	return cleaned, nil
}

func langFromPath(p string) string {
	base := path.Base(p)
	switch base {
	case "Dockerfile":
		return "dockerfile"
	case "Makefile":
		return "makefile"
	}
	switch strings.ToLower(path.Ext(base)) {
	case ".go":
		return "go"
	case ".dart":
		return "dart"
	case ".js", ".mjs", ".cjs":
		return "javascript"
	case ".jsx":
		return "jsx"
	case ".ts":
		return "typescript"
	case ".tsx":
		return "tsx"
	case ".py":
		return "python"
	case ".rb":
		return "ruby"
	case ".rs":
		return "rust"
	case ".java":
		return "java"
	case ".kt", ".kts":
		return "kotlin"
	case ".c", ".h":
		return "c"
	case ".cpp", ".cc", ".cxx", ".hpp":
		return "cpp"
	case ".cs":
		return "csharp"
	case ".swift":
		return "swift"
	case ".php":
		return "php"
	case ".sh", ".bash", ".zsh":
		return "bash"
	case ".yaml", ".yml":
		return "yaml"
	case ".json":
		return "json"
	case ".toml":
		return "toml"
	case ".xml":
		return "xml"
	case ".html", ".htm":
		return "html"
	case ".css":
		return "css"
	case ".scss":
		return "scss"
	case ".sql":
		return "sql"
	case ".md", ".markdown":
		return "markdown"
	case ".proto":
		return "protobuf"
	case ".tf":
		return "hcl"
	case ".lua":
		return "lua"
	case ".scala":
		return "scala"
	case ".ex", ".exs":
		return "elixir"
	case ".zig":
		return "zig"
	case ".nix":
		return "nix"
	default:
		return ""
	}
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
