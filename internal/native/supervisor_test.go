package native

import (
	"os"
	"runtime"
	"strings"
	"testing"

	"github.com/sistematlan/damp/internal/runtimes"
)

func TestBuildMasterCaddyfileCombinesNativePHPNodeAndDocker(t *testing.T) {
	mgr := runtimes.NewManager(t.TempDir())
	sup := NewSupervisor(mgr)

	webItem := runtimes.Item{
		ID:          "frankenphp",
		Installed:   true,
		EmbeddedPHP: "8.4",
	}
	routes := []Route{
		{
			Name:          "mancii",
			Domain:        "mancii.test",
			LocalDomain:   "mancii.localhost",
			ExecutionMode: "native",
			Template:      "frankenphp",
			PHPVersion:    "8.4",
			Path:          "/Users/dev/mancii",
			DocumentRoot:  "public",
		},
		{
			Name:          "holanda",
			Domain:        "holanda.test",
			LocalDomain:   "holanda.localhost",
			ExecutionMode: "native",
			Template:      "php-fpm",
			PHPVersion:    "8.2",
			Path:          "/Users/dev/holanda",
			DocumentRoot:  "public",
		},
		{
			Name:          "tlanex-app",
			Domain:        "tlanex-app.test",
			LocalDomain:   "tlanex-app.localhost",
			ExecutionMode: "native",
			Template:      "node",
			UpstreamAddr:  "127.0.0.1:15320",
		},
	}
	fpmSockets := map[string]string{
		"8.2": "unix//tmp/php-8.2.sock",
	}

	cf := sup.buildMasterCaddyfile(webItem, routes, fpmSockets, "127.0.0.1", "test", 9200, true)
	checks := []string{
		"frankenphp {\n\t\tnum_threads 2\n\t}",
		"bind 127.0.0.1",
		"damp.test, damp.localhost",
		"mancii.test, mancii.localhost",
		"\tphp_server",
		"holanda.test, holanda.localhost",
		"\tphp_fastcgi unix//tmp/php-8.2.sock",
		"tlanex-app.test, tlanex-app.localhost",
		"\treverse_proxy 127.0.0.1:15320",
	}
	for _, want := range checks {
		if !strings.Contains(cf, want) {
			t.Fatalf("generated Caddyfile missing %q:\n%s", want, cf)
		}
	}
	if !strings.Contains(cf, "pma.test, pma.localhost") {
		t.Fatalf("generated Caddyfile missing pma route:\n%s", cf)
	}
}

func TestSpawnLockedDetectsImmediateStartupCrashAndReapsZombie(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix sh failure probe")
	}
	mgr := runtimes.NewManager(t.TempDir())
	sup := NewSupervisor(mgr)

	sup.mu.Lock()
	_, err := sup.spawnLocked("crash-probe", "/bin/sh", []string{"-c", "echo 'address already in use :8443' >&2; exit 1"}, t.TempDir(), os.Environ())
	sup.mu.Unlock()

	if err == nil {
		t.Fatal("expected spawnLocked to return error when process crashes immediately on startup")
	}
	if !strings.Contains(err.Error(), "address already in use :8443") {
		t.Fatalf("expected error to surface recent log tail, got: %v", err)
	}
	if sup.IsRunning("crash-probe") {
		t.Fatal("expected crashed process not to be reported as running")
	}
}
