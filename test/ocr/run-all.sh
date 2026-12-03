#!/bin/sh
# Build the Linux binaries, then run each distro service and summarise.
#   ./run-all.sh                 all services
#   ./run-all.sh debian fedora   just these
set -u
cd "$(dirname "$0")"
root=$(cd ../.. && pwd)
mkdir -p dist
for arch in amd64 arm64; do
  (cd "$root" && CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -o "test/ocr/dist/aos-linux-$arch" ./cmd/aos \
    && CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -o "test/ocr/dist/score-linux-$arch" ./test/ocr/score) || exit 1
done
services=${*:-debian ubuntu fedora arch debian-sudo debian-preinstalled debian-screen}
failed=""
for s in $services; do
  docker compose run --rm --build "$s" 2>&1 | tee "dist/$s.log"
  grep -q "^RESULT .*: PASS" "dist/$s.log" || failed="$failed $s"
done
echo
echo "================ summary"
for s in $services; do
  grep -h "^RESULT" "dist/$s.log" || echo "RESULT $s: no result (see dist/$s.log)"
done
[ -z "$failed" ] || { echo "failed:$failed"; exit 1; }
