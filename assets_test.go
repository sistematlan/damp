package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMaterializeEmbeddedCoreCreatesStandaloneStack(t *testing.T) {
	dest := t.TempDir()
	if err := MaterializeEmbeddedCore(dest); err != nil {
		t.Fatalf("MaterializeEmbeddedCore() error = %v", err)
	}

	required := []string{
		"docker-compose.yml",
		".env",
		"caddy/Caddyfile",
		"mysql/low-memory.cnf",
		"templates/frankenphp",
		"templates/node",
		"templates/php-fpm",
		"templates/php-legacy",
		"templates/php-ancient",
		"templates/wordpress",
	}
	for _, rel := range required {
		if _, err := os.Stat(filepath.Join(dest, rel)); err != nil {
			t.Fatalf("expected materialized %s in standalone core dir: %v", rel, err)
		}
	}
}
