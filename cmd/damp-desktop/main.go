// Command damp-desktop launches DAMP Desktop (Robust Edition): a native OS
// window (WKWebView on macOS, Edge WebView2 on Windows) + live Menubar / System
// Tray icon backed by the exact same Hybrid Go Engine and Web UI as `damp` Lite.
package main

import (
	"fmt"
	"os"

	coreassets "github.com/sistematlan/damp/core"
	"github.com/sistematlan/damp/internal/controlplane"
	"github.com/sistematlan/damp/internal/desktop"
)

var (
	version = "1.0.0"
)

func main() {
	coreDir, err := coreassets.ResolveCoreDir()
	if err != nil {
		fmt.Fprintf(os.Stderr, "DAMP Desktop failed to resolve core assets: %v\n", err)
		os.Exit(1)
	}

	srv := controlplane.NewServer(controlplane.Options{
		CoreDir: coreDir,
		Version: version,
	})

	app := desktop.New(srv, version)
	if err := app.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "DAMP Desktop error: %v\n", err)
		os.Exit(1)
	}
}
