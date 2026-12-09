package site

import (
	"context"
	"encoding/json"
	"fmt"
	"html/template"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const siteMetaFilename = "site-meta.json"

// SiteMeta stores summary metadata for one built wiki in a multi-wiki library.
type SiteMeta struct {
	Owner        string `json:"owner"`
	Repo         string `json:"repo"`
	Title        string `json:"title"`
	CommitHash   string `json:"commit_hash"`
	ShortCommit  string `json:"short_commit"`
	GitHubURL    string `json:"github_url"`
	DeepWikiURL  string `json:"deepwiki_url"`
	ArticleCount int    `json:"article_count"`
	SnippetCount int    `json:"snippet_count"`
	CodeCache    string `json:"code_cache"`
	CachedFiles  int    `json:"cached_files"`
	RelPath      string `json:"rel_path"`
}

// CatalogOptions configures multi-wiki library root index generation.
type CatalogOptions struct {
	OutDir   string
	BasePath string
}

type catalogEntry struct {
	SiteMeta
	WikiURL string
	CodeURL string
	LLMsURL string
	HasCode bool
}

type catalogPageData struct {
	BasePath string
	Entries  []catalogEntry
}

var catalogTmpl = template.Must(template.New("catalog").Parse(catalogHTMLTemplate))

// WriteSiteMeta writes site-meta.json inside a built wiki directory.
func WriteSiteMeta(wikiDir string, meta SiteMeta) error {
	if meta.ShortCommit == "" && meta.CommitHash != "" {
		meta.ShortCommit = meta.CommitHash
		if len(meta.ShortCommit) > 8 {
			meta.ShortCommit = meta.ShortCommit[:8]
		}
	}
	return writeJSONFile(filepath.Join(wikiDir, siteMetaFilename), meta)
}

// BuildCatalog scans OutDir for built wikis (<owner>/<repo>/site-meta.json)
// and writes root index.html, llms.txt, and catalog assets.
func BuildCatalog(ctx context.Context, opts CatalogOptions) ([]SiteMeta, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(opts.OutDir) == "" {
		return nil, fmt.Errorf("site: catalog out_dir is required")
	}
	if err := os.MkdirAll(opts.OutDir, 0o755); err != nil {
		return nil, fmt.Errorf("site: create catalog out_dir: %w", err)
	}

	metas, err := scanSiteMetas(ctx, opts.OutDir)
	if err != nil {
		return nil, err
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := writeCatalogAssets(opts.OutDir); err != nil {
		return nil, fmt.Errorf("site: write catalog assets: %w", err)
	}

	basePath := normalizeBasePath(opts.BasePath)
	entries := make([]catalogEntry, 0, len(metas))
	for _, m := range metas {
		rel := strings.Trim(m.RelPath, "/")
		if rel == "" {
			rel = m.Owner + "/" + m.Repo
		}
		prefix := basePath + "/" + rel
		entries = append(entries, catalogEntry{
			SiteMeta: m,
			WikiURL:  prefix + "/",
			CodeURL:  prefix + "/code/",
			LLMsURL:  prefix + "/llms.txt",
			HasCode:  m.CodeCache != "" && m.CodeCache != "none",
		})
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := renderToFile(filepath.Join(opts.OutDir, "index.html"), catalogTmpl, catalogPageData{
		BasePath: basePath,
		Entries:  entries,
	}); err != nil {
		return nil, fmt.Errorf("site: write catalog index.html: %w", err)
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := writeCatalogLLMsTxt(opts.OutDir, metas); err != nil {
		return nil, fmt.Errorf("site: write catalog llms.txt: %w", err)
	}

	return metas, nil
}

func scanSiteMetas(ctx context.Context, outDir string) ([]SiteMeta, error) {
	ownerEntries, err := os.ReadDir(outDir)
	if err != nil {
		return nil, fmt.Errorf("site: read catalog dir: %w", err)
	}

	var metas []SiteMeta
	for _, oe := range ownerEntries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !oe.IsDir() || strings.HasPrefix(oe.Name(), ".") || oe.Name() == "assets" {
			continue
		}
		repoEntries, err := os.ReadDir(filepath.Join(outDir, oe.Name()))
		if err != nil {
			continue
		}
		for _, re := range repoEntries {
			if !re.IsDir() || strings.HasPrefix(re.Name(), ".") {
				continue
			}
			metaPath := filepath.Join(outDir, oe.Name(), re.Name(), siteMetaFilename)
			raw, err := os.ReadFile(metaPath)
			if err != nil {
				continue
			}
			var m SiteMeta
			if err := json.Unmarshal(raw, &m); err != nil {
				continue
			}
			if m.RelPath == "" {
				m.RelPath = oe.Name() + "/" + re.Name()
			}
			if m.ShortCommit == "" && m.CommitHash != "" {
				m.ShortCommit = m.CommitHash
				if len(m.ShortCommit) > 8 {
					m.ShortCommit = m.ShortCommit[:8]
				}
			}
			metas = append(metas, m)
		}
	}

	sort.Slice(metas, func(i, j int) bool {
		return strings.ToLower(metas[i].Title) < strings.ToLower(metas[j].Title)
	})
	return metas, nil
}

func writeCatalogAssets(outDir string) error {
	files := []string{
		"assets/style.css",
		"assets/fonts/Geist-Variable.woff2",
		"assets/fonts/Geist-Italic-Variable.woff2",
		"assets/fonts/GeistMono-Variable.woff2",
		"assets/fonts/GeistMono-Italic-Variable.woff2",
	}
	for _, p := range files {
		data, err := embeddedAssets.ReadFile(p)
		if err != nil {
			return fmt.Errorf("read embedded asset %s: %w", p, err)
		}
		dest := filepath.Join(outDir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(dest, data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

func writeCatalogLLMsTxt(outDir string, metas []SiteMeta) error {
	var b strings.Builder
	b.WriteString("# DeepWiki Offline Library\n\n")
	if len(metas) == 0 {
		b.WriteString("No wikis built yet.\n")
	} else {
		for _, m := range metas {
			rel := strings.Trim(m.RelPath, "/")
			if rel == "" {
				rel = m.Owner + "/" + m.Repo
			}
			fmt.Fprintf(&b, "- [%s](%s/llms.txt) ([full](%s/llms-full.txt)) — commit `%s`, %d articles, code cache: %s\n",
				m.Title, rel, rel, m.ShortCommit, m.ArticleCount, m.CodeCache)
		}
	}
	return os.WriteFile(filepath.Join(outDir, "llms.txt"), []byte(b.String()), 0o644)
}

const catalogHTMLTemplate = `<!DOCTYPE html>
<html lang="en" class="dark">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>DeepWiki Offline Library</title>
  <script>
    (function() {
      try {
        var saved = localStorage.getItem('dw-theme');
        if (saved === 'light') {
          document.documentElement.classList.remove('dark');
          document.documentElement.classList.add('light');
        }
      } catch (e) {}
    })();
  </script>
  <link rel="stylesheet" href="{{.BasePath}}/assets/style.css">
</head>
<body>
  <header class="dw-header">
    <div class="dw-header-left">
      <a class="dw-brand" href="{{.BasePath}}/">DeepWiki Library</a>
      <span class="dw-commit">{{len .Entries}} {{if eq (len .Entries) 1}}wiki{{else}}wikis{{end}}</span>
    </div>
    <div class="dw-header-center">
      <div class="dw-search-wrap">
        <input type="search" id="dw-catalog-filter" class="dw-search-input" placeholder="Filter wikis..." autocomplete="off" aria-label="Filter wikis">
      </div>
    </div>
    <div class="dw-header-right">
      <a class="dw-header-link" href="{{.BasePath}}/llms.txt">llms.txt</a>
      <button type="button" id="dw-theme-toggle" class="dw-theme-btn" aria-label="Toggle color theme" title="Toggle light/dark theme">Theme</button>
    </div>
  </header>
  <main class="dw-catalog-main">
    <div class="dw-catalog-intro">
      <h1>Offline Wikis</h1>
      <p>Local documentation archives ready for offline reading and LLM context.</p>
    </div>
    {{- if .Entries}}
    <div class="dw-catalog-grid" id="dw-catalog-grid">
      {{- range .Entries}}
      <article class="dw-catalog-card" data-title="{{.Title}}">
        <div class="dw-catalog-card-top">
          <a class="dw-catalog-title" href="{{.WikiURL}}">{{.Title}}</a>
          <span class="dw-commit" title="Commit {{.CommitHash}}">{{.ShortCommit}}</span>
        </div>
        <div class="dw-catalog-meta">
          <span>{{.ArticleCount}} articles</span>
          <span>&middot;</span>
          <span>{{.SnippetCount}} snippets</span>
          <span>&middot;</span>
          {{- if .HasCode}}
          <span class="dw-catalog-cached">Code cached ({{.CachedFiles}})</span>
          {{- else}}
          <span>Wiki only</span>
          {{- end}}
        </div>
        <div class="dw-catalog-actions">
          <a class="dw-code-btn dw-code-btn-cached" href="{{.WikiURL}}">Open Wiki</a>
          <a class="dw-code-btn" href="{{.CodeURL}}">{{if .HasCode}}Code{{else}}Cited Files{{end}}</a>
          <a class="dw-header-link" href="{{.LLMsURL}}">llms.txt</a>
        </div>
      </article>
      {{- end}}
    </div>
    {{- else}}
    <div class="dw-empty-state">No wikis built yet. Drop DeepWiki .zip files into <code>archives/</code> and run <code>deepwiki-site build</code>.</div>
    {{- end}}
  </main>
  <script>
    (function() {
      var btn = document.getElementById('dw-theme-toggle');
      function currentTheme() {
        return document.documentElement.classList.contains('light') ? 'light' : 'dark';
      }
      function updateBtn() {
        if (btn) btn.textContent = currentTheme() === 'dark' ? 'Light' : 'Dark';
      }
      if (btn) {
        updateBtn();
        btn.addEventListener('click', function() {
          var next = currentTheme() === 'dark' ? 'light' : 'dark';
          document.documentElement.classList.remove('dark', 'light');
          document.documentElement.classList.add(next);
          try { localStorage.setItem('dw-theme', next); } catch (e) {}
          updateBtn();
        });
      }
      var input = document.getElementById('dw-catalog-filter');
      var cards = document.querySelectorAll('.dw-catalog-card');
      if (input && cards.length) {
        input.addEventListener('input', function() {
          var q = (input.value || '').trim().toLowerCase();
          cards.forEach(function(card) {
            var title = (card.getAttribute('data-title') || '').toLowerCase();
            card.style.display = !q || title.indexOf(q) !== -1 ? '' : 'none';
          });
        });
      }
    })();
  </script>
</body>
</html>
`
