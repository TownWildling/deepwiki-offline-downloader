#!/usr/bin/env bash
set -euo pipefail

OUT_DIR="${1:-bin}"
mkdir -p "$OUT_DIR"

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
  ext=""
  if [[ "$os" == "windows" ]]; then
    ext=".exe"
  fi
  out="${OUT_DIR}/deepwiki-site-${os}-${arch}${ext}"
  echo "Building ${out}..."
  CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build -trimpath -ldflags="-s -w" -o "$out" ./cmd/deepwiki-site
done

if command -v sha256sum >/dev/null 2>&1; then
  (cd "$OUT_DIR" && sha256sum deepwiki-site-* > SHA256SUMS)
elif command -v shasum >/dev/null 2>&1; then
  (cd "$OUT_DIR" && shasum -a 256 deepwiki-site-* > SHA256SUMS)
fi

echo "Done. Artifacts written to ${OUT_DIR}/"
