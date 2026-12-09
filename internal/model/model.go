package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"

	"deepwiki-site/internal/citation"
	"deepwiki-site/internal/codecache"
	"deepwiki-site/internal/schema"
)

// Options configures static model-layer generation.
type Options struct {
	Archive *schema.Archive
	Cache   *codecache.Result
	OutDir  string
	Refresh bool
}

// Summary reports counts and missing citations produced by Build.
type Summary struct {
	ArticleCount     int
	SnippetCount     int
	CachedFileCount  int
	MissingCitations []string
}

// Build generates the complete static model layer under opts.OutDir.
func Build(ctx context.Context, opts Options) (*Summary, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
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
	archiveFP := opts.Archive.Fingerprint()
	if !opts.Refresh {
		if cachedSummary, ok := loadMatchingModelCache(outDir, archiveFP, manifest.CommitHash, cacheMode, opts.Cache, hasCache); ok {
			return cachedSummary, nil
		}
	}
	_ = os.Remove(filepath.Join(outDir, modelCacheMarkerName))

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

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := writeLLMsTxt(outDir, manifest, cacheMode, hasCache); err != nil {
		return nil, err
	}

	snippets, err := writeArticlesAndFull(ctx, outDir, manifest, flatTOC, tocArticles, idToSlug, opts.Cache, hasCache)
	if err != nil {
		return nil, err
	}

	summary.SnippetCount = len(snippets)
	if err := writeSnippets(ctx, outDir, manifest, snippets, opts.Cache, hasCache, missingSet); err != nil {
		return nil, err
	}

	if hasCache {
		copied, err := copyCachedCodeAndIndex(ctx, outDir, opts.Cache, cacheMode, opts.Refresh)
		if err != nil {
			return nil, err
		}
		summary.CachedFileCount = copied
	}

	if err := copyAssets(ctx, outDir, opts.Archive.Assets); err != nil {
		return nil, err
	}

	if len(missingSet) > 0 {
		summary.MissingCitations = make([]string, 0, len(missingSet))
		for p := range missingSet {
			summary.MissingCitations = append(summary.MissingCitations, p)
		}
		sort.Strings(summary.MissingCitations)
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	if archiveFP != "" {
		var missingCited []string
		if hasCache && opts.Cache != nil {
			missingCited = opts.Cache.MissingCited
		}
		if markerBytes, err := json.Marshal(modelCacheMarker{
			ArchiveFingerprint: archiveFP,
			CommitHash:         manifest.CommitHash,
			CacheMode:          string(cacheMode),
			CachedFileCount:    expectedCodeFileCount(opts.Cache, cacheMode),
			MissingCited:       missingCited,
			Summary:            *summary,
		}); err == nil {
			_ = os.WriteFile(filepath.Join(outDir, modelCacheMarkerName), markerBytes, 0o644)
		}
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
	ctx context.Context,
	outDir string,
	manifest schema.Manifest,
	flatTOC []schema.TocNode,
	tocArticles map[string]string,
	idToSlug map[string]string,
	cache *codecache.Result,
	hasCache bool,
) ([]citation.SnippetKey, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	mdDir := filepath.Join(outDir, "md")
	if err := os.MkdirAll(mdDir, 0o755); err != nil {
		return nil, fmt.Errorf("model: create md directory: %w", err)
	}

	fullParts := make([]string, len(flatTOC))
	articleSnippets := make([][]citation.SnippetKey, len(flatTOC))

	workers := runtime.GOMAXPROCS(0)
	if workers < 1 {
		workers = 1
	}
	if workers > len(flatTOC) {
		workers = len(flatTOC)
	}

	jobCh := make(chan int, len(flatTOC))
	for idx := range flatTOC {
		jobCh <- idx
	}
	close(jobCh)

	var (
		wg       sync.WaitGroup
		errMu    sync.Mutex
		firstErr error
	)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-ctx.Done():
					return
				default:
				}
				var (
					idx int
					ok  bool
				)
				select {
				case <-ctx.Done():
					return
				case idx, ok = <-jobCh:
					if !ok {
						return
					}
				}
				node := flatTOC[idx]
				raw := tocArticles[node.Slug]
				rewrittenMD, rewrittenFull, snips := rewriteArticleDual(raw, idToSlug, cache, hasCache)
				outPath := filepath.Join(mdDir, node.Slug+".md")
				if err := os.WriteFile(outPath, []byte(rewrittenMD), 0o644); err != nil {
					errMu.Lock()
					if firstErr == nil {
						firstErr = fmt.Errorf("model: write article %q: %w", node.Slug, err)
					}
					errMu.Unlock()
					return
				}
				fullParts[idx] = rewrittenFull
				articleSnippets[idx] = snips
			}
		}()
	}
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	totalFullLen := 512
	for _, part := range fullParts {
		totalFullLen += len(part) + 256
	}
	var full strings.Builder
	full.Grow(totalFullLen)
	fmt.Fprintf(&full, "# %s\n\n", manifest.Title)
	fmt.Fprintf(&full, "Commit: `%s`\n", manifest.CommitHash)
	fmt.Fprintf(&full, "GitHub: %s\n", manifest.GitHubURL)
	fmt.Fprintf(&full, "DeepWiki: %s\n", manifest.DeepWikiURL)

	for idx, node := range flatTOC {
		full.WriteString("\n================================================================================\nArticle ")
		full.WriteString(node.ID)
		full.WriteString(": ")
		full.WriteString(node.Title)
		full.WriteString(" (md/")
		full.WriteString(node.Slug)
		full.WriteString(".md)\n================================================================================\n\n")
		full.WriteString(strings.TrimRight(fullParts[idx], "\n"))
		full.WriteByte('\n')
	}

	if err := os.WriteFile(filepath.Join(outDir, "llms-full.txt"), []byte(full.String()), 0o644); err != nil {
		return nil, fmt.Errorf("model: write llms-full.txt: %w", err)
	}

	seen := make(map[citation.SnippetKey]struct{})
	for _, list := range articleSnippets {
		for _, k := range list {
			seen[k] = struct{}{}
		}
	}
	snippets := make([]citation.SnippetKey, 0, len(seen))
	for k := range seen {
		snippets = append(snippets, k)
	}
	sort.Slice(snippets, func(i, j int) bool {
		if snippets[i].Path != snippets[j].Path {
			return snippets[i].Path < snippets[j].Path
		}
		if snippets[i].StartLine != snippets[j].StartLine {
			return snippets[i].StartLine < snippets[j].StartLine
		}
		return snippets[i].EndLine < snippets[j].EndLine
	})
	return snippets, nil
}

func rewriteArticleDual(
	raw string,
	idToSlug map[string]string,
	cache *codecache.Result,
	hasCache bool,
) (string, string, []citation.SnippetKey) {
	bodyMD, sourcesMD := citation.ExtractRelevantSourceFiles(raw)
	var snips []citation.SnippetKey
	mdOut, fullOut := citation.RewriteMarkdownDual(bodyMD, func(c citation.Citation) (string, string) {
		switch c.Kind {
		case citation.KindRange:
			snips = append(snips, citation.SnippetKey{
				Path:      c.Path,
				StartLine: c.StartLine,
				EndLine:   c.EndLine,
			})
			base := path.Base(c.Path)
			startStr := strconv.Itoa(c.StartLine)
			endStr := strconv.Itoa(c.EndLine)
			var label string
			if c.StartLine == c.EndLine {
				label = base + " L" + startStr
			} else {
				label = base + " L" + startStr + "-" + endStr
			}
			suffix := "snippets/" + c.Path + "/L" + startStr + "-L" + endStr + ".md"
			return "[" + label + "](../" + suffix + ")", "[" + label + "](" + suffix + ")"
		case citation.KindFile:
			label := c.Label
			if label == "" {
				label = c.Path
			}
			if hasCache && cache != nil && cache.CitedFiles[c.Path] {
				return "[" + label + "](../code/" + c.Path + ")", "[" + label + "](code/" + c.Path + ")"
			}
			link := "[" + label + "](" + c.Path + ")"
			return link, link
		default:
			return c.Raw, c.Raw
		}
	})
	if sourcesMD != "" {
		for _, c := range citation.ParseMarkdown(sourcesMD) {
			if c.Kind == citation.KindRange {
				snips = append(snips, citation.SnippetKey{
					Path:      c.Path,
					StartLine: c.StartLine,
					EndLine:   c.EndLine,
				})
			}
		}
	}
	return rewriteSectionLinks(mdOut, idToSlug, ""), rewriteSectionLinks(fullOut, idToSlug, "md/"), snips
}

func rewriteSectionLinks(md string, idToSlug map[string]string, articlePrefix string) string {
	if len(idToSlug) == 0 || !strings.Contains(md, "#") || !strings.Contains(md, "](") {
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

		if strings.IndexByte(line, '#') != -1 && strings.Contains(line, "](") {
			out.WriteString(rewriteSectionLinksLine(line, idToSlug, articlePrefix))
		} else {
			out.WriteString(line)
		}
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
	ctx context.Context,
	outDir string,
	manifest schema.Manifest,
	snippets []citation.SnippetKey,
	cache *codecache.Result,
	hasCache bool,
	missingSet map[string]struct{},
) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(snippets) == 0 {
		return nil
	}

	type snippetGroup struct {
		path string
		dir  string
		keys []citation.SnippetKey
	}
	groupIdx := make(map[string]int)
	groups := make([]snippetGroup, 0)
	for _, s := range snippets {
		idx, ok := groupIdx[s.Path]
		if !ok {
			idx = len(groups)
			groupIdx[s.Path] = idx
			groups = append(groups, snippetGroup{
				path: s.Path,
				dir:  filepath.Join(outDir, "snippets", filepath.FromSlash(s.Path)),
			})
		}
		groups[idx].keys = append(groups[idx].keys, s)
	}

	for _, g := range groups {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := os.MkdirAll(g.dir, 0o755); err != nil {
			return fmt.Errorf("model: create snippet dir %q: %w", g.path, err)
		}
	}

	workers := runtime.GOMAXPROCS(0)
	if workers < 1 {
		workers = 1
	}
	if workers > len(groups) {
		workers = len(groups)
	}

	jobs := make(chan snippetGroup, len(groups))
	for _, g := range groups {
		jobs <- g
	}
	close(jobs)

	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		firstErr error
	)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-ctx.Done():
					return
				default:
				}
				var (
					g  snippetGroup
					ok bool
				)
				select {
				case <-ctx.Done():
					return
				case g, ok = <-jobs:
					if !ok {
						return
					}
				}
				var (
					lines   []string
					missing bool
				)
				if hasCache {
					srcPath := filepath.Join(cache.CacheDir, filepath.FromSlash(g.path))
					data, err := os.ReadFile(srcPath)
					if err != nil {
						if errors.Is(err, os.ErrNotExist) {
							missing = true
							mu.Lock()
							missingSet[g.path] = struct{}{}
							mu.Unlock()
						} else {
							mu.Lock()
							if firstErr == nil {
								firstErr = fmt.Errorf("model: read cached file %q: %w", g.path, err)
							}
							mu.Unlock()
							return
						}
					} else {
						lines = splitSourceLines(string(data))
					}
				}

				for _, s := range g.keys {
					if ctx.Err() != nil {
						return
					}
					var content string
					switch {
					case !hasCache:
						content = renderSnippetWithoutCache(manifest, s)
					case missing:
						content = renderSnippetMissing(manifest, s)
					default:
						content = renderSnippetFromLines(manifest, s, lines)
					}
					outPath := filepath.Join(g.dir, fmt.Sprintf("L%d-L%d.md", s.StartLine, s.EndLine))
					if err := os.WriteFile(outPath, []byte(content), 0o644); err != nil {
						mu.Lock()
						if firstErr == nil {
							firstErr = fmt.Errorf("model: write snippet %s L%d-L%d: %w", s.Path, s.StartLine, s.EndLine, err)
						}
						mu.Unlock()
						return
					}
				}
			}
		}()
	}
	wg.Wait()
	if firstErr != nil {
		return firstErr
	}
	return ctx.Err()
}

func formatLineRange(start, end int) string {
	if start == end {
		return "L" + strconv.Itoa(start)
	}
	return "L" + strconv.Itoa(start) + "-L" + strconv.Itoa(end)
}

func renderSnippetFromLines(manifest schema.Manifest, s citation.SnippetKey, lines []string) string {
	extracted := sliceLines(lines, s.StartLine, s.EndLine)
	lang := langFromPath(s.Path)
	fence := safeFence(extracted)
	startStr := strconv.Itoa(s.StartLine)
	endStr := strconv.Itoa(s.EndLine)

	var b strings.Builder
	b.Grow(len(extracted) + len(s.Path)*2 + len(manifest.CommitHash) + 96)
	b.WriteString("# ")
	b.WriteString(s.Path)
	b.WriteString(" (")
	b.WriteString(formatLineRange(s.StartLine, s.EndLine))
	b.WriteString(")\n\n- File: `")
	b.WriteString(s.Path)
	b.WriteString("`\n- Lines: ")
	b.WriteString(startStr)
	b.WriteByte('-')
	b.WriteString(endStr)
	b.WriteString("\n- Commit: `")
	b.WriteString(manifest.CommitHash)
	b.WriteString("`\n\n")
	b.WriteString(fence)
	b.WriteString(lang)
	b.WriteByte('\n')
	if extracted != "" {
		b.WriteString(extracted)
		if !strings.HasSuffix(extracted, "\n") {
			b.WriteByte('\n')
		}
	}
	b.WriteString(fence)
	b.WriteByte('\n')
	return b.String()
}

func renderSnippetMissing(manifest schema.Manifest, s citation.SnippetKey) string {
	startStr := strconv.Itoa(s.StartLine)
	endStr := strconv.Itoa(s.EndLine)
	var b strings.Builder
	b.Grow(len(s.Path)*3 + len(manifest.CommitHash)*2 + 128)
	b.WriteString("# ")
	b.WriteString(s.Path)
	b.WriteString(" (")
	b.WriteString(formatLineRange(s.StartLine, s.EndLine))
	b.WriteString(")\n\n- File: `")
	b.WriteString(s.Path)
	b.WriteString("`\n- Lines: ")
	b.WriteString(startStr)
	b.WriteByte('-')
	b.WriteString(endStr)
	b.WriteString("\n- Commit: `")
	b.WriteString(manifest.CommitHash)
	b.WriteString("`\n\nThe cited file `")
	b.WriteString(s.Path)
	b.WriteString("` was not found at commit `")
	b.WriteString(manifest.CommitHash)
	b.WriteString("`.\n")
	return b.String()
}

func renderSnippetWithoutCache(manifest schema.Manifest, s citation.SnippetKey) string {
	startStr := strconv.Itoa(s.StartLine)
	endStr := strconv.Itoa(s.EndLine)
	var b strings.Builder
	b.Grow(len(s.Path)*3 + len(manifest.CommitHash)*2 + 256)
	b.WriteString("# ")
	b.WriteString(s.Path)
	b.WriteString(" (")
	b.WriteString(formatLineRange(s.StartLine, s.EndLine))
	b.WriteString(")\n\n- File: `")
	b.WriteString(s.Path)
	b.WriteString("`\n- Lines: ")
	b.WriteString(startStr)
	b.WriteByte('-')
	b.WriteString(endStr)
	b.WriteString("\n- Commit: `")
	b.WriteString(manifest.CommitHash)
	b.WriteString("`\n\nLocal code cache is absent for this build. Fetch these lines with the GitHub CLI:\n\n```bash\ngh api repos/")
	b.WriteString(manifest.Owner)
	b.WriteByte('/')
	b.WriteString(manifest.Repo)
	b.WriteString("/contents/")
	b.WriteString(s.Path)
	b.WriteString("?ref=")
	b.WriteString(manifest.CommitHash)
	b.WriteString(" --jq .content | base64 -d | sed -n '")
	b.WriteString(startStr)
	b.WriteByte(',')
	b.WriteString(endStr)
	b.WriteString("p'\n```\n")
	return b.String()
}

func splitSourceLines(source string) []string {
	normalized := source
	if strings.IndexByte(normalized, '\r') != -1 {
		normalized = strings.ReplaceAll(normalized, "\r\n", "\n")
	}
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

const (
	codeCacheMarkerName  = ".dw-code-cache.json"
	modelCacheMarkerName = ".dw-model-cache.json"
)

type modelCacheMarker struct {
	ArchiveFingerprint string   `json:"archive_fingerprint"`
	CommitHash         string   `json:"commit_hash"`
	CacheMode          string   `json:"cache_mode"`
	CachedFileCount    int      `json:"cached_file_count"`
	MissingCited       []string `json:"missing_cited,omitempty"`
	Summary            Summary  `json:"summary"`
}

func expectedCodeFileCount(cache *codecache.Result, mode codecache.Mode) int {
	if cache == nil {
		return 0
	}
	if mode == codecache.ModeCited {
		return len(cache.CitedFiles)
	}
	if mode == codecache.ModeFull {
		return len(cache.AllFiles)
	}
	return 0
}

func stringSlicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func loadMatchingModelCache(outDir, archiveFP, commitHash string, mode codecache.Mode, cache *codecache.Result, hasCache bool) (*Summary, bool) {
	if archiveFP == "" {
		return nil, false
	}
	raw, err := os.ReadFile(filepath.Join(outDir, modelCacheMarkerName))
	if err != nil {
		return nil, false
	}
	var m modelCacheMarker
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, false
	}
	if m.ArchiveFingerprint != archiveFP || m.CommitHash != commitHash || m.CacheMode != string(mode) {
		return nil, false
	}
	if m.CachedFileCount != expectedCodeFileCount(cache, mode) {
		return nil, false
	}
	var missingCited []string
	if hasCache && cache != nil {
		missingCited = cache.MissingCited
	}
	if !stringSlicesEqual(m.MissingCited, missingCited) {
		return nil, false
	}
	if _, err := os.Stat(filepath.Join(outDir, "llms.txt")); err != nil {
		return nil, false
	}
	if _, err := os.Stat(filepath.Join(outDir, "llms-full.txt")); err != nil {
		return nil, false
	}
	if hasCache && !codeCacheMarkerMatches(outDir, cache.CommitHash, mode, expectedCodeFileCount(cache, mode)) {
		return nil, false
	}
	sum := m.Summary
	return &sum, true
}

type codeCacheMarker struct {
	CommitHash string `json:"commit_hash"`
	Mode       string `json:"mode"`
	FileCount  int    `json:"file_count"`
}

var copyBufPool = sync.Pool{
	New: func() any {
		buf := make([]byte, 64*1024)
		return &buf
	},
}

func codeCacheMarkerMatches(outDir, commitHash string, mode codecache.Mode, fileCount int) bool {
	if commitHash == "" {
		return false
	}
	if _, err := os.Stat(filepath.Join(outDir, "code-index.txt")); err != nil {
		return false
	}
	raw, err := os.ReadFile(filepath.Join(outDir, "code", codeCacheMarkerName))
	if err != nil {
		return false
	}
	var m codeCacheMarker
	if err := json.Unmarshal(raw, &m); err != nil {
		return false
	}
	return m.CommitHash == commitHash && m.Mode == string(mode) && m.FileCount == fileCount
}

func copyCachedCodeAndIndex(ctx context.Context, outDir string, cache *codecache.Result, mode codecache.Mode, refresh bool) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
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

	if !refresh && codeCacheMarkerMatches(outDir, cache.CommitHash, mode, len(files)) {
		return len(files), nil
	}
	_ = os.Remove(filepath.Join(outDir, "code", codeCacheMarkerName))

	type copyJob struct {
		cleaned string
		src     string
		dst     string
	}
	jobs := make([]copyJob, 0, len(files))
	dirs := make(map[string]struct{})
	for _, rel := range files {
		cleaned, err := cleanRelPath(rel)
		if err != nil {
			return 0, fmt.Errorf("model: invalid cached file path %q: %w", rel, err)
		}
		src := filepath.Join(cache.CacheDir, filepath.FromSlash(cleaned))
		dst := filepath.Join(outDir, "code", filepath.FromSlash(cleaned))
		jobs = append(jobs, copyJob{cleaned: cleaned, src: src, dst: dst})
		dirs[filepath.Dir(dst)] = struct{}{}
	}

	if err := os.MkdirAll(filepath.Join(outDir, "code"), 0o755); err != nil {
		return 0, fmt.Errorf("model: create code dir: %w", err)
	}
	for d := range dirs {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		if err := os.MkdirAll(d, 0o755); err != nil {
			return 0, fmt.Errorf("model: create code subdir %q: %w", d, err)
		}
	}

	if len(jobs) > 0 {
		workers := runtime.GOMAXPROCS(0)
		if workers < 1 {
			workers = 1
		}
		if workers > len(jobs) {
			workers = len(jobs)
		}

		jobCh := make(chan copyJob, len(jobs))
		for _, j := range jobs {
			jobCh <- j
		}
		close(jobCh)

		var (
			wg       sync.WaitGroup
			errMu    sync.Mutex
			firstErr error
		)
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				bufPtr := copyBufPool.Get().(*[]byte)
				defer copyBufPool.Put(bufPtr)
				buf := *bufPtr
				for {
					select {
					case <-ctx.Done():
						return
					default:
					}
					var (
						job copyJob
						ok  bool
					)
					select {
					case <-ctx.Done():
						return
					case job, ok = <-jobCh:
						if !ok {
							return
						}
					}
					if err := copyFileBuffered(job.src, job.dst, buf); err != nil {
						errMu.Lock()
						if firstErr == nil {
							firstErr = fmt.Errorf("model: copy cached file %q: %w", job.cleaned, err)
						}
						errMu.Unlock()
						return
					}
				}
			}()
		}
		wg.Wait()
		if firstErr != nil {
			return 0, firstErr
		}
	}

	if err := ctx.Err(); err != nil {
		return 0, err
	}

	var idx strings.Builder
	idx.Grow(len(jobs) * 64)
	for _, job := range jobs {
		idx.WriteString("code/")
		idx.WriteString(job.cleaned)
		if mode == codecache.ModeFull && cache.CitedFiles[job.cleaned] {
			idx.WriteString(" [cited]\n")
		} else {
			idx.WriteByte('\n')
		}
	}
	if err := writeFileAtomic(filepath.Join(outDir, "code-index.txt"), []byte(idx.String())); err != nil {
		return 0, fmt.Errorf("model: write code-index.txt: %w", err)
	}

	if cache.CommitHash != "" {
		if markerBytes, err := json.Marshal(codeCacheMarker{
			CommitHash: cache.CommitHash,
			Mode:       string(mode),
			FileCount:  len(jobs),
		}); err == nil {
			_ = os.WriteFile(filepath.Join(outDir, "code", codeCacheMarkerName), markerBytes, 0o644)
		}
	}

	return len(jobs), nil
}

func copyAssets(ctx context.Context, outDir string, assets map[string][]byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(assets) == 0 {
		return nil
	}
	keys := make([]string, 0, len(assets))
	for k := range assets {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, rel := range keys {
		if err := ctx.Err(); err != nil {
			return err
		}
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

func copyFileBuffered(src, dst string, buf []byte) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	for {
		n, rerr := in.Read(buf)
		if n > 0 {
			if _, werr := out.Write(buf[:n]); werr != nil {
				_ = out.Close()
				return werr
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			_ = out.Close()
			return rerr
		}
	}
	return out.Close()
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
