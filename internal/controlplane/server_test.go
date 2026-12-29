package controlplane

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIsLocalOriginIncludesLocalhostAndWails(t *testing.T) {
	t.Setenv("DAMP_TLD", "test")
	t.Setenv("DAMP_DOMAIN", "damp.test")

	tests := []struct {
		origin  string
		allowed bool
	}{
		{"", true},
		{"https://damp.test", true},
		{"https://damp.localhost", true},
		{"http://wails.localhost", true},
		{"wails://wails.localhost:34115", true},
		{"http://localhost:9200", true},
		{"http://127.0.0.1:9200", true},
		{"http://[::1]:9200", true},
		{"https://example.com", false},
		{"https://evil-damp.test", false},
		{"javascript:alert(1)", false},
	}
	for _, tt := range tests {
		if got := isLocalOrigin(tt.origin); got != tt.allowed {
			t.Errorf("isLocalOrigin(%q) = %v, want %v", tt.origin, got, tt.allowed)
		}
	}
}

func TestSecurityMiddlewareAndAdaptiveModeEndpoint(t *testing.T) {
	coreDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(coreDir, ".env"), []byte("DAMP_TLD=test\nDAMP_ADAPTIVE_MODE=auto\n"), 0o644)
	t.Setenv("DAMP_TLD", "test")
	t.Setenv("DAMP_DASHBOARD_TOKEN", "")

	srv := NewServer(Options{CoreDir: coreDir, Version: "1.0.0-test"})

	// 1. Foreign Host header (DNS rebinding) rejected
	rebindReq := httptest.NewRequest(http.MethodGet, "/api/status", nil)
	rebindReq.Host = "attacker.com"
	rebindRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rebindRec, rebindReq)
	if rebindRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for DNS rebinding Host, got %d", rebindRec.Code)
	}

	// 2. Switching Adaptive Mode via POST /api/adaptive/mode works offline without crashing
	body := bytes.NewBufferString(`{"mode":"eco"}`)
	modeReq := httptest.NewRequest(http.MethodPost, "/api/adaptive/mode", body)
	modeReq.Host = "damp.localhost"
	modeReq.Header.Set("Origin", "https://damp.localhost")
	modeRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(modeRec, modeReq)
	if modeRec.Code != http.StatusOK {
		t.Fatalf("expected 200 from /api/adaptive/mode, got %d: %s", modeRec.Code, modeRec.Body.String())
	}
	var resp struct {
		ResolvedTier string `json:"resolved_tier"`
	}
	if err := json.Unmarshal(modeRec.Body.Bytes(), &resp); err != nil || resp.ResolvedTier != "eco" {
		t.Fatalf("expected resolved_tier=eco, got %s (%v)", modeRec.Body.String(), err)
	}

	// 3. Host open rejects unregistered arbitrary paths
	openReq := httptest.NewRequest(http.MethodPost, "/api/host/open", bytes.NewBufferString(`{"project":"nonexistent","target":"folder"}`))
	openReq.Host = "127.0.0.1:9200"
	openRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(openRec, openReq)
	if openRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unregistered project in /api/host/open, got %d", openRec.Code)
	}

	// 4. Static web assets disable browser/WKWebView caching so fresh UI builds always run
	indexReq := httptest.NewRequest(http.MethodGet, "/", nil)
	indexReq.Host = "127.0.0.1:9200"
	indexRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(indexRec, indexReq)
	if indexRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on /, got %d", indexRec.Code)
	}
	if cc := indexRec.Header().Get("Cache-Control"); !strings.Contains(cc, "no-store") {
		t.Fatalf("expected Cache-Control no-store on embedded UI, got %q", cc)
	}
	if !strings.Contains(indexRec.Body.String(), "toast-root") {
		t.Fatalf("expected embedded index.html to include #toast-root")
	}

	// 5. Runtime switch on an unlinked project returns 428 Precondition Required (triggering Link Folder modal)
	caddyDir := filepath.Join(coreDir, "caddy", "projects.d")
	_ = os.MkdirAll(caddyDir, 0o755)
	_ = os.WriteFile(filepath.Join(caddyDir, "unlinked-app.caddy"), []byte("unlinked-app.test, unlinked-app.localhost {\n  reverse_proxy unlinked-app:80\n}\n"), 0o644)

	rtReq := httptest.NewRequest(http.MethodPost, "/api/projects/unlinked-app/runtime", bytes.NewBufferString(`{"execution_mode":"native"}`))
	rtReq.Host = "127.0.0.1:9200"
	rtRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rtRec, rtReq)
	if rtRec.Code != http.StatusPreconditionRequired {
		t.Fatalf("expected 428 Precondition Required for unlinked project runtime switch, got %d: %s", rtRec.Code, rtRec.Body.String())
	}

	// 6. File path in registry.json (e.g. ".../api/Caddyfile") heals automatically to its parent directory
	projDir := filepath.Join(t.TempDir(), "veteripro", "api")
	_ = os.MkdirAll(filepath.Join(projDir, "public"), 0o755)
	_ = os.WriteFile(filepath.Join(projDir, "public", "index.php"), []byte("<?php echo 'ok';"), 0o644)
	caddyFile := filepath.Join(projDir, "Caddyfile")
	_ = os.WriteFile(caddyFile, []byte(":80"), 0o644)
	_ = srv.Config().RegisterProject("veteripro-api", caddyFile, "")

	projects, err := srv.Config().ListProjectsWithContainers(nil)
	if err != nil {
		t.Fatalf("ListProjectsWithContainers error: %v", err)
	}
	foundHealed := false
	for _, p := range projects {
		if p.Name == "veteripro-api" {
			foundHealed = true
			if p.Health != "ok" || p.Path != projDir {
				t.Fatalf("expected veteripro-api path healed to %q with health=ok, got path=%q health=%q", projDir, p.Path, p.Health)
			}
		}
	}
	if !foundHealed {
		t.Fatal("expected veteripro-api in project list")
	}
}
