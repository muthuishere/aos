#!/bin/sh
# Starts a throwaway Linux desktop (Xvfb + xterm) with `aos serve mcp`
# limited to the live group, on 127.0.0.1:7777. The token comes from
# AOS_MCP_TOKEN in your environment; it is never printed.
set -eu
cd "$(dirname "$0")/../../.."
: "${AOS_MCP_TOKEN:?set AOS_MCP_TOKEN (16+ random characters) first}"
ARCH=$(docker info --format '{{.Architecture}}' | sed 's/aarch64/arm64/;s/x86_64/amd64/')
mkdir -p test/live/linux/bin
GOOS=linux GOARCH=$ARCH CGO_ENABLED=0 go build -o test/live/linux/bin/aos ./cmd/aos
docker build -q -t aos-live-linux test/live/linux >/dev/null
docker rm -f aos-live-demo >/dev/null 2>&1 || true
docker run -d --name aos-live-demo -p 127.0.0.1:7777:7777 -e AOS_MCP_TOKEN \
  -v "$PWD/test/live/linux:/work" aos-live-linux sh -c '
    export DISPLAY=:99 AOS_NO_SKILL_AUTOINSTALL=1 HOME=/tmp/home; mkdir -p $HOME
    Xvfb :99 -screen 0 1280x800x24 >/dev/null 2>&1 & sleep 1
    xterm -geometry 90x25+40+40 -e sh -c "cd /tmp && exec sh" & sleep 1.5
    xdotool mousemove 400 300
    exec /work/bin/aos serve mcp --addr=0.0.0.0:7777 --groups=live --gui=on --quiet' >/dev/null
sleep 3
echo "aos MCP: http://127.0.0.1:7777/mcp (bearer token = \$AOS_MCP_TOKEN); stop with: docker rm -f aos-live-demo"
