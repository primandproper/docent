#!/usr/bin/env bash
set -euo pipefail

# Retake the README's screenshots, in docs/screenshots: the production
# frontend bundle in WebKit, against the browser tests' fixture.
# Usage: screenshots.sh [playwright args...]

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "${ROOT}"

go run ./cmd/tools/fixture frontend/e2e/testdata frontend/e2e/public/fixture.json

cd frontend
pnpm exec vite build --mode mock --logLevel warn
pnpm exec playwright test --config playwright.screenshots.config.ts "$@"
