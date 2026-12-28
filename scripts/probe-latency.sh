#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")/.."
tmp="$(mktemp -d)"
trap 'rm -f "$tmp/tune" "$tmp/avc.h264" "$tmp/hevc.hevc"; rmdir "$tmp"' EXIT
export LOCALLINK_SWIFT_CACHE="$PWD/.cache/modules"
ffmpeg -hide_banner -loglevel error -f lavfi -i 'testsrc2=size=2560x1440:rate=165' -frames:v 24 -pix_fmt yuv420p -c:v libx264 -preset ultrafast -tune zerolatency -b:v 75M -x264-params 'aud=1:bframes=0' -f h264 "$tmp/avc.h264"
ffmpeg -hide_banner -loglevel error -f lavfi -i 'testsrc2=size=2560x1440:rate=165' -frames:v 24 -pix_fmt yuv420p10le -c:v libx265 -preset ultrafast -b:v 75M -x265-params 'log-level=error:bframes=0:pools=3:aud=1' -f hevc "$tmp/hevc.hevc"
probe=LatencyProbe
if [[ "${1:-}" == "--parse-only" ]]; then probe=ParserProbe; fi
swiftc -D LOCALLINK_VIDEO_PROBE -module-cache-path "$LOCALLINK_SWIFT_CACHE" -parse-as-library -O -target arm64-apple-macosx14.0 platform/mac/{LiveSession,LocalDiagnostics,LatencyTrace,VideoWindow,VideoOptions,AudioMonitor}.swift platform/mac/media/{HEVC,HardwareDecoder}.swift "scripts/fixtures/$probe.swift" -o "$tmp/tune"
"$tmp/tune" "$tmp/avc.h264" "$tmp/hevc.hevc"
