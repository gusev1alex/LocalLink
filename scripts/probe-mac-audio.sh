#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")/.."
tmp="$(mktemp -d)"
trap 'rm -rf -- "$tmp"' EXIT
swiftc -D LL_QUEUE_TEST -module-cache-path "${LOCALLINK_SWIFT_CACHE:-$tmp/modules}" -parse-as-library -O -target arm64-apple-macosx14.0 \
  platform/mac/LiveSession.swift platform/mac/LocalDiagnostics.swift platform/mac/LatencyTrace.swift platform/mac/AudioMonitor.swift platform/mac/media/AudioQueueProbe.swift -o "$tmp/queue"
swiftc -D LL_QUEUE_TEST -module-cache-path "${LOCALLINK_SWIFT_CACHE:-$tmp/modules}" -parse-as-library -O -target arm64-apple-macosx14.0 \
  platform/mac/LiveSession.swift platform/mac/LocalDiagnostics.swift platform/mac/LatencyTrace.swift platform/mac/AudioMonitor.swift platform/mac/media/AudioRetryProbe.swift -o "$tmp/retry"
"$tmp/queue"
"$tmp/retry" "$tmp/attempt"
