# =============================================================
# DAMP Build Targets — Shared Engine, Two Editions:
#   make build           -> bin/damp (Lite CLI + Web App, CGO_ENABLED=0)
#   make desktop         -> dist/DAMP.app (macOS Native Cocoa WKWebView + Menubar)
#   make desktop-install -> Builds & installs ~/Applications/DAMP.app
#   make desktop-windows -> dist/DAMP-Desktop.exe (Win32 System Tray + WebView2)
# =============================================================

build:
	CGO_ENABLED=0 go build -ldflags="-s -w" -o bin/damp .

desktop:
	bash scripts/bundle-macos-app.sh

desktop-install:
	bash scripts/bundle-macos-app.sh --install

desktop-windows:
	mkdir -p dist
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -ldflags="-s -w -H=windowsgui" -o dist/DAMP-Desktop.exe ./cmd/damp-desktop

test:
	go test -count=1 ./...

clean-bin:
	rm -rf bin/ dist/
