#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")/.."
tmp="$(mktemp -d)"
trap 'rm -rf -- "$tmp"' EXIT
swiftc -module-cache-path "${LOCALLINK_SWIFT_CACHE:-$tmp/modules}" -parse-as-library -O -target arm64-apple-macosx14.0 platform/mac/media/{HardwareDecoder,HEVC,SDRFrameRenderer,DecoderProbe}.swift -o "$tmp/probe"
ffmpeg -hide_banner -loglevel error -f lavfi -i 'testsrc2=size=2560x1440:rate=165:duration=2' \
   -pix_fmt yuv420p10le -color_primaries bt709 -colorspace bt709 -color_trc bt709 -color_range tv \
   -c:v libx265 -preset ultrafast -x265-params 'log-level=error:bframes=0:pools=4:aud=1:colorprim=bt709:transfer=bt709:colormatrix=bt709:range=limited' \
   -f hevc "$tmp/synthetic-sdr10.hevc"
ffprobe -v error -select_streams v:0 -show_entries stream=codec_name,profile,pix_fmt,color_space,color_transfer,color_primaries,r_frame_rate -of default=nw=1 "$tmp/synthetic-sdr10.hevc"
"$tmp/probe" "$tmp/synthetic-sdr10.hevc"
