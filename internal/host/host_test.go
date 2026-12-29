package host

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestInstallAndRemoveShortcut(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("WScript.Shell tested on Windows runners")
	}
	home := t.TempDir()
	_ = os.MkdirAll(filepath.Join(home, "Desktop"), 0o755)
	fakeBin := filepath.Join(home, "bin", "damp")
	_ = os.MkdirAll(filepath.Dir(fakeBin), 0o755)
	_ = os.WriteFile(fakeBin, []byte("#!/bin/sh\n"), 0o755)

	created, err := InstallShortcut(home, fakeBin, "<svg/>", true)
	if err != nil {
		t.Fatalf("InstallShortcut error: %v", err)
	}
	if _, err := os.Stat(created); err != nil {
		t.Fatalf("expected shortcut at %s: %v", created, err)
	}

	removed, err := RemoveShortcut(home)
	if err != nil || len(removed) == 0 {
		t.Fatalf("RemoveShortcut error: %v, removed=%v", err, removed)
	}
	if _, err := RemoveShortcut(home); !errors.Is(err, ErrShortcutNotFound) {
		t.Fatalf("expected ErrShortcutNotFound on second remove, got %v", err)
	}
}
