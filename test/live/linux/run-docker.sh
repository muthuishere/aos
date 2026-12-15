#!/bin/sh
# Builds aos and the bench for Linux and runs test/live/linux/inside.sh in
# a throwaway container (no network needed after the image is built).
set -eu
cd "$(dirname "$0")/../../.."
ARCH=$(docker info --format '{{.Architecture}}' | sed 's/aarch64/arm64/;s/x86_64/amd64/')
mkdir -p test/live/linux/bin
GOOS=linux GOARCH=$ARCH CGO_ENABLED=0 go build -o test/live/linux/bin/aos ./cmd/aos
GOOS=linux GOARCH=$ARCH CGO_ENABLED=0 go build -o test/live/linux/bin/bench ./test/live/bench
docker build -q -t aos-live-linux test/live/linux >/dev/null
docker run --rm -e N="${N:-20}" -v "$PWD/test/live/linux:/work" aos-live-linux sh /work/inside.sh
