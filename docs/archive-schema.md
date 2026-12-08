# Archive schema (v1)

The archive is a plain directory or a `.zip` file with the same internal layout. The extractor writes it and the builder reads it.

## Directory layout

```
<archive-root>/
  manifest.json
  articles/
    <slug>.md
  assets/
    <image-file>
  diagrams/
    <slug>-<index>.<ext>
```

When packaged as a `.zip` file, entries may sit at the zip root or inside one top-level wrapper directory. The builder resolves the root that contains `manifest.json`.

## `manifest.json`

```json
{
  "schema_version": 1,
  "owner": "sindresorhus",
  "repo": "awesome",
  "title": "sindresorhus/awesome",
  "deepwiki_url": "https://deepwiki.com/sindresorhus/awesome",
  "github_url": "https://github.com/sindresorhus/awesome",
  "commit_hash": "c4919d35",
  "extracted_at": "2026-12-08T18:00:00Z",
  "toc": [
    {
      "id": "1",
      "title": "Overview",
      "slug": "1-overview",
      "file": "articles/1-overview.md",
      "children": [
        {
          "id": "1.1",
          "title": "Getting Started and Build Setup",
          "slug": "1.1-getting-started-and-build-setup",
          "file": "articles/1.1-getting-started-and-build-setup.md",
          "children": []
        }
      ]
    }
  ],
  "assets": [
    {
      "path": "assets/architecture.png",
      "original_url": "https://example.com/architecture.png",
      "mime_type": "image/png"
    }
  ],
  "diagrams": [
    {
      "article_slug": "1-overview",
      "index": 1,
      "format": "mermaid",
      "file": "diagrams/1-overview-1.mmd"
    }
  ]
}
```

### Required fields

- `schema_version`: integer, currently `1`.
- `owner`: repository owner string.
- `repo`: repository name string.
- `title`: `owner/repo`.
- `deepwiki_url`: canonical DeepWiki repository URL.
- `github_url`: canonical GitHub repository URL.
- `commit_hash`: full or short commit SHA recorded on DeepWiki for the indexed snapshot.
- `toc`: ordered tree of `TocNode` objects in exact DeepWiki table-of-contents order. Every article appears once in `toc`.

### `TocNode` fields

- `id`: DeepWiki section identifier such as `"1"` or `"4.3.1"`.
- `title`: human-readable article title.
- `slug`: URL-safe article slug matching DeepWiki's path segment.
- `file`: archive-relative path to the article markdown file (`articles/<slug>.md`).
- `children`: ordered array of child `TocNode` objects (empty array for leaves).

### Optional metadata fields

- `extracted_at`: RFC 3339 UTC timestamp.
- `generated_at`: DeepWiki index generation timestamp when available.
- `assets`: array of saved image descriptors (`path`, `original_url`, `mime_type`).
- `diagrams`: array of saved plain-text diagram descriptors (`article_slug`, `index`, `format`, `file`).

## Article markdown files

Each `articles/<slug>.md` file stores the raw markdown for one DeepWiki page.

- **Headings and prose**: preserved verbatim from DeepWiki.
- **Diagrams**: kept inline as fenced code blocks (for example, ```` ```mermaid ````) and also written as plain text to `diagrams/<slug>-<index>.mmd` (1-based index per article).
- **Images**: downloaded into `assets/` and linked from markdown using archive-relative paths (`../assets/<filename>`).
- **Internal article links**: preserved in DeepWiki's `#<section-id>` shape (for example, `[App Startup](#1.2)`) or relative slug link; the builder resolves both to `/wiki/<slug>/` in HTML and `<slug>.md` in the model layer.
- **Code citations**: preserved in their original DeepWiki shape or short relative link shape:
  - `[path/to/file.ext:10-25]()` (DeepWiki line-range citation)
  - `[path/to/file.ext:10]()` (DeepWiki single-line citation)
  - `[path/to/file.ext:10-20,30-45]()` (DeepWiki multi-range citation; expanded by the builder into individual range links)
  - `[label](path/to/file.ext#L10-L25)` or `[label](path/to/file.ext#L10)` (short relative link citation)
  - `[path/to/file.ext](path/to/file.ext)` (file-level citation, such as inside `<details>Relevant source files</details>`)

A source file counts as cited only when at least one article links to it.
