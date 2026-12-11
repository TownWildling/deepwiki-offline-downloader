package site

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"html/template"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"deepwiki-site/internal/citation"
	"deepwiki-site/internal/codecache"
	"deepwiki-site/internal/highlight"
	"deepwiki-site/internal/schema"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer"
	gmhtml "github.com/yuin/goldmark/renderer/html"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// Options configures static human-facing HTML site generation.
type Options struct {
	Archive        *schema.Archive
	ParsedArticles map[string]*citation.Article
	Cache          *codecache.Result
	OutDir         string
	BasePath       string
	LibraryURL     string
	Refresh        bool
}

const siteCacheMarkerName = ".dw-site-cache.json"

type siteCacheMarker struct {
	ArchiveFingerprint string `json:"archive_fingerprint"`
	CommitHash         string `json:"commit_hash"`
	CacheMode          string `json:"cache_mode"`
	CachedFileCount    int    `json:"cached_file_count"`
	MissingCitedCount  int    `json:"missing_cited_count"`
	BasePath           string `json:"base_path"`
	LibraryURL         string `json:"library_url"`
}

func siteCacheMatches(outDir string, want siteCacheMarker) bool {
	if want.ArchiveFingerprint == "" {
		return false
	}
	raw, err := os.ReadFile(filepath.Join(outDir, siteCacheMarkerName))
	if err != nil {
		return false
	}
	var got siteCacheMarker
	if err := json.Unmarshal(raw, &got); err != nil {
		return false
	}
	if got != want {
		return false
	}
	for _, rel := range []string{"index.html", "search-index.json", filepath.Join("code", "index.html"), filepath.Join("code-data", "index.json")} {
		if _, err := os.Stat(filepath.Join(outDir, rel)); err != nil {
			return false
		}
	}
	return true
}

type searchEntry struct {
	Slug  string `json:"slug"`
	ID    string `json:"id"`
	Title string `json:"title"`
	URL   string `json:"url"`
	Text  string `json:"text"`
}

type codeIndexJSON struct {
	Cached       bool              `json:"cached"`
	Mode         string            `json:"mode"`
	CommitHash   string            `json:"commit_hash"`
	Owner        string            `json:"owner"`
	Repo         string            `json:"repo"`
	GitHubURL    string            `json:"github_url"`
	Files        []codeFileSummary `json:"files"`
	CitedFiles   []string          `json:"cited_files"`
	MissingCited []string          `json:"missing_cited,omitempty"`
}

// Build generates the complete static HTML site into opts.OutDir.
func Build(ctx context.Context, opts Options) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if opts.Archive == nil {
		return errors.New("site: archive is nil")
	}
	if err := opts.Archive.Manifest.Validate(); err != nil {
		return fmt.Errorf("site: invalid manifest: %w", err)
	}
	if strings.TrimSpace(opts.OutDir) == "" {
		return errors.New("site: out_dir is required")
	}

	basePath := schema.NormalizeBasePath(opts.BasePath)
	manifest := opts.Archive.Manifest
	flatTOC := schema.FlattenTOC(manifest.TOC)
	if len(flatTOC) == 0 {
		return errors.New("site: manifest toc is empty")
	}

	if err := os.MkdirAll(opts.OutDir, 0o755); err != nil {
		return fmt.Errorf("site: create output dir: %w", err)
	}

	hasCodeCache := opts.Cache.Enabled()
	cacheMode := string(codecache.ModeNone)
	cachedFileCount := 0
	var missingCited []string
	if hasCodeCache {
		cacheMode = string(opts.Cache.Mode)
		cachedFileCount = len(opts.Cache.AllFiles)
		if opts.Cache.Mode == codecache.ModeCited {
			cachedFileCount = len(opts.Cache.CitedFiles)
		}
		missingCited = opts.Cache.MissingCited
	}
	marker := siteCacheMarker{
		ArchiveFingerprint: opts.Archive.Fingerprint(),
		CommitHash:         manifest.CommitHash,
		CacheMode:          cacheMode,
		CachedFileCount:    cachedFileCount,
		MissingCitedCount:  len(missingCited),
		BasePath:           basePath,
		LibraryURL:         opts.LibraryURL,
	}
	if !opts.Refresh && siteCacheMatches(opts.OutDir, marker) {
		return nil
	}
	_ = os.Remove(filepath.Join(opts.OutDir, siteCacheMarkerName))

	if err := ctx.Err(); err != nil {
		return err
	}
	chromaCSS, err := highlight.GenerateChromaCSS()
	if err != nil {
		return fmt.Errorf("site: generate chroma css: %w", err)
	}
	if err := writeEmbeddedAssets(opts.OutDir, chromaCSS, nil); err != nil {
		return fmt.Errorf("site: write embedded assets: %w", err)
	}
	if err := writeArchiveAssets(ctx, opts.OutDir, opts.Archive.Assets); err != nil {
		if errors.Is(err, context.Canceled) {
			return err
		}
		return fmt.Errorf("site: write archive assets: %w", err)
	}

	idToSlug := schema.BuildIDToSlugMap(manifest.TOC)
	slugSet := make(map[string]bool, len(flatTOC))
	for _, n := range flatTOC {
		slugSet[n.Slug] = true
	}

	firstURL := basePath + "/wiki/" + flatTOC[0].Slug + "/"
	codeURL := basePath + "/code/"
	basePage := pageBaseData{
		SiteTitle:    manifest.Title,
		Owner:        manifest.Owner,
		Repo:         manifest.Repo,
		CommitHash:   manifest.CommitHash,
		ShortCommit:  schema.ShortCommit(manifest.CommitHash),
		GitHubURL:    manifest.GitHubURL,
		DeepWikiURL:  manifest.DeepWikiURL,
		BasePath:     basePath,
		LibraryURL:   opts.LibraryURL,
		FirstURL:     firstURL,
		CodeURL:      codeURL,
		HasCodeCache: hasCodeCache,
		CacheMode:    cacheMode,
	}

	if err := ctx.Err(); err != nil {
		return err
	}
	// Emit root redirect index.html
	if err := renderToFile(filepath.Join(opts.OutDir, "index.html"), redirectTmpl, redirectPageData{
		SiteTitle: manifest.Title,
		TargetURL: firstURL,
	}); err != nil {
		return fmt.Errorf("site: write root index.html: %w", err)
	}

	if err := ctx.Err(); err != nil {
		return err
	}
	// Render every article in parallel and collect search index entries in TOC order.
	if err := os.MkdirAll(filepath.Join(opts.OutDir, "wiki"), 0o755); err != nil {
		return fmt.Errorf("site: create wiki dir: %w", err)
	}
	tocTree := buildTOCTree(manifest.TOC, basePath)
	searchEntries := make([]searchEntry, len(flatTOC))
	articleCited := make([][]string, len(flatTOC))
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
				art := opts.ParsedArticles[node.Slug]
				if art == nil {
					art = citation.ParseArticle(opts.Archive.Articles[node.Slug])
				}
				var cited []string
				renderedHTML, headings, plainText, err := renderArticleMarkdown(art.Body, art.BodySpans, basePath, idToSlug, slugSet, &cited)
				if err != nil {
					errMu.Lock()
					if firstErr == nil {
						firstErr = fmt.Errorf("site: render article %s: %w", node.Slug, err)
					}
					errMu.Unlock()
					return
				}
				var sourcesHTML string
				if art.Sources != "" {
					sourcesHTML, _, _, err = renderArticleMarkdown(art.Sources, art.SourcesSpans, basePath, idToSlug, slugSet, &cited)
					if err != nil {
						errMu.Lock()
						if firstErr == nil {
							firstErr = fmt.Errorf("site: render article sources %s: %w", node.Slug, err)
						}
						errMu.Unlock()
						return
					}
				}
				articleCited[idx] = cited

				pageBase := basePage
				pageBase.PageTitle = node.Title
				pageBase.TOCHTML = renderTOCHTML(tocTree, node.Slug)
				data := articlePageData{
					pageBaseData: pageBase,
					ArticleTitle: node.Title,
					ArticleSlug:  node.Slug,
					ContentHTML:  template.HTML(renderedHTML),
					SourcesHTML:  template.HTML(sourcesHTML),
					Headings:     headings,
				}
				if idx > 0 {
					data.PrevTitle = flatTOC[idx-1].Title
					data.PrevURL = basePath + "/wiki/" + flatTOC[idx-1].Slug + "/"
				}
				if idx+1 < len(flatTOC) {
					data.NextTitle = flatTOC[idx+1].Title
					data.NextURL = basePath + "/wiki/" + flatTOC[idx+1].Slug + "/"
				}

				articlePath := filepath.Join(opts.OutDir, "wiki", node.Slug, "index.html")
				if err := renderToFile(articlePath, articleTmpl, data); err != nil {
					errMu.Lock()
					if firstErr == nil {
						firstErr = fmt.Errorf("site: write article %s: %w", node.Slug, err)
					}
					errMu.Unlock()
					return
				}

				searchEntries[idx] = searchEntry{
					Slug:  node.Slug,
					ID:    node.ID,
					Title: node.Title,
					URL:   basePath + "/wiki/" + node.Slug + "/",
					Text:  plainText,
				}
			}
		}()
	}
	wg.Wait()
	if firstErr != nil {
		return firstErr
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	// Write search-index.json
	if err := writeJSONFile(filepath.Join(opts.OutDir, "search-index.json"), searchEntries); err != nil {
		return fmt.Errorf("site: write search-index.json: %w", err)
	}

	// Deduplicate and sort cited files collected during article rendering.
	citedSeen := make(map[string]struct{})
	for _, list := range articleCited {
		for _, p := range list {
			citedSeen[p] = struct{}{}
		}
	}
	citedFiles := make([]string, 0, len(citedSeen))
	for p := range citedSeen {
		citedFiles = append(citedFiles, p)
	}
	sort.Strings(citedFiles)

	if err := ctx.Err(); err != nil {
		return err
	}
	// Pre-render code-data and emit /code/index.html
	codeSummaries, err := writeCodeData(opts.OutDir, manifest, opts.Cache, hasCodeCache, citedFiles)
	if err != nil {
		return fmt.Errorf("site: write code data: %w", err)
	}

	cachedCitedCount := 0
	for _, f := range codeSummaries {
		if f.Cited {
			cachedCitedCount++
		}
	}

	codeBase := basePage
	codeBase.PageTitle = "Code"
	codeBase.TOCHTML = renderTOCHTML(tocTree, "")
	codeData := codePageData{
		pageBaseData:     codeBase,
		FilesCount:       len(codeSummaries),
		CitedFilesCount:  len(citedFiles),
		CachedCitedCount: cachedCitedCount,
		MissingCited:     missingCited,
		CloneCmd: "gh repo clone " + schema.ShellQuote(manifest.Owner+"/"+manifest.Repo) +
			" && cd -- " + schema.ShellQuote(manifest.Repo) +
			" && git checkout " + schema.ShellQuote(manifest.CommitHash),
	}
	if err := renderToFile(filepath.Join(opts.OutDir, "code", "index.html"), codeTmpl, codeData); err != nil {
		return fmt.Errorf("site: write code/index.html: %w", err)
	}

	if err := ctx.Err(); err != nil {
		return err
	}
	if marker.ArchiveFingerprint != "" {
		if err := writeJSONFile(filepath.Join(opts.OutDir, siteCacheMarkerName), marker); err != nil {
			return fmt.Errorf("site: write cache marker: %w", err)
		}
	}

	return nil
}

func writeArchiveAssets(ctx context.Context, outDir string, assets map[string][]byte) error {
	reserved, err := embeddedAssetSet()
	if err != nil {
		return fmt.Errorf("index embedded assets: %w", err)
	}
	for rawPath, data := range assets {
		if err := ctx.Err(); err != nil {
			return err
		}
		cleaned, err := schema.CleanRel(rawPath)
		if err != nil {
			return fmt.Errorf("invalid asset path %q: %w", rawPath, err)
		}
		rel := cleaned
		if !strings.HasPrefix(rel, "assets/") {
			rel = "assets/" + rel
		}
		if isEmbeddedAssetCollision(rel, reserved) {
			continue
		}
		dest := filepath.Join(outDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(dest, data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

type articleMarkdownEngine struct {
	md      goldmark.Markdown
	fcr     *fencedCodeRenderer
	trusted trustedSlots
	htmlBuf bytes.Buffer
}

var markdownEnginePool = sync.Pool{
	New: func() any {
		eng := &articleMarkdownEngine{}
		eng.fcr = &fencedCodeRenderer{trusted: &eng.trusted}
		eng.md = goldmark.New(
			goldmark.WithExtensions(
				extension.GFM,
			),
			goldmark.WithParserOptions(
				parser.WithAutoHeadingID(),
			),
			goldmark.WithRendererOptions(
				gmhtml.WithUnsafe(),
				renderer.WithNodeRenderers(
					util.Prioritized(eng.fcr, 100),
				),
			),
		)
		return eng
	},
}

const citeLinkPrefix = "dw-cite:"

type citeReplacement struct {
	html  string
	label string
}

func renderArticleMarkdown(md string, spans []citation.Span, basePath string, idToSlug map[string]string, slugSet map[string]bool, citedOut *[]string) (string, []headingItem, string, error) {
	var cites []citeReplacement
	escBasePath := html.EscapeString(basePath)
	addCite := func(c citation.Citation) string {
		if citedOut != nil {
			*citedOut = append(*citedOut, c.Path)
		}
		var rendered, label string
		// Guard against relative article slug links (e.g. [Title](1-overview)).
		if c.Kind == citation.KindFile {
			candidate := strings.TrimSuffix(c.Path, ".md")
			if slugSet[candidate] {
				label = c.Label
				if label == "" {
					label = candidate
				}
				rendered = `<a class="dw-article-link" href="` + escBasePath + `/wiki/` + html.EscapeString(candidate) + `/">` + html.EscapeString(label) + `</a>`
				idx := len(cites)
				cites = append(cites, citeReplacement{html: rendered, label: label})
				return "[](" + citeLinkPrefix + strconv.Itoa(idx) + ")"
			}
		}
		label = c.Label
		if label == "" {
			label = c.Path
		}
		href := basePath + "/code/?file=" + url.QueryEscape(c.Path)
		escPath := html.EscapeString(c.Path)
		escLabel := html.EscapeString(label)
		if c.Kind == citation.KindRange && c.StartLine > 0 {
			end := c.EndLine
			if end < c.StartLine {
				end = c.StartLine
			}
			startStr := strconv.Itoa(c.StartLine)
			endStr := strconv.Itoa(end)
			href += "#L" + startStr + "-L" + endStr
			rendered = `<a class="dw-cite" href="` + html.EscapeString(href) + `" data-path="` + escPath + `" data-start="` + startStr + `" data-end="` + endStr + `">` + escLabel + `</a>`
		} else {
			rendered = `<a class="dw-cite" href="` + html.EscapeString(href) + `" data-path="` + escPath + `">` + escLabel + `</a>`
		}
		idx := len(cites)
		cites = append(cites, citeReplacement{html: rendered, label: label})
		return "[](" + citeLinkPrefix + strconv.Itoa(idx) + ")"
	}

	rewritten := citation.RewriteSpans(md, spans, func(sp citation.Span) (string, bool) {
		if len(sp.Citations) == 0 {
			return "", false
		}
		if len(sp.Citations) == 1 {
			return addCite(sp.Citations[0]), true
		}
		parts := make([]string, len(sp.Citations))
		for i, c := range sp.Citations {
			parts[i] = addCite(c)
		}
		return strings.Join(parts, " "), true
	})

	eng := markdownEnginePool.Get().(*articleMarkdownEngine)
	defer markdownEnginePool.Put(eng)
	eng.fcr.diagramCount = 0
	if err := eng.trusted.reset(); err != nil {
		return "", nil, "", err
	}

	src := []byte(rewritten)
	doc := eng.md.Parser().Parse(text.NewReader(src))

	var headings []headingItem
	var plainBuf strings.Builder
	plainBuf.Grow(len(src) / 2)

	type linkSwap struct {
		link *ast.Link
		cit  *citationNode
	}
	var swaps []linkSwap

	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch v := n.(type) {
		case *ast.Heading:
			if v.Level == 2 || v.Level == 3 {
				idVal, _ := v.AttributeString("id")
				idStr := ""
				switch t := idVal.(type) {
				case []byte:
					idStr = string(t)
				case string:
					idStr = t
				}
				headingText := strings.TrimSpace(extractNodeText(v, src, cites))
				if idStr != "" && headingText != "" {
					headings = append(headings, headingItem{
						Level: v.Level,
						ID:    idStr,
						Text:  headingText,
					})
				}
			}
		case *ast.Link:
			dest := string(v.Destination)
			if idxStr, ok := strings.CutPrefix(dest, citeLinkPrefix); ok {
				if idx, err := strconv.Atoi(idxStr); err == nil && idx >= 0 && idx < len(cites) {
					plainBuf.WriteString(cites[idx].label)
					plainBuf.WriteByte(' ')
					swaps = append(swaps, linkSwap{
						link: v,
						cit:  &citationNode{html: cites[idx].html, label: cites[idx].label},
					})
					return ast.WalkSkipChildren, nil
				}
			}
			if strings.HasPrefix(dest, "#") {
				if slug, ok := idToSlug[dest[1:]]; ok {
					v.Destination = []byte(basePath + "/wiki/" + slug + "/")
					v.SetAttributeString("class", []byte("dw-article-link"))
				}
			} else if strings.HasPrefix(dest, "../assets/") {
				v.Destination = []byte(basePath + "/assets/" + strings.TrimPrefix(dest, "../assets/"))
			} else if strings.HasPrefix(dest, basePath+"/wiki/") {
				v.SetAttributeString("class", []byte("dw-article-link"))
			}
			if !schema.IsSafeArticleURL(string(v.Destination)) {
				v.Destination = nil
			}
		case *ast.Image:
			dest := string(v.Destination)
			if strings.HasPrefix(dest, "../assets/") {
				v.Destination = []byte(basePath + "/assets/" + strings.TrimPrefix(dest, "../assets/"))
			}
			if !schema.IsSafeArticleURL(string(v.Destination)) {
				v.Destination = nil
			}
		case *ast.FencedCodeBlock:
			// Skip mermaid diagram source from search plain text.
			if strings.EqualFold(strings.TrimSpace(string(v.Language(src))), "mermaid") {
				return ast.WalkSkipChildren, nil
			}
		case *ast.Text:
			seg := v.Segment
			plainBuf.Write(seg.Value(src))
			plainBuf.WriteByte(' ')
		case *ast.CodeSpan:
			plainBuf.WriteString(extractNodeText(v, src, cites))
			plainBuf.WriteByte(' ')
		}
		return ast.WalkContinue, nil
	})

	for _, sw := range swaps {
		if p := sw.link.Parent(); p != nil {
			p.ReplaceChild(p, sw.link, sw.cit)
		}
	}

	eng.htmlBuf.Reset()
	if err := eng.md.Renderer().Render(&eng.htmlBuf, src, doc); err != nil {
		return "", nil, "", err
	}

	// Sanitize full rendered HTML with bluemonday before rewriting asset paths
	// and restoring trusted Chroma/Mermaid/citation fragments.
	htmlStr := articleRawHTMLPolicy.Sanitize(eng.htmlBuf.String())
	if strings.Contains(htmlStr, "../assets/") {
		assetPrefix := basePath + "/assets/"
		htmlStr = strings.ReplaceAll(htmlStr, `src="../assets/`, `src="`+assetPrefix)
		htmlStr = strings.ReplaceAll(htmlStr, `href="../assets/`, `href="`+assetPrefix)
	}
	htmlStr = eng.trusted.restore(htmlStr)

	return htmlStr, headings, collapseWhitespace(plainBuf.String()), nil
}

func extractNodeText(n ast.Node, src []byte, cites []citeReplacement) string {
	var b strings.Builder
	_ = ast.Walk(n, func(cur ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch v := cur.(type) {
		case *ast.Text:
			b.Write(v.Segment.Value(src))
			if v.SoftLineBreak() {
				b.WriteByte(' ')
			}
		case *ast.Link:
			if idxStr, ok := strings.CutPrefix(string(v.Destination), citeLinkPrefix); ok {
				if idx, err := strconv.Atoi(idxStr); err == nil && idx >= 0 && idx < len(cites) {
					b.WriteString(cites[idx].label)
					return ast.WalkSkipChildren, nil
				}
			}
		}
		return ast.WalkContinue, nil
	})
	return b.String()
}

func collapseWhitespace(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	inSpace := false
	for _, r := range s {
		if unicode.IsSpace(r) {
			if !inSpace && b.Len() > 0 {
				b.WriteByte(' ')
				inSpace = true
			}
			continue
		}
		b.WriteRune(r)
		inSpace = false
	}
	return strings.TrimSpace(b.String())
}

func writeCodeData(outDir string, manifest schema.Manifest, cache *codecache.Result, hasCodeCache bool, citedFiles []string) ([]codeFileSummary, error) {
	codeDataDir := filepath.Join(outDir, "code-data")
	if err := os.MkdirAll(codeDataDir, 0o755); err != nil {
		return nil, err
	}

	idx := codeIndexJSON{
		Cached:     hasCodeCache,
		Mode:       string(codecache.ModeNone),
		CommitHash: manifest.CommitHash,
		Owner:      manifest.Owner,
		Repo:       manifest.Repo,
		GitHubURL:  manifest.GitHubURL,
		CitedFiles: citedFiles,
		Files:      []codeFileSummary{},
	}

	if hasCodeCache {
		idx.Mode = string(cache.Mode)
		idx.MissingCited = cache.MissingCited

		// Remove stale pre-highlighted JSON blobs from older builds.
		_ = os.RemoveAll(filepath.Join(codeDataDir, "files"))

		citedMap := make(map[string]bool, len(citedFiles))
		for _, f := range citedFiles {
			citedMap[f] = true
		}
		for f, ok := range cache.CitedFiles {
			if ok {
				citedMap[f] = true
			}
		}

		// Defer syntax highlighting to on-demand serving (/code-data/highlight)
		// with raw /code/<path> fallback for pure static hosts.
		var indexedPaths []string
		if cache.Mode == codecache.ModeCited {
			indexedPaths = make([]string, 0, len(cache.CitedFiles))
			for rel, ok := range cache.CitedFiles {
				if ok {
					indexedPaths = append(indexedPaths, rel)
				}
			}
			sort.Strings(indexedPaths)
		} else {
			indexedPaths = cache.AllFiles
		}
		idx.Files = make([]codeFileSummary, 0, len(indexedPaths))
		for _, rel := range indexedPaths {
			idx.Files = append(idx.Files, codeFileSummary{
				Path:     rel,
				Language: highlight.LanguageForPath(rel),
				Cited:    citedMap[rel],
			})
		}
	}

	if err := writeJSONFile(filepath.Join(codeDataDir, "index.json"), idx); err != nil {
		return nil, err
	}
	return idx.Files, nil
}

var renderBufPool = sync.Pool{
	New: func() any {
		return bytes.NewBuffer(make([]byte, 0, 32*1024))
	},
}

func renderToFile(dest string, tmpl *template.Template, data any) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	buf := renderBufPool.Get().(*bytes.Buffer)
	buf.Reset()
	defer func() {
		if buf.Cap() <= 1024*1024 {
			renderBufPool.Put(buf)
		}
	}()
	if err := tmpl.Execute(buf, data); err != nil {
		return err
	}
	return os.WriteFile(dest, buf.Bytes(), 0o644)
}

func writeJSONFile(dest string, v any) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return os.WriteFile(dest, data, 0o644)
}
