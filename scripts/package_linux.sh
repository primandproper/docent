#!/usr/bin/env bash
set -euo pipefail

# Build the Linux binary other repos' CI runs `docent check` with.
# Usage: package_linux.sh <version>
#
# Only the headless commands are supported on Linux. The purego tag is what
# lets Wails build without cgo, so this cross-compiles from a Mac.

VERSION="${1:?usage: package_linux.sh <version>}"

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
OUT="${ROOT}/bin/release"
STAMP="github.com/primandproper/primitives-go/v3/version"

cd "${ROOT}"

[ -d frontend/dist ] || (cd frontend && pnpm install --frozen-lockfile && pnpm run build)

mkdir -p "${OUT}"

GOOS=linux GOARCH=amd64 CGO_ENABLED=0 \
  go build -tags production,purego -trimpath -buildvcs=false \
  -ldflags "-w -s -X ${STAMP}.Version=${VERSION} -X ${STAMP}.CommitHash=$(git rev-parse HEAD) -X ${STAMP}.CommitTime=$(git log -1 --format=%cI)" \
  -o "${OUT}/docent-linux-amd64" .

echo "${OUT}/docent-linux-amd64"
