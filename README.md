# DeepWiki Downloader & Static Site Builder

Two tools sharing one portable archive schema:

1. **Extractor (`extractor/deepwiki-extractor.user.js`)**: A standalone browser userscript for `deepwiki.com` that saves a complete repository wiki (table of contents, Markdown articles, images, and diagram sources) into a single `.zip` archive.
2. **Builder (`deepwiki-site`)**: A single cross-platform Go binary that turns any DeepWiki archive directory or `.zip` file into an offline static website for humans plus a relative-linked Markdown and snippet layer for LLMs.

## Installing the Extractor

1. Install a userscript manager such as [Tampermonkey](https://www.tampermonkey.net/) or [Violentmonkey](https://violentmonkey.github.io/).
2. Open `extractor/deepwiki-extractor.user.js` and install it as a new userscript.
3. Visit any repository on `https://deepwiki.com/<owner>/<repo>`.
4. Use the floating **Export DeepWiki ZIP** panel (bottom-right) or the userscript menu command to download `<owner>-<repo>-deepwiki.zip`.

### Extractor Options

- **Delay (s)**: Pause between sequential network requests (default `3` seconds, saved across sessions).
- **Rate-limit handling**: Automatically retries `429` / `503` responses and waits the full server-directed `Retry-After` duration (even beyond 60 seconds) while displaying a live countdown on the separate pause-timer line.
- **Atomic export**: If any page or image fails after retries, the export aborts cleanly without downloading a partial archive.

## Building `deepwiki-site`

Requires Go 1.22+ to compile (the resulting binary has zero runtime dependencies; `git` is only needed when using `--code` or `--full-code`).

```sh
go build -o deepwiki-site ./cmd/deepwiki-site
```

## Usage

### Build a static site from an archive

```sh
# Wiki only (no local source code cache)
./deepwiki-site build ~/Downloads/sindresorhus-awesome-deepwiki.zip -o ./dist

# Include cited source files (git sparse checkout at the archived commit)
./deepwiki-site build ./sindresorhus-awesome-deepwiki.zip --code -o ./dist

# Include the full repository at the archived commit (overrides --code)
./deepwiki-site build ./sindresorhus-awesome-deepwiki.zip --full-code -o ./dist

# Host under a subpath (for example GitHub Pages)
./deepwiki-site build ./sindresorhus-awesome-deepwiki.zip --base-path /awesome -o ./dist
```

#### `build` flags

| Flag | Default | Description |
| --- | --- | --- |
| `-o`, `--output <dir>` | `./dist` | Output directory |
| `--code` | `false` | Cache cited source files via `git` sparse checkout |
| `--full-code` | `false` | Cache the full repository at the archived commit (overrides `--code`) |
| `--refresh` | `false` | Re-fetch the local git cache even if already present |
| `--base-path <path>` | `""` | URL prefix for subpath hosting |
| `--cache-dir <dir>` | OS user cache | Override the local git cache root |
| `-h`, `--help` | — | Show command help |

### Preview locally

```sh
./deepwiki-site serve ./dist
```

#### `serve` flags

| Flag | Default | Description |
| --- | --- | --- |
| `--host <addr>` | `127.0.0.1` | Bind host address |
| `--port <num>` | `8000` | Bind port (falls back to an available port if busy) |
| `--no-open` | `false` | Do not open the default browser automatically |
| `-h`, `--help` | — | Show command help |

## Output Structure

The output directory contains both the human-facing site and the static model layer:

- **Human site**: `/index.html`, `/wiki/<slug>/index.html`, `/code/index.html`, `/search-index.json`, and self-hosted `/assets/` (Geist fonts, Mermaid JS, CSS, and downloaded images — zero external requests).
- **Model layer**: `/llms.txt` (nested TOC), `/llms-full.txt`, `/md/<slug>.md`, `/snippets/<path>/L<start>-L<end>.md`, and (when `--code` or `--full-code` is used) `/code/<path>` and `/code-index.txt`.

## Documentation

- Archive format specification: `docs/archive-schema.md`
- Architecture and design decisions: `docs/architecture.md`
