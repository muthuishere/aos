#!/usr/bin/env bash
# The UI and logic that ship INSIDE the APK (release 1.0.0 / code 1): the floor every update moves forward from and every
# rollback returns to. Generated into git-ignored assets; release.sh and the F-Droid prebuild run this first.
set -euo pipefail
here="$(cd "$(dirname "$0")/.." && pwd)"
assets="$here/app/src/main/assets"
mkdir -p "$assets"
[ -d "$here/ui/node_modules" ] || (cd "$here/ui" && npm ci --no-audit --no-fund --ignore-scripts=false >/dev/null)
(cd "$here/ui" && node build.mjs --out "$assets/ui-baseline" --version 1.0.0 --code 1 --level 1 >/dev/null)
"$here/scripts/build-logic.sh" "$assets/logic-baseline.wasm" 1.0.0 1 v1
ls -la "$assets" "$assets/ui-baseline"
