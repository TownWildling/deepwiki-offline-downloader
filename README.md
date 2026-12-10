# DeepWiki Offline Downloader

Export [DeepWiki](https://deepwiki.com/) repositories as portable `.zip` archives, then build them into a self-contained offline website and an LLM-ready Markdown library.

[![Install Userscript](https://img.shields.io/badge/Install%20Userscript-%2300485B.svg?style=for-the-badge&logo=tampermonkey&logoColor=white)](https://raw.githubusercontent.com/TownWildling/deepwiki-offline-downloader/main/extractor/deepwiki-extractor.user.js)
[![Download Release](https://img.shields.io/badge/Download%20Release-%23181717.svg?style=for-the-badge&logo=github&logoColor=white)](https://github.com/TownWildling/deepwiki-offline-downloader/releases/latest)

Two tools share one archive format:

- **Extractor** — A browser userscript that exports a repository wiki from `deepwiki.com` into a `.zip` archive with its table of contents, Markdown articles, and diagram sources.
- **`deepwiki-site`** — A single-binary CLI that builds offline HTML sites and LLM Markdown files from `.zip` archives, and serves them over local HTTP.

Generated sites embed all fonts, scripts, styles, and images locally, making zero external network requests.

## Quick start

1. **Install the Extractor.** Add [Tampermonkey](https://www.tampermonkey.net/) or [Violentmonkey](https://violentmonkey.github.io/) to your browser, then click **Install Userscript** above.
2. **Export a wiki.** Open `https://deepwiki.com/<owner>/<repo>` and click **Export ZIP** in the top bar (between **Edit Wiki** and **Share**).
3. **Download and extract `deepwiki-site`.** Get the `.zip` package for your OS and CPU architecture from [GitHub Releases](https://github.com/TownWildling/deepwiki-offline-downloader/releases/latest) and extract it.

   Each release package contains:

   ```text
   deepwiki-site/
   ├── deepwiki-site        # or deepwiki-site.exe on Windows
   ├── archives/            # drop exported .zip files here
   ├── dist/                # built offline library output
   ├── README.md
   └── LICENSE
   ```

4. **Add your archive.** Move `<owner>-<repo>-deepwiki.zip` into the `archives/` folder.
5. **Build and open your library.** Open a terminal inside the extracted `deepwiki-site/` folder and run:

   ```sh
   # Linux / macOS
   ./deepwiki-site build --serve

   # Windows (PowerShell / Command Prompt)
   .\deepwiki-site.exe build --serve
   ```

   This builds every archive in `archives/` into `dist/` and opens `http://127.0.0.1:8000/` in your default browser.

> **macOS note:** Release binaries are unsigned. If macOS blocks the binary on first run, clear the quarantine attribute with `xattr -d com.apple.quarantine ./deepwiki-site`.

## Extractor

On any `https://deepwiki.com/<owner>/<repo>` page, click **Export ZIP** in the top bar or run the userscript menu command. The browser downloads `<owner>-<repo>-deepwiki.zip` once every page completes.

Export behavior:

- **Paced requests:** Waits 3 seconds between fallback fetches when a page is missing from the initial payload.
- **Rate-limit handling:** Retries HTTP `429` and `503` responses automatically, honors the full `Retry-After` duration, and shows a countdown on the button.
- **Atomic output:** Stops without saving a partial `.zip` if any page fails after retries.

## CLI usage

Prebuilt release packages for Linux, macOS, and Windows (`amd64` and `arm64`) are published on [GitHub Releases](https://github.com/TownWildling/deepwiki-offline-downloader/releases). No external runtime is required; `git` is only needed when you use `--code` or `--full-code`.

Examples below use `./deepwiki-site`; on Windows, run `.\deepwiki-site.exe`.

### Build a library

Without positional arguments, `build` reads all `.zip` archives in `./archives` and writes each wiki to `./dist/<owner>/<repo>/` with a searchable root catalog at `./dist/index.html` and `./dist/llms.txt`.

```sh
# Build all archives in ./archives into ./dist
./deepwiki-site build

# Build and launch the local preview server
./deepwiki-site build --serve

# Build a specific archive into ./dist
./deepwiki-site build ~/Downloads/sindresorhus-awesome-deepwiki.zip

# Include cited source files at the archived commit (requires git)
./deepwiki-site build --code

# Include the full repository at the archived commit (overrides --code)
./deepwiki-site build --full-code

# Build one archive at the output root for single-repo hosting
./deepwiki-site build ./archives/sindresorhus-awesome-deepwiki.zip --single --base-path /awesome -o ./dist
```

| Flag | Default | Description |
| --- | --- | --- |
| `-o`, `--output <dir>` | `./dist` | Output directory |
| `--single` | `false` | Build one archive at the output root instead of `<out>/<owner>/<repo>/` |
| `--code` | `false` | Cache cited source files via `git` sparse checkout |
| `--full-code` | `false` | Cache every file at the archived commit (shallow full mode) |
| `--refresh` | `false` | Re-fetch the local git cache even if it already exists |
| `--base-path <path>` | `""` | URL prefix for subpath hosting |
| `--cache-dir <dir>` | OS user cache | Override the local git cache directory |
| `--serve` | `false` | Start the local HTTP server after building |
| `--host <addr>` | `127.0.0.1` | Bind host when `--serve` is set |
| `--port <num>` | `8000` | Bind port when `--serve` is set |
| `--no-open` | `false` | Do not open the browser when `--serve` is set |
| `-v`, `--verbose` | `false` | Show git progress, build timings, and missing cited files |
| `-h`, `--help` | — | Show command help |

`--full-code` uses shallow full mode. The builder fetches only the archived commit with `git fetch --depth=1`. The cache contains every file at that commit. The builder does not download older commits. If that fetch fails, the builder clones the repository. Then the builder runs `git checkout` for the same commit.

`build` stops at the first archive that fails. Archives that already completed stay in the output directory. In library mode, `deepwiki-site` does not update the root catalog after that stop. Fix the failed archive. Then run the command again.

### Serve an existing build

Preview a built library without rebuilding archives:

```sh
# Serve ./dist on 127.0.0.1:8000
./deepwiki-site serve

# Serve a custom directory on port 8080
./deepwiki-site serve ./dist --port 8080
```

| Flag | Default | Description |
| --- | --- | --- |
| `--host <addr>` | `127.0.0.1` | Bind host address |
| `--port <num>` | `8000` | Bind port (falls back to the next free port if busy) |
| `--no-open` | `false` | Do not open the default browser |
| `-h`, `--help` | — | Show command help |

If the selected port is busy, `serve` and `build --serve` print the new port on stderr and continue. After the URL, the server prints `Press Ctrl-C to stop.`

### Clear the code cache

Remove cached repository clones created by `--code` or `--full-code`:

```sh
./deepwiki-site clear-cache
./deepwiki-site clear-cache --cache-dir ./my-cache
```

## Output structure

In library mode, `./dist` contains a root catalog and one folder per repository:

```text
dist/
├── index.html                  # Filterable library catalog
├── llms.txt                    # Index of all wikis for LLMs
├── assets/                     # Shared styles and self-hosted fonts
└── <owner>/<repo>/
    ├── index.html              # Wiki home page
    ├── wiki/<slug>/index.html  # Rendered articles
    ├── code/index.html         # Code browser (when --code or --full-code is set)
    ├── search-index.json       # Client-side search index
    ├── assets/                 # Self-hosted Geist fonts, Mermaid JS, CSS, images
    ├── llms.txt                # Per-wiki LLM table of contents
    ├── llms-full.txt           # Complete wiki in one Markdown file
    ├── md/<slug>.md            # Individual Markdown articles
    └── snippets/               # Extracted cited code snippets
```

## Build and test from source

Requires the Go version listed in [`go.mod`](https://github.com/TownWildling/deepwiki-offline-downloader/blob/main/go.mod). Node.js is only needed to run the userscript tests.

```sh
# Build for your current platform
go build -o deepwiki-site ./cmd/deepwiki-site

# Package all platform release .zip files and SHA256SUMS into ./bin/
bash scripts/build-all.sh

# Run tests
go vet ./...
go test -count=1 -race ./...
node --test extractor/extractor.test.mjs
```

The Extractor at [`extractor/deepwiki-extractor.user.js`](https://github.com/TownWildling/deepwiki-offline-downloader/blob/main/extractor/deepwiki-extractor.user.js) has no dependencies and requires no build step.

## Further documentation

- [Archive schema](https://github.com/TownWildling/deepwiki-offline-downloader/blob/main/docs/archive-schema.md) — v1 `.zip` archive contract shared by the Extractor and `deepwiki-site`.
- [Architecture](https://github.com/TownWildling/deepwiki-offline-downloader/blob/main/docs/architecture.md) — builder pipeline, embedded assets, and server design.

## License

Licensed under the [MIT License](LICENSE). Embedded third-party assets (Geist fonts and Mermaid JS) retain their original licenses.
