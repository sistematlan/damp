package desktop

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sistematlan/damp/internal/controlplane"
)

func TestEmbeddedDesktopIconsAndStatusSummary(t *testing.T) {
	if len(trayIconPNG) < 200 {
		t.Fatalf("expected embedded tray_icon.png, got %d bytes", len(trayIconPNG))
	}
	if len(AppIconICNS) < 4096 || string(AppIconICNS[:4]) != "icns" {
		t.Fatalf("expected embedded Apple ICNS icon, got %d bytes", len(AppIconICNS))
	}

	coreDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(coreDir, ".env"), []byte("DAMP_TLD=test\n"), 0o644)
	srv := controlplane.NewServer(controlplane.Options{CoreDir: coreDir, Version: "1.0.0"})
	app := New(srv, "1.0.0")
	summary := app.CurrentStatusSummary()
	if !strings.Contains(summary, "DAMP v1.0.0") {
		t.Fatalf("unexpected desktop tray summary: %q", summary)
	}
}
