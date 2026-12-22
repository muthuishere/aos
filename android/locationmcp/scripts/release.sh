#!/usr/bin/env bash
# Build the signed release APK with the app's own key (password from sec, never printed) and stage it.
# This does NOT publish anything. Publishing to fdroid.deemwar.com is a separate, owner-approved step
# (docs/android-location-mcp.md, "Publish").
# Usage: scripts/release.sh   (bump versionCode and versionName in app/build.gradle.kts first)
set -euo pipefail
cd "$(dirname "$0")/.."
export JAVA_HOME=${JAVA_HOME:-$HOME/.jenv/versions/openjdk64-17.0.19}
L=$HOME/upipay-release-local
scripts/build-baseline.sh     # the UI and logic built into the APK (the floor for updates and rollbacks)
scripts/build-aos.sh          # libaos.so (AOS) and liblogichost.so (the stable WebAssembly logic host), android/arm64
gradle --no-daemon -q testDebugUnitTest
sec run LOCATIONMCP_APP_KS_PASS -- sh -c "KS_PASS=\$LOCATIONMCP_APP_KS_PASS KS_PATH=$L/deemwar-locationmcp.jks gradle --no-daemon -q assembleRelease"
VC=$(sed -n 's/.*versionCode = \([0-9]*\).*/\1/p' app/build.gradle.kts | head -1)
mkdir -p "$L/apk"
cp app/build/outputs/apk/release/app-release.apk "$L/apk/com.deemwar.locationmcp_$VC.apk"
BT=$(ls -d /opt/homebrew/share/android-commandlinetools/build-tools/* | tail -1)
"$BT/apksigner" verify --print-certs "$L/apk/com.deemwar.locationmcp_$VC.apk" | grep -E 'SHA-256|^Verifies'
echo "staged: $L/apk/com.deemwar.locationmcp_$VC.apk"
