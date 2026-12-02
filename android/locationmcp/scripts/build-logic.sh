#!/usr/bin/env bash
# Build a logic module (Go -> WASI reactor). Usage: scripts/build-logic.sh <out.wasm> <version> <code> [v1] [badping] [hang]
set -euo pipefail
out=${1:?out.wasm}; ver=${2:?version}; code=${3:?code}; shift 3
tags=""; mode=""
for t in "$@"; do case "$t" in v1) tags="-tags v1";; badping) mode="-X main.mode=badping";; hang) mode="-X main.mode=hang";; esac; done
cd "$(dirname "$0")/../logic/locationkit"
GOOS=wasip1 GOARCH=wasm CGO_ENABLED=0 go build $tags -trimpath -buildmode=c-shared \
  -ldflags "-s -w -X main.version=$ver -X main.code=$code $mode" -o "$out" .
