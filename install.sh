#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
BIN_DIR="$HOME/.local/bin"
SHARE_DIR="$HOME/.local/share/auspix"
PLUGINS_DIR="$HOME/.config/omarchy/plugins"
PLUGIN_ID="shakilnwz.auspix"
BUILT_APK_PATH="$ROOT_DIR/android/app/build/outputs/apk/debug/app-debug.apk"
PREBUILT_APK_PATH="$ROOT_DIR/apk/auspix.apk"
APK_PATH=""
if [[ -f "$BUILT_APK_PATH" ]]; then
  APK_PATH="$BUILT_APK_PATH"
elif [[ -f "$PREBUILT_APK_PATH" ]]; then
  APK_PATH="$PREBUILT_APK_PATH"
fi

echo "==> Building auspix daemon..."
(cd "$ROOT_DIR/daemon" && go build -o auspix .)
mkdir -p "$BIN_DIR"
install -m 755 "$ROOT_DIR/daemon/auspix" "$BIN_DIR/auspix"

if [[ -n "$APK_PATH" ]]; then
  echo "==> Installing APK copy to $SHARE_DIR/auspix.apk..."
  mkdir -p "$SHARE_DIR"
  install -m 644 "$APK_PATH" "$SHARE_DIR/auspix.apk"
fi

echo "==> Installing Omarchy plugin..."
mkdir -p "$PLUGINS_DIR"
rm -rf "$PLUGINS_DIR/$PLUGIN_ID"
mkdir -p "$PLUGINS_DIR/$PLUGIN_ID"
cp -R "$ROOT_DIR/plugin/manifest.json" "$ROOT_DIR/plugin/BarWidget.qml" "$ROOT_DIR/plugin/Panel.qml" "$ROOT_DIR/plugin/Model.js" "$ROOT_DIR/plugin/i18n" "$PLUGINS_DIR/$PLUGIN_ID/"

echo "==> Validating plugin..."
omarchy plugin validate "$PLUGINS_DIR/$PLUGIN_ID"

echo "==> Placing widget on Omarchy bar..."
omarchy bar put "$PLUGIN_ID" --section right

if command -v omarchy-shell >/dev/null 2>&1; then
  omarchy-shell shell reloadPlugins >/dev/null 2>&1 || true
fi

echo "Done! Auspix installed:"
echo "  Binary: $BIN_DIR/auspix"
if [[ -f "$SHARE_DIR/auspix.apk" ]]; then
  echo "  APK:    $SHARE_DIR/auspix.apk"
fi
echo "  Plugin: $PLUGINS_DIR/$PLUGIN_ID"
