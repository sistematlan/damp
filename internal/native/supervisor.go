// Package native supervises zero-Docker native host processes for DAMP:
//   - Master FrankenPHP / Caddy Auto-SSL server (serving all native PHP projects
//     in-process or via shared per-version PHP-FPM pools, plus proxying Node apps)
//   - Shared `ondemand` PHP-FPM pools for secondary PHP versions (7.4, 8.1..8.5)
//   - Native Node.js / Vite / Next / Astro dev servers with live file-backed logs
//   - Native Mailpit single-binary SMTP sandbox
//   - Native Host MySQL / MariaDB / PostgreSQL / Redis control (via Homebrew / systemd)
package native

import (
	"context"
	"fmt"
	"hash/fnv"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sistematlan/damp/internal/runtimes"
)

const (
	DefaultUnprivHTTPPort  = 8480
	DefaultUnprivHTTPSPort = 8443
	NativeAdminPort        = 2029
	maxLogSizeBeforeTrim   = 5 * 1024 * 1024
)

// Route describes one project virtualhost to be served by Native FrankenPHP/Caddy.
type Route struct {
	Name          string // project slug
	Domain        string // e.g. mancii.test
	LocalDomain   string // e.g. mancii.localhost
	ExecutionMode string // "native" | "docker"
	Template      string // "frankenphp", "php-fpm", "php-legacy", "wordpress", "node", etc.
	PHPVersion    string // e.g. "8.4", "8.2", "7.4"
	Path          string // host folder path
	DocumentRoot  string // e.g. "public", "."
	UpstreamAddr  string // e.g. "127.0.0.1:15321" for native Node or Docker hybrid port
}

// ProcessStatus reports a running or stopped native host process so the UI can
// display native processes alongside (or instead of!) Docker containers.
type ProcessStatus struct {
	Name        string `json:"name"` // e.g. "native-web", "native-php-8.2", "native-mailpit", or project name
	Project     string `json:"project,omitempty"`
	Role        string `json:"role"`  // "core" | "project"
	State       string `json:"state"` // "running" | "stopped"
	PID         int    `json:"pid,omitempty"`
	MemoryBytes uint64 `json:"memory_bytes,omitempty"`
	Port        int    `json:"port,omitempty"`
	Detail      string `json:"detail,omitempty"`
	LogPath     string `json:"log_path,omitempty"`
}

// Supervisor manages PID files, logs, Caddyfile generation, PHP-FPM pools, and Node processes.
type Supervisor struct {
	mu          sync.Mutex
	runtimeMgr  *runtimes.Manager
	stateDir    string // ~/.damp
}

func NewSupervisor(mgr *runtimes.Manager) *Supervisor {
	return &Supervisor{
		runtimeMgr: mgr,
		stateDir:   mgr.RootDir(),
	}
}

func (s *Supervisor) RunDir() string {
	return filepath.Join(s.stateDir, "run")
}

func (s *Supervisor) LogsDir() string {
	return filepath.Join(s.stateDir, "logs")
}

func (s *Supervisor) CaddyDataDir() string {
	return filepath.Join(s.stateDir, "caddy-data")
}

func (s *Supervisor) CaddyConfigDir() string {
	return filepath.Join(s.stateDir, "caddy-config")
}

func (s *Supervisor) RootCACertPath() string {
	return filepath.Join(s.CaddyDataDir(), "caddy", "pki", "authorities", "local", "root.crt")
}

func (s *Supervisor) pidFile(id string) string {
	return filepath.Join(s.RunDir(), id+".pid")
}

func (s *Supervisor) LogFile(id string) string {
	return filepath.Join(s.LogsDir(), id+".log")
}

// Ports returns the HTTP and HTTPS ports Native FrankenPHP/Caddy listens on,
// plus whether standard port-free URLs (`https://app.localhost` on 443) are active.
func (s *Supervisor) Ports(bind string) (httpPort, httpsPort int, cleanPort443 bool) {
	if hp, _ := strconv.Atoi(strings.TrimSpace(os.Getenv("DAMP_NATIVE_HTTP_PORT"))); hp > 0 {
		sp, _ := strconv.Atoi(strings.TrimSpace(os.Getenv("DAMP_NATIVE_HTTPS_PORT")))
		if sp <= 0 {
			sp = DefaultUnprivHTTPSPort
		}
		return hp, sp, sp == 443
	}
	if bind == "" {
		bind = "127.0.0.1"
	}
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		return 80, 443, true
	}
	if HasPortForwarding() {
		return DefaultUnprivHTTPPort, DefaultUnprivHTTPSPort, true
	}
	return DefaultUnprivHTTPPort, DefaultUnprivHTTPSPort, false
}

func nativeAdminPort() int {
	if ap, _ := strconv.Atoi(strings.TrimSpace(os.Getenv("DAMP_NATIVE_ADMIN_PORT"))); ap > 0 {
		return ap
	}
	return NativeAdminPort
}

// HasPortForwarding returns true when clean port-free 80/443 routing is active
// (e.g. macOS `/etc/pf.anchors/com.damp` loopback redirect installed by `damp trust`,
// Windows native unprivileged bind, or Linux root/setcap).
func HasPortForwarding() bool {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		return true
	}
	if runtime.GOOS == "darwin" {
		if _, err := os.Stat("/etc/pf.anchors/com.damp"); err == nil {
			return true
		}
	}
	return false
}

// FormatURL builds the clean or `:8443` HTTPS URL for a host depending on port forwarding.
func (s *Supervisor) FormatURL(host string) string {
	_, httpsPort, clean := s.Ports("127.0.0.1")
	if clean || httpsPort == 443 {
		return "https://" + host
	}
	return fmt.Sprintf("https://%s:%d", host, httpsPort)
}

// DeterministicProjectPort assigns a stable loopback port in 15100..15899 for a native Node app.
func DeterministicProjectPort(projectName string) int {
	h := fnv.New32a()
	_, _ = h.Write([]byte(projectName))
	return 15100 + int(h.Sum32()%800)
}

// ── Native Master Web Server (FrankenPHP / Caddy) ────────

// SyncAndStartWeb writes `~/.damp/run/Caddyfile` for all active native routes,
// starts any required secondary PHP-FPM pools, and starts or hot-reloads Native FrankenPHP/Caddy.
func (s *Supervisor) SyncAndStartWeb(routes []Route, bind, tld string, dashboardPort int, ecoMode bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	webItem, ok := s.runtimeMgr.PrimaryWebServer()
	if !ok {
		return fmt.Errorf("no native web engine found (click 'Install FrankenPHP' in Runtimes or run `damp runtime install frankenphp`)")
	}

	for _, dir := range []string{s.RunDir(), s.LogsDir(), s.CaddyDataDir(), s.CaddyConfigDir()} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}

	// Start secondary PHP-FPM pools for any native PHP project requesting a PHP minor
	// different from FrankenPHP's embedded PHP when that FPM binary is installed.
	fpmSockets := make(map[string]string)
	for _, rt := range routes {
		if rt.ExecutionMode != "native" || rt.Template == "node" || rt.PHPVersion == "" {
			continue
		}
		if webItem.ID == "frankenphp" && rt.PHPVersion == webItem.EmbeddedPHP {
			continue // served directly in-process by FrankenPHP!
		}
		if _, already := fpmSockets[rt.PHPVersion]; already {
			continue
		}
		if sock, err := s.ensurePHPFPMLocked(rt.PHPVersion, ecoMode); err == nil && sock != "" {
			fpmSockets[rt.PHPVersion] = sock
		}
	}

	caddyContent := s.buildMasterCaddyfile(webItem, routes, fpmSockets, bind, tld, dashboardPort, ecoMode)
	caddyPath := filepath.Join(s.RunDir(), "Caddyfile")
	if err := os.WriteFile(caddyPath, []byte(caddyContent), 0o644); err != nil {
		return err
	}

	if pid := s.readAlivePID("native-web"); pid > 0 {
		// Hot reload via Caddy admin API / CLI
		reloadCmd := exec.Command(webItem.BinaryPath, "reload", "--config", caddyPath, "--address", fmt.Sprintf("127.0.0.1:%d", nativeAdminPort()))
		reloadCmd.Env = s.caddyEnv()
		if err := reloadCmd.Run(); err == nil {
			return nil
		}
		// Fallback: restart process cleanly if reload failed
		s.stopPIDLocked("native-web")
	}

	args := []string{"run", "--config", caddyPath}
	if _, err := s.spawnLocked("native-web", webItem.BinaryPath, args, s.RunDir(), s.caddyEnv()); err != nil {
		return err
	}
	return nil
}

// SyncWebIfRunning updates & reloads `~/.damp/run/Caddyfile` only if `native-web` is currently running.
func (s *Supervisor) SyncWebIfRunning(routes []Route, bind, tld string, dashboardPort int, ecoMode bool) {
	if !s.IsRunning("native-web") {
		return
	}
	_ = s.SyncAndStartWeb(routes, bind, tld, dashboardPort, ecoMode)
}

func (s *Supervisor) caddyEnv() []string {
	return append(os.Environ(),
		"XDG_DATA_HOME="+s.CaddyDataDir(),
		"XDG_CONFIG_HOME="+s.CaddyConfigDir(),
		"CI_ENVIRONMENT=development",
		"APP_ENV=local",
		"DB_HOST=127.0.0.1",
		"database.default.hostname=127.0.0.1",
		"REDIS_HOST=127.0.0.1",
		"MAIL_HOST=127.0.0.1",
		"MAIL_PORT=1025",
	)
}

func (s *Supervisor) buildMasterCaddyfile(webItem runtimes.Item, routes []Route, fpmSockets map[string]string, bind, tld string, dashboardPort int, ecoMode bool) string {
	if strings.TrimSpace(bind) == "" {
		bind = "127.0.0.1"
	}
	if strings.TrimSpace(tld) == "" {
		tld = "test"
	}
	if dashboardPort <= 0 {
		dashboardPort = 9200
	}
	httpPort, httpsPort, _ := s.Ports(bind)

	var b strings.Builder
	b.WriteString("{\n")
	if webItem.ID == "frankenphp" {
		threads := 4
		if ecoMode {
			threads = 2
		}
		fmt.Fprintf(&b, "\tfrankenphp {\n\t\tnum_threads %d\n\t}\n", threads)
	}
	b.WriteString("\tlocal_certs\n\tskip_install_trust\n")
	fmt.Fprintf(&b, "\thttp_port %d\n\thttps_port %d\n\tadmin 127.0.0.1:%d\n", httpPort, httpsPort, nativeAdminPort())
	b.WriteString("}\n\n")

	fmt.Fprintf(&b, "(damp_common) {\n\tbind %s\n\tencode zstd gzip\n}\n\n", bind)

	// 1. DAMP Control Panel
	fmt.Fprintf(&b, "damp.%s, damp.localhost {\n\timport damp_common\n\treverse_proxy 127.0.0.1:%d\n}\n\n", tld, dashboardPort)

	// 2. Mailpit & PHPMyAdmin
	fmt.Fprintf(&b, "mail.%s, mail.localhost {\n\timport damp_common\n\treverse_proxy 127.0.0.1:8025\n}\n\n", tld)
	pmaPort := strings.TrimSpace(os.Getenv("PMA_PORT"))
	if pmaPort == "" {
		pmaPort = "8080"
	}
	fmt.Fprintf(&b, "pma.%s, pma.localhost {\n\timport damp_common\n\treverse_proxy 127.0.0.1:%s\n}\n\n", tld, pmaPort)

	// 3. Registered Projects
	for _, rt := range routes {
		if rt.Name == "" {
			continue
		}
		dom := rt.Domain
		if dom == "" {
			dom = rt.Name + "." + tld
		}
		localDom := rt.LocalDomain
		if localDom == "" {
			localDom = rt.Name + ".localhost"
		}

		// Node or Docker-bridged upstream
		if rt.Template == "node" || rt.ExecutionMode == "docker" {
			if rt.UpstreamAddr == "" {
				continue
			}
			fmt.Fprintf(&b, "%s, %s {\n\timport damp_common\n\treverse_proxy %s\n}\n\n", dom, localDom, rt.UpstreamAddr)
			continue
		}

		// Native PHP / WordPress project!
		if rt.Path == "" {
			continue
		}
		rootDir := rt.Path
		if rt.DocumentRoot != "" && rt.DocumentRoot != "." {
			cand := filepath.Join(rt.Path, rt.DocumentRoot)
			if st, err := os.Stat(cand); err == nil && st.IsDir() {
				rootDir = cand
			}
		}

		if sock, hasFPM := fpmSockets[rt.PHPVersion]; hasFPM {
			fmt.Fprintf(&b, "%s, %s {\n\timport damp_common\n\troot * %q\n\tphp_fastcgi %s\n\tfile_server\n}\n\n",
				dom, localDom, rootDir, sock)
		} else if webItem.ID == "frankenphp" {
			fmt.Fprintf(&b, "%s, %s {\n\timport damp_common\n\troot * %q\n\tphp_server\n}\n\n",
				dom, localDom, rootDir)
		}
	}

	return b.String()
}

// ensurePHPFPMLocked starts a lightweight `ondemand` PHP-FPM pool for `ver` if installed.
func (s *Supervisor) ensurePHPFPMLocked(ver string, ecoMode bool) (string, error) {
	for _, it := range s.runtimeMgr.Discover() {
		if it.Kind != runtimes.KindPHP || it.Version != ver || !it.Installed || it.FPMPath == "" {
			continue
		}
		poolID := "native-php-" + ver
		sockPath := filepath.Join(s.RunDir(), "php-"+ver+".sock")
		caddyUpstream := "unix/" + sockPath
		if runtime.GOOS == "windows" {
			port := 19000 + int(ver[len(ver)-1]-'0')*10
			sockPath = fmt.Sprintf("127.0.0.1:%d", port)
			caddyUpstream = sockPath
		}

		if s.readAlivePID(poolID) > 0 {
			return caddyUpstream, nil
		}

		maxChildren := 5
		if ecoMode {
			maxChildren = 2
		}
		confPath := filepath.Join(s.RunDir(), "php-fpm-"+ver+".conf")
		errLog := s.LogFile(poolID)
		conf := fmt.Sprintf(`[global]
error_log = %s
daemonize = no

[www]
listen = %s
pm = ondemand
pm.max_children = %d
pm.process_idle_timeout = 10s
pm.max_requests = 500
clear_env = no
`, errLog, sockPath, maxChildren)
		if err := os.WriteFile(confPath, []byte(conf), 0o644); err != nil {
			return "", err
		}
		if strings.HasPrefix(caddyUpstream, "unix/") {
			_ = os.Remove(sockPath)
		}
		if _, err := s.spawnLocked(poolID, it.FPMPath, []string{"--nodaemonize", "--fpm-config", confPath}, s.RunDir(), s.caddyEnv()); err != nil {
			return "", err
		}
		return caddyUpstream, nil
	}
	return "", fmt.Errorf("PHP %s FPM not installed natively", ver)
}

// ── Native Node / Vite / Next / Astro Supervisor ─────────

// StartNodeProject launches a Node/Vite/Next/Astro dev server natively on the host
// (zero Docker volume overhead!) bound to `127.0.0.1:<port>`.
func (s *Supervisor) StartNodeProject(projectName, projectPath string, port int) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	procID := "proj-" + projectName
	if pid := s.readAlivePID(procID); pid > 0 {
		return port, nil
	}

	nodeItem := s.findRuntime(runtimes.KindNode)
	if !nodeItem.Installed {
		return 0, fmt.Errorf("Node.js is not installed on the host")
	}

	if port <= 0 {
		port = DeterministicProjectPort(projectName)
	}

	nodeBinDir := filepath.Dir(nodeItem.BinaryPath)
	env := prependPathEnv(os.Environ(), nodeBinDir)
	env = append(env,
		fmt.Sprintf("PORT=%d", port),
		"HOST=127.0.0.1",
		"BROWSER=none",
	)

	cmdStr := buildNativeNodeDevCommand(projectPath, port)
	var bin string
	var args []string
	if runtime.GOOS == "windows" {
		bin = "cmd.exe"
		args = []string{"/C", cmdStr}
	} else {
		bin = "/bin/sh"
		args = []string{"-c", cmdStr}
	}

	if _, err := s.spawnLocked(procID, bin, args, projectPath, env); err != nil {
		return 0, err
	}
	return port, nil
}

func buildNativeNodeDevCommand(dir string, port int) string {
	pm := "npm"
	if fileExists(filepath.Join(dir, "bun.lockb")) || fileExists(filepath.Join(dir, "bun.lock")) {
		if _, err := exec.LookPath("bun"); err == nil {
			pm = "bun"
		}
	} else if fileExists(filepath.Join(dir, "pnpm-lock.yaml")) {
		if _, err := exec.LookPath("pnpm"); err == nil {
			pm = "pnpm"
		}
	}

	installPrefix := ""
	if !dirExists(filepath.Join(dir, "node_modules")) {
		installPrefix = pm + " install && "
	}

	pkgRaw, _ := os.ReadFile(filepath.Join(dir, "package.json"))
	pkg := string(pkgRaw)
	switch {
	case strings.Contains(pkg, `"next"`):
		return fmt.Sprintf("%s%s run dev -- -p %d -H 127.0.0.1", installPrefix, pm, port)
	case strings.Contains(pkg, `"astro"`), strings.Contains(pkg, `"vite"`), strings.Contains(pkg, `"@sveltejs/kit"`), strings.Contains(pkg, `"nuxt"`):
		return fmt.Sprintf("%s%s run dev -- --port %d --strictPort --host 127.0.0.1", installPrefix, pm, port)
	case strings.Contains(pkg, `"@angular/cli"`):
		return fmt.Sprintf("%s%s start -- --port %d --host 127.0.0.1", installPrefix, pm, port)
	case strings.Contains(pkg, `"react-scripts"`):
		return fmt.Sprintf("%s%s start", installPrefix, pm)
	default:
		return fmt.Sprintf("%s%s run dev -- --port %d --host 127.0.0.1", installPrefix, pm, port)
	}
}

func (s *Supervisor) StopNodeProject(projectName string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopPIDLocked("proj-" + projectName)
}

func (s *Supervisor) IsNodeProjectRunning(projectName string) bool {
	return s.IsRunning("proj-" + projectName)
}

// ── Native Mailpit & Host Databases ──────────────────────

func (s *Supervisor) StartMailpit() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.readAlivePID("native-mailpit") > 0 {
		return nil
	}
	mp := s.findRuntime(runtimes.KindMailpit)
	if !mp.Installed {
		return fmt.Errorf("Mailpit binary not installed yet (click Install Mailpit in Runtimes or run `damp runtime install mailpit`)")
	}
	args := []string{"--listen", "127.0.0.1:8025", "--smtp", "127.0.0.1:1025"}
	_, err := s.spawnLocked("native-mailpit", mp.BinaryPath, args, s.RunDir(), os.Environ())
	return err
}

func (s *Supervisor) StopMailpit() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopPIDLocked("native-mailpit")
}

// ControlHostDB starts or stops a native host database/cache service (`mysql`,
// `postgres`, `redis`) via Homebrew `brew services` on macOS or `systemctl` on Linux.
func (s *Supervisor) ControlHostDB(service, action string) error {
	if runtime.GOOS == "darwin" {
		brewBin := ""
		for _, c := range []string{"/opt/homebrew/bin/brew", "/usr/local/bin/brew"} {
			if fileExists(c) {
				brewBin = c
				break
			}
		}
		if brewBin == "" {
			return fmt.Errorf("Homebrew not found to control native %s", service)
		}
		formula := resolveBrewFormula(brewBin, service)
		if formula == "" {
			return fmt.Errorf("native %s formula is not installed in Homebrew", service)
		}
		out, err := exec.Command(brewBin, "services", action, formula).CombinedOutput()
		if err != nil {
			return fmt.Errorf("brew services %s %s: %w (%s)", action, formula, err, strings.TrimSpace(string(out)))
		}
		s.waitForHostDBState(service, action)
		return nil
	}
	if runtime.GOOS == "linux" {
		unit := service
		if service == "mysql" && !fileExists("/lib/systemd/system/mysql.service") {
			unit = "mariadb"
		}
		if service == "postgres" {
			unit = "postgresql"
		}
		out, err := exec.Command("systemctl", action, unit).CombinedOutput()
		if err != nil {
			return fmt.Errorf("run `sudo systemctl %s %s`: %s", action, unit, strings.TrimSpace(string(out)))
		}
		s.waitForHostDBState(service, action)
		return nil
	}
	return fmt.Errorf("manage native %s via Windows Services or use Docker mode", service)
}

func (s *Supervisor) waitForHostDBState(service, action string) {
	port := 0
	switch service {
	case "mysql":
		port, _ = strconv.Atoi(strings.TrimSpace(os.Getenv("DB_PORT")))
		if port <= 0 {
			port = 3306
		}
	case "postgres":
		port, _ = strconv.Atoi(strings.TrimSpace(os.Getenv("PG_PORT")))
		if port <= 0 {
			port = 5432
		}
	case "redis":
		port, _ = strconv.Atoi(strings.TrimSpace(os.Getenv("REDIS_PORT")))
		if port <= 0 {
			port = 6379
		}
	}
	if port <= 0 {
		return
	}
	wantUp := action == "start" || action == "restart"
	wantDown := action == "stop"
	if !wantUp && !wantDown {
		return
	}
	bind := strings.TrimSpace(os.Getenv("DAMP_BIND"))
	if bind == "" || bind == "0.0.0.0" {
		bind = "127.0.0.1"
	}
	for i := 0; i < 16; i++ {
		up := IsTCPListening(bind, port)
		if (wantUp && up) || (wantDown && !up) {
			return
		}
		time.Sleep(250 * time.Millisecond)
	}
}

func resolveBrewFormula(brewBin, service string) string {
	optRoot := filepath.Join(filepath.Dir(filepath.Dir(brewBin)), "opt")
	var prefixes []string
	switch service {
	case "mysql":
		prefixes = []string{"mysql@8.4", "mysql@8.0", "mysql", "mariadb"}
	case "postgres":
		prefixes = []string{"postgresql@17", "postgresql@16", "postgresql@15", "postgresql"}
	case "redis":
		prefixes = []string{"redis"}
	}
	for _, p := range prefixes {
		if dirExists(filepath.Join(optRoot, p)) {
			return p
		}
	}
	return ""
}

// IsTCPListening returns true when host:port accepts a TCP connection.
func IsTCPListening(host string, port int) bool {
	if host == "" {
		host = "127.0.0.1"
	}
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(port)), 220*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// StopAll stops Native FrankenPHP/Caddy, all shared PHP-FPM pools, Native Mailpit,
// and all running Native Node projects.
func (s *Supervisor) StopAll(alsoStopHostMySQL bool) {
	s.mu.Lock()
	entries, _ := os.ReadDir(s.RunDir())
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".pid") {
			id := strings.TrimSuffix(e.Name(), ".pid")
			s.stopPIDLocked(id)
		}
	}
	s.mu.Unlock()

	if alsoStopHostMySQL {
		_ = s.ControlHostDB("mysql", "stop")
	}
}

// StopIdleProjects stops all running Native Node project dev servers (except keepProject)
// and Native Mailpit to free RAM immediately for Eco/Meet mode.
func (s *Supervisor) StopIdleProjects(keepProject string) (stopped []string, freedBytes uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()

	entries, _ := os.ReadDir(s.RunDir())
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".pid") {
			continue
		}
		id := strings.TrimSuffix(e.Name(), ".pid")
		if id == "native-mailpit" || (strings.HasPrefix(id, "proj-") && strings.TrimPrefix(id, "proj-") != keepProject) {
			pid := s.readAlivePID(id)
			if pid > 0 {
				rss := ProcessRSSBytes(pid)
				if rss == 0 {
					rss = 48 * 1024 * 1024
				}
				s.stopPIDLocked(id)
				stopped = append(stopped, id)
				freedBytes += rss
			}
		}
	}
	return stopped, freedBytes
}

// ListProcesses returns live status & RSS memory of all active native processes.
func (s *Supervisor) ListProcesses() []ProcessStatus {
	entries, err := os.ReadDir(s.RunDir())
	if err != nil {
		return nil
	}
	var list []ProcessStatus
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".pid") {
			continue
		}
		id := strings.TrimSuffix(e.Name(), ".pid")
		pid := s.readAlivePID(id)
		if pid <= 0 {
			continue
		}
		role := "core"
		proj := ""
		if strings.HasPrefix(id, "proj-") {
			role = "project"
			proj = strings.TrimPrefix(id, "proj-")
		}
		list = append(list, ProcessStatus{
			Name:        id,
			Project:     proj,
			Role:        role,
			State:       "running",
			PID:         pid,
			MemoryBytes: ProcessRSSBytes(pid),
			LogPath:     s.LogFile(id),
		})
	}
	return list
}

func (s *Supervisor) IsRunning(id string) bool {
	return s.readAlivePID(id) > 0
}

// StreamLogFile tails `~/.damp/logs/<id>.log` and emits lines until ctx is cancelled.
func (s *Supervisor) StreamLogFile(ctx context.Context, id string, emit func(string) error) error {
	logPath := s.LogFile(id)
	f, err := os.Open(logPath)
	if err != nil {
		return fmt.Errorf("no native logs yet for %s", id)
	}
	defer f.Close()

	// Seek to last ~16 KiB for recent context
	if st, err := f.Stat(); err == nil && st.Size() > 16384 {
		_, _ = f.Seek(st.Size()-16384, io.SeekStart)
	}

	buf := make([]byte, 4096)
	var partial string
	for {
		n, readErr := f.Read(buf)
		if n > 0 {
			chunk := partial + string(buf[:n])
			lines := strings.Split(chunk, "\n")
			partial = lines[len(lines)-1]
			for _, ln := range lines[:len(lines)-1] {
				if err := emit(strings.TrimRight(ln, "\r")); err != nil {
					return err
				}
			}
		}
		if readErr == io.EOF {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(350 * time.Millisecond):
				continue
			}
		}
		if readErr != nil {
			return readErr
		}
	}
}

// ── Internal Process Helpers ─────────────────────────────

func (s *Supervisor) findRuntime(k runtimes.Kind) runtimes.Item {
	for _, it := range s.runtimeMgr.Discover() {
		if it.Kind == k && it.Installed {
			return it
		}
	}
	return runtimes.Item{}
}

func (s *Supervisor) readAlivePID(id string) int {
	raw, err := os.ReadFile(s.pidFile(id))
	if err != nil {
		return 0
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || pid <= 1 {
		return 0
	}
	if !IsProcessAlive(pid) {
		_ = os.Remove(s.pidFile(id))
		return 0
	}
	return pid
}

func (s *Supervisor) spawnLocked(id, bin string, args []string, workDir string, env []string) (int, error) {
	if err := os.MkdirAll(s.RunDir(), 0o755); err != nil {
		return 0, err
	}
	if err := os.MkdirAll(s.LogsDir(), 0o755); err != nil {
		return 0, err
	}

	logPath := s.LogFile(id)
	var startOffset int64
	if st, err := os.Stat(logPath); err == nil {
		if st.Size() > maxLogSizeBeforeTrim {
			_ = os.Truncate(logPath, 0)
		} else {
			startOffset = st.Size()
		}
	}
	lf, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return 0, err
	}

	cmd := exec.Command(bin, args...)
	cmd.Dir = workDir
	cmd.Env = env
	cmd.Stdout = lf
	cmd.Stderr = lf
	configureDetachedProcess(cmd)

	if err := cmd.Start(); err != nil {
		lf.Close()
		return 0, fmt.Errorf("start %s (%s): %w", id, bin, err)
	}
	pid := cmd.Process.Pid
	_ = os.WriteFile(s.pidFile(id), []byte(strconv.Itoa(pid)), 0o644)

	// Reap child process on exit so crashed or stopped processes never remain Unix zombies
	// (which would otherwise fool kill(pid, 0) into reporting them as still running).
	waitCh := make(chan error, 1)
	go func() {
		wErr := cmd.Wait()
		_ = lf.Close()
		waitCh <- wErr
	}()

	// Verify the daemon survived initial boot (~280ms) before claiming success.
	select {
	case wErr := <-waitCh:
		_ = os.Remove(s.pidFile(id))
		detail := readRecentLogSnippet(logPath, startOffset)
		if detail != "" {
			return 0, fmt.Errorf("%s failed to start: %s", id, detail)
		}
		if wErr != nil {
			return 0, fmt.Errorf("%s exited immediately: %w", id, wErr)
		}
		return 0, fmt.Errorf("%s exited immediately after startup", id)
	case <-time.After(280 * time.Millisecond):
		return pid, nil
	}
}

func readRecentLogSnippet(logPath string, offset int64) string {
	f, err := os.Open(logPath)
	if err != nil {
		return ""
	}
	defer f.Close()
	if offset > 0 {
		_, _ = f.Seek(offset, io.SeekStart)
	}
	raw, err := io.ReadAll(io.LimitReader(f, 8192))
	if err != nil || len(raw) == 0 {
		return ""
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	var tail []string
	for i := len(lines) - 1; i >= 0 && len(tail) < 3; i-- {
		ln := strings.TrimSpace(lines[i])
		if ln != "" {
			tail = append([]string{ln}, tail...)
		}
	}
	msg := strings.Join(tail, " | ")
	if len(msg) > 260 {
		msg = msg[len(msg)-260:]
	}
	return msg
}

func (s *Supervisor) stopPIDLocked(id string) {
	raw, err := os.ReadFile(s.pidFile(id))
	if err != nil {
		return
	}
	_ = os.Remove(s.pidFile(id))
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || pid <= 1 {
		return
	}
	TerminateProcessGroup(pid)
	for i := 0; i < 12; i++ {
		if !IsProcessAlive(pid) {
			return
		}
		time.Sleep(80 * time.Millisecond)
	}
	ForceKillProcessGroup(pid)
}

func prependPathEnv(env []string, dir string) []string {
	sep := string(os.PathListSeparator)
	out := make([]string, 0, len(env)+1)
	replaced := false
	for _, kv := range env {
		if strings.HasPrefix(kv, "PATH=") {
			out = append(out, "PATH="+dir+sep+strings.TrimPrefix(kv, "PATH="))
			replaced = true
		} else {
			out = append(out, kv)
		}
	}
	if !replaced {
		out = append(out, "PATH="+dir)
	}
	return out
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

func dirExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}
