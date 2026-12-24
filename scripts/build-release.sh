#!/bin/bash
# Build the program that other apps can carry: scripts/build-release.sh [FOLDER]
# It is not signed with a Developer ID. An app that carries it signs it.
set -euo pipefail
cd "$(dirname "$0")/.."
out=${1:-build/release}
mkdir -p "$out"
CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -trimpath -ldflags='-s -w' -o "$out/mouthpiece-macos-arm64" ./cmd/mouthpiece
cd "$out"
shasum -a 256 mouthpiece-macos-arm64 | tee mouthpiece-macos-arm64.sha256
