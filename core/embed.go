package coreassets

import (
	"embed"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// FS embeds the core configuration, Caddyfile, MySQL defaults, runtime templates,
// and SSL/DNS helper scripts so both `damp` Lite and `DAMP Desktop` run standalone
// anywhere without requiring a git checkout.
//
//go:embed docker-compose.yml docker-compose.wsl.yml .env.example caddy/Caddyfile mysql/* templates/* public/* bin/trust-cert.sh bin/setup-dns.sh
var FS embed.FS

// ResolveCoreDir locates the active DAMP core directory:
//  1. Explicit DAMP_DIR environment variable if valid
//  2. Local repository `<exeDir>/../core` or `<cwd>/core` if docker-compose.yml exists
//  3. Bootstrapped `~/.damp/core` materialized from embedded FS
func ResolveCoreDir() (string, error) {
	if envDir := strings.TrimSpace(os.Getenv("DAMP_DIR")); envDir != "" && envDir != "/damp" {
		if hasCompose(envDir) {
			return filepath.Clean(envDir), nil
		}
	}

	if exe, err := os.Executable(); err == nil && exe != "" {
		if resolved, err := filepath.EvalSymlinks(exe); err == nil {
			exe = resolved
		}
		exeDir := filepath.Dir(exe)
		for _, cand := range []string{
			filepath.Join(exeDir, "core"),
			filepath.Join(exeDir, "..", "core"),
			filepath.Join(exeDir, "..", "..", "core"),
			filepath.Join(exeDir, "..", "..", "..", "..", "core"), // when running inside dist/DAMP.app/Contents/MacOS/DAMP
		} {
			if hasCompose(cand) {
				if abs, err := filepath.Abs(cand); err == nil {
					rememberActiveCoreDir(abs)
					return abs, nil
				}
			}
		}
	}

	if cwd, err := os.Getwd(); err == nil {
		if hasCompose(filepath.Join(cwd, "core")) {
			abs := filepath.Join(cwd, "core")
			rememberActiveCoreDir(abs)
			return abs, nil
		}
		if hasCompose(cwd) && fileExists(filepath.Join(cwd, "caddy", "Caddyfile")) {
			rememberActiveCoreDir(cwd)
			return cwd, nil
		}
	}

	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", fmt.Errorf("cannot determine user home directory: %w", err)
	}
	if remembered := readRememberedCoreDir(home); remembered != "" && hasCompose(remembered) {
		return remembered, nil
	}
	targetCore := filepath.Join(home, ".damp", "core")
	if err := Materialize(targetCore); err != nil {
		return "", err
	}
	return targetCore, nil
}

func rememberActiveCoreDir(coreDir string) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return
	}
	defaultCore := filepath.Join(home, ".damp", "core")
	if filepath.Clean(coreDir) == filepath.Clean(defaultCore) {
		return
	}
	_ = os.MkdirAll(filepath.Join(home, ".damp"), 0o755)
	_ = os.WriteFile(filepath.Join(home, ".damp", "active_core_dir"), []byte(filepath.Clean(coreDir)), 0o644)
}

func readRememberedCoreDir(home string) string {
	raw, err := os.ReadFile(filepath.Join(home, ".damp", "active_core_dir"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

// Materialize extracts embedded core assets into targetCore while preserving user `.env` and `projects.d`.
func Materialize(targetCore string) error {
	if err := os.MkdirAll(filepath.Join(targetCore, "caddy", "projects.d"), 0o755); err != nil {
		return err
	}
	err := fs.WalkDir(FS, ".", func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == "." {
			return nil
		}
		dest := filepath.Join(targetCore, filepath.FromSlash(path))
		if d.IsDir() {
			return os.MkdirAll(dest, 0o755)
		}
		data, err := FS.ReadFile(path)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return err
		}
		perm := os.FileMode(0o644)
		if strings.HasSuffix(dest, ".sh") {
			perm = 0o755
		}
		return os.WriteFile(dest, data, perm)
	})
	if err != nil {
		return fmt.Errorf("materialize embedded core: %w", err)
	}

	envPath := filepath.Join(targetCore, ".env")
	if !fileExists(envPath) {
		if example, err := os.ReadFile(filepath.Join(targetCore, ".env.example")); err == nil {
			_ = os.WriteFile(envPath, example, 0o644)
		}
	}
	return nil
}

func hasCompose(dir string) bool {
	return fileExists(filepath.Join(dir, "docker-compose.yml"))
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}
