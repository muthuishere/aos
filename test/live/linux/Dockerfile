# Headless Linux check for `aos live`: Xvfb + xterm, driven through the CLI.
# Build and run: test/live/linux/run-docker.sh
FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends \
      xvfb x11-xserver-utils xdotool imagemagick xprintidle xterm procps ca-certificates \
    && rm -rf /var/lib/apt/lists/*
WORKDIR /work
