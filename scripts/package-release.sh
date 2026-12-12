#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
OUT_DIR="${1:-$ROOT_DIR/dist}"

mkdir -p "$OUT_DIR"
OUT_DIR="$(cd "$OUT_DIR" && pwd)"

STAGE_DIR="$(mktemp -d)"
cleanup() {
  rm -rf "$STAGE_DIR"
}
trap cleanup EXIT

for arch in amd64 arm64; do
  for variant in lean webserve; do
    stage="$STAGE_DIR/$variant-$arch"
    mkdir -p "$stage/plugin"

    build_args=(-trimpath -ldflags="-s -w" -o "$stage/auspix")
    bundle_name="auspix-linux-$arch.tar.gz"
    if [ "$variant" = "webserve" ]; then
      build_args=(-tags webserve "${build_args[@]}")
      bundle_name="auspix-webserve-linux-$arch.tar.gz"
    fi

    echo "==> Building auspix daemon ($variant, linux/$arch)..."
    (
      cd "$ROOT_DIR/daemon"
      CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build "${build_args[@]}" .
    )
    chmod 755 "$stage/auspix"

    cp -R \
      "$ROOT_DIR/plugin/manifest.json" \
      "$ROOT_DIR/plugin/BarWidget.qml" \
      "$ROOT_DIR/plugin/Panel.qml" \
      "$ROOT_DIR/plugin/Model.js" \
      "$ROOT_DIR/plugin/i18n" \
      "$stage/plugin/"

    tar -C "$stage" -czf "$OUT_DIR/$bundle_name" auspix plugin
  done
done

install -m 644 "$ROOT_DIR/apk/auspix.apk" "$OUT_DIR/auspix.apk"
install -m 755 "$ROOT_DIR/install.sh" "$OUT_DIR/install.sh"

(
  cd "$OUT_DIR"
  sha256sum \
    auspix-linux-amd64.tar.gz \
    auspix-linux-arm64.tar.gz \
    auspix-webserve-linux-amd64.tar.gz \
    auspix-webserve-linux-arm64.tar.gz \
    auspix.apk \
    install.sh > checksums.txt
)

echo "==> Packaged release assets in $OUT_DIR:"
ls -lh "$OUT_DIR"
