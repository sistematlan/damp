package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestIsLocalOrigin(t *testing.T) {
	t.Setenv("DAMP_TLD", "test")
	t.Setenv("DAMP_DOMAIN", "damp.test")

	tests := []struct {
		origin  string
		allowed bool
	}{
		{"", true},
		{"https://damp.test", true},
		{"http://damp.test", true},
		{"https://damp.localhost", true},
		{"http://localhost:9200", true},
		{"http://127.0.0.1:9000", true},
		{"http://[::1]:9000", true},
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

func TestSecurityMiddlewareBlocksDNSRebindingAndForeignOrigins(t *testing.T) {
	t.Setenv("DAMP_TLD", "test")
	t.Setenv("DAMP_DASHBOARD_TOKEN", "")

	okHandler := securityMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	// 1. Legitimate POST from https://damp.test must succeed
	req := httptest.NewRequest(http.MethodPost, "/api/services/redis/start", nil)
	req.Host = "damp.test"
	req.Header.Set("Origin", "https://damp.test")
	rec := httptest.NewRecorder()
	okHandler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for legitimate damp.test POST, got %d", rec.Code)
	}

	// 2. Foreign Host header (DNS rebinding) must be rejected even with empty Origin
	rebindReq := httptest.NewRequest(http.MethodGet, "/api/browse", nil)
	rebindReq.Host = "attacker.com"
	rebindRec := httptest.NewRecorder()
	okHandler.ServeHTTP(rebindRec, rebindReq)
	if rebindRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for DNS rebinding Host, got %d", rebindRec.Code)
	}

	// 3. Token enforcement when DAMP_DASHBOARD_TOKEN is set
	t.Setenv("DAMP_DASHBOARD_TOKEN", "secret-homelab-token")
	noTokenReq := httptest.NewRequest(http.MethodGet, "/api/status", nil)
	noTokenReq.Host = "damp.test"
	noTokenRec := httptest.NewRecorder()
	okHandler.ServeHTTP(noTokenRec, noTokenReq)
	if noTokenRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 when token missing, got %d", noTokenRec.Code)
	}

	withTokenReq := httptest.NewRequest(http.MethodGet, "/api/status", nil)
	withTokenReq.Host = "damp.test"
	withTokenReq.Header.Set("X-Damp-Token", "secret-homelab-token")
	withTokenRec := httptest.NewRecorder()
	okHandler.ServeHTTP(withTokenRec, withTokenReq)
	if withTokenRec.Code != http.StatusOK {
		t.Fatalf("expected 200 when valid token supplied, got %d", withTokenRec.Code)
	}
}
