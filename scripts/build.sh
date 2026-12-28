#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")/.."
output="${LOCALLINK_BUILD_DIR:-dist}"
app="$output/LocalLink.app"
mkdir -p "$app/Contents/"{MacOS,Helpers}
mkdir -p .cache
go tool rsrc -arch amd64 -ico cmd/locallink/LocalLink.ico -o cmd/locallink/brand_windows_amd64.syso
MACOSX_DEPLOYMENT_TARGET=14.0 CGO_ENABLED=1 GOOS=darwin GOARCH=arm64 go build -trimpath -buildmode=c-archive -o .cache/surface.a ./cmd/surface
export CGO_ENABLED=0
env GOOS=windows GOARCH=amd64 go build -trimpath -ldflags '-s -w -H windowsgui' -o "$output/LocalLink-Windows-x64.exe" ./cmd/locallink
env GOOS=darwin GOARCH=arm64 go build -trimpath -ldflags '-s -w' -o "$app/Contents/Helpers/locallink" ./cmd/locallink
mkdir -p "$app/Contents/Resources"
cp platform/mac/LocalLink.icns platform/mac/LocalLinkTemplate.png "$app/Contents/Resources/"
mkdir -p "$app/Contents/Resources/Fonts"
cp internal/canvas/fonts/*.ttf "$app/Contents/Resources/Fonts/"
cp internal/canvas/fonts/*.txt "$app/Contents/Resources/"
cp scripts/merge-diagnostics.py "$app/Contents/Resources/"
cp platform/mac/Info.plist "$app/Contents/Info.plist"
swift_flags=()
if [[ -n "${LOCALLINK_SWIFT_CACHE:-}" ]]; then
    swift_flags+=(-module-cache-path "$LOCALLINK_SWIFT_CACHE")
fi
swiftc ${swift_flags[@]+"${swift_flags[@]}"} -parse-as-library -O -target arm64-apple-macosx14.0 platform/mac/*.swift platform/mac/media/{HEVC,HardwareDecoder}.swift .cache/surface.a -o "$app/Contents/MacOS/LocalLink"
strip -S "$app/Contents/MacOS/LocalLink"
identity="${LOCALLINK_SIGN_IDENTITY:--}"
codesign --force --sign "$identity" --identifier com.locallink.desktop.helper "$app/Contents/Helpers/locallink"
codesign --force --sign "$identity" "$app"
codesign --verify --deep --strict "$app"
