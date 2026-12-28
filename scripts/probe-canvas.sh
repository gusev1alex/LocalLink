#!/bin/bash
# Compare Swift CGImage pixels and hit areas against the pre-blit Win32 DIB.
set -euo pipefail
cd "$(dirname "$0")/.."
mkdir -p .cache
dir="$(mktemp -d "$PWD/.cache/canvas.XXXXXXXX")"
go run ./cmd/artwork audit "$dir"
MACOSX_DEPLOYMENT_TARGET=14.0 CGO_ENABLED=1 GOOS=darwin GOARCH=arm64 go build -trimpath -buildmode=c-archive -o "$dir/surface.a" ./cmd/surface
swiftc -module-cache-path "${LOCALLINK_SWIFT_CACHE:-$PWD/.cache/modules}" -parse-as-library -O -target arm64-apple-macosx14.0 \
    platform/mac/CanvasFrame.swift scripts/fixtures/CanvasProbe.swift "$dir/surface.a" -o "$dir/probe"
"$dir/probe" "$dir"
echo "Headless fixture output: $dir"
