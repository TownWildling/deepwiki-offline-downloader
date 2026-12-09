#!/usr/bin/env bash
set -euo pipefail

if ! command -v zip >/dev/null 2>&1; then
  echo "error: zip is required to package release archives" >&2
  exit 1
fi

OUT_DIR="${1:-bin}"
mkdir -p "$OUT_DIR"
OUT_DIR_ABS="$(cd "$OUT_DIR" && pwd)"

STAGE_ROOT="$(mktemp -d)"
trap 'rm -rf "$STAGE_ROOT"' EXIT

TARGETS=(
  "linux/amd64"
  "linux/arm64"
  "darwin/amd64"
  "darwin/arm64"
  "windows/amd64"
  "windows/arm64"
)

for target in "${TARGETS[@]}"; do
  os="${target%/*}"
  arch="${target#*/}"
  bin_name="deepwiki-site"
  if [[ "$os" == "windows" ]]; then
    bin_name="deepwiki-site.exe"
  fi

  stage_parent="${STAGE_ROOT}/${os}-${arch}"
  stage_dir="${stage_parent}/deepwiki-site"
  mkdir -p "${stage_dir}/archives" "${stage_dir}/dist"

  zip_name="deepwiki-site-${os}-${arch}.zip"
  zip_out="${OUT_DIR_ABS}/${zip_name}"
  rm -f "$zip_out"

  echo "Building ${zip_name}..."
  CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build -trimpath -ldflags="-s -w" -o "${stage_dir}/${bin_name}" ./cmd/deepwiki-site

  if [[ "$os" != "windows" ]]; then
    chmod 0755 "${stage_dir}/${bin_name}"
  fi

  cp README.md LICENSE "${stage_dir}/"

  (cd "$stage_parent" && zip -qr "$zip_out" deepwiki-site)
done

if command -v sha256sum >/dev/null 2>&1; then
  (cd "$OUT_DIR_ABS" && sha256sum deepwiki-site-*.zip > SHA256SUMS)
elif command -v shasum >/dev/null 2>&1; then
  (cd "$OUT_DIR_ABS" && shasum -a 256 deepwiki-site-*.zip > SHA256SUMS)
fi

echo "Done. Packages written to ${OUT_DIR}/"
