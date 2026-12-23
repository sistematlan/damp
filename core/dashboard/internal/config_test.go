package internal

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInspectFolderParityWithCLI(t *testing.T) {
	t.Setenv("DAMP_TLD", "test")

	// 1. Vite / React Node app -> port 5173, no database by default, proxy <name>:5173
	viteDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(viteDir, "package.json"), []byte(`{"devDependencies":{"vite":"^6.0.0"}}`), 0644)
	_ = os.WriteFile(filepath.Join(viteDir, "vite.config.ts"), []byte("export default defineConfig({\n  plugins: [],\n})\n"), 0644)

	viteInfo := InspectFolder(viteDir, "Frontend App", "")
	if viteInfo.Template != "node" {
		t.Fatalf("expected node template, got %s", viteInfo.Template)
	}
	if viteInfo.NodePort != "5173" {
		t.Fatalf("expected port 5173, got %s", viteInfo.NodePort)
	}
	if viteInfo.ProxyTarget != "frontend-app:5173" {
		t.Fatalf("expected frontend-app:5173, got %s", viteInfo.ProxyTarget)
	}
	if viteInfo.CreateDB {
		t.Fatalf("expected CreateDB=false for node project")
	}

	patchViteConfigIfNeeded(viteDir)
	patched, _ := os.ReadFile(filepath.Join(viteDir, "vite.config.ts"))
	if !strings.Contains(string(patched), "allowedHosts: true") {
		t.Fatalf("expected vite.config.ts to be patched with allowedHosts, got:\n%s", string(patched))
	}

	// 2. CodeIgniter 4 with PHP 8.3 constraint and public/index.php -> frankenphp, 8.3, public, proxy <name>:80
	ciDir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(ciDir, "public"), 0755)
	_ = os.WriteFile(filepath.Join(ciDir, "public", "index.php"), []byte("<?php"), 0644)
	_ = os.WriteFile(filepath.Join(ciDir, "composer.json"), []byte(`{"require":{"php":"^8.3","codeigniter4/framework":"^4.5"}}`), 0644)

	ciInfo := InspectFolder(ciDir, "mancii", "")
	if ciInfo.Template != "frankenphp" || ciInfo.PHPVersion != "8.3" || ciInfo.DocumentRoot != "public" {
		t.Fatalf("unexpected CI4 inspection: %+v", ciInfo)
	}
	if ciInfo.ProxyTarget != "mancii:80" {
		t.Fatalf("expected mancii:80, got %s", ciInfo.ProxyTarget)
	}

	// 3. PHP 5.6 legacy rescue -> php-ancient, proxy <name>:80 (NOT -web:80!)
	ancientDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(ancientDir, "composer.json"), []byte(`{"require":{"php":"5.6.*"}}`), 0644)
	ancientInfo := InspectFolder(ancientDir, "legacy-erp", "")
	if ancientInfo.Template != "php-ancient" || ancientInfo.ProxyTarget != "legacy-erp:80" {
		t.Fatalf("expected php-ancient on legacy-erp:80, got %+v", ancientInfo)
	}

	// 4. PHP-FPM -> nginx proxy <name>-nginx:80
	fpmInfo := InspectFolder(t.TempDir(), "classic-app", "php-fpm")
	if fpmInfo.ProxyTarget != "classic-app-nginx:80" {
		t.Fatalf("expected classic-app-nginx:80, got %s", fpmInfo.ProxyTarget)
	}
}
