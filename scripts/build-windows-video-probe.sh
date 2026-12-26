#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")/.."
mkdir -p dist
zig c++ -std=c++17 -O2 -target x86_64-windows-gnu \
  platform/windows/media/{DesktopCapture,CaptureProbe}.cpp -ld3d11 -ldxgi -o dist/LocalLink-CaptureProbe.exe
file dist/LocalLink-CaptureProbe.exe
