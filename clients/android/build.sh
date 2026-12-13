#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
export JAVA_HOME="${JAVA_HOME:-}"
export ANDROID_HOME="${ANDROID_HOME:-$HOME/Android/Sdk}"
export ANDROID_SDK_ROOT="$ANDROID_HOME"
if [[ -n "$JAVA_HOME" ]]; then
  export PATH="$JAVA_HOME/bin:$PATH"
fi
export PATH="$ANDROID_HOME/build-tools/35.0.0:$ANDROID_HOME/platform-tools:$PATH"

GRADLE_BIN="$(ls "$HOME"/.gradle/wrapper/dists/gradle-8.9-bin/*/gradle-8.9/bin/gradle 2>/dev/null | head -n 1 || true)"
if [[ -z "$GRADLE_BIN" ]]; then
  GRADLE_BIN="$(command -v gradle)"
fi

KEYSTORE_PATH="${IMX_KEYSTORE_FILE:-$HOME/.android/im-xiaoming-release.jks}"
KEY_ALIAS="${IMX_KEY_ALIAS:-imxiaoming}"
# Override IMX_KEYSTORE_PASS for real release builds.
KEY_PASS="${IMX_KEYSTORE_PASS:-changeit}"

mkdir -p "$(dirname "$KEYSTORE_PATH")" "$SCRIPT_DIR/dist"
if [[ ! -f "$KEYSTORE_PATH" ]]; then
  echo "==> Generating persistent release keystore: $KEYSTORE_PATH"
  keytool -genkeypair -v \
    -keystore "$KEYSTORE_PATH" \
    -storepass "$KEY_PASS" \
    -keypass "$KEY_PASS" \
    -alias "$KEY_ALIAS" \
    -keyalg RSA \
    -keysize 2048 \
    -validity 10000 \
    -dname "CN=im xiaoming, OU=Client, O=OnRightPath" >/dev/null 2>&1
  chmod 600 "$KEYSTORE_PATH"
fi

echo "==> Building release APK with Gradle"
cd "$SCRIPT_DIR"
IMX_KEYSTORE_FILE="$KEYSTORE_PATH" \
IMX_KEYSTORE_PASS="$KEY_PASS" \
IMX_KEY_ALIAS="$KEY_ALIAS" \
IMX_KEY_PASS="$KEY_PASS" \
"$GRADLE_BIN" --no-daemon --offline assembleRelease \
  || IMX_KEYSTORE_FILE="$KEYSTORE_PATH" \
     IMX_KEYSTORE_PASS="$KEY_PASS" \
     IMX_KEY_ALIAS="$KEY_ALIAS" \
     IMX_KEY_PASS="$KEY_PASS" \
     "$GRADLE_BIN" --no-daemon assembleRelease

SRC_APK="$SCRIPT_DIR/app/build/outputs/apk/release/app-release.apk"
OUT_APK="$SCRIPT_DIR/dist/im-xiaoming-v2.1.0.apk"
cp -f "$SRC_APK" "$OUT_APK"

echo "==> Verifying APK signature"
apksigner verify --print-certs "$OUT_APK"
echo "==> Built: $OUT_APK ($(du -sh "$OUT_APK" | awk '{print $1}'))"
