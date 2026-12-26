#!/bin/bash
# Render synthetic video in a temporary AppKit window. No LAN or desktop capture.
set -euo pipefail
cd "$(dirname "$0")/.."
mkdir -p .cache
tmp="$(mktemp -d "$PWD/.cache/presentation.XXXXXXXX")"
trap 'rm -rf -- "$tmp"' EXIT
base="$tmp/Presentation.app/Contents"
mkdir -p "$base/MacOS" "$base/Helpers" "$tmp/home"
cat > "$base/Info.plist" <<'XML'
<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
<key>CFBundleExecutable</key><string>Presentation</string>
<key>CFBundleIdentifier</key><string>com.locallink.synthetic.presentation</string>
<key>CFBundlePackageType</key><string>APPL</string>
<key>LSUIElement</key><true/>
</dict></plist>
XML
swiftc -module-cache-path "${LOCALLINK_SWIFT_CACHE:-$PWD/.cache/presentation-modules}" -D LOCALLINK_VIDEO_PROBE \
  -target arm64-apple-macosx14.0 -parse-as-library -O \
  platform/mac/{LiveSession,LocalDiagnostics,LatencyTrace,VideoWindow,VideoOptions}.swift platform/mac/media/{HEVC,HardwareDecoder}.swift \
  scripts/fixtures/VideoPresentationProbe.swift -o "$base/MacOS/Presentation"
cp "$base/MacOS/Presentation" "$base/Helpers/locallink"
ffmpeg -nostdin -hide_banner -loglevel error -f lavfi -i testsrc2=size=320x180:rate=30:duration=0.5 \
    -pix_fmt yuv420p -c:v libx264 -preset ultrafast -tune zerolatency -crf 38 -x264-params aud=1:bframes=0:keyint=30 \
    -f h264 "$base/Helpers/fixture.tiny"
ffmpeg -nostdin -hide_banner -loglevel error -f lavfi -i testsrc2=size=1280x720:rate=30:duration=1 \
    -pix_fmt yuv420p -c:v libx264 -preset ultrafast -tune zerolatency -x264-params aud=1:bframes=0:keyint=30 \
    -f h264 "$base/Helpers/fixture.h264"
ffmpeg -nostdin -hide_banner -loglevel error -f lavfi -i testsrc2=size=1920x1080:rate=30:duration=1 \
    -pix_fmt yuv420p10le -c:v libx265 -preset ultrafast -x265-params log-level=error:pools=4:aud=1:bframes=0:keyint=30 \
    -f hevc "$base/Helpers/fixture.hevc"
HOME="$tmp/home" CFFIXED_USER_HOME="$tmp/home" "$base/MacOS/Presentation" "$@"
