#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")"

SDK="${ANDROID_HOME:-${ANDROID_SDK_ROOT:-$HOME/Library/Android/sdk}}"
ANDROID_JAR="${ANDROID_JAR:-$SDK/platforms/android-36/android.jar}"
if [[ ! -f "$ANDROID_JAR" ]]; then
  ANDROID_JAR="$(ls -1 "$SDK"/platforms/*/android.jar | sort -V | tail -1)"
fi

BUILD_TOOLS_VERSION="${ANDROID_BUILD_TOOLS:-$(ls -1 "$SDK/build-tools" | sort -V | tail -1)}"
D8="$SDK/build-tools/$BUILD_TOOLS_VERSION/d8"
if [[ ! -x "$D8" ]]; then
  echo "d8 not found at $D8" >&2
  exit 1
fi

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
mkdir -p "$TMP/classes" "$TMP/dex"

javac -source 8 -target 8 -Xlint:-options \
  -classpath "$ANDROID_JAR" \
  -d "$TMP/classes" \
  MoteDriver.java

"$D8" --min-api 26 --output "$TMP/dex" "$TMP"/classes/*.class
cp "$TMP/dex/classes.dex" ./mote-android-driver.dex
echo "Built $(pwd)/mote-android-driver.dex (android.jar: $ANDROID_JAR, d8: $BUILD_TOOLS_VERSION)"
