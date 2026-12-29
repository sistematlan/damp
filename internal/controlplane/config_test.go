package controlplane

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInspectFolderParityWithCLI(t *testing.T) {
	t.Setenv("DAMP_TLD", "test")

	viteDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(viteDir, "package.json"), []byte(`{"devDependencies":{"vite":"^6.0.0"}}`), 0o644)
	_ = os.WriteFile(filepath.Join(viteDir, "vite.config.ts"), []byte("export default defineConfig({\n  plugins: [],\n})\n"), 0o644)

	viteInfo := InspectFolder(viteDir, "Frontend App", "")
	if viteInfo.Template != "node" || viteInfo.NodePort != "5173" || viteInfo.ProxyTarget != "frontend-app:5173" {
		t.Fatalf("unexpected Vite inspection: %+v", viteInfo)
	}
	if viteInfo.LocalDomain != "frontend-app.localhost" {
		t.Fatalf("expected frontend-app.localhost, got %s", viteInfo.LocalDomain)
	}
	if viteInfo.CreateDB {
		t.Fatalf("expected CreateDB=false for node project")
	}

	ciDir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(ciDir, "public"), 0o755)
	_ = os.WriteFile(filepath.Join(ciDir, "public", "index.php"), []byte("<?php"), 0o644)
	_ = os.WriteFile(filepath.Join(ciDir, "composer.json"), []byte(`{"require":{"php":"^8.3","codeigniter4/framework":"^4.5"}}`), 0o644)

	ciInfo := InspectFolder(ciDir, "mancii", "")
	if ciInfo.Template != "frankenphp" || ciInfo.PHPVersion != "8.3" || ciInfo.DocumentRoot != "public" || ciInfo.ProxyTarget != "mancii:80" {
		t.Fatalf("unexpected CI4 inspection: %+v", ciInfo)
	}

	ancientDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(ancientDir, "composer.json"), []byte(`{"require":{"php":"5.6.*"}}`), 0o644)
	ancientInfo := InspectFolder(ancientDir, "legacy-erp", "")
	if ancientInfo.Template != "php-ancient" || ancientInfo.ProxyTarget != "legacy-erp:80" {
		t.Fatalf("expected php-ancient on legacy-erp:80, got %+v", ancientInfo)
	}

	fpmInfo := InspectFolder(t.TempDir(), "classic-app", "php-fpm")
	if fpmInfo.ProxyTarget != "classic-app-nginx:80" {
		t.Fatalf("expected classic-app-nginx:80, got %s", fpmInfo.ProxyTarget)
	}
}

func TestNonInvasiveAdoptLeavesRepoUntouchedAndSupportsPHPSwitch(t *testing.T) {
	t.Setenv("DAMP_TLD", "test")
	runtimeRoot := t.TempDir()
	t.Setenv("DAMP_RUNTIME_DIR", runtimeRoot)

	// Fake core dir with templates
	coreDir := t.TempDir()
	for _, tpl := range []string{"frankenphp", "php-legacy", "php-ancient", "php-fpm", "node"} {
		_ = os.MkdirAll(filepath.Join(coreDir, "templates", tpl), 0o755)
	}
	_ = os.WriteFile(filepath.Join(coreDir, ".env"), []byte("DAMP_TLD=test\nDAMP_ADAPTIVE_MODE=eco\n"), 0o644)

	// Existing client Laravel/PHP repo with ONLY composer.json and public/index.php
	repoDir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(repoDir, "public"), 0o755)
	_ = os.WriteFile(filepath.Join(repoDir, "public", "index.php"), []byte("<?php echo 'hello';"), 0o644)
	_ = os.WriteFile(filepath.Join(repoDir, "composer.json"), []byte(`{"require":{"php":"^8.3","laravel/framework":"^11.0"}}`), 0o644)

	cc := NewConfigClient(coreDir)
	createDB := false
	res, err := cc.CreateProject(CreateProjectRequest{
		Name:     "client-portal",
		Template: "frankenphp",
		Path:     repoDir,
		CreateDB: &createDB,
	}, nil, nil, false)
	if err != nil {
		t.Fatalf("CreateProject error: %v", err)
	}
	if res.RuntimeMode != "non-invasive" || res.ExecutionMode != "native" {
		t.Fatalf("expected non-invasive + native execution mode by default, got runtime=%s exec=%s", res.RuntimeMode, res.ExecutionMode)
	}

	// Verify ZERO Docker/DAMP files were added to the user's git repo!
	for _, forbidden := range []string{"Dockerfile", "docker-compose.yml", "Caddyfile", "Dampfile", "nginx.conf"} {
		if fileExists(filepath.Join(repoDir, forbidden)) {
			t.Fatalf("Non-Invasive mode polluted user repo with %s!", forbidden)
		}
	}

	// Verify runtime files exist under DAMP_RUNTIME_DIR/projects/client-portal
	niCompose := filepath.Join(runtimeRoot, "projects", "client-portal", "docker-compose.yml")
	composeRaw, err := os.ReadFile(niCompose)
	if err != nil {
		t.Fatalf("expected non-invasive compose at %s: %v", niCompose, err)
	}
	// Must mount resolved repoDir -> /app and apply Eco adaptive limits (256m, restart: "no")
	if !strings.Contains(string(composeRaw), res.Path+":/app") || !strings.Contains(string(composeRaw), "mem_limit: 256m") {
		t.Fatalf("unexpected non-invasive compose contents:\n%s", string(composeRaw))
	}

	// Verify dual-domain Caddyfile (<name>.test, <name>.localhost)
	caddyRoute, err := os.ReadFile(filepath.Join(coreDir, "caddy", "projects.d", "client-portal.caddy"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(caddyRoute), "client-portal.test, client-portal.localhost") {
		t.Fatalf("expected dual .test + .localhost route, got:\n%s", string(caddyRoute))
	}

	// 1-Click MAMP PHP Switch + Native <-> Docker toggle
	entry74, err := cc.SwitchProjectRuntime(context.Background(), "client-portal", "7.4", "", "", nil, false)
	if err != nil {
		t.Fatalf("SwitchProjectRuntime(7.4) error: %v", err)
	}
	if entry74.Template != "php-legacy" || entry74.PHPVersion != "7.4" {
		t.Fatalf("expected php-legacy 7.4, got %+v", entry74)
	}
	caddy74, _ := os.ReadFile(filepath.Join(coreDir, "caddy", "projects.d", "client-portal.caddy"))
	if !strings.Contains(string(caddy74), "client-portal-nginx:80") {
		t.Fatalf("expected Caddy upstream updated to client-portal-nginx:80 for php-legacy:\n%s", string(caddy74))
	}

	entryDocker, err := cc.SwitchProjectRuntime(context.Background(), "client-portal", "8.4", "", "docker", nil, false)
	if err != nil || entryDocker.ExecutionMode != "docker" {
		t.Fatalf("SwitchProjectRuntime(docker) = %+v, err=%v", entryDocker, err)
	}

	entry84, err := cc.SwitchProjectRuntime(context.Background(), "client-portal", "8.4", "", "native", nil, false)
	if err != nil {
		t.Fatalf("SwitchProjectRuntime(8.4, native) error: %v", err)
	}
	if entry84.Template != "frankenphp" || entry84.PHPVersion != "8.4" || entry84.ExecutionMode != "native" {
		t.Fatalf("expected frankenphp 8.4 native, got %+v", entry84)
	}
	df84, _ := os.ReadFile(filepath.Join(runtimeRoot, "projects", "client-portal", "Dockerfile"))
	if !strings.Contains(string(df84), "FROM dunglas/frankenphp:1-php8.4") {
		t.Fatalf("expected Dockerfile upgraded to php8.4:\n%s", string(df84))
	}

	// Optional Eject into repo
	if _, err := cc.EjectProject(context.Background(), "client-portal", nil); err != nil {
		t.Fatalf("EjectProject error: %v", err)
	}
	if !fileExists(filepath.Join(repoDir, "docker-compose.yml")) || !fileExists(filepath.Join(repoDir, "Dampfile")) {
		t.Fatalf("expected EjectProject to write docker-compose.yml and Dampfile into repo")
	}
}
