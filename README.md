# DeepWiki Offline Downloader

Download [DeepWiki](https://deepwiki.com/) repositories as portable `.zip` archives, then turn those archives into an offline static website and an LLM-ready Markdown library.

[![Install Userscript](https://img.shields.io/badge/Install%20Userscript-%2300485B.svg?style=for-the-badge&logo=tampermonkey&logoColor=white)](https://raw.githubusercontent.com/TownWildling/deepwiki-offline-downloader/main/extractor/deepwiki-extractor.user.js)

Jump to [Quick start](#quick-start), [CLI usage](#cli-usage), [Output structure](#output-structure), or [Build and test from source](#build-and-test-from-source).

## What it includes

This repository provides two tools that share one archive format:

- **Extractor.** A browser userscript at [`extractor/deepwiki-extractor.user.js`](extractor/deepwiki-extractor.user.js) that exports a repository wiki from `deepwiki.com` into one `.zip` archive with the table of contents, Markdown articles, and diagram sources.
- **`deepwiki-site`.** A self-contained Go CLI binary that builds offline HTML sites and LLM Markdown files from `.zip` archives, and serves them with a built-in local HTTP server.

Generated sites self-host all fonts, scripts, styles, and images, so pages make zero external network requests.

## Quick start

Follow these steps to archive a wiki and browse it offline:

1. Install a userscript manager such as [Tampermonkey](https://www.tampermonkey.net/) or [Violentmonkey](https://violentmonkey.github.io/), then click **Install Userscript** above to install the Extractor.
2. Open a repository page at `https://deepwiki.com/<owner>/<repo>` and click **Export ZIP** in the top bar between **Edit Wiki** and **Share**.
3. Move the downloaded `<owner>-<repo>-deepwiki.zip` file into the `archives/` directory.
4. Download the `deepwiki-site` binary for your platform from [GitHub Releases](https://github.com/TownWildling/deepwiki-offline-downloader/releases), or [build it from source](#build-and-test-from-source).
5. Build your library and open it in the browser:

```sh
./deepwiki-site build --serve
```

The server opens `http://127.0.0.1:8000/` in your default browser and lists every wiki built into `dist/`.

## Extractor

Install the userscript with the one-click button at the top of this page, or copy [`extractor/deepwiki-extractor.user.js`](extractor/deepwiki-extractor.user.js) into a new script in [Tampermonkey](https://www.tampermonkey.net/) or [Violentmonkey](https://violentmonkey.github.io/).

Visit `https://deepwiki.com/<owner>/<repo>` and click **Export ZIP** in the top bar between **Edit Wiki** and **Share**, or run the userscript menu command. The browser downloads `<owner>-<repo>-deepwiki.zip` when every page finishes.

The Extractor follows three rules during export:

- **Request delay.** Pauses for `3` seconds between fallback network requests when a page is missing from the initial payload.
- **Rate-limit retries.** Retries HTTP `429` and `503` responses automatically. It waits the full `Retry-After` duration, even past 60 seconds, and displays a countdown on the button.
- **Atomic export.** Stops without downloading a partial archive if any page fails after retries.

## CLI usage

Prebuilt binaries for Linux, macOS, and Windows on `amd64` and `arm64` attach to each `builder/v*` entry on [GitHub Releases](https://github.com/TownWildling/deepwiki-offline-downloader/releases). The binary needs no external runtime tools or web server. You only need `git` when you pass `--code` or `--full-code`.

### Build a wiki library

By default, `build` reads every `.zip` archive in `./archives` and writes each wiki to `./dist/<owner>/<repo>/`, along with a root catalog at `./dist/index.html` and `./dist/llms.txt`.

```sh
# Build every archive in ./archives into ./dist
./deepwiki-site build

# Build and open the library in your browser
./deepwiki-site build --serve

# Build one archive and add it to ./dist
./deepwiki-site build ~/Downloads/sindresorhus-awesome-deepwiki.zip

# Cache cited source files at the archived commit
./deepwiki-site build --code

# Cache the full repository at the archived commit (overrides --code)
./deepwiki-site build --full-code

# Build one archive at the root of ./dist for single-repo hosting
./deepwiki-site build ./archives/sindresorhus-awesome-deepwiki.zip --single --base-path /awesome -o ./dist
```

#### `build` flags

| Flag | Default | Description |
| --- | --- | --- |
| `-o`, `--output <dir>` | `./dist` | Output directory |
| `--single` | `false` | Build one archive at the output root instead of `<out>/<owner>/<repo>/` |
| `--code` | `false` | Cache cited source files with `git` sparse checkout |
| `--full-code` | `false` | Cache the full repository at the archived commit |
| `--refresh` | `false` | Update the local git cache even if it already exists |
| `--base-path <path>` | `""` | URL prefix for subpath hosting |
| `--cache-dir <dir>` | OS user cache | Override the local git cache path |
| `--serve` | `false` | Start the local HTTP server after the build completes |
| `--host <addr>` | `127.0.0.1` | Bind host when `--serve` is set |
| `--port <num>` | `8000` | Bind port when `--serve` is set |
| `--no-open` | `false` | Do not open the default browser when `--serve` is set |
| `-v`, `--verbose` | `false` | Show git progress and list individual missing cited files |
| `-h`, `--help` | None | Show command help |

### Preview locally

Run `serve` to preview an existing build without rebuilding archives:

```sh
# Serve ./dist
./deepwiki-site serve

# Serve a custom directory on port 8080
./deepwiki-site serve ./dist --port 8080
```

#### `serve` flags

| Flag | Default | Description |
| --- | --- | --- |
| `--host <addr>` | `127.0.0.1` | Bind host address |
| `--port <num>` | `8000` | Bind port, or the next free port if busy |
| `--no-open` | `false` | Do not open the default browser |
| `-h`, `--help` | None | Show command help |

### Clear the code cache

Run `clear-cache` to delete cached repository clones created by `--code` or `--full-code`:

```sh
# Clear the default OS cache directory
./deepwiki-site clear-cache

# Clear a custom cache directory
./deepwiki-site clear-cache --cache-dir ./my-cache
```

## Output structure

In library mode, `./dist` contains a root catalog and one subdirectory per repository:

- **Library root.** `/index.html` for the filterable wiki catalog, `/llms.txt` for the index of all wikis, and `/assets/`.
- **Per-wiki HTML site (`/<owner>/<repo>/`).** `/index.html`, `/wiki/<slug>/index.html`, `/code/index.html`, `/search-index.json`, and self-hosted `/assets/` with Geist fonts, Mermaid JS, CSS, and downloaded images.
- **Per-wiki LLM layer (`/<owner>/<repo>/`).** `/llms.txt`, `/llms-full.txt`, `/md/<slug>.md`, and `/snippets/<path>/L<start>-L<end>.md`. When you pass `--code` or `--full-code`, the builder also writes `/code/<path>` and `/code-index.txt`.

## Build and test from source

Install the Go toolchain version listed in [`go.mod`](go.mod). Install Node.js if you want to run the userscript tests.

### Compile `deepwiki-site`

```sh
# Build for your current platform
go build -o deepwiki-site ./cmd/deepwiki-site

# Build release binaries for Linux, macOS, and Windows (amd64 and arm64) into ./bin/
bash scripts/build-all.sh
```

The release script is at [`scripts/build-all.sh`](scripts/build-all.sh). The Extractor at [`extractor/deepwiki-extractor.user.js`](extractor/deepwiki-extractor.user.js) has no dependencies and needs no build step.

### Run tests

Run the Go and Node test suites after any code change:

```sh
go vet ./...
go test -count=1 -race ./...
node --test extractor/extractor.test.mjs
```

## Documentation

Read the project specifications for archive internals and design details:

- [Archive schema](docs/archive-schema.md) defines the v1 `.zip` archive contract shared by the Extractor and `deepwiki-site`.
- [Architecture notes](docs/architecture.md) explains the builder pipeline, offline asset embedding, and server behavior.

## License

This project uses the [MIT License](LICENSE). Third-party assets embedded in `internal/site/assets/` keep their own licenses in [`internal/site/assets/licenses/`](internal/site/assets/licenses/).
