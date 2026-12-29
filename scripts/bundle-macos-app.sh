#!/bin/bash
# =============================================================
#  Bundles DAMP Desktop into a native macOS Application:
#    dist/DAMP.app  (WKWebView + Menubar Status Item + Retina Axolotl ICNS)
#  Pass --install to also copy DAMP.app into ~/Applications/DAMP.app.
# =============================================================
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
VERSION="$(tr -d '[:space:]' < "$ROOT_DIR/VERSION" 2>/dev/null || echo "1.0.0")"
APP_DIR="$ROOT_DIR/dist/DAMP.app"
CONTENTS="$APP_DIR/Contents"
MACOS_DIR="$CONTENTS/MacOS"
RES_DIR="$CONTENTS/Resources"

rm -rf "$APP_DIR"
mkdir -p "$MACOS_DIR" "$RES_DIR"

echo "Compiling native macOS DAMP Desktop (Cocoa WKWebView + Menubar)..."
(cd "$ROOT_DIR" && CGO_ENABLED=1 go build -ldflags="-s -w -X main.version=${VERSION}" -o "$MACOS_DIR/DAMP" ./cmd/damp-desktop)

cp "$ROOT_DIR/internal/desktop/assets/DAMP.icns" "$RES_DIR/AppIcon.icns"

cat > "$CONTENTS/Info.plist" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>CFBundleName</key>
  <string>DAMP</string>
  <key>CFBundleDisplayName</key>
  <string>DAMP</string>
  <key>CFBundleIdentifier</key>
  <string>com.sistematlan.damp.desktop</string>
  <key>CFBundleVersion</key>
  <string>${VERSION}</string>
  <key>CFBundleShortVersionString</key>
  <string>${VERSION}</string>
  <key>CFBundlePackageType</key>
  <string>APPL</string>
  <key>CFBundleExecutable</key>
  <string>DAMP</string>
  <key>CFBundleIconFile</key>
  <string>AppIcon</string>
  <key>NSHighResolutionCapable</key>
  <true/>
  <key>LSMinimumSystemVersion</key>
  <string>12.0</string>
  <key>NSAppTransportSecurity</key>
  <dict>
    <key>NSAllowsLocalNetworking</key>
    <true/>
  </dict>
</dict>
</plist>
EOF

# Ad-hoc sign so Apple Silicon Gatekeeper/AMFI runs the bundle cleanly
if command -v codesign >/dev/null 2>&1; then
  codesign --force --deep --sign - "$APP_DIR"
fi

echo "✔ Built native macOS bundle: $APP_DIR"

if [ "${1:-}" = "--install" ]; then
  mkdir -p "$HOME/Applications"
  rm -rf "$HOME/Applications/DAMP.app"
  cp -R "$APP_DIR" "$HOME/Applications/DAMP.app"
  echo "✔ Installed to $HOME/Applications/DAMP.app (ready in Spotlight & Finder!)"
fi
