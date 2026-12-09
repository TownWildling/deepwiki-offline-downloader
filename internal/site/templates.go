package site

import (
	"html"
	"html/template"
	"net/url"
	"strings"

	"deepwiki-site/internal/schema"
)

type tocItem struct {
	ID       string
	Title    string
	EscTitle string
	Slug     string
	URL      string
	EscURL   string
	Active   bool
	Children []tocItem
}

type headingItem struct {
	Level int
	ID    string
	Text  string
}

type pageBaseData struct {
	SiteTitle      string
	PageTitle      string
	Owner          string
	Repo           string
	CommitHash     string
	ShortCommit    string
	GitHubURL      string
	DeepWikiURL    string
	BasePath       string
	LibraryURL     string
	FirstURL       string
	CodeURL        string
	HasCodeCache   bool
	CodeButtonText string
	TOCHTML        template.HTML
}

type articlePageData struct {
	pageBaseData
	ArticleTitle string
	ArticleSlug  string
	ContentHTML  template.HTML
	SourcesHTML  template.HTML
	Headings     []headingItem
	PrevTitle    string
	PrevURL      string
	NextTitle    string
	NextURL      string
}

type codeFileSummary struct {
	Path     string `json:"path"`
	DataFile string `json:"data_file,omitempty"`
	Language string `json:"language,omitempty"`
	Lines    int    `json:"lines,omitempty"`
	Cited    bool   `json:"cited"`
	Binary   bool   `json:"binary,omitempty"`
}

type codePageData struct {
	pageBaseData
	CacheMode        string
	FilesCount       int
	CitedFilesCount  int
	SidebarListHTML  template.HTML
	UncachedListHTML template.HTML
	MissingCited     []string
}

type redirectPageData struct {
	SiteTitle string
	TargetURL string
}

func buildTOCTree(nodes []schema.TocNode, basePath string) []tocItem {
	out := make([]tocItem, 0, len(nodes))
	for _, n := range nodes {
		u := basePath + "/wiki/" + n.Slug + "/"
		out = append(out, tocItem{
			ID:       n.ID,
			Title:    n.Title,
			EscTitle: html.EscapeString(n.Title),
			Slug:     n.Slug,
			URL:      u,
			EscURL:   html.EscapeString(u),
			Children: buildTOCTree(n.Children, basePath),
		})
	}
	return out
}

func renderTOCHTML(items []tocItem, activeSlug string) template.HTML {
	var b strings.Builder
	b.Grow(len(items) * 256)
	writeTOCListHTML(&b, items, activeSlug)
	return template.HTML(b.String())
}

func writeTOCListHTML(b *strings.Builder, items []tocItem, activeSlug string) {
	b.WriteString("<ul class=\"dw-toc-list\">")
	for i := range items {
		item := &items[i]
		b.WriteString("\n  <li class=\"dw-toc-item\">\n    <a class=\"dw-toc-link")
		if item.Slug == activeSlug {
			b.WriteString(" active\" href=\"")
			b.WriteString(item.EscURL)
			b.WriteString("\" aria-current=\"page\">")
		} else {
			b.WriteString("\" href=\"")
			b.WriteString(item.EscURL)
			b.WriteString("\">")
		}
		b.WriteString(item.EscTitle)
		b.WriteString("</a>")
		if len(item.Children) > 0 {
			b.WriteString("\n    ")
			writeTOCListHTML(b, item.Children, activeSlug)
		}
		b.WriteString("\n  </li>")
	}
	b.WriteString("\n</ul>")
}

func writeHTMLEscaped(b *strings.Builder, s string) {
	if !strings.ContainsAny(s, "&<>\"'") {
		b.WriteString(s)
		return
	}
	b.WriteString(html.EscapeString(s))
}

const upperHex = "0123456789ABCDEF"

func writeQueryEscaped(b *strings.Builder, s string) {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.' || c == '~' {
			b.WriteByte(c)
		} else if c == ' ' {
			b.WriteByte('+')
		} else {
			b.WriteByte('%')
			b.WriteByte(upperHex[c>>4])
			b.WriteByte(upperHex[c&15])
		}
	}
}

func renderCachedFilesSidebarHTML(codeURL string, files []codeFileSummary) template.HTML {
	var b strings.Builder
	b.Grow(len(files) * 280)
	escCodeURL := html.EscapeString(codeURL)
	for _, f := range files {
		b.WriteString("\n          <li class=\"dw-file-item\" data-file-path=\"")
		writeHTMLEscaped(&b, f.Path)
		b.WriteString("\">\n            <a class=\"dw-file-link\" href=\"")
		b.WriteString(escCodeURL)
		b.WriteString("?file=")
		writeQueryEscaped(&b, f.Path)
		b.WriteString("\" data-code-file=\"")
		writeHTMLEscaped(&b, f.Path)
		b.WriteString("\">\n              <span class=\"dw-file-path\">")
		writeHTMLEscaped(&b, f.Path)
		b.WriteString("</span>")
		if f.Cited {
			b.WriteString("<span class=\"dw-cited-badge\">Cited</span>")
		}
		b.WriteString("\n            </a>\n          </li>")
	}
	return template.HTML(b.String())
}

func renderUncachedFilesSidebarHTML(codeURL string, citedFiles []string) template.HTML {
	var b strings.Builder
	b.Grow(len(citedFiles) * 200)
	escCodeURL := html.EscapeString(codeURL)
	for _, f := range citedFiles {
		escPath := html.EscapeString(f)
		qPath := url.QueryEscape(f)
		b.WriteString("\n          <li class=\"dw-file-item\">\n            <a class=\"dw-file-link\" href=\"")
		b.WriteString(escCodeURL)
		b.WriteString("?file=")
		b.WriteString(qPath)
		b.WriteString("\" data-uncached-file=\"")
		b.WriteString(escPath)
		b.WriteString("\">\n              <span class=\"dw-file-path\">")
		b.WriteString(escPath)
		b.WriteString("</span>\n              <span class=\"dw-cited-badge\">Cited</span>\n            </a>\n          </li>")
	}
	return template.HTML(b.String())
}

func renderUncachedGHListHTML(owner, repo, commitHash string, citedFiles []string) template.HTML {
	var b strings.Builder
	b.Grow(len(citedFiles) * 220)
	escPrefix := "gh api repos/" + html.EscapeString(owner) + "/" + html.EscapeString(repo) + "/contents/"
	escSuffix := "?ref=" + html.EscapeString(commitHash) + " -q .content | base64 -d"
	for _, f := range citedFiles {
		escPath := html.EscapeString(f)
		b.WriteString("\n          <li class=\"dw-uncached-item\">\n            <div class=\"dw-uncached-file-name\"><code>")
		b.WriteString(escPath)
		b.WriteString("</code></div>\n            <div class=\"dw-gh-block\">\n              <pre class=\"dw-gh-cmd\">")
		b.WriteString(escPrefix)
		b.WriteString(escPath)
		b.WriteString(escSuffix)
		b.WriteString("</pre>\n              <button type=\"button\" class=\"dw-copy-btn\" data-copy-prev>Copy</button>\n            </div>\n          </li>")
	}
	return template.HTML(b.String())
}

var (
	redirectTmpl = template.Must(template.New("redirect").Parse(redirectHTMLTemplate))
	articleTmpl  = template.Must(template.New("article").Parse(sharedTemplates + articleHTMLTemplate))
	codeTmpl     = template.Must(template.New("code").Parse(sharedTemplates + codeHTMLTemplate))
)

const redirectHTMLTemplate = `<!DOCTYPE html>
<html lang="en" class="dark">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <meta http-equiv="refresh" content="0; url={{.TargetURL}}">
  <title>{{.SiteTitle}}</title>
  <script>window.location.replace({{.TargetURL}});</script>
</head>
<body style="background:#101010;color:#cbcbcb;font-family:sans-serif;padding:2rem;">
  <p>Redirecting to <a href="{{.TargetURL}}" style="color:#60a5fa;">{{.SiteTitle}}</a>...</p>
</body>
</html>
`

const sharedTemplates = `{{define "head"}}
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>{{.PageTitle}} · {{.SiteTitle}}</title>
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
{{end}}

{{define "header"}}
<header class="dw-header">
  <div class="dw-header-left">
    <button type="button" class="dw-menu-btn" id="dw-sidebar-toggle" aria-label="Toggle navigation" aria-expanded="false">&#9776;</button>
    {{- if .LibraryURL}}
    <a class="dw-header-link dw-library-link" href="{{.LibraryURL}}" title="All offline wikis">Library</a>
    {{- end}}
    <a class="dw-brand" href="{{.FirstURL}}">{{.SiteTitle}}</a>
    <span class="dw-commit" title="Commit {{.CommitHash}}">{{.ShortCommit}}</span>
  </div>
  <div class="dw-header-center">
    <div class="dw-search-wrap">
      <input type="search" id="dw-search-input" class="dw-search-input" placeholder="Search wiki..." autocomplete="off" aria-label="Search wiki">
      <div id="dw-search-results" class="dw-search-results" hidden></div>
    </div>
  </div>
  <div class="dw-header-right">
    <a class="dw-header-link" href="{{.GitHubURL}}" target="_blank" rel="noopener noreferrer">GitHub</a>
    <a class="dw-header-link" href="{{.DeepWikiURL}}" target="_blank" rel="noopener noreferrer">DeepWiki</a>
    <a class="dw-code-btn{{if .HasCodeCache}} dw-code-btn-cached{{end}}" href="{{.CodeURL}}">{{.CodeButtonText}}</a>
    <button type="button" id="dw-theme-toggle" class="dw-theme-btn" aria-label="Toggle color theme" title="Toggle light/dark theme">Theme</button>
  </div>
</header>
{{end}}

{{define "toc-list"}}
<ul class="dw-toc-list">
{{- range .}}
  <li class="dw-toc-item">
    <a class="dw-toc-link{{if .Active}} active{{end}}" href="{{.URL}}"{{if .Active}} aria-current="page"{{end}}>{{.Title}}</a>
    {{- if .Children}}
    {{template "toc-list" .Children}}
    {{- end}}
  </li>
{{- end}}
</ul>
{{end}}

{{define "code-modal"}}
<div id="dw-code-modal" class="dw-modal-backdrop" hidden role="dialog" aria-modal="true" aria-labelledby="dw-modal-title">
  <div class="dw-modal">
    <div class="dw-modal-header">
      <div class="dw-modal-meta">
        <span id="dw-modal-title" class="dw-modal-path"></span>
        <span id="dw-modal-lang" class="dw-modal-lang"></span>
        <span id="dw-modal-range" class="dw-modal-range"></span>
      </div>
      <div class="dw-modal-actions">
        <a id="dw-modal-open-page" class="dw-modal-link" href="#" hidden>Open in Code Viewer</a>
        <button type="button" id="dw-modal-close" class="dw-modal-close" aria-label="Close code preview">&times;</button>
      </div>
    </div>
    <div id="dw-modal-body" class="dw-modal-body"></div>
  </div>
</div>
{{end}}
`

const articleHTMLTemplate = `<!DOCTYPE html>
<html lang="en" class="dark">
{{template "head" .}}
<body data-base-path="{{.BasePath}}" data-has-code-cache="{{if .HasCodeCache}}true{{else}}false{{end}}" data-owner="{{.Owner}}" data-repo="{{.Repo}}" data-commit="{{.CommitHash}}">
  {{template "header" .}}
  <div class="dw-layout">
    <aside class="dw-sidebar" id="dw-sidebar" aria-label="Table of contents">
      <nav class="dw-sidebar-nav">
        {{.TOCHTML}}
      </nav>
    </aside>
    <main class="dw-main">
      <article class="dw-content">
        {{.ContentHTML}}
      </article>
      {{- if .SourcesHTML}}
      <footer class="dw-article-sources dw-content" aria-label="Relevant source files">
        {{.SourcesHTML}}
      </footer>
      {{- end}}
      {{- if or .PrevURL .NextURL}}
      <nav class="dw-pager" aria-label="Article pagination">
        <div>
          {{- if .PrevURL}}
          <a class="dw-pager-link" href="{{.PrevURL}}">&larr; {{.PrevTitle}}</a>
          {{- end}}
        </div>
        <div>
          {{- if .NextURL}}
          <a class="dw-pager-link" href="{{.NextURL}}">{{.NextTitle}} &rarr;</a>
          {{- end}}
        </div>
      </nav>
      {{- end}}
    </main>
    <aside class="dw-on-this-page" aria-label="On this page">
      {{- if .Headings}}
      <div class="dw-otp-title">On this page</div>
      <ul class="dw-otp-list">
        {{- range .Headings}}
        <li class="dw-otp-item dw-otp-h{{.Level}}">
          <a class="dw-otp-link" href="#{{.ID}}">{{.Text}}</a>
        </li>
        {{- end}}
      </ul>
      {{- end}}
    </aside>
  </div>
  {{template "code-modal" .}}
  <script src="{{.BasePath}}/assets/mermaid.min.js"></script>
  <script src="{{.BasePath}}/assets/app.js"></script>
</body>
</html>
`

const codeHTMLTemplate = `<!DOCTYPE html>
<html lang="en" class="dark">
{{template "head" .}}
<body data-base-path="{{.BasePath}}" data-has-code-cache="{{if .HasCodeCache}}true{{else}}false{{end}}" data-owner="{{.Owner}}" data-repo="{{.Repo}}" data-commit="{{.CommitHash}}" data-page="code">
  {{template "header" .}}
  <div class="dw-layout dw-code-layout">
    <aside class="dw-sidebar" id="dw-sidebar" aria-label="Repository files">
      <div class="dw-sidebar-section">
        <a class="dw-back-link" href="{{.FirstURL}}">&larr; Back to Wiki</a>
      </div>
      {{- if .HasCodeCache}}
      <div class="dw-sidebar-section">
        <div class="dw-otp-title">Cached files ({{.FilesCount}})</div>
        <input type="search" id="dw-file-filter" class="dw-file-filter" placeholder="Filter files..." aria-label="Filter files">
        <ul class="dw-file-list" id="dw-file-list">{{.SidebarListHTML}}
        </ul>
      </div>
      {{- else}}
      <div class="dw-sidebar-section">
        <div class="dw-otp-title">Cited files ({{.CitedFilesCount}})</div>
        <ul class="dw-file-list">{{.SidebarListHTML}}
        </ul>
      </div>
      {{- end}}
    </aside>
    <main class="dw-code-main">
      {{- if .HasCodeCache}}
      <div class="dw-code-viewer-header">
        <div class="dw-code-viewer-title">
          <span id="dw-viewer-path" class="dw-modal-path">Select a file</span>
          <span id="dw-viewer-lang" class="dw-modal-lang"></span>
        </div>
        <span class="dw-code-meta">Mode: {{.CacheMode}} &middot; Commit {{.ShortCommit}}</span>
      </div>
      <div id="dw-code-viewer-body" class="dw-code-viewer-body">
        <div class="dw-empty-state">Select a file from the sidebar to inspect syntax-highlighted source code.</div>
      </div>
      {{- else}}
      <div class="dw-uncached-box">
        <h1>Source code is not cached on disk</h1>
        <p>This static site was built without a local code cache. Source files are not on disk in this build.</p>
        <p>You can inspect repository files at commit <code>{{.CommitHash}}</code> using the GitHub CLI (<code>gh</code>):</p>
        <div class="dw-gh-block">
          <pre class="dw-gh-cmd" id="dw-gh-selected-cmd">gh repo clone {{.Owner}}/{{.Repo}} &amp;&amp; cd {{.Repo}} &amp;&amp; git checkout {{.CommitHash}}</pre>
          <button type="button" class="dw-copy-btn" data-copy-target="dw-gh-selected-cmd">Copy</button>
        </div>
        {{- if .CitedFilesCount}}
        <h2>Cited source files</h2>
        <ul class="dw-uncached-list">{{.UncachedListHTML}}
        </ul>
        {{- end}}
      </div>
      {{- end}}
    </main>
  </div>
  {{template "code-modal" .}}
  <script src="{{.BasePath}}/assets/app.js"></script>
</body>
</html>
`
