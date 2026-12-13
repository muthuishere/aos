#!/usr/bin/env bash
# Build the two native binaries the APK ships, both for android/arm64 and both from this repo's source:
#   libaos.so       the AOS CLI (serve mcp, 124 tools)           -> changes only with an APK update
#   liblogichost.so the stable WebAssembly logic host (wazero)   -> changes only with an APK update
# They live in the native library directory, the only place Android lets an app run its own binary.
# F-Droid builds do the same in a prebuild step. Output is git-ignored.
set -euo pipefail
root="$(cd "$(dirname "$0")/../../.." && pwd)"
app="$root/android/locationmcp"
out="$app/app/src/main/jniLibs/arm64-v8a"
mkdir -p "$out"
cd "$root"
AOS_NO_SKILL_AUTOINSTALL=1 GOOS=android GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o "$out/libaos.so" ./cmd/aos
(cd "$app/logichost" && GOOS=android GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o "$out/liblogichost.so" ./cmd/logichost)
ls -la "$out"
