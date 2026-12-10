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

- Do not commit personal paths, usernames, emails, tokens, or private repository names.
- Use `sindresorhus/awesome` for documentation examples and test fixtures.
- A version bump is a release. Complete steps 1 to 5. Do not stop after the version commit.
  1. Set the version only for the component that you release.
  2. For the builder, set `version` in `cmd/deepwiki-site/main.go`.
  3. For the extractor, set `@version` in `extractor/deepwiki-extractor.user.js`.
  4. Commit that file change.
  5. Create a Git tag on that commit. Use the name `builder/vX.Y.Z` or `extractor/vX.Y.Z`. The tag name must match the new version string.
  6. Push the commit and the tag only if the user asks.
- A push of a `builder/v*` tag starts the Release Builder workflow.
- Keep the Git repository in SHA-1 format when you rewrite history.

## Writing and code rules

- Write `README.md` and `AGENTS.md` in Simplified Technical English (STE).
- Keep the Go binary self-contained. Embed runtime web assets in `internal/site/assets/`.
- Do not add external network requests to generated sites.
- Keep `extractor/deepwiki-extractor.user.js` dependency-free with no build step.

## Open work

- Test `extractor/deepwiki-extractor.user.js` inside Tampermonkey or Violentmonkey.
- Run a live test on a DeepWiki repository that contains images or unresolved pages.
- Run live tests for `--full-code`, `--refresh`, and `--base-path`.
