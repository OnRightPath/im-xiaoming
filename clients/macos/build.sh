#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
APP_NAME="im 小明"
EXEC_NAME="IMXiaoming"
BUILD_DIR="$SCRIPT_DIR/build"
DIST_DIR="$SCRIPT_DIR/dist"
APP_BUNDLE="$DIST_DIR/${APP_NAME}.app"
INSTALL_PATH="/Applications/${APP_NAME}.app"

INSTALL=0
MAKE_DMG=0
for arg in "$@"; do
  case "$arg" in
    --install) INSTALL=1 ;;
    --dmg) MAKE_DMG=1 ;;
    *) echo "Unknown argument: $arg" >&2; exit 2 ;;
  esac
done

ARCH="$(uname -m)"
TARGET="${ARCH}-apple-macos13.0"

echo "==> Building ${APP_NAME}.app (${TARGET})"
rm -rf "$BUILD_DIR" "$APP_BUNDLE"
mkdir -p "$BUILD_DIR" "$APP_BUNDLE/Contents/MacOS" "$APP_BUNDLE/Contents/Resources"

# 1. Generate macOS AppIcon.icns via CoreGraphics + sips + iconutil
echo "==> Generating AppIcon.icns"
swiftc -O -swift-version 5 "$SCRIPT_DIR/tools/GenerateIcon.swift" \
  -framework AppKit -framework CoreGraphics \
  -o "$BUILD_DIR/GenerateIcon"

BASE_PNG="$BUILD_DIR/icon_1024.png"
ICONSET_DIR="$BUILD_DIR/AppIcon.iconset"
mkdir -p "$ICONSET_DIR"
"$BUILD_DIR/GenerateIcon" "$BASE_PNG"

for sz in 16 32 128 256 512; do
  sips -z "$sz" "$sz" "$BASE_PNG" --out "$ICONSET_DIR/icon_${sz}x${sz}.png" >/dev/null
  sz2=$((sz * 2))
  sips -z "$sz2" "$sz2" "$BASE_PNG" --out "$ICONSET_DIR/icon_${sz}x${sz}@2x.png" >/dev/null
done
iconutil -c icns "$ICONSET_DIR" -o "$APP_BUNDLE/Contents/Resources/AppIcon.icns"

# 2. Compile native Swift application
echo "==> Compiling Swift sources"
swiftc -O -swift-version 5 \
  -target "$TARGET" \
  -framework AppKit \
  -framework WebKit \
  "$SCRIPT_DIR/Sources/AppConfig.swift" \
  "$SCRIPT_DIR/Sources/WebBridge.swift" \
  "$SCRIPT_DIR/Sources/DownloadManager.swift" \
  "$SCRIPT_DIR/Sources/BrowserWindow.swift" \
  "$SCRIPT_DIR/Sources/SettingsWindow.swift" \
  "$SCRIPT_DIR/Sources/AppDelegate.swift" \
  "$SCRIPT_DIR/Sources/main.swift" \
  -o "$APP_BUNDLE/Contents/MacOS/${EXEC_NAME}"

cp "$SCRIPT_DIR/Info.plist" "$APP_BUNDLE/Contents/Info.plist"
printf 'APPL????' > "$APP_BUNDLE/Contents/PkgInfo"

# 3. Ad-hoc sign bundle (required on Apple Silicon)
echo "==> Signing ${APP_NAME}.app"
codesign --force --deep --sign - "$APP_BUNDLE"
codesign --verify --deep --strict "$APP_BUNDLE"

echo "==> Built: $APP_BUNDLE ($(du -sh "$APP_BUNDLE" | awk '{print $1}'))"

if [[ "$INSTALL" -eq 1 ]]; then
  echo "==> Installing to $INSTALL_PATH"
  pkill -x "$EXEC_NAME" 2>/dev/null || true
  sleep 0.4
  rm -rf "$INSTALL_PATH"
  ditto "$APP_BUNDLE" "$INSTALL_PATH"
  xattr -cr "$INSTALL_PATH" 2>/dev/null || true
  echo "==> Installed: $INSTALL_PATH"
fi

if [[ "$MAKE_DMG" -eq 1 ]]; then
  DMG_STAGE="$BUILD_DIR/dmg-stage"
  DMG_OUT="$DIST_DIR/${APP_NAME}.dmg"
  rm -rf "$DMG_STAGE" "$DMG_OUT"
  mkdir -p "$DMG_STAGE"
  ditto "$APP_BUNDLE" "$DMG_STAGE/${APP_NAME}.app"
  ln -s /Applications "$DMG_STAGE/Applications"
  hdiutil create -volname "$APP_NAME" -srcfolder "$DMG_STAGE" -ov -format UDZO "$DMG_OUT" >/dev/null
  echo "==> Packaged DMG: $DMG_OUT"
fi
