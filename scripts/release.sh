#!/bin/bash
# Publish only the fixed five assets of a reviewed build, as a draft.
set -euo pipefail
cd "$(dirname "$0")/.."
repo=gusev1alex/LocalLink
version=$(sed -n 's/^version=//p' scripts/package.sh)
[[ $version =~ ^[0-9]+\.[0-9]+\.[0-9]+(-rc\.[1-9][0-9]*)?$ ]]
tag=v$version
out="dist/releases/$tag"
case "${1:-}" in
 build)
   [[ ! -e "$out" ]]
   go test ./internal/update ./internal/transfer -run 'TestReleaseChecks|TestRedirectAndVersions|TestUpdateWhileViewing'
   bash scripts/build-windows-audio.sh
   bash scripts/build-windows-ffmpeg.sh
   bash scripts/package.sh "$out"
   git rev-parse HEAD > "$out/build-commit"
   ;;
 draft)
   [[ "$(gh api user --jq .login)" == gusev1alex ]]
   [[ -z "$(git status --porcelain)" ]]
   head=$(git rev-parse HEAD)
   [[ "$(cat "$out/build-commit")" == "$head" ]]
   [[ "$(gh api "repos/$repo/commits/main" --jq .sha)" == "$head" ]]
   mac="$out/LocalLink-$version-macOS-arm64.zip"
   win="$out/LocalLink-$version-Windows-x64.zip"
   exe="$out/LocalLink-$version-x64.exe"
   python3 scripts/check-release.py "$mac" "$win" "$exe"
   if [[ ! -f "$out/manifest.sig" ]]; then go run ./cmd/release sign "$version" "$out"; fi
   go run ./cmd/release verify "$version" "$out"
   flags=(--draft)
   if [[ $version == *-rc.* ]]; then flags+=(--prerelease); fi
   gh release create "$tag" --repo "$repo" --target "$head" "${flags[@]}" --title "LocalLink $version" \
      --notes-file "docs/RELEASE-$version.md" "$exe" "$mac" "$win" "$out/manifest.json" "$out/manifest.sig"
   ;;
 *) echo 'Usage: bash scripts/release.sh build | draft' >&2; exit 2 ;;
esac
