package runtimes

import (
	"testing"
)

func TestMatchStaticPHPAssetURL(t *testing.T) {
	sample := []byte(`
		<a href="php-8.2.25-fpm-macos-aarch64.tar.gz">8.2.25</a>
		<a href="php-8.2.26-fpm-macos-aarch64.tar.gz">8.2.26</a>
		<a href="php-8.2.26-cli-macos-aarch64.tar.gz">8.2.26 cli</a>
	`)
	got := matchStaticPHPAssetURL(sample, "8.2", "fpm", "macos", "aarch64")
	want := "https://dl.static-php.dev/static-php-cli/common/php-8.2.26-fpm-macos-aarch64.tar.gz"
	if got != want {
		t.Fatalf("matchStaticPHPAssetURL() = %q, want %q", got, want)
	}
}

func TestDiscoverFindsHostOrDampRuntimes(t *testing.T) {
	mgr := NewManager(t.TempDir())
	items := mgr.Discover()
	if len(items) < 6 {
		t.Fatalf("expected at least 6 runtime inventory entries, got %d", len(items))
	}
}
