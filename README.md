# DeepWiki Offline Downloader

This repository contains two tools that share one archive format:

1. **Extractor (`extractor/deepwiki-extractor.user.js`)**: A browser userscript for `deepwiki.com`. It exports a repository wiki (table of contents, Markdown articles, images, and diagram sources) to one `.zip` archive.
2. **Builder (`deepwiki-site`)**: A Go CLI tool. It converts a DeepWiki archive directory or `.zip` file into an offline static website for humans and a Markdown layer for LLMs.

## Install the Extractor

1. Install a userscript manager such as [Tampermonkey](https://www.tampermonkey.net/) or [Violentmonkey](https://violentmonkey.github.io/).
2. Open `extractor/deepwiki-extractor.user.js` and add it as a new userscript.
3. Visit a repository page at `https://deepwiki.com/<owner>/<repo>`.
4. Click **Export DeepWiki ZIP** in the bottom-right panel, or run the userscript menu command. The browser downloads `<owner>-<repo>-deepwiki.zip`.

### Extractor behavior

- **Request delay**: Sets the pause between sequential network requests. The default is `3` seconds, and the userscript saves your setting across sessions.
- **Rate limits**: Retries HTTP `429` and `503` responses automatically. It waits the full `Retry-After` duration, even past 60 seconds, and shows a countdown timer.
- **Atomic export**: Aborts without downloading a partial archive if any page or image fails after retries.

## Build `deepwiki-site`

Compiling requires Go (see `go.mod`). The compiled binary needs no external runtime tools. You only need `git` when you pass `--code` or `--full-code`.

```sh
go build -o deepwiki-site ./cmd/deepwiki-site
```

## Usage

### Build a static site

```sh
# Wiki only (no local source code)
./deepwiki-site build ~/Downloads/sindresorhus-awesome-deepwiki.zip -o ./dist

# Cache cited source files at the archived commit
./deepwiki-site build ./sindresorhus-awesome-deepwiki.zip --code -o ./dist

# Cache the full repository at the archived commit (overrides --code)
./deepwiki-site build ./sindresorhus-awesome-deepwiki.zip --full-code -o ./dist

# Host under a subpath (such as GitHub Pages)
./deepwiki-site build ./sindresorhus-awesome-deepwiki.zip --base-path /awesome -o ./dist
```

#### `build` flags

| Flag | Default | Description |
| --- | --- | --- |
| `-o`, `--output <dir>` | `./dist` | Output directory |
| `--code` | `false` | Cache cited source files with `git` sparse checkout |
| `--full-code` | `false` | Cache the full repository at the archived commit (overrides `--code`) |
| `--refresh` | `false` | Fetch the local git cache again even if it exists |
| `--base-path <path>` | `""` | URL prefix for subpath hosting |
| `--cache-dir <dir>` | OS user cache | Override the local git cache path |
| `-h`, `--help` | — | Show command help |

### Preview locally

```sh
./deepwiki-site serve ./dist
```

#### `serve` flags

| Flag | Default | Description |
| --- | --- | --- |
| `--host <addr>` | `127.0.0.1` | Bind host address |
| `--port <num>` | `8000` | Bind port (selects the next free port if busy) |
| `--no-open` | `false` | Do not open the default browser |
| `-h`, `--help` | — | Show command help |

## Output structure

The output directory contains a human website and an LLM layer:

- **Human site**: `/index.html`, `/wiki/<slug>/index.html`, `/code/index.html`, `/search-index.json`, and self-hosted `/assets/` (Geist fonts, Mermaid JS, CSS, and downloaded images). Pages make zero external requests.
- **LLM layer**: `/llms.txt` (nested table of contents), `/llms-full.txt`, `/md/<slug>.md`, and `/snippets/<path>/L<start>-L<end>.md`. When you pass `--code` or `--full-code`, the builder also writes `/code/<path>` and `/code-index.txt`.

## Documentation

- Archive format: `docs/archive-schema.md`
- Architecture notes: `docs/architecture.md`

## License

MIT License. See `LICENSE` for details.

Third-party assets embedded in `internal/site/assets/` keep their own licenses in `internal/site/assets/licenses/`.
