#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")/.."
ROOT="$PWD"
deps="$ROOT/.vendor"
mkdir -p "$deps"
source_url="https://ffmpeg.org/releases/ffmpeg-8.0.1.tar.xz"
headers_url="https://codeload.github.com/FFmpeg/nv-codec-headers/tar.gz/refs/tags/n13.0.19.0"
if [ ! -s "$deps/ffmpeg-8.0.1.tar.xz" ]; then
 curl -fLSs --retry 2 "$source_url" -o "$deps/ffmpeg-8.0.1.tar.xz"
fi
if [ ! -s "$deps/nv-codec-headers-13.0.19.0.tar.gz" ]; then
 curl -fLSs --retry 2 "$headers_url" -o "$deps/nv-codec-headers-13.0.19.0.tar.gz"
fi
(cd "$deps"; shasum -a 256 -c <<'CHECKSUMS'
05ee0b03119b45c0bdb4df654b96802e909e0a752f72e4fe3794f487229e5a41  ffmpeg-8.0.1.tar.xz
86d15d1a7c0ac73a0eafdfc57bebfeba7da8264595bf531cf4d8db1c22940116  nv-codec-headers-13.0.19.0.tar.gz
CHECKSUMS
)
if [ ! -f "$deps/ffmpeg-8.0.1/configure" ]; then tar -C "$deps" -xf "$deps/ffmpeg-8.0.1.tar.xz"; fi
if [ ! -f "$deps/nv-codec-headers-n13.0.19.0/Makefile" ]; then tar -C "$deps" -xf "$deps/nv-codec-headers-13.0.19.0.tar.gz"; fi
make -C "$deps/nv-codec-headers-n13.0.19.0" PREFIX="$deps/install" install
cd "$deps/ffmpeg-8.0.1"
if ! grep -q 'LOCALLINK_STAGE_TRACE' fftools/ffmpeg_mux.c; then
    patch -p1 < "$ROOT/scripts/ffmpeg-locallink-timings.patch"
fi
if ! grep -q 'LOCALLINK_AU_TAIL' libavformat/rawenc.c; then
    echo "Build 0.11.12 from a clean FFmpeg archive for the AU tail patch" >&2
    exit 1
fi
if ! grep -q 'dda->pace_timer' libavfilter/vsrc_ddagrab.c; then
    echo "FFmpeg has an older LocalLink patch. Re-extract the original 8.0.1 archive in a clean build directory." >&2
    exit 1
fi
for component in fftools/ffmpeg_mux.c libavfilter/vsrc_ddagrab.c libavcodec/nvenc.c; do
    grep -Eq 'LOCALLINK_(VIDEO_TIMINGS|STAGE_TRACE)' "$component" || { echo "Incomplete LocalLink timing patch" >&2; exit 1; }
done
export PKG_CONFIG_PATH="$deps/install/lib/pkgconfig"
shim="$deps/bin"
mkdir -p "$shim"
cat > "$shim/cc" <<'EOT'
#!/bin/sh
exec zig cc -target x86_64-windows-gnu "$@"
EOT
cat > "$shim/ar" <<'EOT'
#!/bin/sh
exec zig ar "$@"
EOT
cat > "$shim/ranlib" <<'EOT'
#!/bin/sh
exec zig ranlib "$@"
EOT
cat > "$shim/ld" <<'EOT'
#!/bin/sh
exec zig cc -target x86_64-windows-gnu -s "$@"
EOT
chmod +x "$shim/"*
# Keep the release configuration independent of the builder's home directory.
shim=../bin
./configure --enable-cross-compile --target-os=mingw32 --arch=x86_64 \
  --cc="$shim/cc" --ld="$shim/ld" --ar="$shim/ar" --ranlib="$shim/ranlib" --nm=nm --disable-stripping \
  --disable-x86asm --enable-debug=1 --disable-doc --disable-ffprobe --disable-ffplay --disable-autodetect \
  --disable-everything --enable-ffmpeg --enable-avdevice --enable-avfilter --enable-swscale --disable-network \
  --enable-d3d11va --enable-mediafoundation --enable-nvenc --enable-ffnvcodec \
  --enable-indev=lavfi --enable-filter=ddagrab,scale_d3d11,format,hwdownload,scale,fps \
  --enable-decoder=wrapped_avframe --enable-encoder=h264_nvenc,hevc_nvenc,h264_mf \
  --enable-protocol=file,pipe --enable-muxer=h264,hevc --enable-bsf=h264_metadata,hevc_metadata \
  --enable-parser=h264,hevc --extra-cflags="-I../install/include"
make -j5 ffmpeg.exe
mkdir -p "$ROOT/dist/helpers"
cp ffmpeg.exe "$ROOT/dist/helpers/ffmpeg.exe"
file "$ROOT/dist/helpers/ffmpeg.exe"
