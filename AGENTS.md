# AGENTS.md

This repository holds two tools that share one archive format:

- `extractor/`: browser userscript (`deepwiki-extractor.user.js`) and Node tests (`extractor.test.mjs`).
- `cmd/deepwiki-site/` and `internal/`: Go builder, multi-wiki library catalog, and local HTTP server (`deepwiki-site`).
- `archives/`: drop-in folder for local `.zip` archives (ignored by Git except `.gitkeep`).
- `scripts/`: cross-platform release build script (`build-all.sh`).
- `docs/`: archive contract (`archive-schema.md`) and design notes (`architecture.md`).

## Build and test

Run all tests after code changes:

```sh
go vet ./...
go test -count=1 -race ./...
node --test extractor/extractor.test.mjs
```

Build the CLI binary:

```sh
go build -o deepwiki-site ./cmd/deepwiki-site
bash scripts/build-all.sh
```

## Git and release rules

- Keep the local Git identity set to `TownWildling`.
- Do not commit personal paths, usernames, emails, tokens, or private repository names.
- Use `sindresorhus/awesome` for documentation examples and test fixtures.
- Tag releases with component prefixes: `builder/vX.Y.Z` and `extractor/vX.Y.Z`.
- Keep `version` in `cmd/deepwiki-site/main.go` and `@version` in `extractor/deepwiki-extractor.user.js` aligned with release tags.
- Keep the Git repository in SHA-256 format when you rewrite history.

## Writing and code rules

- Write `README.md` and `AGENTS.md` in Simplified Technical English (STE).
- Keep the Go binary self-contained. Embed runtime web assets in `internal/site/assets/`.
- Do not add external network requests to generated sites.
- Keep `extractor/deepwiki-extractor.user.js` dependency-free with no build step.

## Open work

- Test `extractor/deepwiki-extractor.user.js` inside Tampermonkey or Violentmonkey.
- Run a live test on a DeepWiki repository that contains images or unresolved pages.
- Run live tests for `--full-code`, `--refresh`, and `--base-path`.
