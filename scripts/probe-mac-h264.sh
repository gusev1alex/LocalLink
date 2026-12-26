#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")/.."
tmp="$(mktemp -d)"
trap 'rm -rf -- "$tmp"' EXIT
swiftc -module-cache-path "${LOCALLINK_SWIFT_CACHE:-$tmp/modules}" -parse-as-library -O -target arm64-apple-macosx14.0 -D LOCALLINK_VIDEO_PROBE platform/mac/LiveSession.swift platform/mac/LocalDiagnostics.swift platform/mac/LatencyTrace.swift platform/mac/VideoWindow.swift platform/mac/VideoOptions.swift platform/mac/media/HEVC.swift \
 platform/mac/media/HardwareDecoder.swift platform/mac/media/H264PreviewProbe.swift -o "$tmp/probe"
ffmpeg -hide_banner -loglevel error -f lavfi -i 'testsrc2=size=1920x1080:rate=60:duration=2' \
   -pix_fmt yuv420p -c:v libx264 -preset ultrafast -tune zerolatency -x264-params 'aud=1:bframes=0' \
   -g 60 -f h264 "$tmp/fixture.h264"
"$tmp/probe" "$tmp/fixture.h264" h264 "$@"
ffmpeg -hide_banner -loglevel error -f lavfi -i 'testsrc2=size=2560x1440:rate=165:duration=2' \
  -pix_fmt yuv420p10le -c:v libx265 -preset ultrafast \
  -x265-params 'log-level=error:bframes=0:pools=4:aud=1:colorprim=bt709:transfer=bt709:colormatrix=bt709:range=limited' \
  -f hevc "$tmp/fixture.hevc"
"$tmp/probe" "$tmp/fixture.hevc" hevc "$@"

ffmpeg -hide_banner -loglevel error -f lavfi -i 'testsrc2=size=2560x1440:rate=165:duration=2' \
  -pix_fmt yuv420p -c:v libx264 -preset ultrafast -tune zerolatency -b:v 75M \
  -x264-params 'aud=1:bframes=0' -g 165 -f h264 "$tmp/qhd.h264"
"$tmp/probe" "$tmp/qhd.h264" h264 --qhd165 "$@"

if [[ "${1:-}" == "--with-files" ]]; then
    go test -c -o "$tmp/transfer.test" ./internal/transfer
    LOCALLINK_LARGE_FILE=1 python3 scripts/fixtures/DecodeDuringTransfer.py "$tmp"
fi
