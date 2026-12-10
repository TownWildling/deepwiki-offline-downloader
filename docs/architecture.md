# Architecture and technical decisions

## Live DeepWiki inspection findings

Inspection of `https://deepwiki.com/sindresorhus/awesome` on 2026-12-08 established the following facts:

- **Data delivery**: DeepWiki is a Next.js App Router site. Fetching a repository page returns the full React Server Component flight stream in `self.__next_f.push([1, "..."])` script tags.
- **Embedded wiki payload**: The flight stream contains a `wiki` JSON object with `metadata` (`repo_name`, `repo_full_name`, `commit_hash`, `full_commit_sha`, `generated_at`) and `pages` (`page_plan: { id, title }`, `content: "$17"`). Each `$<hex>` reference resolves to a `<hex>:T<hexlen>,<markdown>` chunk containing the full raw markdown of that article. For `sindresorhus/awesome`, all 18 articles are embedded in the stream. If any page content is missing from the initial stream, the extractor falls back to fetching that page's URL with a configurable delay (default 3 seconds) and full retry/backoff handling.
- **Citation syntax**: Raw markdown uses empty-href links such as `[readme.md:93-121]()`, `[.gitattributes:3]()`, and multi-range `[pull_request_template.md:16,51-52]()`, plus file-level links `[readme.md](readme.md)` in `<details><summary>Relevant source files</summary>` blocks. Internal wiki cross-links use `[Title](#1.2)`.
- **Diagram format**: All 83 diagrams across `sindresorhus/awesome` are fenced `mermaid` code blocks (`graph`: 67, `sequenceDiagram`: 8, `flowchart`: 7, `timeline`: 1).
- **Visual design**:
  - Fonts: `Geist` (variable, 100-900) for UI and prose, `Geist Mono` (variable, 100-900) for code. Both are SIL OFL 1.1 open-license fonts.
  - Dark mode (default): background `#101010`, foreground `#cbcbcb`, secondary surface `#202020`, code block background `#242424`, citation pill `#252525` / `#2a2a2a`, GitHub Dark syntax palette (`#B392F0`, `#9ECBFF`).
  - Light mode: background `#f8f7f6`, foreground `#333333`, surface `#f2f1f0`, code block background `#e5e5e5`, citation pill `#e5e5e5` / `#d8d8d8`, GitHub Light syntax palette (`#6F42C1`, `#032F62`).
  - Layout: sticky left sidebar (`271px`), centered reading column (`672px` max width), right-hand on-page table of contents.

## Vector diagram renderer comparison

| Renderer | Output | Runtime requirements | Mermaid coverage | Offline / self-contained |
| --- | --- | --- | --- | --- |
| Bundled `mermaid.min.js` (embedded in Go binary, emitted to `/assets/mermaid.min.js`) | SVG vectors | Browser JS only; zero build-time deps | 100% (`flowchart`, `graph`, `sequenceDiagram`, `classDiagram`, `stateDiagram`, `erDiagram`, etc.) | Yes, zero external hosts |
| `mermaid-cli` (`mmdc`) at build time | Pre-rendered SVG | Node.js + headless Chromium | 100% | Fails CLI rule (no Node/browser required) |
| Pure-Go diagram libraries (`go-mermaid`, `d2`) | SVG vectors | Go binary only | Partial or different syntax (`d2` is not Mermaid) | Yes, but breaks on real DeepWiki Mermaid syntax |

**Decision**: Embed `mermaid.min.js` in the Go binary via `//go:embed` and emit it into the static output directory alongside a lightweight pan-and-zoom SVG wrapper. This produces true SVG vectors for every Mermaid diagram type with zero external network calls and zero non-Go build dependencies. Diagrams render inside a max-height viewport with mouse-drag panning, wheel zooming, and zoom controls. Raw diagram code blocks are hidden in the human site and preserved as fenced code blocks in the model layer.

## Two-program architecture

1. **Extractor (`extractor/deepwiki-extractor.user.js`)**: Standalone Tampermonkey/Violentmonkey userscript. Parses the RSC flight stream from the live page (and fetches any missing page URLs sequentially with a configurable delay, default 3 seconds, honoring `Retry-After` headers and rate-limit pauses even past 60 seconds). Downloads referenced images, extracts diagram sources into `diagrams/`, stages all files in memory, and exports a single `.zip` archive only after all requests succeed. Displays a two-line overlay: line 1 for permanent progress, line 2 for active pause timers.
2. **Builder (`cmd/deepwiki-site`, `internal/...`)**: Single cross-platform Go binary with `build` and `serve` subcommands.
   - `internal/schema`: Canonical Go types and validation for `manifest.json` and archive reading (directory or `.zip`).
   - `internal/citation`: Pure parser for DeepWiki citation shapes and short relative `#L` links, plus deduplicated snippet extraction.
   - `internal/codecache`: Git cache for repository source. `--code` stores only cited files (sparse checkout). `--full-code` (shallow full mode) fetches only the archived commit (`--depth=1`). If that fetch fails, the builder clones the repository and runs `git checkout` for the same commit. A failed operation removes the partial cache. Missing cited files produce warnings.
   - `internal/model`: Static model-layer emitter (`/llms.txt`, `/llms-full.txt`, `/md/<slug>.md`, `/snippets/<path>/L<start>-L<end>.md`, `/code/<path>`, `/code-index.txt`).
   - `internal/site`: Static human-site generator using Go `html/template`, Goldmark, Chroma, bundled Geist / Geist Mono fonts, bundled Mermaid JS, client-side search index (`search-index.json`), interactive code popup, and local code viewer page.
   - `internal/server`: Static HTTP server (`serve`) with UTF-8 MIME types for `.md`/`.txt`, automatic next-free-port binding, readiness check, and optional browser launch.
