# DeepWiki Offline Downloader

This repository contains two tools that share one archive format:

1. **Extractor (`extractor/deepwiki-extractor.user.js`)**: A browser userscript for `deepwiki.com`. It exports a repository wiki (table of contents, Markdown articles, images, and diagram sources) to one `.zip` archive.
2. **Builder (`deepwiki-site`)**: A Go CLI tool. It converts DeepWiki archives into an offline static website for humans and a Markdown layer for LLMs. It also includes a local HTTP server.

## Quick start

1. Download the `deepwiki-site` binary for your platform from GitHub Releases, or compile it with Go.
2. Export one or more wikis with the userscript and place the `.zip` files in `archives/`.
3. Build the library and open it in your browser:

```sh
./deepwiki-site build --serve
```

The browser opens a library page at `http://127.0.0.1:8000/` listing every wiki in `dist/`.

## Install the Extractor

1. Install a userscript manager such as [Tampermonkey](https://www.tampermonkey.net/) or [Violentmonkey](https://violentmonkey.github.io/).
2. Open `extractor/deepwiki-extractor.user.js` and add it as a new userscript.
3. Visit a repository page at `https://deepwiki.com/<owner>/<repo>`.
4. Click **Export DeepWiki ZIP** in the bottom-right panel, or run the userscript menu command. The browser downloads `<owner>-<repo>-deepwiki.zip`.

### Extractor behavior

- **Request delay**: Sets the pause between sequential network requests. The default is `3` seconds, and the userscript saves your setting across sessions.
- **Rate limits**: Retries HTTP `429` and `503` responses automatically. It waits the full `Retry-After` duration, even past 60 seconds, and shows a countdown timer.
- **Atomic export**: Aborts without downloading a partial archive if any page or image fails after retries.

## Download or build `deepwiki-site`

Prebuilt binaries for Linux, macOS, and Windows (`amd64` and `arm64`) attach to each `builder/v*` GitHub Release. The binary needs no external runtime tools or web server. You only need `git` when you pass `--code` or `--full-code`.

To compile from source, install Go (see `go.mod`):

```sh
# Current platform
go build -o deepwiki-site ./cmd/deepwiki-site

# All platforms (Linux, macOS, Windows; amd64 and arm64) into ./bin/
bash scripts/build-all.sh
```

## Usage

### Build a multi-wiki library (default)

By default, `build` reads every `.zip` archive in `./archives` and writes each wiki to `./dist/<owner>/<repo>/`, plus a catalog page at `./dist/index.html` and `./dist/llms.txt`.

```sh
# Build every archive in ./archives into ./dist
./deepwiki-site build

# Build and immediately open in the browser
./deepwiki-site build --serve

# Build a specific archive and add it to ./dist
./deepwiki-site build ~/Downloads/sindresorhus-awesome-deepwiki.zip

# Cache cited source files at the archived commit
./deepwiki-site build --code

# Cache the full repository at the archived commit (overrides --code)
./deepwiki-site build --full-code

# Build one archive at the root of ./dist (for single-repo hosting)
./deepwiki-site build ./archives/sindresorhus-awesome-deepwiki.zip --single --base-path /awesome -o ./dist
```

#### `build` flags

| Flag | Default | Description |
| --- | --- | --- |
| `-o`, `--output <dir>` | `./dist` | Output directory |
| `--single` | `false` | Build one archive at the output root instead of `<out>/<owner>/<repo>/` |
| `--code` | `false` | Cache cited source files with `git` sparse checkout |
| `--full-code` | `false` | Cache the full repository at the archived commit (overrides `--code`) |
| `--refresh` | `false` | Update the local git cache even if it exists |
| `--base-path <path>` | `""` | URL prefix for subpath hosting |
| `--cache-dir <dir>` | OS user cache | Override the local git cache path |
| `--serve` | `false` | Start the local HTTP server after the build completes |
| `--host <addr>` | `127.0.0.1` | Bind host when using `--serve` |
| `--port <num>` | `8000` | Bind port when using `--serve` |
| `--no-open` | `false` | Do not open the default browser when using `--serve` |
| `-h`, `--help` | — | Show command help |

### Preview locally

```sh
# Serve ./dist (default)
./deepwiki-site serve

# Serve a custom directory
./deepwiki-site serve ./dist --port 8080
```

#### `serve` flags

| Flag | Default | Description |
| --- | --- | --- |
| `--host <addr>` | `127.0.0.1` | Bind host address |
| `--port <num>` | `8000` | Bind port (selects the next free port if busy) |
| `--no-open` | `false` | Do not open the default browser |
| `-h`, `--help` | — | Show command help |

## Output structure

In library mode, `./dist` contains a root catalog and one subdirectory per repository:

- **Library root**: `/index.html` (filterable wiki catalog), `/llms.txt` (index of all wikis), and `/assets/`.
- **Per-wiki human site** (`/<owner>/<repo>/`): `/index.html`, `/wiki/<slug>/index.html`, `/code/index.html`, `/search-index.json`, and self-hosted `/assets/` (Geist fonts, Mermaid JS, CSS, and downloaded images). Pages make zero external requests.
- **Per-wiki LLM layer** (`/<owner>/<repo>/`): `/llms.txt`, `/llms-full.txt`, `/md/<slug>.md`, and `/snippets/<path>/L<start>-L<end>.md`. When you pass `--code` or `--full-code`, the builder also writes `/code/<path>` and `/code-index.txt`.

## Documentation

- Archive format: `docs/archive-schema.md`
- Architecture notes: `docs/architecture.md`

## License

MIT License. See `LICENSE` for details.

Third-party assets embedded in `internal/site/assets/` keep their own licenses in `internal/site/assets/licenses/`.
