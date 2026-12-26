#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")/.."
mkdir -p dist/helpers
zig c++ -std=c++17 -O2 -s -target x86_64-windows-gnu \
  platform/windows/audio/Loopback.cpp -lole32 -luuid -o dist/helpers/locallink-audio.exe
file dist/helpers/locallink-audio.exe
