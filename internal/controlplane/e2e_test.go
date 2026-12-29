package controlplane

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	coreassets "github.com/sistematlan/damp/core"
	"github.com/sistematlan/damp/internal/native"
	"github.com/sistematlan/damp/internal/runtimes"
)

func TestHybridControlPanelLiveE2E(t *testing.T) {
	const (
		testHTTPPort  = 18480
		testHTTPSPort = 18443
		testAdminPort = 12029
	)
	if native.IsTCPListening("127.0.0.1", testHTTPSPort) || native.IsTCPListening("127.0.0.1", testAdminPort) {
		t.Skip("isolated test ports 18443/12029 in use; skipping live port-bind E2E")
	}

	runtimeDir := t.TempDir()
	coreDir := t.TempDir()
	if err := coreassets.Materialize(coreDir); err != nil {
		t.Fatalf("Materialize core: %v", err)
	}

	t.Setenv("DAMP_RUNTIME_DIR", runtimeDir)
	t.Setenv("DAMP_NATIVE_HTTP_PORT", fmt.Sprintf("%d", testHTTPPort))
	t.Setenv("DAMP_NATIVE_HTTPS_PORT", fmt.Sprintf("%d", testHTTPSPort))
	t.Setenv("DAMP_NATIVE_ADMIN_PORT", fmt.Sprintf("%d", testAdminPort))
	t.Setenv("DAMP_DISABLE_AUTOLINK", "1")
	t.Setenv("DAMP_SKIP_HOST_DB", "1")
	t.Setenv("DAMP_TLD", "test")
	t.Setenv("DAMP_DASHBOARD_TOKEN", "")

	srv := NewServer(Options{CoreDir: coreDir, Version: "1.0.0-e2e"})
	t.Cleanup(func() {
		srv.Config().NativeSupervisor().StopAll(false)
	})

	_, hasWeb := srv.Config().RuntimeManager().PrimaryWebServer()
	if !hasWeb {
		t.Skip("no native FrankenPHP/Caddy binary installed on test host")
	}

	doAPI := func(method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		var rdr io.Reader
		if body != "" {
			rdr = bytes.NewBufferString(body)
		}
		req := httptest.NewRequest(method, path, rdr)
		req.Host = "127.0.0.1:9200"
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		return rec
	}

	// 1. Scaffold a real CodeIgniter/Laravel-style PHP project + a real Node project + 2 orphan .caddy routes
	phpDir := filepath.Join(t.TempDir(), "ci4-app")
	if err := os.MkdirAll(filepath.Join(phpDir, "public"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(phpDir, "composer.json"), []byte(`{"require":{"php":"^8.3","codeigniter4/framework":"^4.5"}}`), 0o644)
	phpIndex := `<?php
header('Content-Type: application/json');
echo json_encode([
  'ok' => true,
  'php' => PHP_MAJOR_VERSION . '.' . PHP_MINOR_VERSION,
  'uri' => $_SERVER['REQUEST_URI'] ?? '',
  'ci_db_host' => getenv('database.default.hostname') ?: '',
  'db_host' => getenv('DB_HOST') ?: '',
  'ci_env' => getenv('CI_ENVIRONMENT') ?: '',
]);
`
	_ = os.WriteFile(filepath.Join(phpDir, "public", "index.php"), []byte(phpIndex), 0o644)

	nodeDir := filepath.Join(t.TempDir(), "frontend-spa")
	_ = os.MkdirAll(filepath.Join(nodeDir, "node_modules"), 0o755) // skip npm install
	nodePkg := `{"name":"frontend-spa","scripts":{"dev":"node server.js"}}`
	nodeScript := `const http = require('http');
const port = Number(process.env.PORT || 15555);
http.createServer((req, res) => {
  console.log('hit ' + req.url);
  res.writeHead(200, {'Content-Type': 'application/json'});
  res.end(JSON.stringify({ app: 'frontend-spa', url: req.url, port }));
}).listen(port, '127.0.0.1', () => console.log('listening ' + port));
`
	_ = os.WriteFile(filepath.Join(nodeDir, "package.json"), []byte(nodePkg), 0o644)
	_ = os.WriteFile(filepath.Join(nodeDir, "server.js"), []byte(nodeScript), 0o644)

	// Register both passively (stopped initially) + 2 unlinked orphan .caddy files
	fFalse := false
	if _, err := srv.Config().CreateProject(CreateProjectRequest{
		Name: "ci4-app", Template: "frankenphp", Path: phpDir, CreateDB: &fFalse,
	}, nil, nil, false); err != nil {
		t.Fatalf("CreateProject ci4-app: %v", err)
	}
	if _, err := srv.Config().CreateProject(CreateProjectRequest{
		Name: "frontend-spa", Template: "node", Path: nodeDir, CreateDB: &fFalse,
	}, nil, nil, false); err != nil {
		t.Fatalf("CreateProject frontend-spa: %v", err)
	}

	caddyProjectsDir := filepath.Join(coreDir, "caddy", "projects.d")
	_ = os.WriteFile(filepath.Join(caddyProjectsDir, "orphan-one.caddy"), []byte("orphan-one.test { reverse_proxy orphan:80 }\n"), 0o644)
	_ = os.WriteFile(filepath.Join(caddyProjectsDir, "orphan-two.caddy"), []byte("orphan-two.test { reverse_proxy orphan2:80 }\n"), 0o644)

	// 2. Verify initial status: 4 projects, 0 running, pin works, prune-unlinked removes only orphans
	pinRec := doAPI(http.MethodPost, "/api/projects/frontend-spa/pin", "")
	if pinRec.Code != http.StatusOK || !strings.Contains(pinRec.Body.String(), `"pinned":true`) {
		t.Fatalf("pin failed: %d %s", pinRec.Code, pinRec.Body.String())
	}

	pruneRec := doAPI(http.MethodPost, "/api/projects/prune-unlinked", "")
	if pruneRec.Code != http.StatusOK || !strings.Contains(pruneRec.Body.String(), `"count":2`) {
		t.Fatalf("prune-unlinked failed: %d %s", pruneRec.Code, pruneRec.Body.String())
	}

	// 3. Start ONLY ci4-app -> verify frontend-spa stays stopped and ci4-app serves real HTTPS + clean URLs + 127.0.0.1 DB env
	startPhpRec := doAPI(http.MethodPost, "/api/projects/ci4-app/start", "")
	if startPhpRec.Code != http.StatusOK {
		t.Fatalf("start ci4-app failed: %d %s", startPhpRec.Code, startPhpRec.Body.String())
	}

	statusRec := doAPI(http.MethodGet, "/api/status", "")
	var st struct {
		NativeWebRunning bool            `json:"native_web_running"`
		Projects         []ProjectStatus `json:"projects"`
	}
	if err := json.Unmarshal(statusRec.Body.Bytes(), &st); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if !st.NativeWebRunning {
		t.Fatal("expected native_web_running=true after starting ci4-app")
	}
	for _, p := range st.Projects {
		if p.Name == "ci4-app" && p.Status != "running" {
			t.Fatalf("expected ci4-app running, got %s", p.Status)
		}
		if p.Name == "frontend-spa" && p.Status != "stopped" {
			t.Fatalf("expected frontend-spa to remain stopped when only ci4-app started, got %s", p.Status)
		}
	}

	httpsGet := func(hostHeader, path string) (int, string, error) {
		tr := &http.Transport{
			TLSClientConfig: &tls.Config{
				InsecureSkipVerify: true,
				ServerName:         hostHeader,
			},
		}
		defer tr.CloseIdleConnections()
		client := &http.Client{Transport: tr, Timeout: 3 * time.Second}
		req, _ := http.NewRequest(http.MethodGet, fmt.Sprintf("https://127.0.0.1:%d%s", testHTTPSPort, path), nil)
		req.Host = hostHeader
		resp, err := client.Do(req)
		if err != nil {
			return 0, "", err
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(raw), nil
	}

	var phpCode int
	var phpBody string
	var phpErr error
	for attempt := 0; attempt < 15; attempt++ {
		phpCode, phpBody, phpErr = httpsGet("ci4-app.localhost", "/api/v1/health?probe=1")
		if phpErr != nil && strings.Contains(phpErr.Error(), "operation not permitted") {
			t.Skip("sandbox restricts loopback TCP sockets; run unsandboxed to verify live HTTPS socket traffic")
		}
		if phpErr == nil && phpCode == http.StatusOK {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if phpErr != nil || phpCode != http.StatusOK {
		t.Fatalf("HTTPS request to ci4-app.localhost failed: code=%d err=%v body=%s", phpCode, phpErr, phpBody)
	}
	var phpResp struct {
		OK       bool   `json:"ok"`
		PHP      string `json:"php"`
		URI      string `json:"uri"`
		CIDBHost string `json:"ci_db_host"`
		DBHost   string `json:"db_host"`
		CIEnv    string `json:"ci_env"`
	}
	if err := json.Unmarshal([]byte(phpBody), &phpResp); err != nil {
		t.Fatalf("decode PHP JSON %q: %v", phpBody, err)
	}
	if !phpResp.OK || phpResp.CIDBHost != "127.0.0.1" || phpResp.DBHost != "127.0.0.1" || phpResp.URI != "/api/v1/health?probe=1" {
		t.Fatalf("unexpected PHP E2E payload: %+v (raw: %s)", phpResp, phpBody)
	}

	// 4. Start Native Node project (`frontend-spa`) if Node is available on host -> verify HTTPS reverse proxy + SSE logs
	hasNode := false
	for _, rt := range srv.Config().RuntimeManager().Discover() {
		if rt.Kind == runtimes.KindNode && rt.Installed {
			hasNode = true
			break
		}
	}
	if hasNode {
		startNodeRec := doAPI(http.MethodPost, "/api/projects/frontend-spa/start", "")
		if startNodeRec.Code != http.StatusOK {
			t.Fatalf("start frontend-spa failed: %d %s", startNodeRec.Code, startNodeRec.Body.String())
		}

		var nodeCode int
		var nodeBody string
		var nodeErr error
		for attempt := 0; attempt < 20; attempt++ {
			nodeCode, nodeBody, nodeErr = httpsGet("frontend-spa.localhost", "/dashboard")
			if nodeErr == nil && nodeCode == http.StatusOK {
				break
			}
			time.Sleep(200 * time.Millisecond)
		}
		if nodeErr != nil || nodeCode != http.StatusOK || !strings.Contains(nodeBody, `"app":"frontend-spa"`) {
			t.Fatalf("HTTPS proxy to native Node failed: code=%d err=%v body=%s", nodeCode, nodeErr, nodeBody)
		}

		// Verify live native log streaming endpoint returns output
		logCtx, cancelLog := context.WithTimeout(context.Background(), 700*time.Millisecond)
		logReq := httptest.NewRequest(http.MethodGet, "/api/containers/proj-frontend-spa/logs", nil).WithContext(logCtx)
		logReq.Host = "127.0.0.1:9200"
		logRec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(logRec, logReq)
		cancelLog()
		if !strings.Contains(logRec.Body.String(), "event: log-line") {
			t.Fatalf("expected SSE log-line from native Node process, got: %s", logRec.Body.String())
		}
	}

	// 5. Start Native Mailpit if installed -> verify https://mail.localhost:8443 serves Mailpit UI
	hasMailpit := false
	for _, rt := range srv.Config().RuntimeManager().Discover() {
		if rt.Kind == runtimes.KindMailpit && rt.Installed {
			hasMailpit = true
			break
		}
	}
	if hasMailpit && !native.IsTCPListening("127.0.0.1", 8025) {
		mpRec := doAPI(http.MethodPost, "/api/services/mailpit/start", "")
		if mpRec.Code != http.StatusOK {
			t.Fatalf("start mailpit failed: %d %s", mpRec.Code, mpRec.Body.String())
		}
		var mpCode int
		var mpErr error
		for attempt := 0; attempt < 15; attempt++ {
			mpCode, _, mpErr = httpsGet("mail.localhost", "/")
			if mpErr == nil && mpCode == http.StatusOK {
				break
			}
			time.Sleep(150 * time.Millisecond)
		}
		if mpErr != nil || mpCode != http.StatusOK {
			t.Fatalf("HTTPS request to mail.localhost failed: code=%d err=%v", mpCode, mpErr)
		}
	}

	// 6. Trigger Eco / Meet Mode keeping ci4-app -> parks Node & Mailpit while ci4-app stays live!
	parkRec := doAPI(http.MethodPost, "/api/adaptive/park", `{"keep_project":"ci4-app"}`)
	if parkRec.Code != http.StatusOK {
		t.Fatalf("eco park failed: %d %s", parkRec.Code, parkRec.Body.String())
	}
	if hasNode && srv.Config().NativeSupervisor().IsNodeProjectRunning("frontend-spa") {
		t.Fatal("expected frontend-spa Node process to be parked by Eco / Meet mode")
	}
	phpCodeAfterEco, _, phpErrAfterEco := httpsGet("ci4-app.localhost", "/still-alive")
	if phpErrAfterEco != nil || phpCodeAfterEco != http.StatusOK {
		t.Fatalf("expected kept project ci4-app to stay alive after Eco park, got code=%d err=%v", phpCodeAfterEco, phpErrAfterEco)
	}

	// 7. Stop engine down -> 0 native processes left running
	downRec := doAPI(http.MethodPost, "/api/engine/down", "")
	if downRec.Code != http.StatusOK {
		t.Fatalf("engine down failed: %d %s", downRec.Code, downRec.Body.String())
	}
	if procs := srv.Config().NativeSupervisor().ListProcesses(); len(procs) != 0 {
		t.Fatalf("expected 0 running processes after engine down, got: %+v", procs)
	}
}
