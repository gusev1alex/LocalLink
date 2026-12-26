# Third-party notices

LocalLink launches FFmpeg as a separate executable. This package includes a minimal cross-built FFmpeg 8.0.1 helper (no GPL or nonfree components were enabled), licensed under the GNU LGPL version 2.1 or later. Find its complete corresponding upstream source and the LocalLink build script under third-party-sources in this package. The build identifies enabled encoders as h264_nvenc and hevc_nvenc. Upstream: https://ffmpeg.org/releases/ffmpeg-8.0.1.tar.xz .
The NVENC loader is built with FFmpeg nv-codec-headers n13.0.19.0. Source (including per-file license notices): https://github.com/FFmpeg/nv-codec-headers/tree/n13.0.19.0 . NVIDIA's system driver is not included. Replace the standalone FFmpeg executable with a compatible build if needed.

LocalLink modifies the FFmpeg helper to report local DXGI/NVENC adapter identifiers and per-stage timing samples to its parent over stderr. The corresponding change is provided as `ffmpeg-locallink-timings.patch`. Place it alongside `build-windows-ffmpeg.sh` in the scripts folder before rebuilding from the supplied upstream archives. No driver is bundled.
