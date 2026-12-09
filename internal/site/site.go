package site

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"html/template"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"unicode"

	"deepwiki-site/internal/citation"
	"deepwiki-site/internal/codecache"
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
	Archive    *schema.Archive
	Cache      *codecache.Result
	OutDir     string
	BasePath   string
	LibraryURL string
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

type codeFileJSON struct {
	Path     string   `json:"path"`
	Language string   `json:"language"`
	Lines    []string `json:"lines"`
	Binary   bool     `json:"binary"`
}

// Build generates the complete static HTML site into opts.OutDir.
func Build(opts Options) error {
	if opts.Archive == nil {
		return errors.New("site: archive is nil")
	}
	if err := opts.Archive.Manifest.Validate(); err != nil {
		return fmt.Errorf("site: invalid manifest: %w", err)
	}
	if strings.TrimSpace(opts.OutDir) == "" {
		return errors.New("site: out_dir is required")
	}

	basePath := normalizeBasePath(opts.BasePath)
	manifest := opts.Archive.Manifest
	flatTOC := schema.FlattenTOC(manifest.TOC)
	if len(flatTOC) == 0 {
		return errors.New("site: manifest toc is empty")
	}

	if err := os.MkdirAll(opts.OutDir, 0o755); err != nil {
		return fmt.Errorf("site: create output dir: %w", err)
	}

	chromaCSS, err := generateChromaCSS()
	if err != nil {
		return fmt.Errorf("site: generate chroma css: %w", err)
	}
	if err := writeEmbeddedAssets(opts.OutDir, chromaCSS); err != nil {
		return fmt.Errorf("site: write embedded assets: %w", err)
	}
	if err := writeArchiveAssets(opts.OutDir, opts.Archive.Assets); err != nil {
		return fmt.Errorf("site: write archive assets: %w", err)
	}

	hasCodeCache := opts.Cache != nil && opts.Cache.Mode != "" && opts.Cache.Mode != codecache.ModeNone
	codeButtonText := "Code"
	if hasCodeCache {
		codeButtonText = "Code cached"
	}

	idToSlug := schema.BuildIDToSlugMap(manifest.TOC)
	slugSet := make(map[string]bool, len(flatTOC))
	for _, n := range flatTOC {
		slugSet[n.Slug] = true
	}

	firstURL := basePath + "/wiki/" + flatTOC[0].Slug + "/"
	codeURL := basePath + "/code/"
	shortCommit := manifest.CommitHash
	if len(shortCommit) > 8 {
		shortCommit = shortCommit[:8]
	}

	// Emit root redirect index.html
	if err := renderToFile(filepath.Join(opts.OutDir, "index.html"), redirectTmpl, redirectPageData{
		SiteTitle: manifest.Title,
		TargetURL: firstURL,
	}); err != nil {
		return fmt.Errorf("site: write root index.html: %w", err)
	}

	// Render every article and collect search index entries.
	searchEntries := make([]searchEntry, 0, len(flatTOC))
	for idx, node := range flatTOC {
		rawMD := opts.Archive.Articles[node.Slug]
		bodyMD, sourcesMD := citation.ExtractRelevantSourceFiles(rawMD)
		renderedHTML, headings, plainText, err := renderArticleMarkdown(bodyMD, basePath, idToSlug, slugSet)
		if err != nil {
			return fmt.Errorf("site: render article %s: %w", node.Slug, err)
		}
		var sourcesHTML string
		if sourcesMD != "" {
			sourcesHTML, _, _, err = renderArticleMarkdown(sourcesMD, basePath, idToSlug, slugSet)
			if err != nil {
				return fmt.Errorf("site: render article sources %s: %w", node.Slug, err)
			}
		}

		data := articlePageData{
			pageBaseData: pageBaseData{
				SiteTitle:      manifest.Title,
				PageTitle:      node.Title,
				Owner:          manifest.Owner,
				Repo:           manifest.Repo,
				CommitHash:     manifest.CommitHash,
				ShortCommit:    shortCommit,
				GitHubURL:      manifest.GitHubURL,
				DeepWikiURL:    manifest.DeepWikiURL,
				BasePath:       basePath,
				LibraryURL:     opts.LibraryURL,
				FirstURL:       firstURL,
				CodeURL:        codeURL,
				HasCodeCache:   hasCodeCache,
				CodeButtonText: codeButtonText,
				TOC:            buildTOCTree(manifest.TOC, basePath, node.Slug),
			},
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
			return fmt.Errorf("site: write article %s: %w", node.Slug, err)
		}

		searchEntries = append(searchEntries, searchEntry{
			Slug:  node.Slug,
			ID:    node.ID,
			Title: node.Title,
			URL:   basePath + "/wiki/" + node.Slug + "/",
			Text:  plainText,
		})
	}

	// Write search-index.json
	if err := writeJSONFile(filepath.Join(opts.OutDir, "search-index.json"), searchEntries); err != nil {
		return fmt.Errorf("site: write search-index.json: %w", err)
	}

	// Pre-render code-data and emit /code/index.html
	citedFiles := citation.CollectCitedFiles(opts.Archive.Articles)
	codeSummaries, err := writeCodeData(opts.OutDir, manifest, opts.Cache, hasCodeCache, citedFiles)
	if err != nil {
		return fmt.Errorf("site: write code data: %w", err)
	}

	cacheMode := string(codecache.ModeNone)
	var missingCited []string
	if hasCodeCache {
		cacheMode = string(opts.Cache.Mode)
		missingCited = opts.Cache.MissingCited
	}
	codeData := codePageData{
		pageBaseData: pageBaseData{
			SiteTitle:      manifest.Title,
			PageTitle:      "Code",
			Owner:          manifest.Owner,
			Repo:           manifest.Repo,
			CommitHash:     manifest.CommitHash,
			ShortCommit:    shortCommit,
			GitHubURL:      manifest.GitHubURL,
			DeepWikiURL:    manifest.DeepWikiURL,
			BasePath:       basePath,
			LibraryURL:     opts.LibraryURL,
			FirstURL:       firstURL,
			CodeURL:        codeURL,
			HasCodeCache:   hasCodeCache,
			CodeButtonText: codeButtonText,
			TOC:            buildTOCTree(manifest.TOC, basePath, ""),
		},
		CacheMode:    cacheMode,
		Files:        codeSummaries,
		CitedFiles:   citedFiles,
		MissingCited: missingCited,
	}
	if err := renderToFile(filepath.Join(opts.OutDir, "code", "index.html"), codeTmpl, codeData); err != nil {
		return fmt.Errorf("site: write code/index.html: %w", err)
	}

	return nil
}

func normalizeBasePath(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || s == "/" {
		return ""
	}
	s = strings.ReplaceAll(s, "\\", "/")
	if !strings.HasPrefix(s, "/") {
		s = "/" + s
	}
	s = path.Clean(s)
	if s == "/" || s == "." {
		return ""
	}
	return strings.TrimRight(s, "/")
}

func writeArchiveAssets(outDir string, assets map[string][]byte) error {
	for rawPath, data := range assets {
		cleaned := path.Clean(strings.ReplaceAll(strings.TrimSpace(rawPath), "\\", "/"))
		cleaned = strings.TrimPrefix(cleaned, "/")
		if cleaned == "" || cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
			continue
		}
		var dest string
		if strings.HasPrefix(cleaned, "assets/") {
			dest = filepath.Join(outDir, filepath.FromSlash(cleaned))
		} else {
			dest = filepath.Join(outDir, "assets", filepath.FromSlash(cleaned))
		}
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(dest, data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

func renderArticleMarkdown(md, basePath string, idToSlug map[string]string, slugSet map[string]bool) (string, []headingItem, string, error) {
	rewritten := citation.RewriteMarkdown(md, func(c citation.Citation) string {
		// Guard against relative article slug links (e.g. [Title](1-overview)).
		if c.Kind == citation.KindFile {
			candidate := strings.TrimSuffix(c.Path, ".md")
			if slugSet[candidate] {
				label := c.Label
				if label == "" {
					label = candidate
				}
				return fmt.Sprintf(`<a class="dw-article-link" href="%s/wiki/%s/">%s</a>`,
					html.EscapeString(basePath),
					html.EscapeString(candidate),
					html.EscapeString(label),
				)
			}
		}
		label := c.Label
		if label == "" {
			label = c.Path
		}
		href := basePath + "/code/?file=" + url.QueryEscape(c.Path)
		if c.Kind == citation.KindRange && c.StartLine > 0 {
			end := c.EndLine
			if end < c.StartLine {
				end = c.StartLine
			}
			href += fmt.Sprintf("#L%d-L%d", c.StartLine, end)
			return fmt.Sprintf(`<a class="dw-cite" href="%s" data-path="%s" data-start="%d" data-end="%d">%s</a>`,
				html.EscapeString(href),
				html.EscapeString(c.Path),
				c.StartLine,
				end,
				html.EscapeString(label),
			)
		}
		return fmt.Sprintf(`<a class="dw-cite" href="%s" data-path="%s">%s</a>`,
			html.EscapeString(href),
			html.EscapeString(c.Path),
			html.EscapeString(label),
		)
	})

	fcr := &fencedCodeRenderer{}
	mdParser := goldmark.New(
		goldmark.WithExtensions(
			extension.GFM,
		),
		goldmark.WithParserOptions(
			parser.WithAutoHeadingID(),
		),
		goldmark.WithRendererOptions(
			gmhtml.WithUnsafe(),
			renderer.WithNodeRenderers(
				util.Prioritized(fcr, 100),
			),
		),
	)

	src := []byte(rewritten)
	doc := mdParser.Parser().Parse(text.NewReader(src))

	var headings []headingItem
	var plainBuf strings.Builder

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
				headingText := strings.TrimSpace(extractNodeText(v, src))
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
		case *ast.Image:
			dest := string(v.Destination)
			if strings.HasPrefix(dest, "../assets/") {
				v.Destination = []byte(basePath + "/assets/" + strings.TrimPrefix(dest, "../assets/"))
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
			plainBuf.WriteString(extractNodeText(v, src))
			plainBuf.WriteByte(' ')
		}
		return ast.WalkContinue, nil
	})

	var htmlBuf bytes.Buffer
	if err := mdParser.Renderer().Render(&htmlBuf, src, doc); err != nil {
		return "", nil, "", err
	}

	// Also rewrite any raw HTML src="../assets/..." or href="../assets/..."
	htmlStr := htmlBuf.String()
	assetPrefix := basePath + "/assets/"
	htmlStr = strings.ReplaceAll(htmlStr, `src="../assets/`, `src="`+assetPrefix)
	htmlStr = strings.ReplaceAll(htmlStr, `href="../assets/`, `href="`+assetPrefix)

	return htmlStr, headings, collapseWhitespace(plainBuf.String()), nil
}

func extractNodeText(n ast.Node, src []byte) string {
	var b strings.Builder
	_ = ast.Walk(n, func(cur ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		if t, ok := cur.(*ast.Text); ok {
			b.Write(t.Segment.Value(src))
			if t.SoftLineBreak() {
				b.WriteByte(' ')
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

		filesDir := filepath.Join(codeDataDir, "files")
		if err := os.MkdirAll(filesDir, 0o755); err != nil {
			return nil, err
		}

		citedMap := make(map[string]bool, len(citedFiles))
		for _, f := range citedFiles {
			citedMap[f] = true
		}
		for f, ok := range cache.CitedFiles {
			if ok {
				citedMap[f] = true
			}
		}

		// Pre-highlight cited files in parallel; uncited files in full-code mode
		// are served on demand from /code/<path> without inflating code-data/.
		type highlightJob struct {
			idx int
			rel string
		}
		summaries := make([]codeFileSummary, len(cache.AllFiles))
		var jobs []highlightJob
		for i, rel := range cache.AllFiles {
			if citedMap[rel] {
				jobs = append(jobs, highlightJob{idx: i, rel: rel})
			} else {
				summaries[i] = codeFileSummary{
					Path:  rel,
					Cited: false,
				}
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

			jobCh := make(chan highlightJob, len(jobs))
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
					for job := range jobCh {
						absPath := filepath.Join(cache.CacheDir, filepath.FromSlash(job.rel))
						raw, err := os.ReadFile(absPath)
						if err != nil {
							continue
						}
						dataFileName := hashPath(job.rel) + ".json"
						dataFileRel := "files/" + dataFileName

						isBin := isBinaryContent(raw)
						filePayload := codeFileJSON{
							Path:   job.rel,
							Binary: isBin,
						}
						if isBin {
							filePayload.Language = "Binary"
						} else {
							langName, lines := highlightFileLines(job.rel, string(raw))
							filePayload.Language = langName
							filePayload.Lines = lines
						}

						if err := writeJSONFile(filepath.Join(filesDir, dataFileName), filePayload); err != nil {
							errMu.Lock()
							if firstErr == nil {
								firstErr = err
							}
							errMu.Unlock()
							return
						}

						summaries[job.idx] = codeFileSummary{
							Path:     job.rel,
							DataFile: dataFileRel,
							Language: filePayload.Language,
							Lines:    len(filePayload.Lines),
							Cited:    true,
							Binary:   isBin,
						}
					}
				}()
			}
			wg.Wait()
			if firstErr != nil {
				return nil, firstErr
			}
		}

		for _, s := range summaries {
			if s.Path != "" {
				idx.Files = append(idx.Files, s)
			}
		}
	}

	if err := writeJSONFile(filepath.Join(codeDataDir, "index.json"), idx); err != nil {
		return nil, err
	}
	return idx.Files, nil
}

func hashPath(p string) string {
	sum := sha256.Sum256([]byte(p))
	return hex.EncodeToString(sum[:8])
}

func isBinaryContent(data []byte) bool {
	n := len(data)
	if n > 8192 {
		n = 8192
	}
	return bytes.IndexByte(data[:n], 0) != -1
}

func renderToFile(dest string, tmpl *template.Template, data any) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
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
