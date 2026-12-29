// Package runtimes discovers native host binaries (FrankenPHP, Caddy, multi-version
// PHP-FPM/PHP-CGI, Node/Bun, MySQL/MariaDB, PostgreSQL, Redis, Mailpit) and installs
// standalone static binaries on-demand into `~/.damp/runtimes/` so DAMP runs with
// zero Docker dependency out of the box.
package runtimes

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

// Kind categorizes a runtime component.
type Kind string

const (
	KindWeb     Kind = "web"      // FrankenPHP or Caddy
	KindPHP     Kind = "php"      // PHP 7.4, 8.1, 8.2, 8.3, 8.4, 8.5
	KindNode    Kind = "node"     // Node.js / Bun
	KindMySQL   Kind = "mysql"    // Native MySQL / MariaDB
	KindPG      Kind = "postgres" // Native PostgreSQL
	KindRedis   Kind = "redis"    // Native Redis
	KindMailpit Kind = "mailpit"  // Native Mailpit single binary
)

// Item describes a discovered or downloadable runtime binary.
type Item struct {
	ID          string `json:"id"`           // e.g. "frankenphp", "php@8.4", "php@8.2", "node", "mysql", "mailpit"
	Kind        Kind   `json:"kind"`         // web, php, node, mysql, postgres, redis, mailpit
	Label       string `json:"label"`        // human name
	Version     string `json:"version"`      // detected version string
	Installed   bool   `json:"installed"`    // available on host or ~/.damp/runtimes
	Source      string `json:"source"`       // "damp", "host", "frankenphp", ""
	BinaryPath  string `json:"binary_path"`  // primary executable path
	FPMPath     string `json:"fpm_path,omitempty"`
	CGIPath     string `json:"cgi_path,omitempty"`
	EmbeddedPHP string `json:"embedded_php,omitempty"` // e.g. "8.4" when FrankenPHP embeds PHP
	Installable bool   `json:"installable"`            // can be downloaded in 1 click into ~/.damp/runtimes
}

// Manager locates and installs native runtimes under `<rootDir>/runtimes`.
type Manager struct {
	rootDir     string
	httpClient  *http.Client
	cacheMu     sync.Mutex
	cachedItems []Item
	cachedAt    time.Time
}

// InvalidateCache clears the cached runtime discovery snapshot so the next
// Discover() call re-scans installed binaries on disk.
func (m *Manager) InvalidateCache() {
	m.cacheMu.Lock()
	m.cachedItems = nil
	m.cachedAt = time.Time{}
	m.cacheMu.Unlock()
}

// NewManager constructs a runtime manager rooted at `~/.damp` (or `DAMP_RUNTIME_DIR`).
func NewManager(rootDir string) *Manager {
	if strings.TrimSpace(rootDir) == "" {
		if env := strings.TrimSpace(os.Getenv("DAMP_RUNTIME_DIR")); env != "" {
			rootDir = env
		} else if home, err := os.UserHomeDir(); err == nil && home != "" {
			rootDir = filepath.Join(home, ".damp")
		} else {
			rootDir = filepath.Join(os.TempDir(), "damp")
		}
	}
	return &Manager{
		rootDir:    filepath.Clean(rootDir),
		httpClient: &http.Client{Timeout: 5 * time.Minute},
	}
}

func (m *Manager) RootDir() string {
	return m.rootDir
}

func (m *Manager) BinDir() string {
	return filepath.Join(m.rootDir, "runtimes", "bin")
}

func (m *Manager) PHPDir(ver string) string {
	return filepath.Join(m.rootDir, "runtimes", "php", ver)
}

func exeName(base string) string {
	if runtime.GOOS == "windows" {
		return base + ".exe"
	}
	return base
}

// Discover scans `~/.damp/runtimes` and standard OS paths (Homebrew, nvm, fnm,
// Scoop, system PATH) to build a complete inventory of native runtimes.
func (m *Manager) Discover() []Item {
	m.cacheMu.Lock()
	if len(m.cachedItems) > 0 && time.Since(m.cachedAt) < 30*time.Second {
		cp := make([]Item, len(m.cachedItems))
		copy(cp, m.cachedItems)
		m.cacheMu.Unlock()
		return cp
	}
	m.cacheMu.Unlock()

	var items []Item

	// 1. Web & Embedded PHP Engine: FrankenPHP / Caddy
	fpItem := m.detectFrankenPHP()
	items = append(items, fpItem)

	if !fpItem.Installed {
		items = append(items, m.detectCaddy())
	}

	// 2. PHP Versions (8.4, 8.3, 8.2, 8.1, 7.4 + any additional host version like 8.5)
	supportedPHP := []string{"8.4", "8.3", "8.2", "8.1", "7.4"}
	seenPHP := make(map[string]bool)
	for _, ver := range supportedPHP {
		it := m.detectPHPVersion(ver, fpItem)
		items = append(items, it)
		seenPHP[ver] = true
	}
	// Check if default host `php` is a newer minor (e.g. 8.5)
	if hostPHP, ver := detectDefaultHostPHP(); hostPHP != "" && ver != "" && !seenPHP[ver] {
		fpm, cgi := findSiblingFPMAndCGI(hostPHP, ver)
		items = append(items, Item{
			ID:         "php@" + ver,
			Kind:       KindPHP,
			Label:      "PHP " + ver,
			Version:    ver,
			Installed:  fpm != "" || cgi != "" || hostPHP != "",
			Source:     "host",
			BinaryPath: hostPHP,
			FPMPath:    fpm,
			CGIPath:    cgi,
		})
	}

	// 3. Node.js / Bun
	items = append(items, m.detectNode())

	// 4. Native Databases & Cache (MySQL/MariaDB, PostgreSQL, Redis)
	items = append(items, m.detectMySQL())
	items = append(items, m.detectPostgres())
	items = append(items, m.detectRedis())

	// 5. Native Mailpit (single static binary)
	items = append(items, m.detectMailpit())

	m.cacheMu.Lock()
	m.cachedItems = make([]Item, len(items))
	copy(m.cachedItems, items)
	m.cachedAt = time.Now()
	m.cacheMu.Unlock()

	return items
}

// PrimaryWebServer returns the best installed native reverse-proxy / PHP server
// (preferring FrankenPHP since it serves both Caddy SSL and PHP natively).
func (m *Manager) PrimaryWebServer() (Item, bool) {
	fp := m.detectFrankenPHP()
	if fp.Installed {
		return fp, true
	}
	cd := m.detectCaddy()
	if cd.Installed {
		return cd, true
	}
	return Item{}, false
}

// ResolvePHP returns the runtime entry for a requested `major.minor` PHP version,
// falling back cleanly to FrankenPHP's embedded PHP or the closest installed host PHP
// when exact minor isn't installed yet.
func (m *Manager) ResolvePHP(requested string) (Item, bool) {
	fp := m.detectFrankenPHP()
	if requested != "" {
		exact := m.detectPHPVersion(requested, fp)
		if exact.Installed {
			return exact, true
		}
	}
	if fp.Installed && fp.EmbeddedPHP != "" {
		return Item{
			ID:          "php@" + fp.EmbeddedPHP,
			Kind:        KindPHP,
			Label:       "PHP " + fp.EmbeddedPHP + " (FrankenPHP)",
			Version:     fp.EmbeddedPHP,
			Installed:   true,
			Source:      "frankenphp",
			BinaryPath:  fp.BinaryPath,
			EmbeddedPHP: fp.EmbeddedPHP,
		}, true
	}
	for _, it := range m.Discover() {
		if it.Kind == KindPHP && it.Installed {
			return it, true
		}
	}
	return Item{}, false
}

var frankenVerRe = regexp.MustCompile(`FrankenPHP\s+([0-9.]+)\s+PHP\s+([0-9]+\.[0-9]+)`)

func (m *Manager) detectFrankenPHP() Item {
	installable := runtime.GOOS == "darwin" || runtime.GOOS == "linux"
	item := Item{
		ID:          "frankenphp",
		Kind:        KindWeb,
		Label:       "FrankenPHP (Caddy SSL + PHP)",
		Installable: installable,
	}

	dampBin := filepath.Join(m.BinDir(), exeName("frankenphp"))
	candidates := []struct {
		path   string
		source string
	}{
		{dampBin, "damp"},
		{"/opt/homebrew/bin/frankenphp", "host"},
		{"/usr/local/bin/frankenphp", "host"},
	}
	if p, err := exec.LookPath("frankenphp"); err == nil {
		candidates = append(candidates, struct{ path, source string }{p, "host"})
	}

	for _, c := range candidates {
		if !isExecutable(c.path) {
			continue
		}
		out, err := runQuickOutput(c.path, "version")
		if err != nil && out == "" {
			continue
		}
		item.Installed = true
		item.Source = c.source
		item.BinaryPath = c.path
		if match := frankenVerRe.FindStringSubmatch(out); len(match) == 3 {
			item.Version = match[1]
			item.EmbeddedPHP = match[2]
		} else {
			item.Version = "1.x"
			item.EmbeddedPHP = "8.4"
		}
		return item
	}
	return item
}

func (m *Manager) detectCaddy() Item {
	item := Item{
		ID:          "caddy",
		Kind:        KindWeb,
		Label:       "Caddy v2 (Auto-SSL Proxy)",
		Installable: true,
	}
	dampBin := filepath.Join(m.BinDir(), exeName("caddy"))
	candidates := []struct {
		path   string
		source string
	}{
		{dampBin, "damp"},
		{"/opt/homebrew/bin/caddy", "host"},
		{"/usr/local/bin/caddy", "host"},
	}
	if p, err := exec.LookPath("caddy"); err == nil {
		candidates = append(candidates, struct{ path, source string }{p, "host"})
	}
	for _, c := range candidates {
		if !isExecutable(c.path) {
			continue
		}
		out, _ := runQuickOutput(c.path, "version")
		ver := strings.Fields(out)
		v := "2.x"
		if len(ver) > 0 {
			v = strings.TrimPrefix(ver[0], "v")
		}
		item.Installed = true
		item.Source = c.source
		item.BinaryPath = c.path
		item.Version = v
		return item
	}
	return item
}

func (m *Manager) detectPHPVersion(ver string, fp Item) Item {
	installable := (runtime.GOOS == "darwin" || runtime.GOOS == "linux") && (ver == "8.4" || ver == "8.3" || ver == "8.2" || ver == "8.1" || ver == "7.4")
	it := Item{
		ID:          "php@" + ver,
		Kind:        KindPHP,
		Label:       "PHP " + ver,
		Version:     ver,
		Installable: installable,
	}

	// 1. Check ~/.damp/runtimes/php/<ver>/
	pDir := m.PHPDir(ver)
	dampFPM := filepath.Join(pDir, exeName("php-fpm"))
	dampCGI := filepath.Join(pDir, exeName("php-cgi"))
	dampCLI := filepath.Join(pDir, exeName("php"))
	if isExecutable(dampFPM) || isExecutable(dampCGI) {
		it.Installed = true
		it.Source = "damp"
		if isExecutable(dampCLI) {
			it.BinaryPath = dampCLI
		} else if isExecutable(dampFPM) {
			it.BinaryPath = dampFPM
		} else {
			it.BinaryPath = dampCGI
		}
		if isExecutable(dampFPM) {
			it.FPMPath = dampFPM
		}
		if isExecutable(dampCGI) {
			it.CGIPath = dampCGI
		}
		return it
	}

	// 2. If FrankenPHP embeds this exact major.minor (e.g. PHP 8.4), it runs zero-overhead in-process!
	if fp.Installed && fp.EmbeddedPHP == ver {
		it.Installed = true
		it.Source = "frankenphp"
		it.BinaryPath = fp.BinaryPath
		it.EmbeddedPHP = ver
		return it
	}

	// 3. Check Homebrew / Linux / Windows versioned PHP installations
	searchDirs := []string{
		"/opt/homebrew/opt/php@" + ver,
		"/usr/local/opt/php@" + ver,
	}
	// If default Homebrew `php` matches `ver`, include `/opt/homebrew/opt/php`
	if defPHP, defVer := detectDefaultHostPHP(); defPHP != "" && defVer == ver {
		fpm, cgi := findSiblingFPMAndCGI(defPHP, ver)
		if fpm != "" || cgi != "" {
			it.Installed = true
			it.Source = "host"
			it.BinaryPath = defPHP
			it.FPMPath = fpm
			it.CGIPath = cgi
			return it
		}
	}

	for _, d := range searchDirs {
		cli := filepath.Join(d, "bin", "php")
		fpm := filepath.Join(d, "sbin", "php-fpm")
		cgi := filepath.Join(d, "bin", "php-cgi")
		if isExecutable(fpm) || isExecutable(cgi) {
			it.Installed = true
			it.Source = "host"
			it.BinaryPath = cli
			if isExecutable(fpm) {
				it.FPMPath = fpm
			}
			if isExecutable(cgi) {
				it.CGIPath = cgi
			}
			return it
		}
	}

	if runtime.GOOS == "linux" {
		linuxFPM := "/usr/sbin/php-fpm" + ver
		linuxCLI := "/usr/bin/php" + ver
		if isExecutable(linuxFPM) {
			it.Installed = true
			it.Source = "host"
			it.BinaryPath = linuxCLI
			it.FPMPath = linuxFPM
			return it
		}
	}

	return it
}

var phpCliVerRe = regexp.MustCompile(`PHP\s+([0-9]+\.[0-9]+)`)

func detectDefaultHostPHP() (string, string) {
	cands := []string{"/opt/homebrew/bin/php", "/usr/local/bin/php"}
	if p, err := exec.LookPath("php"); err == nil {
		cands = append([]string{p}, cands...)
	}
	for _, p := range cands {
		if !isExecutable(p) {
			continue
		}
		out, _ := runQuickOutput(p, "-v")
		if m := phpCliVerRe.FindStringSubmatch(out); len(m) == 2 {
			return p, m[1]
		}
	}
	return "", ""
}

func findSiblingFPMAndCGI(phpPath, ver string) (fpm, cgi string) {
	binDir := filepath.Dir(phpPath)
	parent := filepath.Dir(binDir)
	for _, cand := range []string{
		filepath.Join(parent, "sbin", exeName("php-fpm")),
		filepath.Join(binDir, exeName("php-fpm")),
		"/opt/homebrew/sbin/php-fpm",
		"/usr/local/sbin/php-fpm",
		"/usr/sbin/php-fpm" + ver,
	} {
		if isExecutable(cand) {
			fpm = cand
			break
		}
	}
	for _, cand := range []string{
		filepath.Join(binDir, exeName("php-cgi")),
		"/opt/homebrew/bin/php-cgi",
		"/usr/local/bin/php-cgi",
	} {
		if isExecutable(cand) {
			cgi = cand
			break
		}
	}
	return fpm, cgi
}

func (m *Manager) detectNode() Item {
	it := Item{
		ID:    "node",
		Kind:  KindNode,
		Label: "Node.js",
	}
	var cands []string
	if p, err := exec.LookPath("node"); err == nil {
		cands = append(cands, p)
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		// Discover latest nvm Node automatically even when GUI launched without shell rc!
		nvmPattern := filepath.Join(home, ".nvm", "versions", "node", "*", "bin", exeName("node"))
		if matches, err := filepath.Glob(nvmPattern); err == nil && len(matches) > 0 {
			sort.Strings(matches)
			cands = append(cands, matches[len(matches)-1])
		}
		cands = append(cands,
			filepath.Join(home, ".volta", "bin", exeName("node")),
			filepath.Join(home, ".local", "share", "fnm", "aliases", "default", "bin", exeName("node")),
		)
	}
	cands = append(cands, "/opt/homebrew/bin/node", "/usr/local/bin/node", "/usr/bin/node")

	for _, p := range cands {
		if !isExecutable(p) {
			continue
		}
		out, _ := runQuickOutput(p, "-v")
		it.Installed = true
		it.Source = "host"
		it.BinaryPath = p
		it.Version = strings.TrimPrefix(strings.TrimSpace(out), "v")
		return it
	}
	return it
}

func (m *Manager) detectMySQL() Item {
	it := Item{
		ID:    "mysql",
		Kind:  KindMySQL,
		Label: "MySQL / MariaDB (Host)",
	}
	cands := []string{
		"/opt/homebrew/opt/mysql@8.4/bin/mysqld",
		"/opt/homebrew/opt/mysql@8.0/bin/mysqld",
		"/opt/homebrew/bin/mysqld",
		"/opt/homebrew/bin/mariadbd",
		"/usr/local/bin/mysqld",
		"/usr/sbin/mysqld",
	}
	if p, err := exec.LookPath("mysqld"); err == nil {
		cands = append([]string{p}, cands...)
	}
	for _, p := range cands {
		if isExecutable(p) {
			out, _ := runQuickOutput(p, "--version")
			ver := "8.x"
			if m := regexp.MustCompile(`Ver\s+([0-9]+\.[0-9]+\.[0-9]+)`).FindStringSubmatch(out); len(m) == 2 {
				ver = m[1]
			}
			it.Installed = true
			it.Source = "host"
			it.BinaryPath = p
			it.Version = ver
			return it
		}
	}
	return it
}

func (m *Manager) detectPostgres() Item {
	it := Item{
		ID:    "postgres",
		Kind:  KindPG,
		Label: "PostgreSQL (Host)",
	}
	cands := []string{
		"/opt/homebrew/opt/postgresql@17/bin/postgres",
		"/opt/homebrew/opt/postgresql@16/bin/postgres",
		"/opt/homebrew/bin/postgres",
		"/usr/local/bin/postgres",
		"/usr/bin/postgres",
	}
	if p, err := exec.LookPath("postgres"); err == nil {
		cands = append([]string{p}, cands...)
	}
	for _, p := range cands {
		if isExecutable(p) {
			out, _ := runQuickOutput(p, "--version")
			fields := strings.Fields(out)
			ver := "16+"
			if len(fields) > 0 {
				ver = fields[len(fields)-1]
			}
			it.Installed = true
			it.Source = "host"
			it.BinaryPath = p
			it.Version = ver
			return it
		}
	}
	return it
}

func (m *Manager) detectRedis() Item {
	it := Item{
		ID:    "redis",
		Kind:  KindRedis,
		Label: "Redis (Host)",
	}
	cands := []string{"/opt/homebrew/bin/redis-server", "/usr/local/bin/redis-server", "/usr/bin/redis-server"}
	if p, err := exec.LookPath("redis-server"); err == nil {
		cands = append([]string{p}, cands...)
	}
	for _, p := range cands {
		if isExecutable(p) {
			it.Installed = true
			it.Source = "host"
			it.BinaryPath = p
			it.Version = "7.x"
			return it
		}
	}
	return it
}

func (m *Manager) detectMailpit() Item {
	it := Item{
		ID:          "mailpit",
		Kind:        KindMailpit,
		Label:       "Mailpit (Native SMTP)",
		Installable: true,
	}
	dampBin := filepath.Join(m.BinDir(), exeName("mailpit"))
	cands := []struct {
		path   string
		source string
	}{
		{dampBin, "damp"},
		{"/opt/homebrew/bin/mailpit", "host"},
		{"/usr/local/bin/mailpit", "host"},
	}
	if p, err := exec.LookPath("mailpit"); err == nil {
		cands = append(cands, struct{ path, source string }{p, "host"})
	}
	for _, c := range cands {
		if isExecutable(c.path) {
			it.Installed = true
			it.Source = c.source
			it.BinaryPath = c.path
			it.Version = "1.x"
			return it
		}
	}
	return it
}

// ── 1-Click Standalone Binary Downloader (`~/.damp/runtimes/`) ──

// Install downloads and extracts a standalone static runtime (`frankenphp`,
// `caddy`, `mailpit`, or `php@8.4` / `php@8.3` / `php@8.2` / `php@8.1` / `php@7.4`)
// into `~/.damp/runtimes/` with zero root privileges or Docker required.
func (m *Manager) Install(ctx context.Context, id string) (Item, error) {
	defer m.InvalidateCache()
	id = strings.ToLower(strings.TrimSpace(id))
	if err := os.MkdirAll(m.BinDir(), 0o755); err != nil {
		return Item{}, err
	}

	switch {
	case id == "frankenphp":
		if err := m.installFrankenPHP(ctx); err != nil {
			return Item{}, err
		}
		return m.detectFrankenPHP(), nil

	case id == "caddy":
		if err := m.installCaddy(ctx); err != nil {
			return Item{}, err
		}
		return m.detectCaddy(), nil

	case id == "mailpit":
		if err := m.installMailpit(ctx); err != nil {
			return Item{}, err
		}
		return m.detectMailpit(), nil

	case strings.HasPrefix(id, "php@"):
		ver := strings.TrimPrefix(id, "php@")
		if err := m.installStaticPHP(ctx, ver); err != nil {
			return Item{}, err
		}
		return m.detectPHPVersion(ver, m.detectFrankenPHP()), nil

	default:
		return Item{}, fmt.Errorf("runtime %q cannot be auto-downloaded (supported: frankenphp, caddy, mailpit, php@8.4, php@8.3, php@8.2, php@8.1, php@7.4)", id)
	}
}

func (m *Manager) installFrankenPHP(ctx context.Context) error {
	var assetName string
	switch runtime.GOOS + "/" + runtime.GOARCH {
	case "darwin/arm64":
		assetName = "frankenphp-mac-arm64"
	case "darwin/amd64":
		assetName = "frankenphp-mac-x86_64"
	case "linux/amd64":
		assetName = "frankenphp-linux-x86_64"
	case "linux/arm64":
		assetName = "frankenphp-linux-aarch64"
	default:
		return fmt.Errorf("FrankenPHP standalone binary is not available on %s/%s; install `caddy` instead", runtime.GOOS, runtime.GOARCH)
	}

	dlURL := "https://github.com/dunglas/frankenphp/releases/latest/download/" + assetName
	dest := filepath.Join(m.BinDir(), "frankenphp")
	if err := m.downloadExecutable(ctx, dlURL, dest); err != nil {
		return fmt.Errorf("download FrankenPHP: %w", err)
	}
	stripMacQuarantine(dest)
	return nil
}

func (m *Manager) installCaddy(ctx context.Context) error {
	osSlug := runtime.GOOS
	if osSlug == "darwin" {
		osSlug = "mac"
	}
	dlURL := fmt.Sprintf("https://caddyserver.com/api/download?os=%s&arch=%s", osSlug, runtime.GOARCH)
	dest := filepath.Join(m.BinDir(), exeName("caddy"))
	if err := m.downloadExecutable(ctx, dlURL, dest); err != nil {
		return fmt.Errorf("download Caddy: %w", err)
	}
	stripMacQuarantine(dest)
	return nil
}

func (m *Manager) installMailpit(ctx context.Context) error {
	relURL := "https://api.github.com/repos/axllent/mailpit/releases/latest"
	raw, err := m.fetchBytes(ctx, relURL)
	if err != nil {
		return fmt.Errorf("query Mailpit release: %w", err)
	}
	var rel struct {
		Assets []struct {
			Name               string `json:"name"`
			BrowserDownloadURL string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.Unmarshal(raw, &rel); err != nil {
		return err
	}
	wantSuffix := fmt.Sprintf("-%s-%s.tar.gz", runtime.GOOS, runtime.GOARCH)
	if runtime.GOOS == "windows" {
		wantSuffix = fmt.Sprintf("-windows-%s.zip", runtime.GOARCH)
	}
	var assetURL string
	for _, a := range rel.Assets {
		if strings.HasSuffix(strings.ToLower(a.Name), wantSuffix) {
			assetURL = a.BrowserDownloadURL
			break
		}
	}
	if assetURL == "" {
		return fmt.Errorf("no Mailpit binary found for %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	archiveBytes, err := m.fetchBytes(ctx, assetURL)
	if err != nil {
		return err
	}
	dest := filepath.Join(m.BinDir(), exeName("mailpit"))
	if strings.HasSuffix(assetURL, ".zip") {
		err = extractBinaryFromZip(archiveBytes, exeName("mailpit"), dest)
	} else {
		err = extractBinaryFromTarGz(archiveBytes, "mailpit", dest)
	}
	if err != nil {
		return err
	}
	stripMacQuarantine(dest)
	return nil
}

// installStaticPHP downloads official static-php-cli (`dl.static-php.dev`)
// prebuilt `php-fpm` + `php` binaries for macOS (arm64/x86_64) and Linux (x86_64/aarch64)
// so any PHP version (7.4, 8.1, 8.2, 8.3, 8.4) runs natively with zero Homebrew/Docker!
func (m *Manager) installStaticPHP(ctx context.Context, ver string) error {
	var osPart, archPart string
	switch runtime.GOOS {
	case "darwin":
		osPart = "macos"
	case "linux":
		osPart = "linux"
	default:
		return fmt.Errorf("auto-download of static PHP %s on Windows coming soon; install PHP via Scoop (`scoop install php`) and DAMP will detect it automatically", ver)
	}
	switch runtime.GOARCH {
	case "arm64":
		archPart = "aarch64"
	case "amd64":
		archPart = "x86_64"
	default:
		return fmt.Errorf("unsupported architecture %s", runtime.GOARCH)
	}

	// Query dl.static-php.dev JSON index for the latest patch of `ver` (fpm + cli)
	targetDir := m.PHPDir(ver)
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return err
	}

	for _, sapi := range []struct {
		kind string
		bin  string
	}{
		{"fpm", "php-fpm"},
		{"cli", "php"},
	} {
		idxURL := fmt.Sprintf("https://dl.static-php.dev/static-php-cli/common/?format=json&prefix=php-%s", ver)
		idxRaw, err := m.fetchBytes(ctx, idxURL)
		var dlURL string
		if err == nil {
			dlURL = matchStaticPHPAssetURL(idxRaw, ver, sapi.kind, osPart, archPart)
		}
		if dlURL == "" {
			return fmt.Errorf("could not locate static PHP %s (%s) archive for %s-%s on dl.static-php.dev", ver, sapi.kind, osPart, archPart)
		}
		archive, err := m.fetchBytes(ctx, dlURL)
		if err != nil {
			return fmt.Errorf("download PHP %s (%s): %w", ver, sapi.kind, err)
		}
		dest := filepath.Join(targetDir, sapi.bin)
		if err := extractBinaryFromTarGz(archive, sapi.bin, dest); err != nil {
			return fmt.Errorf("extract PHP %s (%s): %w", ver, sapi.kind, err)
		}
		stripMacQuarantine(dest)
	}
	return nil
}

func matchStaticPHPAssetURL(indexJSON []byte, ver, sapi, osPart, archPart string) string {
	// dl.static-php.dev directory listing or JSON list contains filenames like:
	// php-8.3.14-fpm-macos-aarch64.tar.gz
	re := regexp.MustCompile(`php-` + regexp.QuoteMeta(ver) + `\.[0-9]+-` + regexp.QuoteMeta(sapi) + `-` + regexp.QuoteMeta(osPart) + `-` + regexp.QuoteMeta(archPart) + `\.tar\.gz`)
	matches := re.FindAllString(string(indexJSON), -1)
	if len(matches) == 0 {
		// Fallback HTML scrape of directory listing if ?format=json returned HTML
		return ""
	}
	sort.Strings(matches)
	latest := matches[len(matches)-1]
	return "https://dl.static-php.dev/static-php-cli/common/" + latest
}

func (m *Manager) fetchBytes(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "damp-runtime-manager/1.0")
	resp, err := m.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("HTTP %d fetching %s", resp.StatusCode, url)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 256*1024*1024))
}

func (m *Manager) downloadExecutable(ctx context.Context, url, dest string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "damp-runtime-manager/1.0")
	resp, err := m.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("HTTP %d downloading %s", resp.StatusCode, url)
	}
	tmp := dest + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, io.LimitReader(resp.Body, 256*1024*1024)); err != nil {
		f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	_ = os.Chmod(tmp, 0o755)
	return os.Rename(tmp, dest)
}

func extractBinaryFromTarGz(archive []byte, wantBase, dest string) error {
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		if filepath.Base(hdr.Name) == wantBase {
			tmp := dest + ".tmp"
			data, err := io.ReadAll(io.LimitReader(tr, 256*1024*1024))
			if err != nil {
				return err
			}
			if err := os.WriteFile(tmp, data, 0o755); err != nil {
				return err
			}
			return os.Rename(tmp, dest)
		}
	}
	return fmt.Errorf("binary %q not found inside tar.gz archive", wantBase)
}

func extractBinaryFromZip(archive []byte, wantBase, dest string) error {
	zr, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		return err
	}
	for _, f := range zr.File {
		if strings.EqualFold(filepath.Base(f.Name), wantBase) {
			rc, err := f.Open()
			if err != nil {
				return err
			}
			data, err := io.ReadAll(io.LimitReader(rc, 256*1024*1024))
			rc.Close()
			if err != nil {
				return err
			}
			tmp := dest + ".tmp"
			if err := os.WriteFile(tmp, data, 0o755); err != nil {
				return err
			}
			return os.Rename(tmp, dest)
		}
	}
	return fmt.Errorf("binary %q not found inside zip archive", wantBase)
}

func stripMacQuarantine(path string) {
	if runtime.GOOS == "darwin" {
		_ = exec.Command("/usr/bin/xattr", "-d", "com.apple.quarantine", path).Run()
	}
}

func isExecutable(path string) bool {
	if path == "" {
		return false
	}
	st, err := os.Stat(path)
	if err != nil || st.IsDir() {
		return false
	}
	if runtime.GOOS == "windows" {
		return true
	}
	return st.Mode()&0o111 != 0
}

func runQuickOutput(bin string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, args...).CombinedOutput()
	return string(out), err
}
