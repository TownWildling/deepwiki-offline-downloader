package build

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"time"

	"deepwiki-site/internal/citation"
	"deepwiki-site/internal/codecache"
	"deepwiki-site/internal/model"
	"deepwiki-site/internal/schema"
	"deepwiki-site/internal/site"
)

// WikiOptions configures building a single DeepWiki archive into a site + model output.
type WikiOptions struct {
	ArchivePath string
	OutDir      string
	Single      bool
	BasePath    string
	CacheRoot   string
	CacheMode   codecache.Mode
	Refresh     bool
	Verbose     bool
	Stdout      io.Writer
	Stderr      io.Writer
}

// WikiResult summarizes a built wiki and its stage timings.
type WikiResult struct {
	Title      string
	CommitHash string
	TargetDir  string
	CacheMode  codecache.Mode
	Summary    *model.Summary
	LoadDur    time.Duration
	CacheDur   time.Duration
	ModelDur   time.Duration
	SiteDur    time.Duration
}

// Wiki executes the full per-archive build pipeline: load, parse citations once,
// ensure code cache, build model layer, build HTML site, and write site metadata.
func Wiki(ctx context.Context, opts WikiOptions) (*WikiResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	t0 := time.Now()
	archive, err := schema.LoadArchive(ctx, opts.ArchivePath)
	if err != nil {
		return nil, fmt.Errorf("load archive %s: %w", opts.ArchivePath, err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	loadDur := time.Since(t0)

	parsedArticles := citation.ParseArticles(archive.Articles)

	tCache := time.Now()
	var citedFiles []string
	if opts.CacheMode != codecache.ModeNone {
		citedFiles = citation.CollectCitedFilesFromArticles(parsedArticles)
	}
	cacheRes, err := codecache.Ensure(ctx, codecache.Options{
		GitHubURL:  archive.Manifest.GitHubURL,
		CommitHash: archive.Manifest.CommitHash,
		CacheRoot:  opts.CacheRoot,
		Mode:       opts.CacheMode,
		Refresh:    opts.Refresh,
		CitedFiles: citedFiles,
		Warn:       opts.Stderr,
		Progress:   opts.Stdout,
		Verbose:    opts.Verbose,
	})
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cacheDur := time.Since(tCache)

	cleanBase := schema.NormalizeBasePath(opts.BasePath)
	targetDir := opts.OutDir
	wikiBasePath := cleanBase
	libraryURL := ""
	relPath := ""
	if !opts.Single {
		relPath = archive.Manifest.Owner + "/" + archive.Manifest.Repo
		targetDir = filepath.Join(opts.OutDir, archive.Manifest.Owner, archive.Manifest.Repo)
		wikiBasePath = cleanBase + "/" + relPath
		libraryURL = cleanBase + "/"
	}

	if opts.Stdout != nil {
		fmt.Fprintf(opts.Stdout, "  Generating site and Markdown layer for %s...\n", archive.Manifest.Title)
	}

	tModel := time.Now()
	summary, err := model.Build(ctx, model.Options{
		Archive:        archive,
		ParsedArticles: parsedArticles,
		Cache:          cacheRes,
		OutDir:         targetDir,
		Refresh:        opts.Refresh,
		SkipAssets:     true,
	})
	if err != nil {
		return nil, fmt.Errorf("build model layer for %s: %w", archive.Manifest.Title, err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	modelDur := time.Since(tModel)

	tSite := time.Now()
	if err := site.Build(ctx, site.Options{
		Archive:        archive,
		ParsedArticles: parsedArticles,
		Cache:          cacheRes,
		OutDir:         targetDir,
		BasePath:       wikiBasePath,
		LibraryURL:     libraryURL,
		Refresh:        opts.Refresh,
	}); err != nil {
		return nil, fmt.Errorf("build human site for %s: %w", archive.Manifest.Title, err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	siteDur := time.Since(tSite)

	if !opts.Single {
		if err := site.WriteSiteMeta(targetDir, site.SiteMeta{
			Owner:        archive.Manifest.Owner,
			Repo:         archive.Manifest.Repo,
			Title:        archive.Manifest.Title,
			CommitHash:   archive.Manifest.CommitHash,
			ShortCommit:  schema.ShortCommit(archive.Manifest.CommitHash),
			GitHubURL:    archive.Manifest.GitHubURL,
			DeepWikiURL:  archive.Manifest.DeepWikiURL,
			ArticleCount: summary.ArticleCount,
			SnippetCount: summary.SnippetCount,
			CodeCache:    string(cacheRes.Mode),
			CachedFiles:  summary.CachedFileCount,
			CitedFiles:   summary.CitedFileCount,
			RelPath:      relPath,
		}); err != nil {
			return nil, fmt.Errorf("write site metadata for %s: %w", archive.Manifest.Title, err)
		}
	}

	return &WikiResult{
		Title:      archive.Manifest.Title,
		CommitHash: archive.Manifest.CommitHash,
		TargetDir:  targetDir,
		CacheMode:  cacheRes.Mode,
		Summary:    summary,
		LoadDur:    loadDur,
		CacheDur:   cacheDur,
		ModelDur:   modelDur,
		SiteDur:    siteDur,
	}, nil
}
