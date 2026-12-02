#!/usr/bin/env bash
# Build, sign and publish an update release for the UI bundle and/or the logic module. The APK is not involved.
#
#   scripts/publish-artifacts.sh --ui CODE:VERSION:LEVEL --logic CODE:VERSION [--notes "..."] [--seq N]
#                                [--key primary|backup|test] [--local DIR | --upload]
#
# The release always lists the newest UI and logic you name. Artifact files are immutable (ui-<code>.zip, logic-<code>.wasm): an
# existing file is reused, never rebuilt, so a code always means the same bytes. The manifest is signed with the update key
# (the app pins the public halves) and gets the next sequence number, which the app uses to refuse old manifests.
#   --local DIR   write the channel into DIR (for tests: serve DIR with a static server)
#   --upload      put it on https://downloads.deemwar.com/locationmcp/ (Cloudflare R2 bucket deemwar-downloads): artifacts first
#                 (immutable cache), then the signature, then manifest.json last, both no-cache
set -euo pipefail
here="$(cd "$(dirname "$0")/.." && pwd)"
L=$HOME/upipay-release-local/locationmcp-updates
ui=""; logic=""; notes=""; seq=""; key=primary; mode=""; dest=""
while [ $# -gt 0 ]; do case "$1" in
  --ui) ui=$2; shift 2;; --logic) logic=$2; shift 2;; --notes) notes=$2; shift 2;; --seq) seq=$2; shift 2;;
  --key) key=$2; shift 2;; --local) mode=local; dest=$2; shift 2;; --upload) mode=upload; shift;;
  *) echo "unknown option $1" >&2; exit 2;; esac; done
[ -n "$mode" ] || { echo "choose --local DIR or --upload" >&2; exit 2; }
[ -n "$ui$logic" ] || { echo "give --ui and/or --logic" >&2; exit 2; }
[ "$key" = test ] && [ "$mode" = upload ] && { echo "refusing to publish a test-signed release" >&2; exit 2; }
chan=$L/channel; [ "$mode" = local ] && chan=$dest
mkdir -p "$chan"
upd=$(mktemp -t updsign.XXXXXX); (cd "$here/logichost" && go build -o "$upd" ./cmd/updsign)
args=()
if [ -n "$ui" ]; then IFS=: read -r uc uv ul <<<"$ui"; f=$chan/ui-$uc.zip
  [ -f "$f" ] || (cd "$here/ui" && node build.mjs --out "$(mktemp -d)/b" --version "$uv" --code "$uc" --level "${ul:-2}" --zip "$f" >/dev/null)
  args+=(--ui "$f:$uv:$uc"); fi
if [ -n "$logic" ]; then IFS=: read -r lc lv <<<"$logic"; f=$chan/logic-$lc.wasm
  [ -f "$f" ] || "$here/scripts/build-logic.sh" "$f" "$lv" "$lc"
  args+=(--logic "$f:$lv:$lc"); fi
if [ -z "$seq" ]; then last=$(cat "$chan/.sequence" 2>/dev/null || echo 0); seq=$((last + 1)); fi
"$upd" manifest --seq "$seq" --notes "$notes" "${args[@]}" --out "$chan/manifest.json"
"$upd" sign --key "$L/$key.pem" --in "$chan/manifest.json" --out "$chan/manifest.json.sig"
"$upd" verify --pub "$(cat "$L/$key.pub")" --in "$chan/manifest.json" --sig "$chan/manifest.json.sig" >/dev/null
echo "$seq" > "$chan/.sequence"
echo "release sequence $seq signed with the $key key:"; grep -E '"(kind|version|code|file)"' "$chan/manifest.json" | tr -d '\n' | sed 's/  */ /g'; echo
if [ "$mode" = upload ]; then
  put() { sec run CLOUDFLARE_ALLPURPOSE_TOKEN=CLOUDFLARE_API_TOKEN,CLOUDFLARE_ACCOUNT_ID -- \
      wrangler r2 object put "deemwar-downloads/locationmcp/$1" --file "$chan/$1" --remote --content-type "$2" --cache-control "$3" >/dev/null; }
  for f in $(grep -o '"file": "[^"]*"' "$chan/manifest.json" | cut -d'"' -f4); do
    case $f in *.zip) ct=application/zip;; *) ct=application/wasm;; esac
    put "$f" "$ct" "public, max-age=31536000, immutable"
  done
  put manifest.json.sig text/plain "no-cache, max-age=0"
  put manifest.json application/json "no-cache, max-age=0"   # last: the release becomes visible only now
  echo "published: https://downloads.deemwar.com/locationmcp/manifest.json"
fi
