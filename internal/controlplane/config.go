package controlplane

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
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

	"github.com/sistematlan/damp/internal/adaptive"
	"github.com/sistematlan/damp/internal/host"
	"github.com/sistematlan/damp/internal/native"
	"github.com/sistematlan/damp/internal/runtimes"
)

var validName = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

type ConfigClient struct {
	dampDir    string
	runtimeMgr *runtimes.Manager
	nativeSup  *native.Supervisor
	mu         sync.RWMutex
}

type TemplateInfo struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

type DoctorCheck struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Status  string `json:"status"` // "ok" | "info" | "warning" | "error"
	Detail  string `json:"detail"`
	FixHint string `json:"fix_hint,omitempty"`
}

func NewConfigClient(dampDir string) *ConfigClient {
	cc := &ConfigClient{dampDir: dampDir}
	cc.LoadEnvIntoProcess()
	rtMgr := runtimes.NewManager(cc.runtimeRootDir())
	cc.runtimeMgr = rtMgr
	cc.nativeSup = native.NewSupervisor(rtMgr)
	cc.EnsureDualDomainsInProjects()
	return cc
}

func (c *ConfigClient) RuntimeManager() *runtimes.Manager {
	return c.runtimeMgr
}

func (c *ConfigClient) NativeSupervisor() *native.Supervisor {
	return c.nativeSup
}

func (c *ConfigClient) CoreDir() string {
	return c.dampDir
}

func (c *ConfigClient) runtimeRootDir() string {
	if override := strings.TrimSpace(os.Getenv("DAMP_RUNTIME_DIR")); override != "" {
		return filepath.Clean(override)
	}
	home := hostHome()
	if home == "" {
		return filepath.Join(c.dampDir, ".runtime")
	}
	return filepath.Join(home, ".damp")
}

func (c *ConfigClient) nonInvasiveProjectDir(name string) string {
	return filepath.Join(c.runtimeRootDir(), "projects", name)
}

// LoadEnvIntoProcess reads `<coreDir>/.env` (creating it from `.env.example`
// if missing) and populates unset environment variables in the host process.
func (c *ConfigClient) LoadEnvIntoProcess() map[string]string {
	envPath := filepath.Join(c.dampDir, ".env")
	if !fileExists(envPath) {
		exPath := filepath.Join(c.dampDir, ".env.example")
		if raw, err := os.ReadFile(exPath); err == nil {
			_ = os.WriteFile(envPath, raw, 0o644)
		}
	}
	kv := parseEnvFile(envPath)
	for k, v := range kv {
		if os.Getenv(k) == "" {
			_ = os.Setenv(k, v)
		}
	}
	return kv
}

func parseEnvFile(path string) map[string]string {
	out := make(map[string]string)
	data, err := os.ReadFile(path)
	if err != nil {
		return out
	}
	for _, ln := range strings.Split(string(data), "\n") {
		trimmed := strings.TrimSpace(ln)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		eq := strings.IndexByte(trimmed, '=')
		if eq <= 0 {
			continue
		}
		k := strings.TrimSpace(trimmed[:eq])
		v := strings.TrimSpace(trimmed[eq+1:])
		v = strings.Trim(v, `"'`)
		out[k] = v
	}
	return out
}

func (c *ConfigClient) ConfiguredAdaptiveMode() adaptive.Mode {
	kv := parseEnvFile(filepath.Join(c.dampDir, ".env"))
	if raw, ok := kv["DAMP_ADAPTIVE_MODE"]; ok && raw != "" {
		return adaptive.ParseMode(raw)
	}
	return adaptive.ParseMode(os.Getenv("DAMP_ADAPTIVE_MODE"))
}

func (c *ConfigClient) CurrentHardware(dc *DockerClient, ctx context.Context) adaptive.HardwareInfo {
	var spec DockerDaemonSpec
	if dc != nil {
		spec = dc.DaemonInfo(ctx)
	} else {
		spec.Provider = host.DetectInstalledDockerProvider()
	}
	return adaptive.ComputeHardware(adaptive.DetectHostRAM(), runtime.NumCPU(), spec.MemTotal, spec.NCPU, spec.Provider)
}

func (c *ConfigClient) ActiveAdaptiveStatus(dc *DockerClient, ctx context.Context) adaptive.Status {
	hw := c.CurrentHardware(dc, ctx)
	return adaptive.Evaluate(c.ConfiguredAdaptiveMode(), hw)
}

func (c *ConfigClient) HasHostWildcardDNS(tld string) bool {
	candidates := []string{
		"/etc/resolver/" + tld,
		"/etc/dnsmasq.d/damp.conf",
		"/opt/homebrew/etc/dnsmasq.d/damp.conf",
		"/usr/local/etc/dnsmasq.d/damp.conf",
	}
	for _, p := range candidates {
		if fileExists(p) {
			return true
		}
	}
	return false
}

// EnsureDualDomainsInProjects upgrades any single-domain `<name>.caddy` route
// to serve both `<name>.<tld>` AND `<name>.localhost` (RFC 6761 zero-sudo DNS).
func (c *ConfigClient) EnsureDualDomainsInProjects() {
	caddyDir := filepath.Join(c.dampDir, "caddy", "projects.d")
	entries, err := os.ReadDir(caddyDir)
	if err != nil {
		return
	}
	tld := dampTLD()
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".caddy") {
			continue
		}
		name := strings.TrimSuffix(entry.Name(), ".caddy")
		p := filepath.Join(caddyDir, entry.Name())
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		content := string(raw)
		localDom := name + ".localhost"
		if strings.Contains(content, localDom) {
			continue
		}
		lines := strings.Split(content, "\n")
		for i, ln := range lines {
			trimmed := strings.TrimSpace(ln)
			if strings.HasSuffix(trimmed, "{") && strings.Contains(trimmed, name+".") {
				hostPart := strings.TrimSpace(strings.TrimSuffix(trimmed, "{"))
				lines[i] = fmt.Sprintf("%s.%s, %s {", name, tld, localDom)
				if hostPart != "" && !strings.Contains(hostPart, name+"."+tld) {
					lines[i] = fmt.Sprintf("%s, %s {", hostPart, localDom)
				}
				_ = os.WriteFile(p, []byte(strings.Join(lines, "\n")), 0o644)
				break
			}
		}
	}
}

func (c *ConfigClient) ListTemplates() ([]TemplateInfo, error) {
	dir := filepath.Join(c.dampDir, "templates")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}

	defaultDescriptions := map[string]string{
		"frankenphp":  "PHP 8.1–8.4 + FrankenPHP (Laravel, CodeIgniter 4, Symfony)",
		"node":        "Node.js 22 (Vite, React, Vue, Astro, Next.js, SvelteKit)",
		"php-fpm":     "PHP 8.1–8.4 + Nginx + FPM (classic production-like stack)",
		"php-legacy":  "PHP 7.4 + Nginx + FPM (CodeIgniter 3, Laravel 8, legacy apps)",
		"php-ancient": "PHP 5.6 + Apache mod_rewrite (extreme legacy rescue)",
		"wordpress":   "WordPress (official image connected to shared MySQL)",
	}

	var templates []TemplateInfo
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		desc := defaultDescriptions[name]
		if desc == "" {
			desc = name
		}
		descPath := filepath.Join(dir, name, "description.txt")
		if data, err := os.ReadFile(descPath); err == nil {
			if trimmed := strings.TrimSpace(string(data)); trimmed != "" {
				desc = trimmed
			}
		}
		templates = append(templates, TemplateInfo{
			Name:        name,
			Description: desc,
		})
	}
	return templates, nil
}

func HandleTemplates(w http.ResponseWriter, r *http.Request, cc *ConfigClient) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	templates, err := cc.ListTemplates()
	if err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	jsonResponse(w, templates)
}

// ── Stack Detection ────────────────────────────────────────

func DetectTemplate(dir string) string {
	if fileExists(filepath.Join(dir, "wp-config.php")) || dirExists(filepath.Join(dir, "wp-content")) {
		return "wordpress"
	}

	composerPath := filepath.Join(dir, "composer.json")
	if fileExists(composerPath) {
		if data, err := os.ReadFile(composerPath); err == nil {
			content := string(data)
			if strings.Contains(content, `"laravel/framework"`) ||
				strings.Contains(content, `"codeigniter4/framework"`) ||
				strings.Contains(content, `"symfony/`) {
				phpVer := DetectPHPVersion(dir)
				if phpVer == "5.6" {
					return "php-ancient"
				}
				if phpVer == "7.4" {
					return "php-legacy"
				}
				return "frankenphp"
			}
			phpVer := DetectPHPVersion(dir)
			if phpVer == "5.6" {
				return "php-ancient"
			}
			if phpVer == "7.4" {
				return "php-legacy"
			}
		}
		return "php-fpm"
	}

	if fileExists(filepath.Join(dir, "package.json")) {
		return "node"
	}

	for _, sub := range []string{dir, filepath.Join(dir, "public"), filepath.Join(dir, "web")} {
		if entries, err := os.ReadDir(sub); err == nil {
			for _, e := range entries {
				if strings.HasSuffix(e.Name(), ".php") {
					return "php-fpm"
				}
			}
		}
	}

	return ""
}

var phpConstraintRe = regexp.MustCompile(`"php"\s*:\s*"([^"]+)"`)

func DetectPHPVersion(dir string) string {
	data, err := os.ReadFile(filepath.Join(dir, "composer.json"))
	if err != nil {
		return "8.4"
	}
	m := phpConstraintRe.FindStringSubmatch(string(data))
	if len(m) < 2 {
		return "8.4"
	}
	req := m[1]
	switch {
	case regexp.MustCompile(`5\.[0-9]`).MatchString(req):
		return "5.6"
	case regexp.MustCompile(`7\.[0-4]`).MatchString(req):
		return "7.4"
	case regexp.MustCompile(`8\.[0-1]`).MatchString(req):
		return "8.1"
	case regexp.MustCompile(`8\.2`).MatchString(req):
		return "8.2"
	case regexp.MustCompile(`8\.3`).MatchString(req):
		return "8.3"
	default:
		return "8.4"
	}
}

func DetectDocumentRoot(dir, ptype string) string {
	if ptype == "frankenphp" || ptype == "php-fpm" || ptype == "php-legacy" {
		if fileExists(filepath.Join(dir, "public", "index.php")) {
			return "public"
		}
		if fileExists(filepath.Join(dir, "web", "index.php")) {
			return "web"
		}
		if fileExists(filepath.Join(dir, "index.php")) {
			return "."
		}
		if dirExists(filepath.Join(dir, "public")) {
			return "public"
		}
		return "."
	}
	return "."
}

func DetectNodePort(dir string) string {
	data, err := os.ReadFile(filepath.Join(dir, "package.json"))
	if err != nil {
		return "5173"
	}
	pkg := string(data)
	switch {
	case strings.Contains(pkg, `"vite"`), strings.Contains(pkg, `"@sveltejs/kit"`):
		return "5173"
	case strings.Contains(pkg, `"astro"`):
		return "4321"
	case strings.Contains(pkg, `"next"`), strings.Contains(pkg, `"nuxt"`), strings.Contains(pkg, `"react-scripts"`):
		return "3000"
	case strings.Contains(pkg, `"@angular/cli"`):
		return "4200"
	default:
		return "5173"
	}
}

func DetectNodeCommand(dir string) string {
	data, err := os.ReadFile(filepath.Join(dir, "package.json"))
	if err != nil {
		return "npm install && npm run dev -- --host"
	}
	pkg := string(data)
	switch {
	case strings.Contains(pkg, `"next"`), strings.Contains(pkg, `"nuxt"`):
		return "npm install && npm run dev"
	case strings.Contains(pkg, `"react-scripts"`):
		return "npm install && npm start"
	case strings.Contains(pkg, `"@angular/cli"`):
		return "npm install && npm start -- --host 0.0.0.0"
	default:
		return "npm install && npm run dev -- --host"
	}
}

type FolderInspection struct {
	Name         string `json:"name"`
	Domain       string `json:"domain"`
	LocalDomain  string `json:"local_domain"`
	Template     string `json:"template"`
	PHPVersion   string `json:"php_version,omitempty"`
	DocumentRoot string `json:"document_root,omitempty"`
	NodePort     string `json:"node_port,omitempty"`
	Database     string `json:"database"`
	CreateDB     bool   `json:"create_db"`
	ProxyTarget  string `json:"proxy_target"`
	HasDampfile  bool   `json:"has_dampfile"`
	HasCompose   bool   `json:"has_compose"`
	IsEmpty      bool   `json:"is_empty"`
	RuntimeMode  string `json:"runtime_mode"` // "non-invasive" (default) | "repo"
}

func normalizeProjectName(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = regexp.MustCompile(`[^a-z0-9-]+`).ReplaceAllString(s, "-")
	s = regexp.MustCompile(`-+`).ReplaceAllString(s, "-")
	return strings.Trim(s, "-")
}

func isPHPTemplate(tpl string) bool {
	return tpl == "frankenphp" || tpl == "php-fpm" || tpl == "php-legacy" || tpl == "php-ancient"
}

func resolveTemplateForPHP(currentTpl, phpVer string) string {
	switch phpVer {
	case "5.6":
		return "php-ancient"
	case "7.4":
		return "php-legacy"
	default:
		if currentTpl == "php-fpm" {
			return "php-fpm"
		}
		return "frankenphp"
	}
}

func InspectFolder(dir, nameHint, templateOverride string) FolderInspection {
	name := normalizeProjectName(nameHint)
	if name == "" && dir != "" {
		name = normalizeProjectName(filepath.Base(dir))
	}
	if name == "" {
		name = "my-project"
	}

	isEmpty := true
	if entries, err := os.ReadDir(dir); err == nil {
		for _, e := range entries {
			if e.Name() != ".DS_Store" && e.Name() != ".git" {
				isEmpty = false
				break
			}
		}
	}

	tpl := templateOverride
	if tpl == "" {
		tpl = DetectTemplate(dir)
	}
	if tpl == "" {
		tpl = "frankenphp"
	}

	hasCompose := fileExists(filepath.Join(dir, "docker-compose.yml"))
	runtimeMode := "non-invasive"
	if hasCompose {
		runtimeMode = "repo"
	}

	info := FolderInspection{
		Name:        name,
		Domain:      name + "." + dampTLD(),
		LocalDomain: name + ".localhost",
		Template:    tpl,
		HasDampfile: fileExists(filepath.Join(dir, "Dampfile")),
		HasCompose:  hasCompose,
		IsEmpty:     isEmpty,
		RuntimeMode: runtimeMode,
	}

	if tpl == "node" {
		info.NodePort = DetectNodePort(dir)
		info.CreateDB = false
		info.Database = ""
		info.ProxyTarget = fmt.Sprintf("%s:%s", name, info.NodePort)
	} else {
		info.CreateDB = true
		info.Database = strings.ReplaceAll(name, "-", "_") + "_db"
		switch tpl {
		case "php-ancient":
			info.PHPVersion = "5.6"
			info.DocumentRoot = "."
			info.ProxyTarget = name + ":80"
		case "php-legacy":
			info.PHPVersion = "7.4"
			info.DocumentRoot = DetectDocumentRoot(dir, tpl)
			info.ProxyTarget = name + "-nginx:80"
		case "php-fpm":
			info.PHPVersion = DetectPHPVersion(dir)
			if info.PHPVersion == "5.6" || info.PHPVersion == "7.4" {
				info.PHPVersion = "8.4"
			}
			info.DocumentRoot = DetectDocumentRoot(dir, tpl)
			info.ProxyTarget = name + "-nginx:80"
		case "wordpress":
			info.ProxyTarget = name + ":80"
		default: // frankenphp
			info.PHPVersion = DetectPHPVersion(dir)
			if info.PHPVersion == "5.6" || info.PHPVersion == "7.4" {
				info.PHPVersion = "8.4"
			}
			info.DocumentRoot = DetectDocumentRoot(dir, tpl)
			info.ProxyTarget = name + ":80"
		}
	}

	if info.HasCompose {
		if upstream := detectComposeUpstream(filepath.Join(dir, "docker-compose.yml"), name, info.NodePort); upstream != "" {
			info.ProxyTarget = upstream
		}
	}

	return info
}

func detectComposeUpstream(composePath, projectName, nodePort string) string {
	data, err := os.ReadFile(composePath)
	if err != nil {
		return ""
	}
	lines := strings.Split(string(data), "\n")
	var containers []string
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "container_name:") {
			val := strings.TrimSpace(strings.TrimPrefix(trimmed, "container_name:"))
			val = strings.Trim(val, `"'`)
			if val != "" {
				containers = append(containers, val)
			}
		}
	}
	port := "80"
	if nodePort != "" {
		port = nodePort
	}
	for _, c := range containers {
		if strings.HasSuffix(c, "-nginx") || strings.HasSuffix(c, "-web") {
			return c + ":80"
		}
	}
	if len(containers) > 0 {
		return containers[0] + ":" + port
	}
	return projectName + ":" + port
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func dirExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func HandleDetectTemplate(w http.ResponseWriter, r *http.Request) {
	dir := r.URL.Query().Get("path")
	if dir == "" {
		jsonError(w, "path is required", http.StatusBadRequest)
		return
	}
	nameHint := r.URL.Query().Get("name")
	tplOverride := r.URL.Query().Get("template")
	inspection := InspectFolder(dir, nameHint, tplOverride)
	jsonResponse(w, inspection)
}

// ── File Generators (Adaptive + Non-Invasive MAMP Mode) ───

func generateDampfileContent(info FolderInspection, budget adaptive.Budget) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Dampfile v1.0\nversion: \"1.0\"\n\nproject:\n  name: %s\n  domain: %s\n  local_domain: %s\n  type: %s\n",
		info.Name, info.Domain, info.LocalDomain, info.Template)

	if info.PHPVersion != "" {
		docRoot := info.DocumentRoot
		if docRoot == "" {
			docRoot = "public"
		}
		fmt.Fprintf(&b, "\nruntime:\n  php_version: %q\n  document_root: %s\n", info.PHPVersion, docRoot)
	} else if info.Template == "node" && info.NodePort != "" {
		fmt.Fprintf(&b, "\nruntime:\n  port: %s\n", info.NodePort)
	}

	if info.CreateDB && info.Database != "" {
		fmt.Fprintf(&b, "\ndatabase:\n  name: %s\n  create: true\n", info.Database)
	}

	mem := budget.ProjectPHPMemory
	cpus := budget.ProjectPHPCPU
	if info.Template == "node" {
		mem = budget.ProjectNodeMemory
		cpus = budget.ProjectNodeCPU
	}
	fmt.Fprintf(&b, "\nresources:\n  memory: %s\n  cpus: %s\n  pids: 256\n", mem, cpus)
	return b.String()
}

// generateComposeContent builds `docker-compose.yml`. When `sourceMount` is an
// absolute host path (Non-Invasive mode), the user's code directory is mounted
// directly without creating any Docker files inside their git repository.
func generateComposeContent(info FolderInspection, sourceMount, realProjectPath, nodeCmd string, budget adaptive.Budget) string {
	p := info.Name
	db := info.Database
	if db == "" {
		db = strings.ReplaceAll(p, "-", "_") + "_db"
	}
	if sourceMount == "" {
		sourceMount = "."
	}
	modeTag := "non-invasive"
	if sourceMount == "." {
		modeTag = "repo"
	}

	phpLabel := ""
	if info.PHPVersion != "" {
		phpLabel = fmt.Sprintf("      com.damp.php_version: %q\n", info.PHPVersion)
	}
	labels := fmt.Sprintf("    labels:\n      com.damp.managed: \"true\"\n      com.damp.project: %q\n      com.damp.source_path: %q\n      com.damp.runtime_mode: %q\n%s",
		p, realProjectPath, modeTag, phpLabel)

	restartPol := budget.RestartPolicy
	if restartPol == "" {
		restartPol = "unless-stopped"
	}
	phpMem := budget.ProjectPHPMemory
	if phpMem == "" {
		phpMem = "512m"
	}
	phpCPU := budget.ProjectPHPCPU
	if phpCPU == "" {
		phpCPU = "1.5"
	}

	bridgePort := DockerBridgePort(p)

	switch info.Template {
	case "frankenphp":
		return fmt.Sprintf(`name: %s
services:
  app:
    build: .
    container_name: %s
    hostname: %s
%s    ports:
      - "127.0.0.1:%d:80"
    environment:
      - CI_ENVIRONMENT=development
      - database.default.hostname=damp-db
      - database.default.database=%s
      - database.default.username=root
      - database.default.password=root
      - database.default.DBDriver=MySQLi
      - database.default.port=3306
    volumes:
      - %q
      - ./Caddyfile:/etc/caddy/Caddyfile:ro
    restart: %q
    mem_limit: %s
    memswap_limit: %s
    cpus: %s
    pids_limit: 256
    networks:
      - damp

networks:
  damp:
    external: true
`, p, p, p, labels, bridgePort, db, sourceMount+":/app", restartPol, phpMem, phpMem, phpCPU)

	case "php-fpm", "php-legacy":
		envExtra := ""
		if info.Template == "php-fpm" {
			envExtra = fmt.Sprintf(`      - database.default.hostname=damp-db
      - database.default.database=%s
      - database.default.username=root
      - database.default.password=root
      - database.default.DBDriver=MySQLi
      - database.default.port=3306
`, db)
		}
		return fmt.Sprintf(`name: %s
services:
  app:
    build: .
    container_name: %s
%s    volumes:
      - %q
    environment:
      - CI_ENVIRONMENT=development
%s    restart: %q
    mem_limit: %s
    memswap_limit: %s
    cpus: %s
    pids_limit: 256
    networks:
      - damp

  web:
    image: nginx:alpine
    container_name: %s-nginx
    hostname: %s
%s    ports:
      - "127.0.0.1:%d:80"
    volumes:
      - ./nginx.conf:/etc/nginx/conf.d/default.conf:ro
      - %q
    depends_on:
      - app
    restart: %q
    mem_limit: 128m
    memswap_limit: 128m
    cpus: 0.5
    pids_limit: 128
    networks:
      - damp

networks:
  damp:
    external: true
`, p, p, labels, sourceMount+":/app", envExtra, restartPol, phpMem, phpMem, phpCPU, p, p, labels, bridgePort, sourceMount+":/app:ro", restartPol)

	case "php-ancient":
		return fmt.Sprintf(`name: %s
services:
  app:
    build: .
    container_name: %s
    hostname: %s
%s    ports:
      - "127.0.0.1:%d:80"
    volumes:
      - %q
    environment:
      - MYSQL_HOST=damp-db
      - MYSQL_DATABASE=%s
      - MYSQL_USER=root
      - MYSQL_PASSWORD=root
    restart: %q
    mem_limit: %s
    memswap_limit: %s
    cpus: %s
    pids_limit: 256
    networks:
      - damp

networks:
  damp:
    external: true
`, p, p, p, labels, bridgePort, sourceMount+":/var/www/html", db, restartPol, phpMem, phpMem, phpCPU)

	case "node":
		if nodeCmd == "" {
			nodeCmd = "npm install && npm run dev -- --host"
		}
		nodeMem := budget.ProjectNodeMemory
		if nodeMem == "" {
			nodeMem = "768m"
		}
		nodeCPU := budget.ProjectNodeCPU
		if nodeCPU == "" {
			nodeCPU = "2.0"
		}
		oldSpace := budget.ProjectNodeOldSpace
		if oldSpace <= 0 {
			oldSpace = 512
		}
		return fmt.Sprintf(`name: %s
services:
  app:
    image: node:22-alpine
    container_name: %s
    hostname: %s
%s    working_dir: /app
    volumes:
      - %q
    command: sh -c %q
    environment:
      - NODE_ENV=development
      - NODE_OPTIONS=--max-old-space-size=%d
    restart: %q
    mem_limit: %s
    memswap_limit: %s
    cpus: %s
    pids_limit: 256
    networks:
      - damp

networks:
  damp:
    external: true
`, p, p, p, labels, sourceMount+":/app", nodeCmd, oldSpace, restartPol, nodeMem, nodeMem, nodeCPU)

	case "wordpress":
		return fmt.Sprintf(`name: %s
services:
  app:
    image: wordpress:latest
    container_name: %s
    hostname: %s
%s    restart: %q
    mem_limit: %s
    memswap_limit: %s
    cpus: %s
    pids_limit: 256
    environment:
      WORDPRESS_DB_HOST: damp-db
      WORDPRESS_DB_USER: root
      WORDPRESS_DB_PASSWORD: root
      WORDPRESS_DB_NAME: %s
    volumes:
      - %q
    networks:
      - damp

networks:
  damp:
    external: true
`, p, p, p, labels, restartPol, phpMem, phpMem, phpCPU, db, sourceMount+":/var/www/html")
	}
	return ""
}

func generateDockerfileContent(ptype, phpVer string, maxWorkers int) string {
	if phpVer == "" {
		phpVer = "8.4"
	}
	if maxWorkers <= 0 {
		maxWorkers = 5
	}
	switch ptype {
	case "frankenphp":
		return fmt.Sprintf(`FROM dunglas/frankenphp:1-php%s

WORKDIR /app

RUN apt-get update && apt-get install -y \
    git unzip libzip-dev libicu-dev libpng-dev \
    libjpeg-dev libfreetype6-dev libonig-dev \
    && rm -rf /var/lib/apt/lists/*

RUN docker-php-ext-configure gd --with-freetype --with-jpeg \
    && docker-php-ext-install -j2 \
    intl pdo_mysql mysqli zip gd exif opcache mbstring

COPY Caddyfile /etc/caddy/Caddyfile

EXPOSE 80
CMD ["frankenphp", "run", "--config", "/etc/caddy/Caddyfile"]
`, phpVer)

	case "php-fpm", "php-legacy":
		composerTag := "latest"
		if ptype == "php-legacy" {
			phpVer = "7.4"
			composerTag = "2.7"
		}
		return fmt.Sprintf(`FROM php:%s-fpm-alpine

WORKDIR /app

RUN apk add --no-cache \
    git unzip icu-dev libzip-dev libpng-dev \
    libjpeg-turbo-dev freetype-dev oniguruma-dev

RUN docker-php-ext-configure gd --with-freetype --with-jpeg \
    && docker-php-ext-install -j2 \
    intl pdo_mysql mysqli zip gd exif opcache mbstring

COPY --from=composer:%s /usr/bin/composer /usr/bin/composer

RUN printf '[www]\npm = ondemand\npm.max_children = %d\npm.process_idle_timeout = 10s\npm.max_requests = 500\n' \
    > /usr/local/etc/php-fpm.d/zz-damp.conf

EXPOSE 9000
CMD ["php-fpm"]
`, phpVer, composerTag, maxWorkers)

	case "php-ancient":
		return `FROM php:5.6-apache

WORKDIR /var/www/html

RUN apt-get update && apt-get install -y \
    libpng-dev libjpeg-dev libfreetype6-dev \
    && docker-php-ext-configure gd --with-freetype --with-jpeg \
    && docker-php-ext-install -j2 gd mysql mysqli pdo_mysql \
    && apt-get clean && rm -rf /var/lib/apt/lists/*

RUN a2enmod rewrite

EXPOSE 80
`
	}
	return ""
}

func generateProjectCaddyfile(docRoot string) string {
	rootPath := "/app"
	if docRoot != "" && docRoot != "." {
		rootPath = "/app/" + docRoot
	}
	return fmt.Sprintf(`{
	auto_https off
	http_port 80
}

http://:80 {
	root * %s
	php_server

	@notStatic {
		not file
		not path *.ico *.css *.js *.gif *.jpg *.jpeg *.png *.svg *.woff *.woff2 *.ttf *.eot
	}
	rewrite @notStatic /index.php?{query}

	log {
		output stdout
		format console
	}
}
`, rootPath)
}

func generateNginxConf(docRoot string) string {
	rootPath := "/app"
	if docRoot != "" && docRoot != "." {
		rootPath = "/app/" + docRoot
	}
	return fmt.Sprintf(`server {
    listen 80;
    server_name _;
    root %s;

    index index.php index.html;

    add_header X-Frame-Options "SAMEORIGIN";
    add_header X-Content-Type-Options "nosniff";

    location / {
        try_files $uri $uri/ /index.php?$query_string;
    }

    location ~ \.php$ {
        fastcgi_pass app:9000;
        fastcgi_param SCRIPT_FILENAME $realpath_root$fastcgi_script_name;
        include fastcgi_params;
        fastcgi_hide_header X-Powered-By;
    }

    location ~ /\.(?!well-known).* {
        deny all;
    }
}
`, rootPath)
}

func patchViteConfigIfNeeded(dir string) {
	for _, fname := range []string{"vite.config.js", "vite.config.ts", "vite.config.mjs"} {
		cfgPath := filepath.Join(dir, fname)
		if !fileExists(cfgPath) {
			continue
		}
		raw, err := os.ReadFile(cfgPath)
		if err != nil {
			return
		}
		content := string(raw)
		if strings.Contains(content, "allowedHosts") {
			return
		}
		_ = os.WriteFile(cfgPath+".orig", raw, 0o644)
		serverRe := regexp.MustCompile(`(server\s*:\s*\{)`)
		if serverRe.MatchString(content) {
			addition := "$1\n    allowedHosts: true,"
			if !strings.Contains(content, "host:") {
				addition = "$1\n    host: '0.0.0.0',\n    allowedHosts: true,"
			}
			content = serverRe.ReplaceAllString(content, addition)
		} else {
			trimmed := strings.TrimRight(content, " \t\r\n")
			if strings.HasSuffix(trimmed, "})") {
				content = trimmed[:len(trimmed)-2] + ",\n  server: {\n    host: '0.0.0.0',\n    allowedHosts: true,\n  },\n})\n"
			} else if strings.HasSuffix(trimmed, "}") {
				content = trimmed[:len(trimmed)-1] + "  server: {\n    host: '0.0.0.0',\n    allowedHosts: true,\n  },\n}\n"
			}
		}
		_ = os.WriteFile(cfgPath, []byte(content), 0o644)
		return
	}
}

func scaffoldStarterFilesIfEmpty(dir string, info FolderInspection) error {
	if !info.IsEmpty || info.Template == "wordpress" {
		return nil
	}
	if info.Template == "node" {
		pkg := fmt.Sprintf(`{
  "name": %q,
  "private": true,
  "version": "0.1.0",
  "type": "module",
  "scripts": {
    "dev": "vite --host 0.0.0.0 --port 5173"
  },
  "devDependencies": {
    "vite": "^6.0.0"
  }
}
`, info.Name)
		viteCfg := "export default {\n  server: {\n    host: '0.0.0.0',\n    allowedHosts: true,\n  },\n}\n"
		html := fmt.Sprintf("<!doctype html>\n<html><head><meta charset=\"utf-8\"><title>%s</title></head><body style=\"font-family:system-ui;padding:3rem\"><h1>%s is running on DAMP</h1><p>Zero-Sudo URL: <code>https://%s</code> · Custom DNS: <code>https://%s</code></p></body></html>\n",
			info.Name, info.Name, info.LocalDomain, info.Domain)
		if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(pkg), 0o644); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, "vite.config.js"), []byte(viteCfg), 0o644); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dir, "index.html"), []byte(html), 0o644)
	}

	targetDir := dir
	if info.DocumentRoot != "" && info.DocumentRoot != "." {
		targetDir = filepath.Join(dir, info.DocumentRoot)
		if err := os.MkdirAll(targetDir, 0o755); err != nil {
			return err
		}
	}
	indexPHP := filepath.Join(targetDir, "index.php")
	if !fileExists(indexPHP) {
		php := fmt.Sprintf("<?php\necho '<h1>%s is running on DAMP (PHP ' . PHP_VERSION . ')</h1>';\n", info.Name)
		if err := os.WriteFile(indexPHP, []byte(php), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// writeRuntimeBundle writes Dampfile, docker-compose.yml, Dockerfile, and
// Caddyfile/nginx.conf into `runtimeDir`.
func writeRuntimeBundle(runtimeDir, sourceMount, realProjectPath string, info FolderInspection, nodeCmd string, budget adaptive.Budget, overwrite bool) error {
	if err := os.MkdirAll(runtimeDir, 0o755); err != nil {
		return err
	}

	dampfilePath := filepath.Join(runtimeDir, "Dampfile")
	if overwrite || !fileExists(dampfilePath) {
		if err := os.WriteFile(dampfilePath, []byte(generateDampfileContent(info, budget)), 0o644); err != nil {
			return err
		}
	}

	composePath := filepath.Join(runtimeDir, "docker-compose.yml")
	if overwrite || !fileExists(composePath) {
		if err := os.WriteFile(composePath, []byte(generateComposeContent(info, sourceMount, realProjectPath, nodeCmd, budget)), 0o644); err != nil {
			return err
		}
	}

	switch info.Template {
	case "frankenphp":
		df := filepath.Join(runtimeDir, "Dockerfile")
		if overwrite || !fileExists(df) {
			_ = os.WriteFile(df, []byte(generateDockerfileContent(info.Template, info.PHPVersion, budget.ProjectPHPMaxWorkers)), 0o644)
		}
		cf := filepath.Join(runtimeDir, "Caddyfile")
		if overwrite || !fileExists(cf) {
			_ = os.WriteFile(cf, []byte(generateProjectCaddyfile(info.DocumentRoot)), 0o644)
		}
	case "php-fpm", "php-legacy":
		df := filepath.Join(runtimeDir, "Dockerfile")
		if overwrite || !fileExists(df) {
			_ = os.WriteFile(df, []byte(generateDockerfileContent(info.Template, info.PHPVersion, budget.ProjectPHPMaxWorkers)), 0o644)
		}
		nf := filepath.Join(runtimeDir, "nginx.conf")
		if overwrite || !fileExists(nf) {
			_ = os.WriteFile(nf, []byte(generateNginxConf(info.DocumentRoot)), 0o644)
		}
	case "php-ancient":
		df := filepath.Join(runtimeDir, "Dockerfile")
		if overwrite || !fileExists(df) {
			_ = os.WriteFile(df, []byte(generateDockerfileContent(info.Template, "5.6", budget.ProjectPHPMaxWorkers)), 0o644)
		}
	}
	return nil
}

// ── Project Registry & Lifecycle ──────────────────────────

type CreateProjectRequest struct {
	Name          string `json:"name"`
	Template      string `json:"template"`
	PHPVersion    string `json:"php_version,omitempty"`
	ExecutionMode string `json:"execution_mode,omitempty"` // "native" (default) | "docker"
	Path          string `json:"path"`
	CreateDB      *bool  `json:"create_db,omitempty"`
	Database      string `json:"database,omitempty"`
	WriteInRepo   bool   `json:"write_in_repo,omitempty"` // default false -> MAMP Non-Invasive mode!
}

type ProjectEntry struct {
	Name             string `json:"name"`
	Path             string `json:"path"`
	RuntimeDir       string `json:"runtime_dir,omitempty"`
	RuntimeMode      string `json:"runtime_mode,omitempty"`   // "non-invasive" | "repo"
	ExecutionMode    string `json:"execution_mode,omitempty"` // "native" (default) | "docker"
	NativePort       int    `json:"native_port,omitempty"`
	Active           bool   `json:"active,omitempty"`
	Pinned           bool   `json:"pinned,omitempty"`
	Disabled         bool   `json:"disabled,omitempty"`
	Template         string `json:"template,omitempty"`
	PHPVersion       string `json:"php_version,omitempty"`
	DocumentRoot     string `json:"document_root,omitempty"`
	Database         string `json:"database,omitempty"`
	LastStartRequest string `json:"last_start_request,omitempty"`
}

func (c *ConfigClient) registryPath() string {
	return filepath.Join(c.dampDir, "caddy", "projects.d", "registry.json")
}

func (c *ConfigClient) loadRegistry() ([]ProjectEntry, error) {
	data, err := os.ReadFile(c.registryPath())
	if err != nil {
		if os.IsNotExist(err) {
			return []ProjectEntry{}, nil
		}
		return nil, fmt.Errorf("read registry: %w", err)
	}
	var entries []ProjectEntry
	if err := json.Unmarshal(data, &entries); err != nil {
		return nil, fmt.Errorf("decode registry: %w (check %s)", err, c.registryPath())
	}
	return entries, nil
}

func (c *ConfigClient) saveRegistry(entries []ProjectEntry) error {
	if err := os.MkdirAll(filepath.Dir(c.registryPath()), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return fmt.Errorf("encode registry: %w", err)
	}
	return os.WriteFile(c.registryPath(), data, 0o644)
}

func (c *ConfigClient) upsertProjectEntry(entry ProjectEntry) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	entries, err := c.loadRegistry()
	if err != nil {
		return err
	}

	if entry.LastStartRequest == "" {
		entry.LastStartRequest = time.Now().UTC().Format(time.RFC3339)
	}
	found := false
	for i, e := range entries {
		if e.Name == entry.Name {
			if entry.Path != "" {
				entries[i].Path = entry.Path
			}
			if entry.RuntimeDir != "" {
				entries[i].RuntimeDir = entry.RuntimeDir
			}
			if entry.RuntimeMode != "" {
				entries[i].RuntimeMode = entry.RuntimeMode
			}
			if entry.ExecutionMode != "" {
				entries[i].ExecutionMode = entry.ExecutionMode
			}
			if entry.NativePort > 0 {
				entries[i].NativePort = entry.NativePort
			}
			entries[i].Active = entry.Active
			entries[i].Pinned = entry.Pinned
			entries[i].Disabled = entry.Disabled
			if entry.Template != "" {
				entries[i].Template = entry.Template
			}
			if entry.PHPVersion != "" {
				entries[i].PHPVersion = entry.PHPVersion
			}
			if entry.DocumentRoot != "" {
				entries[i].DocumentRoot = entry.DocumentRoot
			}
			if entry.Database != "" {
				entries[i].Database = entry.Database
			}
			entries[i].LastStartRequest = entry.LastStartRequest
			found = true
			break
		}
	}
	if !found {
		entries = append(entries, entry)
	}
	return c.saveRegistry(entries)
}

func (c *ConfigClient) RegisterProject(name, path, template string) error {
	if existing, ok := c.GetProjectEntry(name); ok {
		existing.Path = path
		if template != "" {
			existing.Template = template
		}
		return c.upsertProjectEntry(existing)
	}
	return c.upsertProjectEntry(ProjectEntry{
		Name:     name,
		Path:     path,
		Template: template,
	})
}

func (c *ConfigClient) ToggleProjectPin(name string) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	entries, err := c.loadRegistry()
	if err != nil {
		return false, err
	}
	for i := range entries {
		if entries[i].Name == name {
			entries[i].Pinned = !entries[i].Pinned
			return entries[i].Pinned, c.saveRegistry(entries)
		}
	}
	entries = append(entries, ProjectEntry{
		Name:   name,
		Pinned: true,
	})
	return true, c.saveRegistry(entries)
}

func (c *ConfigClient) ParkNativeProjects(keepProject string) int {
	c.mu.Lock()
	defer c.mu.Unlock()

	entries, err := c.loadRegistry()
	if err != nil {
		return 0
	}
	parked := 0
	for i := range entries {
		if entries[i].Name == keepProject {
			continue
		}
		if entries[i].Active {
			entries[i].Active = false
			entries[i].Disabled = true
			parked++
		}
	}
	if parked > 0 {
		_ = c.saveRegistry(entries)
	}
	return parked
}

func (c *ConfigClient) PruneUnlinkedProjects(dc *DockerClient) ([]string, error) {
	projects, err := c.ListProjectsFromCaddy(dc)
	if err != nil {
		return nil, err
	}
	var pruned []string
	for _, p := range projects {
		if p.Health != "unlinked" {
			continue
		}
		caddyPath := filepath.Join(c.dampDir, "caddy", "projects.d", p.Name+".caddy")
		if err := os.Remove(caddyPath); err == nil || os.IsNotExist(err) {
			_ = c.UnregisterProject(p.Name)
			pruned = append(pruned, p.Name)
		}
	}
	if len(pruned) > 0 {
		_ = reloadCaddy(c.dampDir, dc)
		_ = c.SyncNativeWeb(dc, false)
	}
	return pruned, nil
}

func (c *ConfigClient) GetProjectEntry(name string) (ProjectEntry, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	entries, _ := c.loadRegistry()
	for _, e := range entries {
		if e.Name == name {
			return e, true
		}
	}
	return ProjectEntry{}, false
}

func (c *ConfigClient) ResolveComposeDir(name string) (composeDir, projectPath, mode string) {
	entry, ok := c.GetProjectEntry(name)
	if ok {
		projectPath = entry.Path
		if entry.RuntimeDir != "" && fileExists(filepath.Join(entry.RuntimeDir, "docker-compose.yml")) {
			return entry.RuntimeDir, projectPath, "non-invasive"
		}
	}
	niDir := c.nonInvasiveProjectDir(name)
	if fileExists(filepath.Join(niDir, "docker-compose.yml")) {
		return niDir, projectPath, "non-invasive"
	}
	if projectPath != "" && fileExists(filepath.Join(projectPath, "docker-compose.yml")) {
		return projectPath, projectPath, "repo"
	}
	return "", projectPath, entry.RuntimeMode
}

func (c *ConfigClient) RecordStartRequest(name string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	entries, err := c.loadRegistry()
	if err != nil {
		return err
	}

	for i, e := range entries {
		if e.Name == name {
			entries[i].LastStartRequest = time.Now().UTC().Format(time.RFC3339)
			return c.saveRegistry(entries)
		}
	}
	return nil
}

func (c *ConfigClient) UnregisterProject(name string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	entries, err := c.loadRegistry()
	if err != nil {
		return err
	}

	var filtered []ProjectEntry
	for _, e := range entries {
		if e.Name != name {
			filtered = append(filtered, e)
		}
	}
	return c.saveRegistry(filtered)
}

func (c *ConfigClient) GetProjectPath(name string) string {
	if e, ok := c.GetProjectEntry(name); ok {
		return e.Path
	}
	return ""
}

func (c *ConfigClient) ProjectDatabaseName(projectPath, name string) string {
	if e, ok := c.GetProjectEntry(name); ok && e.Database != "" {
		return e.Database
	}
	for _, dir := range []string{c.nonInvasiveProjectDir(name), projectPath} {
		if dir == "" {
			continue
		}
		if data, err := os.ReadFile(filepath.Join(dir, "Dampfile")); err == nil {
			content := string(data)
			if !strings.Contains(content, "database:") {
				return ""
			}
			for _, line := range strings.Split(content, "\n") {
				trimmed := strings.TrimSpace(line)
				if strings.HasPrefix(trimmed, "name:") && strings.HasSuffix(trimmed, "_db") {
					return strings.TrimSpace(strings.TrimPrefix(trimmed, "name:"))
				}
			}
		}
	}
	return strings.ReplaceAll(name, "-", "_") + "_db"
}

type CreateProjectResponse struct {
	Status        string `json:"status"`
	Name          string `json:"name"`
	Domain        string `json:"domain"`
	LocalDomain   string `json:"local_domain"`
	PrimaryURL    string `json:"primary_url"`
	Path          string `json:"path"`
	RuntimeMode   string `json:"runtime_mode"`
	ExecutionMode string `json:"execution_mode"`
	Template      string `json:"template"`
	PHPVersion    string `json:"php_version,omitempty"`
	Database      string `json:"database,omitempty"`
	Output        string `json:"output"`
}

func (c *ConfigClient) writeProjectCaddyRoute(name, domain, localDomain, proxyTarget string) error {
	caddyDir := filepath.Join(c.dampDir, "caddy", "projects.d")
	if err := os.MkdirAll(caddyDir, 0o755); err != nil {
		return fmt.Errorf("failed to create Caddy projects dir: %w", err)
	}
	caddyConfig := fmt.Sprintf("%s, %s {\n    import common\n    reverse_proxy %s\n}\n", domain, localDomain, proxyTarget)
	caddyPath := filepath.Join(caddyDir, name+".caddy")
	return os.WriteFile(caddyPath, []byte(caddyConfig), 0o644)
}

func (c *ConfigClient) CreateProject(req CreateProjectRequest, dc *DockerClient, dbClient *DatabaseClient, startAsync bool) (*CreateProjectResponse, error) {
	name := normalizeProjectName(req.Name)
	if name == "" || !validName.MatchString(name) {
		return nil, fmt.Errorf("invalid project name")
	}

	if req.PHPVersion != "" && (req.Template == "" || isPHPTemplate(req.Template)) {
		req.Template = resolveTemplateForPHP(req.Template, req.PHPVersion)
	}

	templateDir := filepath.Join(c.dampDir, "templates", req.Template)
	if _, err := os.Stat(templateDir); os.IsNotExist(err) {
		return nil, fmt.Errorf("template '%s' not found", req.Template)
	}

	projectPath := strings.TrimSpace(req.Path)
	if projectPath == "" {
		projectPath = filepath.Join(hostHome(), "damp-projects", name)
	}
	projectPath = filepath.Clean(projectPath)
	if !filepath.IsAbs(projectPath) {
		return nil, fmt.Errorf("path must be absolute (e.g. %s/projects/%s)", hostHome(), name)
	}
	if err := os.MkdirAll(projectPath, 0o755); err != nil {
		return nil, fmt.Errorf("cannot create project directory %s: %w", projectPath, err)
	}
	if evalPath, err := filepath.EvalSymlinks(projectPath); err == nil {
		projectPath = evalPath
	}

	info := InspectFolder(projectPath, name, req.Template)
	if req.PHPVersion != "" && isPHPTemplate(info.Template) {
		info.PHPVersion = req.PHPVersion
	}
	if req.CreateDB != nil {
		info.CreateDB = *req.CreateDB
	}
	if req.Database != "" {
		info.Database = req.Database
	} else if info.CreateDB && info.Database == "" {
		info.Database = strings.ReplaceAll(name, "-", "_") + "_db"
	}
	if !info.CreateDB {
		info.Database = ""
	}

	// 1. Best-effort MySQL database creation when MySQL is running
	if info.CreateDB && info.Database != "" && dbClient != nil {
		if err := dbClient.CreateDatabase(info.Database); err != nil {
			log.Printf("Note: MySQL offline or unreachable during project register (%v); SmartStart will create %s when MySQL starts.", err, info.Database)
		}
	}

	// 2. Scaffold starter app ONLY if directory was completely empty
	if err := scaffoldStarterFilesIfEmpty(projectPath, info); err != nil {
		return nil, fmt.Errorf("failed to scaffold starter files: %w", err)
	}

	// 3. Determine Non-Invasive runtime dir (~/.damp/projects/<name>) vs In-Repo mode
	budget := c.ActiveAdaptiveStatus(dc, context.Background()).Budget
	nodeCmd := ""
	if info.Template == "node" {
		nodeCmd = DetectNodeCommand(projectPath)
		if req.WriteInRepo || info.IsEmpty {
			patchViteConfigIfNeeded(projectPath)
		}
	}

	var composeDir string
	runtimeMode := "non-invasive"
	if info.HasCompose || req.WriteInRepo {
		runtimeMode = "repo"
		composeDir = projectPath
		if !info.HasCompose {
			if err := writeRuntimeBundle(projectPath, ".", projectPath, info, nodeCmd, budget, false); err != nil {
				return nil, fmt.Errorf("write repo runtime: %w", err)
			}
		}
	} else {
		// MAMP Non-Invasive Mode: zero Docker files written inside the user's git repository!
		composeDir = c.nonInvasiveProjectDir(name)
		if err := writeRuntimeBundle(composeDir, projectPath, projectPath, info, nodeCmd, budget, true); err != nil {
			return nil, fmt.Errorf("write non-invasive runtime: %w", err)
		}
	}

	proxyTarget := detectComposeUpstream(filepath.Join(composeDir, "docker-compose.yml"), name, info.NodePort)
	if proxyTarget == "" {
		proxyTarget = info.ProxyTarget
	}

	// 4. Write dual-domain Caddy route (<name>.<tld>, <name>.localhost)
	if err := c.writeProjectCaddyRoute(name, info.Domain, info.LocalDomain, proxyTarget); err != nil {
		return nil, fmt.Errorf("failed to write Caddy config: %w", err)
	}

	if err := reloadCaddy(c.dampDir, dc); err != nil {
		log.Printf("caddy reload note: %v", err)
	}

	execMode := normalizeExecutionMode(req.ExecutionMode, info.Template)
	nativePort := 0
	if info.Template == "node" {
		nativePort = native.DeterministicProjectPort(name)
	}

	prevEntry, hadPrev := c.GetProjectEntry(name)
	if err := c.upsertProjectEntry(ProjectEntry{
		Name:          name,
		Path:          projectPath,
		RuntimeDir:    composeDir,
		RuntimeMode:   runtimeMode,
		ExecutionMode: execMode,
		NativePort:    nativePort,
		Active:        startAsync,
		Pinned:        hadPrev && prevEntry.Pinned,
		Disabled:      !startAsync,
		Template:      info.Template,
		PHPVersion:    info.PHPVersion,
		DocumentRoot:  info.DocumentRoot,
		Database:      info.Database,
	}); err != nil {
		return nil, fmt.Errorf("failed to register project: %w", err)
	}

	statusStr := "starting"
	if execMode == "native" {
		statusStr = "running"
		if startAsync {
			if info.Template == "node" {
				_, _ = c.nativeSup.StartNodeProject(name, projectPath, nativePort)
			}
			_ = c.SyncNativeWeb(dc, true)
		}
	} else {
		runStart := func() {
			_ = exec.Command("docker", "network", "create", NetworkName).Run()
			composeCmd := exec.Command("docker", "compose",
				"--project-directory", composeDir,
				"up", "-d", "--build", "--remove-orphans")
			composeCmd.Dir = composeDir
			composeOut, err := composeCmd.CombinedOutput()
			if err != nil {
				log.Printf("Project %s failed to start: %v\nOutput: %s", name, err, string(composeOut))
			} else {
				log.Printf("Project %s started at https://%s (and https://%s)", name, info.LocalDomain, info.Domain)
			}
		}
		if startAsync {
			if dc == nil || dc.Ping(context.Background()) == nil {
				go runStart()
			}
			_ = c.SyncNativeWeb(dc, false)
		}
	}

	targetHost := info.LocalDomain
	if c.HasHostWildcardDNS(dampTLD()) {
		targetHost = info.Domain
	}
	primaryURL := c.nativeSup.FormatURL(targetHost)

	return &CreateProjectResponse{
		Status:        statusStr,
		Name:          name,
		Domain:        info.Domain,
		LocalDomain:   info.LocalDomain,
		PrimaryURL:    primaryURL,
		Path:          projectPath,
		RuntimeMode:   runtimeMode,
		ExecutionMode: execMode,
		Template:      info.Template,
		PHPVersion:    info.PHPVersion,
		Database:      info.Database,
		Output:        fmt.Sprintf("Project '%s' ready (%s · %s) → %s", name, execMode, runtimeMode, primaryURL),
	}, nil
}

// SwitchProjectRuntime implements MAMP-like 1-click PHP version, template, and
// Native <-> Docker execution mode switching.
func (c *ConfigClient) SwitchProjectRuntime(ctx context.Context, name, phpVersion, templateOverride, execModeOverride string, dc *DockerClient, startWorkloads bool) (*ProjectEntry, error) {
	entry, ok := c.GetProjectEntry(name)
	if !ok || entry.Path == "" {
		if autoPath := c.discoverWorkspaceProjectFolder(name); autoPath != "" {
			_ = c.RegisterProject(name, autoPath, "")
			entry, ok = c.GetProjectEntry(name)
		}
	}
	if !ok || entry.Path == "" {
		return nil, errProjectPathRequired
	}

	oldComposeDir, _, _ := c.ResolveComposeDir(name)

	newTpl := strings.TrimSpace(templateOverride)
	newPHP := strings.TrimSpace(phpVersion)
	if newPHP != "" {
		newTpl = resolveTemplateForPHP(firstNonEmpty(newTpl, entry.Template), newPHP)
	} else if newTpl == "" {
		newTpl = entry.Template
	}

	info := InspectFolder(entry.Path, name, newTpl)
	if newPHP != "" && isPHPTemplate(newTpl) {
		info.PHPVersion = newPHP
	}
	if entry.DocumentRoot != "" && newTpl != "php-ancient" {
		info.DocumentRoot = entry.DocumentRoot
	}
	if entry.Database != "" {
		info.Database = entry.Database
		info.CreateDB = true
	}

	desiredExec := entry.ExecutionMode
	if strings.TrimSpace(execModeOverride) != "" {
		desiredExec = strings.TrimSpace(execModeOverride)
	}
	execMode := normalizeExecutionMode(desiredExec, info.Template)

	// Clean up previous Docker or Native workload when switching
	if oldComposeDir != "" && fileExists(filepath.Join(oldComposeDir, "docker-compose.yml")) && dc != nil && dc.Ping(ctx) == nil {
		downCmd := exec.CommandContext(ctx, "docker", "compose", "--project-directory", oldComposeDir, "down", "--remove-orphans")
		downCmd.Dir = oldComposeDir
		_ = downCmd.Run()
	}
	if execMode == "docker" && info.Template == "node" {
		c.nativeSup.StopNodeProject(name)
	}

	budget := c.ActiveAdaptiveStatus(dc, ctx).Budget
	nodeCmd := ""
	if info.Template == "node" {
		nodeCmd = DetectNodeCommand(entry.Path)
	}

	targetDir := c.nonInvasiveProjectDir(name)
	sourceMount := entry.Path
	mode := "non-invasive"
	if entry.RuntimeMode == "repo" && fileExists(filepath.Join(entry.Path, "docker-compose.yml")) {
		targetDir = entry.Path
		sourceMount = "."
		mode = "repo"
	}

	if err := writeRuntimeBundle(targetDir, sourceMount, entry.Path, info, nodeCmd, budget, true); err != nil {
		return nil, err
	}

	proxyTarget := detectComposeUpstream(filepath.Join(targetDir, "docker-compose.yml"), name, info.NodePort)
	if proxyTarget == "" {
		proxyTarget = info.ProxyTarget
	}
	if err := c.writeProjectCaddyRoute(name, info.Domain, info.LocalDomain, proxyTarget); err != nil {
		return nil, err
	}
	_ = reloadCaddy(c.dampDir, dc)

	entry.Template = info.Template
	entry.PHPVersion = info.PHPVersion
	entry.DocumentRoot = info.DocumentRoot
	entry.RuntimeDir = targetDir
	entry.RuntimeMode = mode
	entry.ExecutionMode = execMode
	if info.Template == "node" && entry.NativePort <= 0 {
		entry.NativePort = native.DeterministicProjectPort(name)
	}
	entry.LastStartRequest = time.Now().UTC().Format(time.RFC3339)
	if err := c.upsertProjectEntry(entry); err != nil {
		return nil, err
	}

	if startWorkloads && entry.Active {
		if execMode == "native" {
			if info.Template == "node" && !entry.Disabled {
				_, _ = c.nativeSup.StartNodeProject(name, entry.Path, entry.NativePort)
			}
			_ = c.SyncNativeWeb(dc, c.nativeSup.IsRunning("native-web"))
		} else if dc != nil && dc.Ping(ctx) == nil {
			_ = c.SyncNativeWeb(dc, false)
			go func() {
				_ = exec.Command("docker", "network", "create", NetworkName).Run()
				upCmd := exec.Command("docker", "compose", "--project-directory", targetDir, "up", "-d", "--build", "--remove-orphans")
				upCmd.Dir = targetDir
				if out, err := upCmd.CombinedOutput(); err != nil {
					log.Printf("SwitchRuntime %s failed: %v (%s)", name, err, string(out))
				}
			}()
		}
	} else if startWorkloads && execMode == "native" {
		_ = c.SyncNativeWeb(dc, false)
	}

	return &entry, nil
}

// EjectProject exports a non-invasive project's generated Docker files into its
// source repository when a user explicitly wants to commit them to git.
func (c *ConfigClient) EjectProject(ctx context.Context, name string, dc *DockerClient) (string, error) {
	entry, ok := c.GetProjectEntry(name)
	if !ok || entry.Path == "" {
		return "", fmt.Errorf("project %q not found", name)
	}
	info := InspectFolder(entry.Path, name, entry.Template)
	if entry.PHPVersion != "" {
		info.PHPVersion = entry.PHPVersion
	}
	budget := c.ActiveAdaptiveStatus(dc, ctx).Budget
	nodeCmd := ""
	if info.Template == "node" {
		nodeCmd = DetectNodeCommand(entry.Path)
	}
	if err := writeRuntimeBundle(entry.Path, ".", entry.Path, info, nodeCmd, budget, false); err != nil {
		return "", err
	}
	entry.RuntimeDir = entry.Path
	entry.RuntimeMode = "repo"
	if err := c.upsertProjectEntry(entry); err != nil {
		return "", err
	}
	return entry.Path, nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func HandleCreateProject(w http.ResponseWriter, r *http.Request, cc *ConfigClient, dc *DockerClient, dbClient *DatabaseClient) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req CreateProjectRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "Invalid request body", http.StatusBadRequest)
		return
	}
	req.Name = normalizeProjectName(req.Name)
	if req.Name == "" || (req.Template == "" && req.PHPVersion == "") {
		jsonError(w, "name and template are required", http.StatusBadRequest)
		return
	}

	result, err := cc.CreateProject(req, dc, dbClient, true)
	if err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	jsonResponse(w, result)
}

// ── Project list from Caddy configs & Registry ───────────

type ProjectStatus struct {
	Name          string `json:"name"`
	Domain        string `json:"domain"`
	LocalDomain   string `json:"local_domain"`
	PrimaryURL    string `json:"primary_url"`
	Template      string `json:"template,omitempty"`
	PHPVersion    string `json:"php_version,omitempty"`
	EffectivePHP  string `json:"effective_php,omitempty"`
	DocumentRoot  string `json:"document_root,omitempty"`
	RuntimeMode   string `json:"runtime_mode,omitempty"`
	ExecutionMode string `json:"execution_mode"` // "native" | "docker"
	NativePort    int    `json:"native_port,omitempty"`
	Active        bool   `json:"active,omitempty"`
	Pinned        bool   `json:"pinned,omitempty"`
	Disabled      bool   `json:"disabled,omitempty"`
	Status        string `json:"status"`
	Path          string `json:"path,omitempty"`
	Health        string `json:"health"` // "ok", "broken_path", "unlinked"
}

func readFieldFromDampfile(dir, key string) string {
	if dir == "" {
		return ""
	}
	data, err := os.ReadFile(filepath.Join(dir, "Dampfile"))
	if err != nil {
		return ""
	}
	prefix := key + ":"
	for _, line := range strings.Split(string(data), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, prefix) {
			val := strings.TrimSpace(strings.TrimPrefix(trimmed, prefix))
			return strings.Trim(val, `"'`)
		}
	}
	return ""
}

func (c *ConfigClient) ListProjectsFromCaddy(dc *DockerClient) ([]ProjectStatus, error) {
	var containers []ContainerInfo
	if dc != nil && dc.Ping(context.Background()) == nil {
		containers, _ = dc.GetAllContainers()
	}
	return c.ListProjectsWithContainers(containers)
}

func (c *ConfigClient) ListProjectsWithContainers(containers []ContainerInfo) ([]ProjectStatus, error) {
	caddyDir := filepath.Join(c.dampDir, "caddy", "projects.d")
	entries, err := os.ReadDir(caddyDir)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}

	registry, _ := c.loadRegistry()
	registryMap := make(map[string]ProjectEntry)
	seenNames := make(map[string]bool)
	var projectNames []string

	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".caddy") || name == "registry.json" {
			continue
		}
		pName := strings.TrimSuffix(name, ".caddy")
		seenNames[pName] = true
		projectNames = append(projectNames, pName)
	}
	for _, e := range registry {
		registryMap[e.Name] = e
		if !seenNames[e.Name] && e.Name != "" {
			seenNames[e.Name] = true
			projectNames = append(projectNames, e.Name)
		}
	}

	tld := dampTLD()
	hasWildcardDNS := c.HasHostWildcardDNS(tld)
	nativeWebRunning := c.nativeSup.IsRunning("native-web")
	embeddedPHP := ""
	if webItem, ok := c.runtimeMgr.PrimaryWebServer(); ok {
		embeddedPHP = webItem.EmbeddedPHP
	}
	installedFPM := make(map[string]bool)
	for _, rt := range c.runtimeMgr.Discover() {
		if rt.Kind == runtimes.KindPHP && rt.Installed && rt.FPMPath != "" {
			installedFPM[rt.Version] = true
		}
	}
	projects := []ProjectStatus{}

	for _, projectName := range projectNames {
		health := "ok"
		projectPath := ""
		tpl := ""
		phpVer := ""
		docRoot := ""
		runtimeMode := "non-invasive"
		rawExecMode := ""
		nativePort := 0
		active := false
		pinned := false
		disabled := false

		if reg, ok := registryMap[projectName]; ok {
			projectPath = reg.Path
			tpl = reg.Template
			phpVer = reg.PHPVersion
			docRoot = reg.DocumentRoot
			rawExecMode = reg.ExecutionMode
			nativePort = reg.NativePort
			active = reg.Active
			pinned = reg.Pinned
			disabled = reg.Disabled
			if reg.RuntimeMode != "" {
				runtimeMode = reg.RuntimeMode
			}
			if projectPath != "" {
				if info, err := os.Stat(projectPath); err != nil {
					health = "broken_path"
				} else if !info.IsDir() {
					// Heal accidental file paths in registry.json (e.g. ".../api/Caddyfile" -> ".../api")
					parentDir := filepath.Dir(projectPath)
					if dirExists(parentDir) {
						projectPath = parentDir
						_ = c.RegisterProject(projectName, parentDir, tpl)
					} else {
						health = "broken_path"
					}
				}
				if health == "ok" && fileExists(filepath.Join(projectPath, "docker-compose.yml")) && reg.RuntimeDir == "" {
					runtimeMode = "repo"
				}
			} else {
				health = "unlinked"
			}
		} else {
			health = "unlinked"
		}

		// Smart local workspace auto-link for legacy `.caddy` projects that existed before registry.json
		if projectPath == "" && health == "unlinked" {
			if autoDir := c.discoverWorkspaceProjectFolder(projectName); autoDir != "" {
				_ = c.RegisterProject(projectName, autoDir, tpl)
				projectPath = autoDir
				health = "ok"
			}
		}

		status := "stopped"
		if health == "unlinked" {
			status = "created"
		}
		hasContainers := false
		detectedPath := ""

		for _, ctr := range containers {
			if ctr.IsDamp || !containerMatchesProject(ctr, projectName) {
				continue
			}
			hasContainers = true
			if ctr.HostPath != "" && detectedPath == "" {
				detectedPath = ctr.HostPath
			}
			if ctr.PHPVersion != "" && phpVer == "" {
				phpVer = ctr.PHPVersion
			}
			switch ctr.State {
			case "running":
				status = "running"
			case "created", "restarting":
				if status != "running" {
					status = "starting"
				}
			default:
				if status != "running" && status != "starting" {
					status = "stopped"
				}
			}
		}

		if projectPath == "" && detectedPath != "" && dirExists(detectedPath) {
			_ = c.RegisterProject(projectName, detectedPath, tpl)
			projectPath = detectedPath
			health = "ok"
		}

		composeDir, _, resolvedMode := c.ResolveComposeDir(projectName)
		if resolvedMode != "" {
			runtimeMode = resolvedMode
		}
		if tpl == "" {
			tpl = firstNonEmpty(
				readFieldFromDampfile(composeDir, "type"),
				readFieldFromDampfile(projectPath, "type"),
			)
			if tpl == "" && projectPath != "" && dirExists(projectPath) {
				tpl = DetectTemplate(projectPath)
			}
		}
		if docRoot == "" && projectPath != "" && dirExists(projectPath) {
			docRoot = firstNonEmpty(
				readFieldFromDampfile(composeDir, "document_root"),
				readFieldFromDampfile(projectPath, "document_root"),
				DetectDocumentRoot(projectPath, tpl),
			)
		}
		if phpVer == "" && isPHPTemplate(tpl) {
			phpVer = firstNonEmpty(
				readFieldFromDampfile(composeDir, "php_version"),
				readFieldFromDampfile(projectPath, "php_version"),
			)
			if phpVer == "" {
				switch tpl {
				case "php-ancient":
					phpVer = "5.6"
				case "php-legacy":
					phpVer = "7.4"
				default:
					if projectPath != "" {
						phpVer = DetectPHPVersion(projectPath)
					} else {
						phpVer = "8.4"
					}
				}
			}
		}

		execMode := normalizeExecutionMode(rawExecMode, tpl)
		effectivePHP := phpVer
		if execMode == "native" && phpVer != "" {
			if phpVer != embeddedPHP && !installedFPM[phpVer] && embeddedPHP != "" {
				effectivePHP = embeddedPHP
			}
		}

		if execMode == "native" && health == "ok" {
			if tpl == "node" {
				if nativePort <= 0 {
					nativePort = native.DeterministicProjectPort(projectName)
				}
				if c.nativeSup.IsNodeProjectRunning(projectName) {
					status = "running"
					active = true
				} else {
					status = "stopped"
				}
			} else {
				// Only explicitly started (Active) PHP/WordPress projects light up as running!
				if nativeWebRunning && active && !disabled {
					status = "running"
				} else {
					status = "stopped"
				}
			}
		} else if !hasContainers && health == "ok" {
			if reg, ok := registryMap[projectName]; ok && reg.LastStartRequest != "" {
				if t, parseErr := time.Parse(time.RFC3339, reg.LastStartRequest); parseErr == nil && time.Since(t) < 45*time.Second {
					status = "starting"
				}
			}
		}

		dom := projectName + "." + tld
		localDom := projectName + ".localhost"
		targetHost := localDom
		if hasWildcardDNS {
			targetHost = dom
		}
		primaryURL := "https://" + targetHost
		if execMode == "native" || nativeWebRunning {
			primaryURL = c.nativeSup.FormatURL(targetHost)
		}

		projects = append(projects, ProjectStatus{
			Name:          projectName,
			Domain:        dom,
			LocalDomain:   localDom,
			PrimaryURL:    primaryURL,
			Template:      tpl,
			PHPVersion:    phpVer,
			EffectivePHP:  effectivePHP,
			DocumentRoot:  docRoot,
			RuntimeMode:   runtimeMode,
			ExecutionMode: execMode,
			NativePort:    nativePort,
			Active:        active,
			Pinned:        pinned,
			Disabled:      disabled,
			Status:        status,
			Path:          projectPath,
			Health:        health,
		})
	}

	sort.SliceStable(projects, func(i, j int) bool {
		rank := func(p ProjectStatus) int {
			if p.Status == "running" {
				return 0
			}
			if p.Status == "starting" {
				return 1
			}
			if p.Pinned && p.Health == "ok" {
				return 2
			}
			if p.Health == "ok" {
				return 3
			}
			return 4
		}
		ri, rj := rank(projects[i]), rank(projects[j])
		if ri != rj {
			return ri < rj
		}
		return projects[i].Name < projects[j].Name
	})

	return projects, nil
}

func hasWebProjectMarkers(dir string) bool {
	if !dirExists(dir) {
		return false
	}
	for _, marker := range []string{
		"composer.json",
		"package.json",
		"Dampfile",
		"wp-config.php",
		"index.php",
		"index.html",
		filepath.Join("public", "index.php"),
		filepath.Join("web", "index.php"),
	} {
		if fileExists(filepath.Join(dir, marker)) {
			return true
		}
	}
	return false
}

// discoverWorkspaceProjectFolder safely locates an existing local project directory
// for legacy `.caddy` routes that were created before `registry.json` existed.
// Only runs when c.dampDir is inside a real user workspace or home directory (never hijacks isolated unit test temp dirs).
func (c *ConfigClient) discoverWorkspaceProjectFolder(projectName string) string {
	if projectName == "" || projectName == "damp" || projectName == "mistah" {
		return ""
	}
	if strings.TrimSpace(os.Getenv("DAMP_DISABLE_AUTOLINK")) == "1" {
		return ""
	}
	// Avoid matching real user folders during isolated unit tests using t.TempDir()
	cleanCore := filepath.Clean(c.dampDir)
	if strings.Contains(cleanCore, os.TempDir()) || strings.HasPrefix(cleanCore, "/var/folders/") || strings.HasPrefix(cleanCore, "/private/var/folders/") || strings.HasPrefix(cleanCore, "/tmp/") {
		return ""
	}

	var roots []string
	seenRoot := make(map[string]bool)
	addRoot := func(r string) {
		if r == "" {
			return
		}
		r = filepath.Clean(r)
		if !seenRoot[r] && dirExists(r) {
			seenRoot[r] = true
			roots = append(roots, r)
		}
	}

	// If dampDir is `<workspace>/damp/core`, `<workspace>` is the sibling project root
	repoParent := filepath.Dir(filepath.Dir(cleanCore))
	if filepath.Base(filepath.Dir(cleanCore)) == "damp" {
		addRoot(repoParent)
	}
	if home := hostHome(); home != "" {
		for _, sub := range []string{"sourcecode", "damp-projects", "Sites", "Projects", "code", "dev"} {
			addRoot(filepath.Join(home, sub))
		}
	}

	var candidates []string
	parts := strings.SplitN(projectName, "-", 2)
	for _, root := range roots {
		candidates = append(candidates, filepath.Join(root, projectName))
		candidates = append(candidates, filepath.Join(root, projectName+"-workspace", projectName))
		candidates = append(candidates, filepath.Join(root, projectName+"-workspace"))
		if len(parts) == 2 && parts[0] != "" && parts[1] != "" {
			prefix, suffix := parts[0], parts[1]
			candidates = append(candidates,
				filepath.Join(root, prefix+"-workspace", projectName),
				filepath.Join(root, prefix+"-workspace", suffix),
				filepath.Join(root, prefix, projectName),
				filepath.Join(root, prefix, suffix),
			)
		}
	}

	for _, cand := range candidates {
		if hasWebProjectMarkers(cand) {
			return cand
		}
	}
	return ""
}

// EnsureProjectCompose heals or materializes a non-invasive runtime directory
// on demand if a registered project has a valid source folder but no compose dir yet.
func (c *ConfigClient) EnsureProjectCompose(ctx context.Context, name string, dc *DockerClient) (string, error) {
	c.nativeSup.StopNodeProject(name)
	composeDir, projectPath, _ := c.ResolveComposeDir(name)
	if composeDir != "" {
		return composeDir, nil
	}
	if projectPath == "" || !dirExists(projectPath) {
		return "", fmt.Errorf("project folder missing")
	}
	entry, _ := c.GetProjectEntry(name)
	info := InspectFolder(projectPath, name, entry.Template)
	if entry.PHPVersion != "" {
		info.PHPVersion = entry.PHPVersion
	}
	budget := c.ActiveAdaptiveStatus(dc, ctx).Budget
	nodeCmd := ""
	if info.Template == "node" {
		nodeCmd = DetectNodeCommand(projectPath)
	}
	niDir := c.nonInvasiveProjectDir(name)
	if err := writeRuntimeBundle(niDir, projectPath, projectPath, info, nodeCmd, budget, true); err != nil {
		return "", err
	}
	entry.Name = name
	entry.Path = projectPath
	entry.RuntimeDir = niDir
	entry.RuntimeMode = "non-invasive"
	entry.Template = info.Template
	entry.PHPVersion = info.PHPVersion
	_ = c.upsertProjectEntry(entry)
	return niDir, nil
}

// ── Delete project ───────────────────────────────────────

func (c *ConfigClient) DeleteProject(name string, dc *DockerClient, dbClient *DatabaseClient) (string, error) {
	dumpPath := ""
	var lastErr error

	c.nativeSup.StopNodeProject(name)
	composeDir, projectPath, _ := c.ResolveComposeDir(name)
	dbName := c.ProjectDatabaseName(projectPath, name)

	if composeDir != "" && fileExists(filepath.Join(composeDir, "docker-compose.yml")) && dc != nil && dc.Ping(context.Background()) == nil {
		cmd := exec.Command("docker", "compose", "--project-directory", composeDir, "down", "--remove-orphans")
		cmd.Dir = composeDir
		if out, err := cmd.CombinedOutput(); err != nil {
			log.Printf("compose down warning for %s: %v (%s)", name, err, string(out))
		}
	} else if dc != nil && dc.Ping(context.Background()) == nil {
		_, _ = dc.ProjectAction(context.Background(), name, "stop")
	}

	// Clean up non-invasive runtime cache (~/.damp/projects/<name>) without touching user's code!
	niDir := c.nonInvasiveProjectDir(name)
	if dirExists(niDir) {
		_ = os.RemoveAll(niDir)
	}

	caddyPath := filepath.Join(c.dampDir, "caddy", "projects.d", name+".caddy")
	if err := os.Remove(caddyPath); err != nil && !os.IsNotExist(err) {
		lastErr = fmt.Errorf("remove caddy config: %w", err)
	}

	if dbClient != nil && dbName != "" {
		dbs, _ := dbClient.ListDatabases()
		dbExists := false
		for _, db := range dbs {
			if db == dbName {
				dbExists = true
				break
			}
		}

		if dbExists && projectPath != "" && dirExists(projectPath) {
			timestamp := time.Now().Format("20060102_150405")
			dumpFileName := fmt.Sprintf("%s_db_dump_%s.sql", name, timestamp)
			dumpPath = filepath.Join(projectPath, dumpFileName)
			if err := dbClient.DumpDatabase(dbName, dumpPath); err != nil {
				log.Printf("Warning: failed to dump database %s: %v", dbName, err)
				dumpPath = ""
			}
		}
		_ = dbClient.DropDatabase(dbName)
	}

	if err := c.UnregisterProject(name); err != nil {
		lastErr = fmt.Errorf("unregister project: %w", err)
	}

	_ = reloadCaddy(c.dampDir, dc)
	_ = c.SyncNativeWeb(dc, false)
	return dumpPath, lastErr
}

// ── Project Actions (Start / Stop / Restart / Runtime / Eject) ──

func HandleProjectSubroutes(w http.ResponseWriter, r *http.Request, dc *DockerClient, cc *ConfigClient, dbClient *DatabaseClient) {
	trimmed := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/projects/"), "/")
	parts := strings.Split(trimmed, "/")
	if len(parts) == 0 || parts[0] == "" || !validName.MatchString(parts[0]) {
		jsonError(w, "Invalid project name", http.StatusBadRequest)
		return
	}
	name := parts[0]

	if len(parts) == 1 && r.Method == http.MethodDelete {
		dumpPath, err := cc.DeleteProject(name, dc, dbClient)
		if err != nil {
			jsonError(w, err.Error(), http.StatusInternalServerError)
			return
		}
		resp := map[string]string{"status": "deleted", "name": name}
		if dumpPath != "" {
			resp["dump"] = dumpPath
		}
		jsonResponse(w, resp)
		return
	}

	if len(parts) != 2 || r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	action := parts[1]
	switch action {
	case "runtime":
		var body struct {
			PHPVersion    string `json:"php_version"`
			Template      string `json:"template"`
			ExecutionMode string `json:"execution_mode"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			jsonError(w, "Invalid JSON body", http.StatusBadRequest)
			return
		}
		entry, err := cc.SwitchProjectRuntime(r.Context(), name, body.PHPVersion, body.Template, body.ExecutionMode, dc, true)
		if err == errProjectPathRequired {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusPreconditionRequired)
			_ = json.NewEncoder(w).Encode(map[string]string{
				"error":   "path_required",
				"message": "Project path unknown. Please link a folder first.",
			})
			return
		}
		if err != nil {
			jsonError(w, err.Error(), http.StatusInternalServerError)
			return
		}
		jsonResponse(w, map[string]interface{}{
			"status":         "switching",
			"name":           name,
			"template":       entry.Template,
			"php_version":    entry.PHPVersion,
			"execution_mode": entry.ExecutionMode,
		})
		return

	case "pin":
		pinned, err := cc.ToggleProjectPin(name)
		if err != nil {
			jsonError(w, err.Error(), http.StatusInternalServerError)
			return
		}
		jsonResponse(w, map[string]interface{}{"name": name, "pinned": pinned})
		return

	case "eject":
		dir, err := cc.EjectProject(r.Context(), name, dc)
		if err != nil {
			jsonError(w, err.Error(), http.StatusInternalServerError)
			return
		}
		jsonResponse(w, map[string]string{"status": "ejected", "path": dir})
		return

	case "start", "stop", "restart":
		st, err := cc.HybridProjectAction(r.Context(), name, action, dc, dbClient)
		if err == errProjectPathRequired {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusPreconditionRequired)
			_ = json.NewEncoder(w).Encode(map[string]string{
				"error":   "path_required",
				"message": "Project path unknown. Please link a folder.",
			})
			return
		}
		if err != nil {
			jsonError(w, err.Error(), http.StatusInternalServerError)
			return
		}
		jsonResponse(w, map[string]interface{}{"status": st, "action": action})
		return

	default:
		jsonError(w, "Unknown project action: "+action, http.StatusBadRequest)
	}
}

// ── Doctor Diagnostics (`GET /api/doctor` & `damp doctor`) ──

func (c *ConfigClient) RunDoctor(ctx context.Context, dc *DockerClient) []DoctorCheck {
	var checks []DoctorCheck

	if web, ok := c.runtimeMgr.PrimaryWebServer(); ok {
		detail := fmt.Sprintf("%s %s ready on host (Zero-Docker Native execution active)", web.Label, web.Version)
		if web.EmbeddedPHP != "" {
			detail = fmt.Sprintf("FrankenPHP %s (Caddy SSL + PHP %s) ready natively on host — 0 MB VM overhead", web.Version, web.EmbeddedPHP)
		}
		checks = append(checks, DoctorCheck{
			ID:     "native-web",
			Label:  "Native Web & PHP Engine",
			Status: "ok",
			Detail: detail,
		})
	} else {
		checks = append(checks, DoctorCheck{
			ID:      "native-web",
			Label:   "Native Web & PHP Engine",
			Status:  "warning",
			Detail:  "No native FrankenPHP/Caddy binary installed yet.",
			FixHint: "Run `damp runtime install frankenphp` or click Install in Dashboard Runtimes.",
		})
	}

	if !native.HasPortForwarding() {
		checks = append(checks, DoctorCheck{
			ID:      "port-forwarding",
			Label:   "Clean Port-Free HTTPS (:443 → :8443)",
			Status:  "info",
			Detail:  "Zero-Sudo URLs currently use https://<app>.localhost:8443 (unprivileged user mode).",
			FixHint: "Run `damp trust` once to enable port-free https://<app>.localhost and trust local SSL CA.",
		})
	} else {
		checks = append(checks, DoctorCheck{
			ID:     "port-forwarding",
			Label:  "Clean Port-Free HTTPS (:443)",
			Status: "ok",
			Detail: "Loopback port forwarding active — https://<app>.localhost works without :8443 or root daemons.",
		})
	}

	spec := DockerDaemonSpec{Provider: host.DetectInstalledDockerProvider()}
	if dc != nil {
		spec = dc.DaemonInfo(ctx)
	}
	if !spec.Running {
		checks = append(checks, DoctorCheck{
			ID:     "docker",
			Label:  "Optional Container Engine (" + spec.Provider + ")",
			Status: "info",
			Detail: spec.Provider + " is stopped (0 MB VM RAM). Native projects work without Docker.",
		})
	} else {
		hw := adaptive.ComputeHardware(adaptive.DetectHostRAM(), runtime.NumCPU(), spec.MemTotal, spec.NCPU, spec.Provider)
		if hw.BottleneckNotice != "" {
			checks = append(checks, DoctorCheck{
				ID:      "docker",
				Label:   "Docker Runtime (" + spec.Provider + ")",
				Status:  "warning",
				Detail:  hw.BottleneckNotice,
				FixHint: "Increase Docker Desktop memory limit to >= 6 GiB or use OrbStack.",
			})
		} else {
			checks = append(checks, DoctorCheck{
				ID:     "docker",
				Label:  "Docker Runtime (" + spec.Provider + ")",
				Status: "ok",
				Detail: fmt.Sprintf("%s running (%.1f GiB RAM · %d CPUs)", spec.Provider, float64(hw.EffectiveRAM)/1073741824.0, hw.HostCPUs),
			})
		}
	}

	// Port conflict check when Caddy/MySQL are stopped
	var runningMap = map[string]bool{}
	if spec.Running && dc != nil {
		ctrs, _ := dc.ListContainers(ctx, true)
		for _, ctr := range ctrs {
			if ctr.State == "running" {
				runningMap[ctr.Name] = true
			}
		}
	}

	bind := normalizeLoopbackHost(os.Getenv("DAMP_BIND"))
	portProbes := []struct {
		port  string
		owner string
		label string
	}{
		{"80", "damp-caddy", "HTTP Port 80"},
		{"443", "damp-caddy", "HTTPS Port 443"},
		{firstNonEmpty(os.Getenv("DB_PORT"), "3306"), "damp-db", "MySQL Port"},
	}
	for _, pr := range portProbes {
		conn, err := net.DialTimeout("tcp", net.JoinHostPort(bind, pr.port), 200*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			if !runningMap[pr.owner] {
				checks = append(checks, DoctorCheck{
					ID:      "port-" + pr.port,
					Label:   pr.label + " (:" + pr.port + ")",
					Status:  "warning",
					Detail:  fmt.Sprintf("Port %s is occupied by another host service while %s is stopped.", pr.port, pr.owner),
					FixHint: fmt.Sprintf("Stop local Apache/Nginx/MySQL occupying port %s (e.g. `brew services list` or MAMP).", pr.port),
				})
			} else {
				checks = append(checks, DoctorCheck{
					ID:     "port-" + pr.port,
					Label:  pr.label + " (:" + pr.port + ")",
					Status: "ok",
					Detail: "Active and bound to " + pr.owner,
				})
			}
		} else {
			checks = append(checks, DoctorCheck{
				ID:     "port-" + pr.port,
				Label:  pr.label + " (:" + pr.port + ")",
				Status: "ok",
				Detail: "Available on " + bind,
			})
		}
	}

	tld := dampTLD()
	if c.HasHostWildcardDNS(tld) {
		checks = append(checks, DoctorCheck{
			ID:     "dns",
			Label:  "Local Domains (*." + tld + " + *.localhost)",
			Status: "ok",
			Detail: fmt.Sprintf("Both https://<app>.%s and https://<app>.localhost are active.", tld),
		})
	} else {
		checks = append(checks, DoctorCheck{
			ID:      "dns",
			Label:   "Zero-Sudo Domains (*.localhost)",
			Status:  "info",
			Detail:  fmt.Sprintf("https://<app>.localhost works immediately without sudo. (*.%s wildcard DNS is optional).", tld),
			FixHint: "Optional: run `damp setup-dns` if you also want custom *." + tld + " domains.",
		})
	}

	return checks
}

// ── Browse host filesystem ───────────────────────────────

type DirEntry struct {
	Name  string `json:"name"`
	IsDir bool   `json:"is_dir"`
}

func reloadCaddy(dampDir string, dc *DockerClient) error {
	if dc == nil || dc.Ping(context.Background()) != nil {
		return nil
	}
	out, err := exec.Command("docker", "exec", "damp-caddy", "caddy", "reload", "--config", "/etc/caddy/Caddyfile").CombinedOutput()
	if err == nil {
		return nil
	}

	caddyfilePath := filepath.Join(dampDir, "caddy", "Caddyfile")
	caddyfile, readErr := os.ReadFile(caddyfilePath)
	if readErr != nil {
		return fmt.Errorf("docker exec caddy reload failed (%v: %s) and read Caddyfile failed: %w", err, strings.TrimSpace(string(out)), readErr)
	}
	resp, postErr := http.Post("http://localhost:2019/load", "application/caddyfile", strings.NewReader(string(caddyfile)))
	if postErr != nil {
		return fmt.Errorf("caddy reload failed: %v (%s)", err, strings.TrimSpace(string(out)))
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("caddy reload %s: %s", resp.Status, string(body))
	}
	return nil
}

func dampTLD() string {
	tld := strings.TrimSpace(os.Getenv("DAMP_TLD"))
	if tld == "" || tld == "local" {
		return "test"
	}
	return tld
}

func hostHome() string {
	h := os.Getenv("HOST_HOME")
	if h != "" {
		return h
	}
	h, _ = os.UserHomeDir()
	return h
}

func HandleHomeDir(w http.ResponseWriter, r *http.Request) {
	home := hostHome()
	_, hasMnt := os.Stat("/mnt/c")
	isWSL := hasMnt == nil
	startPath := home
	if startPath == "" {
		startPath = "/"
	}
	parent := filepath.Dir(home)
	if isWSL {
		parent = "/"
	}
	jsonResponse(w, map[string]string{"home": home, "parent": parent, "start": startPath})
}

func HandleBrowse(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	home := hostHome()
	dirPath := r.URL.Query().Get("path")

	_, hasMnt := os.Stat("/mnt/c")
	isWSL := hasMnt == nil

	if dirPath == "" {
		if isWSL {
			dirPath = "/"
		} else if home != "" {
			dirPath = home
		} else {
			dirPath = "/"
		}
	}

	cleanPath := filepath.Clean(dirPath)
	if resolvedPath, err := filepath.EvalSymlinks(cleanPath); err == nil {
		cleanPath = resolvedPath
	}

	allowed := runtime.GOOS == "windows"
	if !allowed {
		homeParent := filepath.Dir(home)
		allowed = cleanPath == "/" ||
			(home != "" && strings.HasPrefix(cleanPath, homeParent)) ||
			strings.HasPrefix(cleanPath, "/mnt") ||
			strings.HasPrefix(cleanPath, "/Volumes") ||
			strings.HasPrefix(cleanPath, "/home")
	}
	if !allowed {
		jsonError(w, "Access restricted", http.StatusForbidden)
		return
	}

	dirs := []DirEntry{}
	if cleanPath == "/" && runtime.GOOS != "windows" {
		for _, name := range []string{"home", "mnt", "Users", "Volumes"} {
			if info, err := os.Stat("/" + name); err == nil && info.IsDir() {
				dirs = append(dirs, DirEntry{Name: name, IsDir: true})
			}
		}
	} else {
		entries, err := os.ReadDir(cleanPath)
		if err != nil {
			jsonError(w, err.Error(), http.StatusInternalServerError)
			return
		}
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name(), ".") {
				continue
			}
			if entry.IsDir() {
				dirs = append(dirs, DirEntry{Name: entry.Name(), IsDir: true})
			}
		}
	}

	jsonResponse(w, map[string]interface{}{
		"path":    cleanPath,
		"entries": dirs,
	})
}

// ── Engine & Core Service Controls (Host Native) ─────────

type ServiceDefinition struct {
	ComposeName   string
	ContainerName string
	Profile       string
	Controllable  bool
}

var managedServices = map[string]ServiceDefinition{
	"caddy":      {ComposeName: "caddy", ContainerName: "damp-caddy", Controllable: true},
	"mysql":      {ComposeName: "db", ContainerName: "damp-db", Controllable: true},
	"postgres":   {ComposeName: "postgres", ContainerName: "damp-postgres", Profile: "postgres", Controllable: true},
	"redis":      {ComposeName: "redis", ContainerName: "damp-redis", Profile: "cache", Controllable: true},
	"phpmyadmin": {ComposeName: "phpmyadmin", ContainerName: "damp-phpmyadmin", Profile: "tools", Controllable: true},
	"mailpit":    {ComposeName: "mailpit", ContainerName: "damp-mailpit", Profile: "mail", Controllable: true},
}

func (c *ConfigClient) composeCommand(args ...string) *exec.Cmd {
	full := append([]string{"compose", "--project-directory", c.dampDir}, args...)
	cmd := exec.Command("docker", full...)
	cmd.Dir = c.dampDir
	return cmd
}

func (c *ConfigClient) syncAdaptiveBudgetsBeforeUp(dc *DockerClient) {
	st := c.ActiveAdaptiveStatus(dc, context.Background())
	_ = adaptive.ApplyToCoreFiles(c.dampDir, st)
	c.LoadEnvIntoProcess()
}

func (c *ConfigClient) composeServiceUp(dc *DockerClient, service ServiceDefinition) (string, error) {
	c.syncAdaptiveBudgetsBeforeUp(dc)
	var args []string
	if service.Profile != "" {
		args = append(args, "--profile", service.Profile)
	}
	args = append(args, "up", "-d", "--remove-orphans", service.ComposeName)
	cmd := c.composeCommand(args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%s: %s", err, string(out))
	}
	return string(out), nil
}

func HandleServiceAction(w http.ResponseWriter, r *http.Request, cc *ConfigClient, dc *DockerClient) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/api/services/")
	parts := strings.SplitN(path, "/", 2)
	if len(parts) != 2 {
		jsonError(w, "Invalid service action", http.StatusBadRequest)
		return
	}
	output, err := cc.HybridServiceAction(r.Context(), dc, parts[0], parts[1])
	if err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	jsonResponse(w, map[string]string{"status": "ok", "service": parts[0], "action": parts[1], "output": output})
}

func (c *ConfigClient) EngineUp(dc *DockerClient, profile string) (string, error) {
	return c.HybridEngineUp(dc, profile)
}

func (c *ConfigClient) EngineDown(dc *DockerClient) (string, error) {
	return c.HybridEngineDown(dc)
}

func HandleEngine(w http.ResponseWriter, r *http.Request, cc *ConfigClient, dc *DockerClient) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	action := strings.TrimPrefix(r.URL.Path, "/api/engine/")
	var out string
	var err error

	switch action {
	case "up":
		out, err = cc.EngineUp(dc, r.URL.Query().Get("profile"))
	case "down":
		out, err = cc.EngineDown(dc)
	default:
		jsonError(w, "Unknown action: "+action, http.StatusBadRequest)
		return
	}

	if err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	jsonResponse(w, map[string]string{"status": "ok", "output": out})
}

func jsonResponse(w http.ResponseWriter, data interface{}) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(data)
}

func jsonError(w http.ResponseWriter, msg string, status int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}
