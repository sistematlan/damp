package internal

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
)

var validName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

type ConfigClient struct {
	dampDir string
	mu      sync.RWMutex
}

type TemplateInfo struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

func NewConfigClient(dampDir string) *ConfigClient {
	return &ConfigClient{dampDir: dampDir}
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

// ── Stack Detection (100% parity with CLI core/bin/damp) ──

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
	case regexp.MustCompile(`8\.[2-3]`).MatchString(req):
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
		return "public"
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
}

func normalizeProjectName(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = regexp.MustCompile(`[^a-z0-9-]+`).ReplaceAllString(s, "-")
	s = regexp.MustCompile(`-+`).ReplaceAllString(s, "-")
	return strings.Trim(s, "-")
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

	info := FolderInspection{
		Name:        name,
		Domain:      name + "." + dampTLD(),
		Template:    tpl,
		HasDampfile: fileExists(filepath.Join(dir, "Dampfile")),
		HasCompose:  fileExists(filepath.Join(dir, "docker-compose.yml")),
		IsEmpty:     isEmpty,
	}

	if tpl == "node" {
		info.NodePort = DetectNodePort(dir)
		info.CreateDB = false
		info.Database = ""
		info.ProxyTarget = fmt.Sprintf("%s:%s", name, info.NodePort)
	} else {
		info.CreateDB = true
		info.Database = strings.ReplaceAll(name, "-", "_") + "_db"
		if tpl == "php-ancient" {
			info.PHPVersion = "5.6"
			info.DocumentRoot = "."
			info.ProxyTarget = name + ":80"
		} else if tpl == "php-legacy" {
			info.PHPVersion = "7.4"
			info.DocumentRoot = DetectDocumentRoot(dir, tpl)
			info.ProxyTarget = name + "-nginx:80"
		} else if tpl == "php-fpm" {
			info.PHPVersion = DetectPHPVersion(dir)
			if info.PHPVersion == "5.6" || info.PHPVersion == "7.4" {
				info.PHPVersion = "8.4"
			}
			info.DocumentRoot = DetectDocumentRoot(dir, tpl)
			info.ProxyTarget = name + "-nginx:80"
		} else if tpl == "wordpress" {
			info.ProxyTarget = name + ":80"
		} else {
			// frankenphp
			info.PHPVersion = DetectPHPVersion(dir)
			if info.PHPVersion == "5.6" || info.PHPVersion == "7.4" {
				info.PHPVersion = "8.4"
			}
			info.DocumentRoot = DetectDocumentRoot(dir, tpl)
			info.ProxyTarget = name + ":80"
		}
	}

	// If an existing docker-compose.yml already defines container_name, honor it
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

// ── File Generators (Dampfile v1.0 standard) ──────────────

func generateDampfileContent(info FolderInspection) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Dampfile v1.0\nversion: \"1.0\"\n\nproject:\n  name: %s\n  domain: %s\n  type: %s\n",
		info.Name, info.Domain, info.Template)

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

	mem := "512m"
	cpus := "1.5"
	if info.Template == "node" {
		mem = "768m"
		cpus = "2.0"
	}
	fmt.Fprintf(&b, "\nresources:\n  memory: %s\n  cpus: %s\n  pids: 256\n", mem, cpus)
	return b.String()
}

func generateComposeContent(info FolderInspection, nodeCmd string) string {
	p := info.Name
	db := info.Database
	if db == "" {
		db = strings.ReplaceAll(p, "-", "_") + "_db"
	}
	labels := fmt.Sprintf("    labels:\n      com.damp.managed: \"true\"\n      com.damp.project: %q\n", p)

	switch info.Template {
	case "frankenphp":
		return fmt.Sprintf(`name: %s
services:
  app:
    build: .
    container_name: %s
    hostname: %s
%s    environment:
      - CI_ENVIRONMENT=development
      - database.default.hostname=damp-db
      - database.default.database=%s
      - database.default.username=root
      - database.default.password=root
      - database.default.DBDriver=MySQLi
      - database.default.port=3306
    volumes:
      - ./:/app
      - ./Caddyfile:/etc/caddy/Caddyfile:ro
    restart: unless-stopped
    mem_limit: 512m
    memswap_limit: 512m
    cpus: 1.5
    pids_limit: 256
    networks:
      - damp

networks:
  damp:
    external: true
`, p, p, p, labels, db)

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
      - ./:/app
    environment:
      - CI_ENVIRONMENT=development
%s    restart: unless-stopped
    mem_limit: 512m
    memswap_limit: 512m
    cpus: 1.5
    pids_limit: 256
    networks:
      - damp

  web:
    image: nginx:alpine
    container_name: %s-nginx
    hostname: %s
%s    volumes:
      - ./nginx.conf:/etc/nginx/conf.d/default.conf:ro
      - ./:/app:ro
    depends_on:
      - app
    restart: unless-stopped
    mem_limit: 128m
    memswap_limit: 128m
    cpus: 0.5
    pids_limit: 128
    networks:
      - damp

networks:
  damp:
    external: true
`, p, p, labels, envExtra, p, p, labels)

	case "php-ancient":
		return fmt.Sprintf(`name: %s
services:
  app:
    build: .
    container_name: %s
    hostname: %s
%s    volumes:
      - ./:/var/www/html
    environment:
      - MYSQL_HOST=damp-db
      - MYSQL_DATABASE=%s
      - MYSQL_USER=root
      - MYSQL_PASSWORD=root
    restart: unless-stopped
    mem_limit: 512m
    memswap_limit: 512m
    cpus: 1.5
    pids_limit: 256
    networks:
      - damp

networks:
  damp:
    external: true
`, p, p, p, labels, db)

	case "node":
		if nodeCmd == "" {
			nodeCmd = "npm install && npm run dev -- --host"
		}
		return fmt.Sprintf(`name: %s
services:
  app:
    image: node:22-alpine
    container_name: %s
    hostname: %s
%s    working_dir: /app
    volumes:
      - ./:/app
    command: sh -c %q
    environment:
      - NODE_ENV=development
      - NODE_OPTIONS=--max-old-space-size=512
    restart: unless-stopped
    mem_limit: 768m
    memswap_limit: 768m
    cpus: 2.0
    pids_limit: 256
    networks:
      - damp

networks:
  damp:
    external: true
`, p, p, p, labels, nodeCmd)

	case "wordpress":
		return fmt.Sprintf(`name: %s
services:
  app:
    image: wordpress:latest
    container_name: %s
    hostname: %s
%s    restart: unless-stopped
    mem_limit: 512m
    memswap_limit: 512m
    cpus: 1.5
    pids_limit: 256
    environment:
      WORDPRESS_DB_HOST: damp-db
      WORDPRESS_DB_USER: root
      WORDPRESS_DB_PASSWORD: root
      WORDPRESS_DB_NAME: %s
    volumes:
      - ./:/var/www/html
    networks:
      - damp

networks:
  damp:
    external: true
`, p, p, p, labels, db)
	}
	return ""
}

func generateDockerfileContent(ptype, phpVer string) string {
	if phpVer == "" {
		phpVer = "8.4"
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

RUN printf '[www]\npm = ondemand\npm.max_children = 5\npm.process_idle_timeout = 10s\npm.max_requests = 500\n' \
    > /usr/local/etc/php-fpm.d/zz-damp.conf

EXPOSE 9000
CMD ["php-fpm"]
`, phpVer, composerTag)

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
		_ = os.WriteFile(cfgPath+".orig", raw, 0644)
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
		_ = os.WriteFile(cfgPath, []byte(content), 0644)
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
		html := fmt.Sprintf("<!doctype html>\n<html><head><meta charset=\"utf-8\"><title>%s</title></head><body style=\"font-family:system-ui;padding:3rem\"><h1>%s is running on DAMP</h1><p>Domain: <code>https://%s</code></p></body></html>\n",
			info.Name, info.Name, info.Domain)
		if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(pkg), 0644); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, "vite.config.js"), []byte(viteCfg), 0644); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dir, "index.html"), []byte(html), 0644)
	}

	targetDir := dir
	if info.DocumentRoot != "" && info.DocumentRoot != "." {
		targetDir = filepath.Join(dir, info.DocumentRoot)
		if err := os.MkdirAll(targetDir, 0755); err != nil {
			return err
		}
	}
	indexPHP := filepath.Join(targetDir, "index.php")
	if !fileExists(indexPHP) {
		php := fmt.Sprintf("<?php\necho '<h1>%s is running on DAMP (PHP ' . PHP_VERSION . ')</h1>';\n", info.Name)
		if err := os.WriteFile(indexPHP, []byte(php), 0644); err != nil {
			return err
		}
	}
	return nil
}

// ── Project Registry & Lifecycle ──────────────────────────

type CreateProjectRequest struct {
	Name     string `json:"name"`
	Template string `json:"template"`
	Path     string `json:"path"`
	CreateDB *bool  `json:"create_db,omitempty"`
	Database string `json:"database,omitempty"`
}

type ProjectEntry struct {
	Name             string `json:"name"`
	Path             string `json:"path"`
	Template         string `json:"template,omitempty"`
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
	if err := os.MkdirAll(filepath.Dir(c.registryPath()), 0755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return fmt.Errorf("encode registry: %w", err)
	}
	return os.WriteFile(c.registryPath(), data, 0644)
}

func (c *ConfigClient) RegisterProject(name, path, template string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	entries, err := c.loadRegistry()
	if err != nil {
		return err
	}

	now := time.Now().UTC().Format(time.RFC3339)
	found := false
	for i, e := range entries {
		if e.Name == name {
			entries[i].Path = path
			if template != "" {
				entries[i].Template = template
			}
			entries[i].LastStartRequest = now
			found = true
			break
		}
	}
	if !found {
		entries = append(entries, ProjectEntry{
			Name:             name,
			Path:             path,
			Template:         template,
			LastStartRequest: now,
		})
	}
	return c.saveRegistry(entries)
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
	c.mu.RLock()
	defer c.mu.RUnlock()

	entries, _ := c.loadRegistry()
	for _, e := range entries {
		if e.Name == name {
			return e.Path
		}
	}
	return ""
}

func (c *ConfigClient) ProjectDatabaseName(projectPath, name string) string {
	if projectPath != "" {
		if data, err := os.ReadFile(filepath.Join(projectPath, "Dampfile")); err == nil {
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
	Status   string `json:"status"`
	Name     string `json:"name"`
	Domain   string `json:"domain"`
	Path     string `json:"path"`
	Template string `json:"template"`
	Database string `json:"database,omitempty"`
	Output   string `json:"output"`
}

func (c *ConfigClient) CreateProject(req CreateProjectRequest, dbClient *DatabaseClient) (*CreateProjectResponse, error) {
	name := normalizeProjectName(req.Name)
	if name == "" || !validName.MatchString(name) {
		return nil, fmt.Errorf("invalid project name")
	}

	templateDir := filepath.Join(c.dampDir, "templates", req.Template)
	if _, err := os.Stat(templateDir); os.IsNotExist(err) {
		return nil, fmt.Errorf("template '%s' not found", req.Template)
	}

	projectPath := strings.TrimSpace(req.Path)
	if projectPath == "" {
		// Default workspace folder when creating a fresh project from UI without specifying a path
		projectPath = filepath.Join(hostHome(), "damp-projects", name)
	}
	projectPath = filepath.Clean(projectPath)
	if !filepath.IsAbs(projectPath) {
		return nil, fmt.Errorf("path must be absolute (e.g. %s/projects/%s)", hostHome(), name)
	}
	if err := os.MkdirAll(projectPath, 0755); err != nil {
		return nil, fmt.Errorf("cannot create project directory %s: %w", projectPath, err)
	}
	if evalPath, err := filepath.EvalSymlinks(projectPath); err == nil {
		projectPath = evalPath
	}

	info := InspectFolder(projectPath, name, req.Template)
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

	// 1. Create MySQL database when requested
	if info.CreateDB && info.Database != "" && dbClient != nil {
		if err := dbClient.CreateDatabase(info.Database); err != nil {
			return nil, fmt.Errorf("failed to create database '%s': %w", info.Database, err)
		}
	}

	// 2. Scaffold starter app if directory was completely empty
	if err := scaffoldStarterFilesIfEmpty(projectPath, info); err != nil {
		return nil, fmt.Errorf("failed to scaffold starter files: %w", err)
	}

	// 3. Generate Dampfile & Docker runtime files only if missing (never clobber custom compose/Dockerfile!)
	if !info.HasDampfile {
		if err := os.WriteFile(filepath.Join(projectPath, "Dampfile"), []byte(generateDampfileContent(info)), 0644); err != nil {
			return nil, fmt.Errorf("failed to write Dampfile: %w", err)
		}
	}

	if !info.HasCompose {
		nodeCmd := ""
		if info.Template == "node" {
			nodeCmd = DetectNodeCommand(projectPath)
			patchViteConfigIfNeeded(projectPath)
		}
		// Remove residual Laravel compose.yaml if generating DAMP docker-compose.yml
		_ = os.Remove(filepath.Join(projectPath, "compose.yaml"))
		if err := os.WriteFile(filepath.Join(projectPath, "docker-compose.yml"), []byte(generateComposeContent(info, nodeCmd)), 0644); err != nil {
			return nil, fmt.Errorf("failed to write docker-compose.yml: %w", err)
		}
	}

	switch info.Template {
	case "frankenphp":
		if !fileExists(filepath.Join(projectPath, "Dockerfile")) {
			_ = os.WriteFile(filepath.Join(projectPath, "Dockerfile"), []byte(generateDockerfileContent(info.Template, info.PHPVersion)), 0644)
		}
		if !fileExists(filepath.Join(projectPath, "Caddyfile")) {
			_ = os.WriteFile(filepath.Join(projectPath, "Caddyfile"), []byte(generateProjectCaddyfile(info.DocumentRoot)), 0644)
		}
	case "php-fpm", "php-legacy":
		if !fileExists(filepath.Join(projectPath, "Dockerfile")) {
			_ = os.WriteFile(filepath.Join(projectPath, "Dockerfile"), []byte(generateDockerfileContent(info.Template, info.PHPVersion)), 0644)
		}
		if !fileExists(filepath.Join(projectPath, "nginx.conf")) {
			_ = os.WriteFile(filepath.Join(projectPath, "nginx.conf"), []byte(generateNginxConf(info.DocumentRoot)), 0644)
		}
	case "php-ancient":
		if !fileExists(filepath.Join(projectPath, "Dockerfile")) {
			_ = os.WriteFile(filepath.Join(projectPath, "Dockerfile"), []byte(generateDockerfileContent(info.Template, "5.6")), 0644)
		}
	}

	// Re-verify actual upstream container:port from docker-compose.yml on disk
	proxyTarget := detectComposeUpstream(filepath.Join(projectPath, "docker-compose.yml"), name, info.NodePort)
	if proxyTarget == "" {
		proxyTarget = info.ProxyTarget
	}

	// 4. Write Caddy route with compression snippet
	caddyDir := filepath.Join(c.dampDir, "caddy", "projects.d")
	if err := os.MkdirAll(caddyDir, 0755); err != nil {
		return nil, fmt.Errorf("failed to create Caddy projects dir: %w", err)
	}
	caddyConfig := fmt.Sprintf("%s {\n    import common\n    reverse_proxy %s\n}\n", info.Domain, proxyTarget)
	caddyPath := filepath.Join(caddyDir, name+".caddy")
	if err := os.WriteFile(caddyPath, []byte(caddyConfig), 0644); err != nil {
		return nil, fmt.Errorf("failed to write Caddy config: %w", err)
	}

	if err := reloadCaddy(c.dampDir); err != nil {
		log.Printf("caddy reload warning: %v", err)
	}

	addHostEntry(info.Domain)

	if err := c.RegisterProject(name, projectPath, info.Template); err != nil {
		return nil, fmt.Errorf("failed to register project: %w", err)
	}

	// 5. Start containers in background
	go func() {
		composeCmd := exec.Command("docker", "compose",
			"--project-directory", projectPath,
			"up", "-d", "--build", "--remove-orphans")
		composeCmd.Dir = projectPath
		composeOut, err := composeCmd.CombinedOutput()
		if err != nil {
			log.Printf("Project %s failed to start: %v\nOutput: %s", name, err, string(composeOut))
		} else {
			log.Printf("Project %s started successfully at https://%s", name, info.Domain)
		}
	}()

	return &CreateProjectResponse{
		Status:   "starting",
		Name:     name,
		Domain:   info.Domain,
		Path:     projectPath,
		Template: info.Template,
		Database: info.Database,
		Output:   fmt.Sprintf("Project '%s' is building and starting at https://%s (%s).", name, info.Domain, projectPath),
	}, nil
}

func HandleCreateProject(w http.ResponseWriter, r *http.Request, cc *ConfigClient, dbClient *DatabaseClient) {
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
	if req.Name == "" || req.Template == "" {
		jsonError(w, "name and template are required", http.StatusBadRequest)
		return
	}

	result, err := cc.CreateProject(req, dbClient)
	if err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	jsonResponse(w, result)
}

// ── Project list from Caddy configs ──────────────────────

type ProjectStatus struct {
	Name     string `json:"name"`
	Domain   string `json:"domain"`
	Template string `json:"template,omitempty"`
	Status   string `json:"status"`
	Path     string `json:"path,omitempty"`
	Health   string `json:"health"` // "ok", "broken_path", "missing_compose", "unlinked"
}

func readTemplateFromDampfile(projectPath string) string {
	if projectPath == "" {
		return ""
	}
	data, err := os.ReadFile(filepath.Join(projectPath, "Dampfile"))
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "type:") {
			return strings.TrimSpace(strings.TrimPrefix(trimmed, "type:"))
		}
	}
	return ""
}

func (c *ConfigClient) ListProjectsFromCaddy(dc *DockerClient) ([]ProjectStatus, error) {
	var containers []ContainerInfo
	if dc != nil {
		containers, _ = dc.GetAllContainers()
	}
	return c.ListProjectsWithContainers(containers)
}

func (c *ConfigClient) ListProjectsWithContainers(containers []ContainerInfo) ([]ProjectStatus, error) {
	caddyDir := filepath.Join(c.dampDir, "caddy", "projects.d")
	entries, err := os.ReadDir(caddyDir)
	if err != nil {
		if os.IsNotExist(err) {
			return []ProjectStatus{}, nil
		}
		return nil, err
	}

	registry, _ := c.loadRegistry()
	registryMap := make(map[string]ProjectEntry)
	for _, e := range registry {
		registryMap[e.Name] = e
	}

	projects := []ProjectStatus{}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".caddy") || name == "registry.json" {
			continue
		}
		projectName := strings.TrimSuffix(name, ".caddy")

		health := "ok"
		projectPath := ""
		tpl := ""

		if reg, ok := registryMap[projectName]; ok {
			projectPath = reg.Path
			tpl = reg.Template
			if projectPath != "" {
				if info, err := os.Stat(projectPath); err != nil || !info.IsDir() {
					health = "broken_path"
				} else if !fileExists(filepath.Join(projectPath, "docker-compose.yml")) {
					health = "missing_compose"
				}
			} else {
				health = "unlinked"
			}
		} else {
			health = "unlinked"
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

		// Smart Link: auto-link if container bind mount reveals project path
		if projectPath == "" && detectedPath != "" && dirExists(detectedPath) {
			log.Printf("SmartLink: Auto-linking project %s to %s", projectName, detectedPath)
			_ = c.RegisterProject(projectName, detectedPath, tpl)
			projectPath = detectedPath
			if fileExists(filepath.Join(projectPath, "docker-compose.yml")) {
				health = "ok"
			} else {
				health = "missing_compose"
			}
		}

		if tpl == "" && projectPath != "" {
			tpl = readTemplateFromDampfile(projectPath)
		}

		if !hasContainers && health == "ok" {
			if reg, ok := registryMap[projectName]; ok && reg.LastStartRequest != "" {
				if t, parseErr := time.Parse(time.RFC3339, reg.LastStartRequest); parseErr == nil && time.Since(t) < 60*time.Second {
					status = "starting"
				}
			}
		}

		projects = append(projects, ProjectStatus{
			Name:     projectName,
			Domain:   projectName + "." + dampTLD(),
			Template: tpl,
			Status:   status,
			Path:     projectPath,
			Health:   health,
		})
	}
	return projects, nil
}

// ── Delete project ───────────────────────────────────────

func (c *ConfigClient) DeleteProject(name string, dc *DockerClient, dbClient *DatabaseClient) (string, error) {
	dumpPath := ""
	var lastErr error

	projectPath := c.GetProjectPath(name)
	dbName := c.ProjectDatabaseName(projectPath, name)

	// 1. Stop and remove project containers
	if projectPath != "" && fileExists(filepath.Join(projectPath, "docker-compose.yml")) {
		cmd := exec.Command("docker", "compose", "--project-directory", projectPath, "down", "--remove-orphans")
		cmd.Dir = projectPath
		if out, err := cmd.CombinedOutput(); err != nil {
			log.Printf("compose down warning for %s: %v (%s)", name, err, string(out))
		}
	} else if dc != nil {
		ctx := context.Background()
		if _, err := dc.ProjectAction(ctx, name, "stop"); err != nil {
			lastErr = fmt.Errorf("stop containers: %w", err)
		}
	}

	// 2. Remove Caddy config
	caddyPath := filepath.Join(c.dampDir, "caddy", "projects.d", name+".caddy")
	if err := os.Remove(caddyPath); err != nil && !os.IsNotExist(err) {
		lastErr = fmt.Errorf("remove caddy config: %w", err)
	}

	// 3. Backup database before dropping (only if configured)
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

		if err := dbClient.DropDatabase(dbName); err != nil {
			lastErr = fmt.Errorf("drop database: %w", err)
		}
	}

	// 4. Unregister
	if err := c.UnregisterProject(name); err != nil {
		lastErr = fmt.Errorf("unregister project: %w", err)
	}

	// 5. Reload Caddy
	if err := reloadCaddy(c.dampDir); err != nil {
		log.Printf("caddy reload warning after delete: %v", err)
	}

	return dumpPath, lastErr
}

func HandleDeleteProject(w http.ResponseWriter, r *http.Request, cc *ConfigClient, dc *DockerClient, dbClient *DatabaseClient) {
	if r.Method != http.MethodDelete {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	name := strings.TrimPrefix(r.URL.Path, "/api/projects/")
	name = strings.TrimSuffix(name, "/")
	if name == "" || !validName.MatchString(name) {
		jsonError(w, "Invalid project name", http.StatusBadRequest)
		return
	}

	dumpPath, err := cc.DeleteProject(name, dc, dbClient)
	if err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}

	response := map[string]string{
		"status": "deleted",
		"name":   name,
	}
	if dumpPath != "" {
		response["dump"] = dumpPath
	}

	jsonResponse(w, response)
}

// ── Browse host filesystem ───────────────────────────────

type DirEntry struct {
	Name  string `json:"name"`
	IsDir bool   `json:"is_dir"`
}

// reloadCaddy reloads Caddy inside damp-caddy using its locked-down localhost:2019 admin API,
// avoiding exposing port 2019 across the bridge network.
func reloadCaddy(dampDir string) error {
	out, err := exec.Command("docker", "exec", "damp-caddy", "caddy", "reload", "--config", "/etc/caddy/Caddyfile").CombinedOutput()
	if err == nil {
		return nil
	}

	// Fallback for non-Docker local test mode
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

func addHostEntry(domain string) {
	if !regexp.MustCompile(`^[a-z0-9.-]+$`).MatchString(domain) {
		return
	}
	// Skip touching /etc/hosts if wildcard DNS is already active
	tld := dampTLD()
	if fileExists("/etc/resolver/"+tld) || fileExists("/etc/dnsmasq.d/damp.conf") {
		return
	}

	if runtime.GOOS == "windows" {
		entry := "127.0.0.1 " + domain
		script := fmt.Sprintf(`
			$path = "C:\Windows\System32\drivers\etc\hosts"
			if (!(Get-Content $path | Select-String -Pattern "%s")) {
				Add-Content -Path $path -Value "`+"`n"+`%s" -ErrorAction SilentlyContinue
			}
		`, regexp.QuoteMeta(domain), entry)
		_ = exec.Command("powershell", "-NoProfile", "-Command", script).Run()
		return
	}

	hostsPath := "/etc/hosts"
	data, err := os.ReadFile(hostsPath)
	if err != nil || strings.Contains(string(data), domain) {
		return
	}
	f, err := os.OpenFile(hostsPath, os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.WriteString(fmt.Sprintf("\n127.0.0.1   %s\n", domain))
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

	homeParent := filepath.Dir(home)
	cleanPath := filepath.Clean(dirPath)

	if resolvedPath, err := filepath.EvalSymlinks(cleanPath); err == nil {
		cleanPath = resolvedPath
	}

	allowed := cleanPath == "/" ||
		strings.HasPrefix(cleanPath, homeParent) ||
		strings.HasPrefix(cleanPath, "/mnt") ||
		strings.HasPrefix(cleanPath, "/home")
	if !allowed {
		jsonError(w, "Access restricted", http.StatusForbidden)
		return
	}

	dirs := []DirEntry{}
	if cleanPath == "/" {
		for _, name := range []string{"home", "mnt", "Users"} {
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

// ── Engine controls ──────────────────────────────────────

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
	"dashboard":  {ComposeName: "dashboard", ContainerName: "damp-dashboard", Controllable: false},
}

func (c *ConfigClient) composeHostDir() string {
	if v := os.Getenv("DAMP_HOST_DIR"); v != "" {
		return v
	}
	out, err := exec.Command("docker", "inspect", "-f",
		`{{range .Mounts}}{{if eq .Destination "`+c.dampDir+`"}}{{.Source}}{{end}}{{end}}`,
		"damp-dashboard").Output()
	if err != nil {
		return ""
	}
	hostDir := strings.TrimSpace(string(out))
	if hostDir == "" || hostDir == c.dampDir {
		return ""
	}
	if _, err := os.Stat(hostDir); err != nil {
		return ""
	}
	return hostDir
}

func (c *ConfigClient) composeProjectName() string {
	if v := os.Getenv("COMPOSE_PROJECT_NAME"); v != "" {
		return v
	}
	for _, name := range []string{"damp-dashboard", "damp-caddy", "damp-db"} {
		out, err := exec.Command("docker", "inspect", "-f",
			`{{index .Config.Labels "com.docker.compose.project"}}`, name).Output()
		if err == nil {
			if p := strings.TrimSpace(string(out)); p != "" {
				return p
			}
		}
	}
	return ""
}

func (c *ConfigClient) composeCommand(args ...string) *exec.Cmd {
	full := []string{"compose"}
	if dir := c.composeHostDir(); dir != "" {
		full = append(full, "--project-directory", dir)
	} else if p := c.composeProjectName(); p != "" {
		full = append(full, "--project-name", p)
	}
	full = append(full, args...)
	cmd := exec.Command("docker", full...)
	cmd.Dir = c.dampDir
	return cmd
}

func (c *ConfigClient) composeServiceUp(service ServiceDefinition) (string, error) {
	args := []string{}
	if service.Profile != "" {
		args = append(args, "--profile", service.Profile)
	}
	args = append(args, "up", "-d", "--no-recreate", service.ComposeName)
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
	service, ok := managedServices[parts[0]]
	if !ok {
		jsonError(w, "Unknown service: "+parts[0], http.StatusNotFound)
		return
	}
	if !service.Controllable {
		jsonError(w, "The dashboard is the control plane and cannot stop itself", http.StatusConflict)
		return
	}

	action := parts[1]
	var output string
	var err error
	switch action {
	case "start":
		output, err = cc.composeServiceUp(service)
	case "stop":
		err = dc.StopContainer(r.Context(), service.ContainerName)
	case "restart":
		err = dc.RestartContainer(r.Context(), service.ContainerName)
		if err != nil {
			output, err = cc.composeServiceUp(service)
		}
	default:
		jsonError(w, "Unknown action: "+action, http.StatusBadRequest)
		return
	}
	if err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	jsonResponse(w, map[string]string{"status": "ok", "service": parts[0], "action": action, "output": output})
}

func (c *ConfigClient) EngineUp() (string, error) {
	cmd := c.composeCommand("up", "-d", "--no-recreate")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%s: %s", err, string(out))
	}
	return string(out), nil
}

func (c *ConfigClient) EngineDown() (string, error) {
	// Keep the dashboard alive so the user can bring services back up from the UI.
	cmd := c.composeCommand("--profile", "full", "stop", "caddy", "db", "postgres", "redis", "phpmyadmin", "mailpit")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%s: %s", err, string(out))
	}
	return string(out), nil
}

func HandleEngine(w http.ResponseWriter, r *http.Request, cc *ConfigClient) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	action := strings.TrimPrefix(r.URL.Path, "/api/engine/")
	var out string
	var err error

	switch action {
	case "up":
		out, err = cc.EngineUp()
	case "down":
		out, err = cc.EngineDown()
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
