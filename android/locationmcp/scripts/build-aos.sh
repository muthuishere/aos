#!/usr/bin/env bash
# Build the AOS binary for android/arm64 from this repo's source into the APK's native libs.
# F-Droid builds do the same in a prebuild step. Output is git-ignored.
set -euo pipefail
root="$(cd "$(dirname "$0")/../../.." && pwd)"
out="$root/android/locationmcp/app/src/main/jniLibs/arm64-v8a"
mkdir -p "$out"
cd "$root"
AOS_NO_SKILL_AUTOINSTALL=1 GOOS=android GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o "$out/libaos.so" ./cmd/aos
ls -la "$out/libaos.so"
