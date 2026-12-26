#!/bin/bash
# macOS / Bash 3.2. Build privately, then publish only verified ZIPs to a
# directory on the same volume. No installer or Windows helper is executed.
set -euo pipefail
export LC_ALL=C COPYFILE_DISABLE=1
unset ZIP ZIPOPT UNZIP UNZIPOPT

fail() { printf 'LocalLink packaging: %s\n' "$*" >&2; exit 1; }
[[ $# == 1 && -n "$1" ]] || fail "usage: bash scripts/package.sh OUTPUT_DIRECTORY"
case "$1" in
    /*) out="$1" ;;
    *)  out="$PWD/$1" ;;
esac
cd "$(dirname "$0")/.."
root="$PWD"
version=0.11.13
update="LocalLink-$version-x64.exe"
[[ ! -e "$out/$update" && ! -L "$out/$update" ]] || fail "refusing to overwrite $out/$update"
win="LocalLink-$version-Windows-x64"
mac="LocalLink-$version-macOS-arm64"
ffmpeg="${LOCALLINK_FFMPEG:-$root/dist/helpers/ffmpeg.exe}"
audio="$root/dist/helpers/locallink-audio.exe"
ffsrc="$root/.vendor/ffmpeg-8.0.1.tar.xz"
nvsrc="$root/.vendor/nv-codec-headers-13.0.19.0.tar.gz"
notes=(docs/START-HERE.md "docs/RELEASE-$version.md")
for name in "$win" "$mac"; do
    [[ ! -e "$out/$name.zip" && ! -L "$out/$name.zip" ]] || fail "refusing to overwrite $out/$name.zip"
done
for input in "$ffmpeg" "$audio" "$ffsrc" "$nvsrc" "${notes[@]}" docs/THIRD-PARTY-NOTICES.md \
             scripts/BootStatus.ps1 scripts/VerifyDisplay.ps1 scripts/Display165.ps1 scripts/build-windows-ffmpeg.sh scripts/ffmpeg-locallink-timings.patch; do
    [[ -f "$input" && -s "$input" ]] || fail "missing or empty $input"
done
grep -Fq "const Version = \"$version\"" internal/transfer/host.go || fail "Go release version mismatch"
for marker in 'LOCALLINK_AU_TAIL' 'LL capture ' 'LL stages ' 'LL DXGI ' 'LL NVENC '; do
    grep -aFq "$marker" "$ffmpeg" || fail "missing $marker marker in FFmpeg. Use the patched build."
done

mkdir -p "$root/.cache"
stage="$(mktemp -d "$root/.cache/package.XXXXXXXX")"
complete=0
cleanup() {
    # If publishing the second link fails, remove only links to this build.
    if [[ "$complete" == 0 ]]; then
        if [[ -f "$stage/$update" && ! -L "$out/$update" && "$out/$update" -ef "$stage/$update" ]]; then
            unlink "$out/$update"
        fi
        for name in "$win" "$mac"; do
            if [[ -f "$stage/$name.zip" && ! -L "$out/$name.zip" && "$out/$name.zip" -ef "$stage/$name.zip" ]]; then
                unlink "$out/$name.zip"
            fi
        done
    fi
    rm -rf -- "$stage"
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM
mkdir -p "$stage/build" "$stage/$win/helpers" "$stage/$win/third-party-sources" "$stage/$mac" "$stage/check"
export GOCACHE="${GOCACHE:-$stage/go-cache}"
export LOCALLINK_SWIFT_CACHE="${LOCALLINK_SWIFT_CACHE:-$stage/swift-cache}"
LOCALLINK_BUILD_DIR="$stage/build" bash scripts/build.sh
mv "$stage/build/LocalLink.app" "$stage/$mac/"
mv "$stage/build/LocalLink-Windows-x64.exe" "$stage/$win/"
env CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags '-s -w' \
    -o "$stage/$win/helpers/LocalLinkBoot.exe" ./cmd/bootstatus
cp "$ffmpeg" "$stage/$win/helpers/ffmpeg.exe"
cp "$audio" "$stage/$win/helpers/locallink-audio.exe"
cmp "$ffmpeg" "$stage/$win/helpers/ffmpeg.exe"
cmp "$audio" "$stage/$win/helpers/locallink-audio.exe"
for name in "$win" "$mac"; do
    cp internal/canvas/fonts/*.txt "$stage/$name/"
    cp "${notes[@]}" "$stage/$name/"
done
cp scripts/VerifyDisplay.ps1 scripts/Display165.ps1 scripts/MeasurePointer.ps1 docs/THIRD-PARTY-NOTICES.md "$stage/$win/"
cp scripts/measure-pointer-lan.py scripts/merge-diagnostics.py "$stage/$mac/"
sources="$stage/$win/third-party-sources"
cp "$ffsrc" "$nvsrc" scripts/build-windows-ffmpeg.sh scripts/ffmpeg-locallink-timings.patch "$sources/"
tar -xOf "$ffsrc" ffmpeg-8.0.1/COPYING.LGPLv2.1 > "$sources/COPYING.LGPLv2.1"
[[ -s "$sources/COPYING.LGPLv2.1" ]] || fail "missing LGPL license"
tar -tf "$nvsrc" >/dev/null

sha256_of() { shasum -a 256 < "$1" | awk '{print $1}'; }
bootHash="$(sha256_of "$stage/$win/helpers/LocalLinkBoot.exe")"
[[ ${#bootHash} == 64 ]] || fail "invalid boot helper hash"
[[ "$(grep -cF '__BOOT_SHA256__' scripts/BootStatus.ps1)" == 2 ]] || fail "unexpected BootStatus template"
sed "s/__BOOT_SHA256__/$bootHash/g" scripts/BootStatus.ps1 > "$stage/$win/BootStatus.ps1"
executables=(LocalLink-Windows-x64.exe helpers/LocalLinkBoot.exe helpers/locallink-audio.exe helpers/ffmpeg.exe)
macExecutables=(LocalLink.app/Contents/MacOS/LocalLink LocalLink.app/Contents/Helpers/locallink)
( cd "$stage/$win"; shasum -a 256 "${executables[@]}" BootStatus.ps1 VerifyDisplay.ps1 Display165.ps1 MeasurePointer.ps1 > SHA256SUMS )
( cd "$stage/$mac"; shasum -a 256 "${macExecutables[@]}" measure-pointer-lan.py merge-diagnostics.py > SHA256SUMS )

for name in "$win" "$mac"; do
    ( cd "$stage"; zip -q -X -r "$name.zip" "$name" )
    unzip -tq "$stage/$name.zip"
    unzip -q "$stage/$name.zip" -d "$stage/check"
    diff -qr "$stage/$name" "$stage/check/$name"
    ( cd "$stage/check/$name"; shasum -a 256 -c SHA256SUMS )
done
checkedWin="$stage/check/$win"
checkedMac="$stage/check/$mac"
[[ "$(find "$checkedWin" -type f -iname '*.exe' | wc -l | tr -d '[:space:]')" == "${#executables[@]}" ]] || fail "unexpected Windows executable count"
for binary in "${executables[@]}"; do
    description="$(file -b "$checkedWin/$binary")"
    [[ "$description" == *PE32+* && "$description" == *x86-64* ]] || fail "$binary is not Windows x64"
    [[ "$(sha256_of "$stage/$win/$binary")" == "$(sha256_of "$checkedWin/$binary")" ]] || fail "hash mismatch: $binary"
done
[[ "$(grep -cF "$bootHash" "$checkedWin/BootStatus.ps1")" == 2 ]] || fail "BootStatus hash mismatch"
if grep -Fq '__BOOT_SHA256__' "$checkedWin/BootStatus.ps1"; then fail "unexpanded boot hash"; fi
for binary in "${macExecutables[@]}"; do
    [[ -x "$checkedMac/$binary" ]] || fail "lost execute permission: $binary"
    [[ "$(lipo -archs "$checkedMac/$binary")" == arm64 ]] || fail "$binary is not macOS arm64"
    codesign --verify --strict --verbose=2 "$checkedMac/$binary"
done
app="$checkedMac/LocalLink.app"
[[ "$(plutil -extract CFBundleShortVersionString raw -o - "$app/Contents/Info.plist")" == "$version" ]] || fail "bundle release version mismatch"
codesign --verify --deep --strict --verbose=2 "$app"

# Build the installer from the verified host and helpers
# in the tested portable package. The driver ZIP is always supplied separately.
src="$stage/updater"
mkdir -p "$src/cmd"
cp go.mod go.sum "$src/"
cp -R cmd/locallink "$src/cmd/"
cp -R internal "$src/"
payload="$src/cmd/locallink/payload"
mkdir -p "$payload/helpers"
for name in LocalLink-Windows-x64.exe helpers/ffmpeg.exe helpers/locallink-audio.exe helpers/LocalLinkBoot.exe; do
    cp "$checkedWin/$name" "$payload/$name"
    cmp "$payload/$name" "$checkedWin/$name"
done
cat > "$src/cmd/locallink/zz_payload_windows.go" <<'GO'
package main

import ("embed"; "io/fs")

//go:embed payload
var embeddedUpdate embed.FS

func init() {
    var err error
    updateFiles,err = fs.Sub(embeddedUpdate,"payload")
    if err!=nil {panic(err)}
}
GO
( cd "$src"
  export GOOS=windows GOARCH=amd64 CGO_ENABLED=0
  go vet ./cmd/locallink
  go build -trimpath -ldflags '-s -w -H windowsgui' -o "$stage/$update" ./cmd/locallink
)
updaterType="$(file -b "$stage/$update")"
[[ "$updaterType" == *PE32+* && "$updaterType" == *x86-64* ]] || fail "invalid updater"
python3 - "$stage/$update" "$payload" <<'PYTHON'
import sys
from pathlib import Path
exe=Path(sys.argv[1]).read_bytes()
for item in ("LocalLink-Windows-x64.exe","helpers/locallink-audio.exe","helpers/ffmpeg.exe","helpers/LocalLinkBoot.exe"):
    if (Path(sys.argv[2])/item).read_bytes() not in exe:
        raise SystemExit("Incorrect embedded payload "+item)
PYTHON

# Hard links provide no-replace semantics even if a concurrent build wins.
mkdir -p "$out"
for name in "$win" "$mac"; do
    ln "$stage/$name.zip" "$out/"
    [[ "$out/$name.zip" -ef "$stage/$name.zip" ]] || fail "unexpected publication target"
done
ln "$stage/$update" "$out/"
[[ "$out/$update" -ef "$stage/$update" ]] || fail "unexpected updater target"
complete=1
shasum -a 256 "$out/$update" "$out/$win.zip" "$out/$mac.zip"
