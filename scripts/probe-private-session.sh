#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")/.."
out="${1:-.cache/0.11.0/session-verification}"
mkdir -p "$out"
export GOCACHE="${GOCACHE:-$PWD/.cache/0.11.0/go}"
tmp="$(mktemp -d)"
trap 'rm -rf -- "$tmp"' EXIT

go test ./internal/transfer -count=1 -v \
  -run 'Test(PrivateSyntheticMedia|LiveMediaTerminalRevocationAndIdle|DesktopPacingUsesSelectedCertificate|DisconnectReleasesInputBeforeNextViewer|ResumeAfterShortWriteAndManifestProtection)$' \
  | tee "$out/in-memory-transport.log"
swiftc -module-cache-path "${LOCALLINK_SWIFT_CACHE:-$tmp/modules}" -parse-as-library -O -target arm64-apple-macosx14.0 \
  -D LOCALLINK_VIDEO_PROBE platform/mac/{LiveSession,LocalDiagnostics,LatencyTrace,VideoWindow,VideoOptions}.swift platform/mac/media/{HEVC,HardwareDecoder}.swift \
  scripts/fixtures/SessionProbe.swift -o "$tmp/session"
"$tmp/session" "${2:-}" 2>&1 | tee "$out/mac-renderer.log"
swiftc -module-cache-path "${LOCALLINK_SWIFT_CACHE:-$tmp/modules}" -D LOCALLINK_FIXTURES -parse-as-library -O \
  -target arm64-apple-macosx14.0 platform/mac/*.swift platform/mac/media/{HEVC,HardwareDecoder}.swift \
  scripts/fixtures/RenderNative.swift -o "$tmp/layout"
"$tmp/layout" "$out" | tee "$out/mac-layout.log"
