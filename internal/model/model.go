package model

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"

	"deepwiki-site/internal/citation"
	"deepwiki-site/internal/codecache"
	"deepwiki-site/internal/schema"
)

// Options configures static model-layer generation.
type Options struct {
	Archive        *schema.Archive
	ParsedArticles map[string]*citation.Article
	Cache          *codecache.Result
	OutDir         string
	Refresh        bool
	SkipAssets     bool
}

// Summary reports counts and missing citations produced by Build.
type Summary struct {
	ArticleCount     int
	SnippetCount     int
	CachedFileCount  int
	CitedFileCount   int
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
	hasCache := opts.Cache.Enabled()
	if hasCache {
		if opts.Cache.Mode != codecache.ModeCited && opts.Cache.Mode != codecache.ModeFull {
			return nil, fmt.Errorf("model: unsupported cache mode %q", opts.Cache.Mode)
		}
		if strings.TrimSpace(opts.Cache.CacheDir) == "" {
			return nil, errors.New("model: cache directory is required when code cache is enabled")
		}
		cacheMode = opts.Cache.Mode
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

	tocArticles := make(map[string]*citation.Article, len(flatTOC))
	for _, node := range flatTOC {
		if parsed, ok := opts.ParsedArticles[node.Slug]; ok && parsed != nil {
			tocArticles[node.Slug] = parsed
			continue
		}
		md, ok := opts.Archive.Articles[node.Slug]
		if !ok {
			return nil, fmt.Errorf("model: missing article content for slug %q", node.Slug)
		}
		tocArticles[node.Slug] = citation.ParseArticle(md)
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

	var citedList []string
	if hasCache {
		for f, ok := range opts.Cache.CitedFiles {
			if ok {
				citedList = append(citedList, f)
			}
		}
		sort.Strings(citedList)
	} else {
		citedList = citation.CollectCitedFilesFromArticles(tocArticles)
	}
	summary.CitedFileCount = len(citedList)

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if hasCache {
		copied, err := copyCachedCodeAndIndex(ctx, outDir, opts.Cache, cacheMode, opts.Refresh)
		if err != nil {
			return nil, err
		}
		summary.CachedFileCount = copied
	} else if len(citedList) > 0 {
		var citedBuf strings.Builder
		citedBuf.Grow(len(citedList) * 48)
		for _, p := range citedList {
			citedBuf.WriteString(p)
			citedBuf.WriteByte('\n')
		}
		if err := writeFile(filepath.Join(outDir, "cited-files.txt"), []byte(citedBuf.String())); err != nil {
			return nil, fmt.Errorf("model: write cited-files.txt: %w", err)
		}
	}

	if err := writeLLMsTxt(outDir, manifest, cacheMode, hasCache, summary.CachedFileCount, summary.CitedFileCount); err != nil {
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

	if !opts.SkipAssets {
		if err := copyAssets(ctx, outDir, opts.Archive.Assets); err != nil {
			return nil, err
		}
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
		if hasCache {
			missingCited = opts.Cache.MissingCited
		}
		if err := writeCacheMarker(filepath.Join(outDir, modelCacheMarkerName), modelCacheMarker{
			Version:            cacheMarkerVersion,
			ArchiveFingerprint: archiveFP,
			CommitHash:         manifest.CommitHash,
			CacheMode:          string(cacheMode),
			CachedFileCount:    expectedCodeFileCount(opts.Cache, cacheMode),
			MissingCited:       missingCited,
			Summary:            *summary,
		}); err != nil {
			return nil, fmt.Errorf("model: write cache marker: %w", err)
		}
	}

	return summary, nil
}

func writeLLMsTxt(outDir string, manifest schema.Manifest, cacheMode codecache.Mode, hasCache bool, cachedCount, citedCount int) error {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n", manifest.Title)
	fmt.Fprintf(&b, "- Commit: `%s`\n", manifest.CommitHash)
	fmt.Fprintf(&b, "- GitHub: %s\n", manifest.GitHubURL)
	fmt.Fprintf(&b, "- DeepWiki: %s\n", manifest.DeepWikiURL)
	switch cacheMode {
	case codecache.ModeFull:
		fmt.Fprintf(&b, "- Code cache: full (%d files, %d cited)\n", cachedCount, citedCount)
	case codecache.ModeCited:
		fmt.Fprintf(&b, "- Code cache: cited (%d files)\n", cachedCount)
	default:
		if citedCount > 0 {
			fmt.Fprintf(&b, "- Code cache: none (%d cited files)\n", citedCount)
		} else {
			fmt.Fprintf(&b, "- Code cache: %s\n", cacheMode)
		}
	}

	b.WriteString("\n## Index\n\n")
	b.WriteString("- [Full documentation](llms-full.txt)\n")
	if hasCache {
		b.WriteString("- [Code tree](code-tree.txt)\n")
		if cacheMode == codecache.ModeFull {
			b.WriteString("- [Cited files](cited-files.txt)\n")
		}
		b.WriteString("- [Code index](code-index.txt)\n")
	} else if citedCount > 0 {
		b.WriteString("- [Cited files](cited-files.txt)\n")
	}

	b.WriteString("\n## Articles\n\n")
	writeTOCList(&b, manifest.TOC, 0)

	return writeFile(filepath.Join(outDir, "llms.txt"), []byte(b.String()))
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
		cleaned, err := schema.CleanAssetRel(rel)
		if err != nil {
			return fmt.Errorf("model: invalid asset path %q: %w", rel, err)
		}
		dst := filepath.Join(outDir, filepath.FromSlash(cleaned))
		if err := writeFile(dst, assets[rel]); err != nil {
			return fmt.Errorf("model: write asset %q: %w", cleaned, err)
		}
	}
	return nil
}

func writeFile(dst string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	return os.WriteFile(dst, data, 0o644)
}

// parallel executes fn(0..n-1) across up to GOMAXPROCS workers, stopping on the
// first error or context cancellation.
func parallel(ctx context.Context, n int, fn func(int) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if n <= 0 {
		return nil
	}
	workers := runtime.GOMAXPROCS(0)
	if workers < 1 {
		workers = 1
	}
	if workers > n {
		workers = n
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	jobs := make(chan int, n)
	for i := 0; i < n; i++ {
		jobs <- i
	}
	close(jobs)

	var (
		wg       sync.WaitGroup
		errMu    sync.Mutex
		firstErr error
	)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				if runCtx.Err() != nil {
					return
				}
				if err := fn(idx); err != nil {
					errMu.Lock()
					if firstErr == nil {
						firstErr = err
						cancel()
					}
					errMu.Unlock()
					return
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
