package controlplane

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestEvaluateMigrationBannerAndEndpoints(t *testing.T) {
	runtimeDir := t.TempDir()
	coreDir := t.TempDir()
	t.Setenv("DAMP_RUNTIME_DIR", runtimeDir)
	t.Setenv("DAMP_DISABLE_AUTOLINK", "1")
	t.Setenv("DAMP_TLD", "test")

	srv := NewServer(Options{CoreDir: coreDir, Version: "1.0.0-test"})
	cc := srv.Config()

	// 1. Fresh install with only non-invasive project & no Docker containers -> no banner
	freshBanner := cc.EvaluateMigrationBanner(false, nil, []ProjectStatus{
		{Name: "fresh-app", RuntimeMode: "non-invasive", ExecutionMode: "native", Path: "/tmp/fresh"},
	})
	if freshBanner.ShowBanner {
		t.Fatal("expected ShowBanner=false on fresh non-invasive install")
	}

	// 2. Existing v0.8/v0.9 repo-mode project while Docker is stopped -> offers migration banner
	repoBanner := cc.EvaluateMigrationBanner(false, nil, []ProjectStatus{
		{Name: "mancii", RuntimeMode: "repo", ExecutionMode: "native", Path: "/tmp/mancii"},
	})
	if !repoBanner.ShowBanner {
		t.Fatal("expected ShowBanner=true when pre-v1.0 in-repo compose projects exist")
	}

	// 3. Running Docker with damp-db + legacy project container -> reports exact legacy containers
	liveBanner := cc.EvaluateMigrationBanner(true, []ContainerInfo{
		{Name: "damp-db", State: "running", IsDamp: true},
		{Name: "damp-caddy", State: "running", IsDamp: true},
		{Name: "mancii", Project: "mancii", State: "exited", IsDamp: false},
	}, []ProjectStatus{
		{Name: "mancii", RuntimeMode: "non-invasive", ExecutionMode: "native", Path: "/tmp/mancii"},
	})
	if !liveBanner.ShowBanner || !liveBanner.HasDockerMySQL || len(liveBanner.LegacyContainers) != 3 {
		t.Fatalf("unexpected live migration banner: %+v", liveBanner)
	}

	// 4. POST /api/migrate (offline, auto_start_docker=false) completes cleanly & suppresses banner
	migReq := httptest.NewRequest(http.MethodPost, "/api/migrate", bytes.NewBufferString(`{"auto_start_docker":false}`))
	migReq.Host = "127.0.0.1:9200"
	migRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(migRec, migReq)
	if migRec.Code != http.StatusOK {
		t.Fatalf("expected 200 from /api/migrate, got %d: %s", migRec.Code, migRec.Body.String())
	}
	var rep MigrationReport
	if err := json.Unmarshal(migRec.Body.Bytes(), &rep); err != nil || rep.CompletedAt == "" {
		t.Fatalf("unexpected migration report: %s (%v)", migRec.Body.String(), err)
	}

	afterComplete := cc.EvaluateMigrationBanner(true, []ContainerInfo{{Name: "damp-db", IsDamp: true}}, nil)
	if afterComplete.ShowBanner || !afterComplete.Completed {
		t.Fatalf("expected banner hidden after completion, got %+v", afterComplete)
	}

	// 5. POST /api/migrate/dismiss on a second runtime dir sets dismissed=true
	t.Setenv("DAMP_RUNTIME_DIR", t.TempDir())
	srv2 := NewServer(Options{CoreDir: t.TempDir(), Version: "1.0.0-test"})
	disReq := httptest.NewRequest(http.MethodPost, "/api/migrate/dismiss", nil)
	disReq.Host = "127.0.0.1:9200"
	disRec := httptest.NewRecorder()
	srv2.Handler().ServeHTTP(disRec, disReq)
	if disRec.Code != http.StatusOK {
		t.Fatalf("expected 200 from /api/migrate/dismiss, got %d", disRec.Code)
	}
	afterDismiss := srv2.Config().EvaluateMigrationBanner(false, nil, []ProjectStatus{
		{Name: "mancii", RuntimeMode: "repo", ExecutionMode: "native", Path: "/tmp/mancii"},
	})
	if afterDismiss.ShowBanner || !afterDismiss.Dismissed {
		t.Fatalf("expected banner hidden after dismiss, got %+v", afterDismiss)
	}
}
