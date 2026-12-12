#!/bin/sh
set -eu

TMP_DIR=""
TMP_BIN=""

cleanup() {
  if [ -n "${TMP_BIN:-}" ] && [ -f "$TMP_BIN" ]; then
    rm -f "$TMP_BIN"
  fi
  if [ -n "${TMP_DIR:-}" ] && [ -d "$TMP_DIR" ]; then
    rm -rf "$TMP_DIR"
  fi
}

trap cleanup EXIT
trap 'cleanup; trap - EXIT; exit 130' INT
trap 'cleanup; trap - EXIT; exit 143' TERM

die() {
  echo "Error: $*" >&2
  exit 1
}

require_cmd() {
  if ! command -v "$1" >/dev/null 2>&1; then
    die "required command not found: $1"
  fi
}

usage() {
  cat <<'EOF'
Usage: install.sh [OPTIONS]

Install the Auspix daemon, Omarchy shell bar plugin, and Android APK copy.

Options:
  --webserve        Install the full webapp build (USB + Wi-Fi + Web Speaker)
  --version <tag>   Install a specific release tag (e.g. v1.2.0)
  --release         Force downloading prebuilt release assets instead of building locally
  --uninstall       Remove the Auspix binary, APK copy, and Omarchy plugin
  --purge           With --uninstall, also remove saved config, PINs, state, and logs
  -h, --help        Show this help message

Environment overrides:
  AUSPIX_WEBSERVE     Set to 1 to install the webserve build (default: 0)
  AUSPIX_REPO         GitHub repo slug (default: shakilnwz/auspix)
  AUSPIX_VERSION      Release tag to install (default: latest)
  AUSPIX_BASE_URL     Custom base URL for release assets (for mirrors/testing)
  AUSPIX_BIN_DIR      Binary install directory (default: $HOME/.local/bin)
  AUSPIX_SHARE_DIR    APK install directory (default: $HOME/.local/share/auspix)
  AUSPIX_PLUGINS_DIR  Omarchy plugins directory (default: $HOME/.config/omarchy/plugins)
EOF
}

verify_checksum() {
  chk_file="$1"
  chk_name="$2"
  chk_sums="$3"
  chk_tool="$4"

  chk_expected=$(awk -v name="$chk_name" '
    NF >= 2 {
      f = $2
      sub(/^\*/, "", f)
      sub(/^\.\//, "", f)
      if (f == name) {
        print $1
        exit
      }
    }
  ' "$chk_sums")

  if [ -z "$chk_expected" ]; then
    die "missing checksum entry for $chk_name"
  fi

  case "$chk_tool" in
    sha256sum) chk_actual=$(sha256sum "$chk_file" | awk '{print $1}') ;;
    shasum) chk_actual=$(shasum -a 256 "$chk_file" | awk '{print $1}') ;;
    *) die "unsupported checksum tool: $chk_tool" ;;
  esac

  if [ "$chk_actual" != "$chk_expected" ]; then
    die "checksum mismatch for $chk_name (expected $chk_expected, got $chk_actual)"
  fi
}

resolve_omarchy_path() {
  if [ -z "${OMARCHY_PATH:-}" ]; then
    if [ -r /etc/omarchy.conf ]; then
      # shellcheck disable=SC1091
      . /etc/omarchy.conf
    fi
    if [ -z "${OMARCHY_PATH:-}" ]; then
      if [ -d /usr/share/omarchy ]; then
        OMARCHY_PATH="/usr/share/omarchy"
      elif [ -d "$HOME/.local/share/omarchy" ]; then
        OMARCHY_PATH="$HOME/.local/share/omarchy"
      fi
    fi
    if [ -n "${OMARCHY_PATH:-}" ]; then
      export OMARCHY_PATH
    fi
  fi
}

uninstall() {
  echo "==> Stopping Auspix..."
  if [ -x "$BIN_DIR/auspix" ]; then
    "$BIN_DIR/auspix" disconnect >/dev/null 2>&1 || true
  fi
  STATE_DIR="${XDG_STATE_HOME:-$HOME/.local/state}/auspix"
  CONFIG_DIR="${XDG_CONFIG_HOME:-$HOME/.config}/auspix"
  if [ -f "$STATE_DIR/auspixd.pid" ]; then
    pid=$(tr -cd '0-9' < "$STATE_DIR/auspixd.pid")
    if [ -n "$pid" ] && kill -0 "$pid" 2>/dev/null; then
      kill "$pid" 2>/dev/null || true
    fi
  fi

  echo "==> Removing binary $BIN_DIR/auspix..."
  rm -f "$BIN_DIR/auspix"

  echo "==> Removing APK copy $SHARE_DIR..."
  rm -rf "$SHARE_DIR"

  echo "==> Removing Omarchy plugin $PLUGINS_DIR/$PLUGIN_ID..."
  rm -rf "$PLUGINS_DIR/$PLUGIN_ID"
  for bak in "$PLUGINS_DIR"/."$PLUGIN_ID".bak.*; do
    [ -e "$bak" ] && rm -rf "$bak"
  done

  if [ "$PURGE" -eq 1 ]; then
    echo "==> Purging config and state ($CONFIG_DIR, $STATE_DIR)..."
    rm -rf "$CONFIG_DIR" "$STATE_DIR"
  fi

  if command -v omarchy-shell >/dev/null 2>&1; then
    omarchy-shell -q shell rescanPlugins >/dev/null 2>&1 || true
    omarchy-shell shell reloadPlugins >/dev/null 2>&1 || true
  fi

  echo "Done! Auspix uninstalled."
  if [ "$PURGE" -eq 0 ]; then
    echo "  Kept config/state: $CONFIG_DIR, $STATE_DIR (use --uninstall --purge to remove)"
  fi
  echo "  Remove the Android app from your phone separately."
}

main() {
  REPO="${AUSPIX_REPO:-shakilnwz/auspix}"
  VERSION="${AUSPIX_VERSION:-}"
  BASE_URL_OVERRIDE="${AUSPIX_BASE_URL:-}"
  BIN_DIR="${AUSPIX_BIN_DIR:-$HOME/.local/bin}"
  SHARE_DIR="${AUSPIX_SHARE_DIR:-$HOME/.local/share/auspix}"
  PLUGINS_DIR="${AUSPIX_PLUGINS_DIR:-$HOME/.config/omarchy/plugins}"
  PLUGIN_ID="shakilnwz.auspix"
  FORCE_RELEASE=0
  UNINSTALL=0
  PURGE=0
  case "${AUSPIX_WEBSERVE:-0}" in
    1|true|TRUE|yes|YES) WEBSERVE=1 ;;
    0|false|FALSE|no|NO|"") WEBSERVE=0 ;;
    *) die "invalid AUSPIX_WEBSERVE value: $AUSPIX_WEBSERVE (expected 0 or 1)" ;;
  esac

  while [ $# -gt 0 ]; do
    case "$1" in
      --webserve)
        WEBSERVE=1
        ;;
      --version)
        shift
        [ $# -gt 0 ] || die "--version requires an argument"
        VERSION="$1"
        ;;
      --version=*)
        VERSION="${1#--version=}"
        [ -n "$VERSION" ] || die "--version requires an argument"
        ;;
      --release)
        FORCE_RELEASE=1
        ;;
      --uninstall)
        UNINSTALL=1
        ;;
      --purge)
        PURGE=1
        ;;
      -h|--help)
        usage
        return 0
        ;;
      *)
        echo "Unknown option: $1" >&2
        usage >&2
        return 1
        ;;
    esac
    shift
  done

  if [ "$PURGE" -eq 1 ] && [ "$UNINSTALL" -eq 0 ]; then
    die "--purge can only be used with --uninstall"
  fi

  if [ "$UNINSTALL" -eq 1 ]; then
    uninstall
    return 0
  fi

  if [ -n "$VERSION" ]; then
    case "$VERSION" in
      v*) ;;
      *) VERSION="v$VERSION" ;;
    esac
  fi

  LOCAL_ROOT=""
  if [ "$FORCE_RELEASE" -eq 0 ] && [ -z "$VERSION" ] && [ -z "$BASE_URL_OVERRIDE" ]; then
    case "$0" in
      */*|*.sh)
        if [ -f "$0" ]; then
          CANDIDATE_DIR=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
          if [ -f "$CANDIDATE_DIR/daemon/go.mod" ] && [ -f "$CANDIDATE_DIR/plugin/manifest.json" ]; then
            LOCAL_ROOT="$CANDIDATE_DIR"
          fi
        fi
        ;;
    esac
  fi

  APK_SRC=""
  if [ -n "$LOCAL_ROOT" ]; then
    require_cmd go

    BUILT_APK_PATH="$LOCAL_ROOT/android/app/build/outputs/apk/debug/app-debug.apk"
    PREBUILT_APK_PATH="$LOCAL_ROOT/apk/auspix.apk"
    if [ -f "$BUILT_APK_PATH" ]; then
      APK_SRC="$BUILT_APK_PATH"
    elif [ -f "$PREBUILT_APK_PATH" ]; then
      APK_SRC="$PREBUILT_APK_PATH"
    fi

    if [ "$WEBSERVE" -eq 1 ]; then
      echo "==> Building auspix daemon (webserve: USB + Wi-Fi + Web Speaker)..."
      (cd "$LOCAL_ROOT/daemon" && go build -tags webserve -o auspix .)
    else
      echo "==> Building auspix daemon (lean: USB + Wi-Fi)..."
      (cd "$LOCAL_ROOT/daemon" && go build -o auspix .)
    fi
    BIN_SRC="$LOCAL_ROOT/daemon/auspix"
    PLUGIN_SRC_DIR="$LOCAL_ROOT/plugin"
  else
    OS_NAME=$(uname -s)
    if [ "$OS_NAME" != "Linux" ]; then
      die "unsupported OS: $OS_NAME (auspix supports Linux only)"
    fi

    RAW_ARCH=$(uname -m)
    case "$RAW_ARCH" in
      x86_64|amd64) ARCH="amd64" ;;
      aarch64|arm64) ARCH="arm64" ;;
      *) die "unsupported architecture: $RAW_ARCH (supported: x86_64/amd64, aarch64/arm64)" ;;
    esac

    require_cmd curl
    require_cmd tar

    if [ -n "$BASE_URL_OVERRIDE" ]; then
      BASE_URL="${BASE_URL_OVERRIDE%/}"
    elif [ -n "$VERSION" ]; then
      BASE_URL="https://github.com/$REPO/releases/download/$VERSION"
    else
      BASE_URL="https://github.com/$REPO/releases/latest/download"
    fi

    TMP_DIR=$(mktemp -d)
    if [ "$WEBSERVE" -eq 1 ]; then
      BUNDLE_NAME="auspix-webserve-linux-${ARCH}.tar.gz"
      VARIANT_DESC="webserve ($ARCH)"
    else
      BUNDLE_NAME="auspix-linux-${ARCH}.tar.gz"
      VARIANT_DESC="lean ($ARCH)"
    fi
    APK_NAME="auspix.apk"
    CHECKSUMS_NAME="checksums.txt"

    echo "==> Downloading Auspix release assets ($VARIANT_DESC)..."
    curl -fsSL "$BASE_URL/$CHECKSUMS_NAME" -o "$TMP_DIR/$CHECKSUMS_NAME"
    curl -fsSL "$BASE_URL/$BUNDLE_NAME" -o "$TMP_DIR/$BUNDLE_NAME"
    curl -fsSL "$BASE_URL/$APK_NAME" -o "$TMP_DIR/$APK_NAME"

    SHA_TOOL=""
    if command -v sha256sum >/dev/null 2>&1; then
      SHA_TOOL="sha256sum"
    elif command -v shasum >/dev/null 2>&1; then
      SHA_TOOL="shasum"
    else
      echo "Warning: neither sha256sum nor shasum found; skipping SHA-256 verification" >&2
    fi

    if [ -n "$SHA_TOOL" ]; then
      echo "==> Verifying SHA-256 checksums..."
      verify_checksum "$TMP_DIR/$BUNDLE_NAME" "$BUNDLE_NAME" "$TMP_DIR/$CHECKSUMS_NAME" "$SHA_TOOL"
      verify_checksum "$TMP_DIR/$APK_NAME" "$APK_NAME" "$TMP_DIR/$CHECKSUMS_NAME" "$SHA_TOOL"
    fi

    mkdir -p "$TMP_DIR/bundle"
    tar -xzf "$TMP_DIR/$BUNDLE_NAME" -C "$TMP_DIR/bundle"

    BIN_SRC="$TMP_DIR/bundle/auspix"
    APK_SRC="$TMP_DIR/$APK_NAME"
    PLUGIN_SRC_DIR="$TMP_DIR/bundle/plugin"

    [ -f "$BIN_SRC" ] || die "release archive missing auspix binary"
    [ -f "$PLUGIN_SRC_DIR/manifest.json" ] || die "release archive missing plugin files"
  fi

  echo "==> Installing auspix binary to $BIN_DIR/auspix..."
  mkdir -p "$BIN_DIR"
  TMP_BIN="$BIN_DIR/.auspix.tmp.$$"
  install -m 755 "$BIN_SRC" "$TMP_BIN"
  mv -f "$TMP_BIN" "$BIN_DIR/auspix"
  TMP_BIN=""

  if [ -n "$APK_SRC" ] && [ -f "$APK_SRC" ]; then
    echo "==> Installing APK copy to $SHARE_DIR/auspix.apk..."
    mkdir -p "$SHARE_DIR"
    install -m 644 "$APK_SRC" "$SHARE_DIR/auspix.apk"
  fi

  echo "==> Installing Omarchy plugin..."
  mkdir -p "$PLUGINS_DIR"
  rm -rf "$PLUGINS_DIR/$PLUGIN_ID"
  mkdir -p "$PLUGINS_DIR/$PLUGIN_ID"
  cp -R \
    "$PLUGIN_SRC_DIR/manifest.json" \
    "$PLUGIN_SRC_DIR/BarWidget.qml" \
    "$PLUGIN_SRC_DIR/Panel.qml" \
    "$PLUGIN_SRC_DIR/Model.js" \
    "$PLUGIN_SRC_DIR/i18n" \
    "$PLUGINS_DIR/$PLUGIN_ID/"

  resolve_omarchy_path

  if command -v omarchy >/dev/null 2>&1; then
    echo "==> Validating plugin..."
    omarchy plugin validate "$PLUGINS_DIR/$PLUGIN_ID"

    if command -v omarchy-shell >/dev/null 2>&1; then
      omarchy-shell -q shell rescanPlugins >/dev/null 2>&1 || true
    fi

    echo "==> Placing widget on Omarchy bar..."
    omarchy bar put "$PLUGIN_ID" --section right
  else
    echo "Note: 'omarchy' CLI not found; skipping Omarchy plugin validation and bar placement."
  fi

  if command -v omarchy-shell >/dev/null 2>&1; then
    omarchy-shell shell reloadPlugins >/dev/null 2>&1 || true
  fi

  echo "Done! Auspix installed:"
  if [ "$WEBSERVE" -eq 1 ]; then
    echo "  Variant: webserve (USB + Wi-Fi + Web Speaker)"
  else
    echo "  Variant: lean (USB + Wi-Fi)"
  fi
  echo "  Binary:  $BIN_DIR/auspix"
  if [ -f "$SHARE_DIR/auspix.apk" ]; then
    echo "  APK:     $SHARE_DIR/auspix.apk"
  fi
  echo "  Plugin:  $PLUGINS_DIR/$PLUGIN_ID"

  case ":${PATH:-}:" in
    *":$BIN_DIR:"*) ;;
    *)
      echo ""
      echo "Note: $BIN_DIR is not in your PATH. Add it with:"
      echo "  export PATH=\"$BIN_DIR:\$PATH\""
      ;;
  esac
}

main "$@"
