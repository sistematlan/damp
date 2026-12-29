package controlplane

import (
	"context"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"syscall"
	"time"

	"github.com/sistematlan/damp/internal/adaptive"
	"github.com/sistematlan/damp/internal/host"
	"github.com/sistematlan/damp/internal/native"
)

//go:embed web/*
var webFS embed.FS

// FaviconSVG returns the embedded DAMP SVG icon for Linux desktop shortcuts.
func FaviconSVG() string {
	data, _ := webFS.ReadFile("web/favicon.svg")
	return string(data)
}

// Options configures the shared Host Control Plane server (used identically by
// `damp` Lite HTTP server AND Phase 2 `DAMP Desktop` Wails AssetServer).
type Options struct {
	CoreDir string
	Version string
}

// Server owns the Host Control Plane HTTP mux, Docker socket client, DB clients,
// and Adaptive Hardware Engine.
type Server struct {
	opts    Options
	docker  *DockerClient
	config  *ConfigClient
	handler http.Handler
}

func ensureDesktopPATH() {
	if runtime.GOOS == "windows" {
		return
	}
	cur := os.Getenv("PATH")
	extra := []string{"/opt/homebrew/bin", "/usr/local/bin", "/usr/bin", "/bin", "/usr/sbin", "/sbin"}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		extra = append([]string{filepath.Join(home, ".orbstack", "bin"), filepath.Join(home, ".rd", "bin")}, extra...)
	}
	existing := make(map[string]bool)
	for _, p := range strings.Split(cur, ":") {
		if p != "" {
			existing[p] = true
		}
	}
	var add []string
	for _, p := range extra {
		if !existing[p] {
			add = append(add, p)
		}
	}
	if len(add) > 0 {
		_ = os.Setenv("PATH", strings.Join(add, ":")+":"+cur)
	}
}

func NewServer(opts Options) *Server {
	ensureDesktopPATH()
	if opts.Version == "" {
		opts.Version = "1.0.0"
	}
	cc := NewConfigClient(opts.CoreDir)
	dc := NewDockerClient()

	s := &Server{
		opts:   opts,
		docker: dc,
		config: cc,
	}
	s.handler = loggingMiddleware(securityMiddleware(recoveryMiddleware(s.buildMux())))
	return s
}

func (s *Server) Handler() http.Handler {
	return s.handler
}

func (s *Server) Docker() *DockerClient {
	return s.docker
}

func (s *Server) Config() *ConfigClient {
	return s.config
}

func (s *Server) currentDBClients() (*DatabaseClient, *PostgresClient, string, string) {
	s.config.LoadEnvIntoProcess()
	bind := firstNonEmpty(os.Getenv("DB_HOST"), os.Getenv("DAMP_BIND"), "127.0.0.1")
	pass := firstNonEmpty(os.Getenv("DB_ROOT_PASSWORD"), "root")
	dbPort := firstNonEmpty(os.Getenv("DB_PORT"), "3306")
	pgPort := firstNonEmpty(os.Getenv("PG_PORT"), "5432")
	redisPort := firstNonEmpty(os.Getenv("REDIS_PORT"), "6379")

	return NewDatabaseClient(bind, dbPort, pass),
		NewPostgresClient(bind, pgPort, pass),
		bind,
		redisPort
}

func recoveryMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if err := recover(); err != nil {
				log.Printf("[PANIC ERROR] %v\nStack: %s", err, debug.Stack())
				if r.Header.Get("Accept") == "text/event-stream" {
					fmt.Fprintf(w, "event: error\ndata: Internal server error\n\n")
					return
				}
				http.Error(w, "Internal server error", http.StatusInternalServerError)
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func configuredDashboardHosts() map[string]bool {
	tld := strings.ToLower(strings.TrimSpace(os.Getenv("DAMP_TLD")))
	if tld == "" {
		tld = "test"
	}
	hosts := map[string]bool{
		"localhost":       true,
		"127.0.0.1":       true,
		"::1":             true,
		"damp-dashboard":  true,
		"damp." + tld:     true,
		"damp.localhost":  true,
		"wails.localhost": true, // Phase 2 Wails native WebView origin
	}
	if customDomain := strings.ToLower(strings.TrimSpace(os.Getenv("DAMP_DOMAIN"))); customDomain != "" {
		hosts[customDomain] = true
	}
	if bind := strings.ToLower(strings.TrimSpace(os.Getenv("DAMP_BIND"))); bind != "" && bind != "0.0.0.0" {
		hosts[bind] = true
	}
	return hosts
}

func stripHostPort(hostport string) string {
	hostport = strings.TrimSpace(strings.ToLower(hostport))
	if hostport == "" {
		return ""
	}
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		return strings.Trim(h, "[]")
	}
	return strings.Trim(hostport, "[]")
}

func isAllowedHost(hostHeader string) bool {
	h := stripHostPort(hostHeader)
	if h == "" {
		return false
	}
	return configuredDashboardHosts()[h]
}

func isLocalOrigin(origin string) bool {
	if origin == "" {
		return true
	}
	if strings.HasPrefix(origin, "wails://") {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	h := strings.ToLower(strings.Trim(u.Hostname(), "[]"))
	return configuredDashboardHosts()[h]
}

func checkDashboardToken(r *http.Request) bool {
	expected := strings.TrimSpace(os.Getenv("DAMP_DASHBOARD_TOKEN"))
	if expected == "" {
		return true
	}
	candidate := ""
	if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
		candidate = strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
	}
	if candidate == "" {
		candidate = strings.TrimSpace(r.Header.Get("X-Damp-Token"))
	}
	if candidate == "" {
		if c, err := r.Cookie("damp_token"); err == nil {
			candidate = strings.TrimSpace(c.Value)
		}
	}
	if candidate == "" {
		candidate = strings.TrimSpace(r.URL.Query().Get("token"))
	}
	return subtle.ConstantTimeCompare([]byte(candidate), []byte(expected)) == 1
}

func securityMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "" && !isAllowedHost(r.Host) {
			http.Error(w, "Host not allowed", http.StatusForbidden)
			return
		}

		origin := r.Header.Get("Origin")
		if origin != "" {
			if !isLocalOrigin(origin) {
				http.Error(w, "Origin not allowed", http.StatusForbidden)
				return
			}
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Vary", "Origin")
		}
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-Damp-Token")

		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}

		if strings.HasPrefix(r.URL.Path, "/api/") && !checkDashboardToken(r) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"Authentication token required (DAMP_DASHBOARD_TOKEN)"}`))
			return
		}

		next.ServeHTTP(w, r)
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func (w *statusWriter) Flush() {
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (w *statusWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func loggingMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(sw, r)
		if r.URL.Path != "/api/status" && r.URL.Path != "/api/events" {
			log.Printf("%s %s %d %v", r.Method, r.URL.Path, sw.status, time.Since(start))
		}
	})
}

func (s *Server) buildMux() *http.ServeMux {
	mux := http.NewServeMux()

	mux.HandleFunc("/api/status", s.handleStatus)
	mux.HandleFunc("/api/doctor", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		jsonResponse(w, s.config.RunDoctor(r.Context(), s.docker))
	})
	mux.HandleFunc("/api/docker/start", s.handleStartDocker)
	mux.HandleFunc("/api/migrate", s.handleMigrate)
	mux.HandleFunc("/api/migrate/dismiss", s.handleMigrateDismiss)
	mux.HandleFunc("/api/adaptive/mode", s.handleAdaptiveMode)
	mux.HandleFunc("/api/adaptive/park", s.handleAdaptivePark)
	mux.HandleFunc("/api/host/open", s.handleHostOpen)
	mux.HandleFunc("/api/runtimes", func(w http.ResponseWriter, r *http.Request) {
		HandleRuntimes(w, r, s.config)
	})
	mux.HandleFunc("/api/runtimes/install", func(w http.ResponseWriter, r *http.Request) {
		HandleRuntimeInstall(w, r, s.config, s.docker)
	})

	mux.HandleFunc("/api/containers", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var dockerCtrs []ContainerInfo
		dockerAlive := s.docker.Ping(r.Context()) == nil
		if dockerAlive {
			dockerCtrs, _ = s.docker.ListContainers(r.Context(), true)
		}
		all, _ := s.config.BuildUnifiedWorkloads(r.Context(), s.docker, dockerAlive, dockerCtrs, RuntimeSummary{})
		jsonResponse(w, all)
	})
	mux.HandleFunc("/api/containers/", func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/containers/"), "/")
		if len(parts) >= 2 && parts[1] == "logs" && (strings.HasPrefix(parts[0], "native-") || strings.HasPrefix(parts[0], "proj-")) {
			s.handleNativeLogs(w, r, parts[0])
			return
		}
		HandleContainerAction(w, r, s.docker)
	})
	mux.HandleFunc("/api/services/", func(w http.ResponseWriter, r *http.Request) {
		HandleServiceAction(w, r, s.config, s.docker)
	})
	mux.HandleFunc("/api/databases", func(w http.ResponseWriter, r *http.Request) {
		dbClient, pgClient, _, _ := s.currentDBClients()
		HandleDatabases(w, r, dbClient, pgClient)
	})
	mux.HandleFunc("/api/databases/", func(w http.ResponseWriter, r *http.Request) {
		dbClient, pgClient, _, _ := s.currentDBClients()
		HandleDatabaseAction(w, r, dbClient, pgClient)
	})
	mux.HandleFunc("/api/redis", func(w http.ResponseWriter, r *http.Request) {
		_, _, redisHost, redisPort := s.currentDBClients()
		HandleRedis(w, r, redisHost, redisPort)
	})
	mux.HandleFunc("/api/home", HandleHomeDir)
	mux.HandleFunc("/api/browse", HandleBrowse)
	mux.HandleFunc("/api/templates", func(w http.ResponseWriter, r *http.Request) {
		HandleTemplates(w, r, s.config)
	})
	mux.HandleFunc("/api/detect-template", HandleDetectTemplate)
	mux.HandleFunc("/api/projects", func(w http.ResponseWriter, r *http.Request) {
		dbClient, _, _, _ := s.currentDBClients()
		if r.Method == http.MethodPost {
			HandleCreateProject(w, r, s.config, s.docker, dbClient)
			return
		}
		projects, err := s.config.ListProjectsFromCaddy(s.docker)
		if err != nil {
			jsonError(w, err.Error(), http.StatusInternalServerError)
			return
		}
		jsonResponse(w, projects)
	})
	mux.HandleFunc("/api/projects/prune-unlinked", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		pruned, err := s.config.PruneUnlinkedProjects(s.docker)
		if err != nil {
			jsonError(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if pruned == nil {
			pruned = []string{}
		}
		jsonResponse(w, map[string]interface{}{
			"pruned": pruned,
			"count":  len(pruned),
		})
	})
	mux.HandleFunc("/api/projects/", func(w http.ResponseWriter, r *http.Request) {
		dbClient, _, _, _ := s.currentDBClients()
		HandleProjectSubroutes(w, r, s.docker, s.config, dbClient)
	})
	mux.HandleFunc("/api/engine/", func(w http.ResponseWriter, r *http.Request) {
		HandleEngine(w, r, s.config, s.docker)
	})
	mux.HandleFunc("/api/events", func(w http.ResponseWriter, r *http.Request) {
		s.handleHybridSSEEvents(w, r)
	})

	webContent, _ := fs.Sub(webFS, "web")
	fileServer := http.FileServer(http.FS(webContent))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		if path != "/" && !strings.Contains(path, ".") && !strings.HasPrefix(path, "/api/") {
			r.URL.Path = "/"
		}
		// Never cache embedded UI scripts/styles so WKWebView & browsers always execute the current build.
		w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
		w.Header().Set("Pragma", "no-cache")
		fileServer.ServeHTTP(w, r)
	})

	return mux
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	started := time.Now()
	ctx, cancel := context.WithTimeout(r.Context(), 3500*time.Millisecond)
	defer cancel()

	dbClient, pgClient, redisHost, redisPort := s.currentDBClients()

	type dockerResult struct {
		spec       DockerDaemonSpec
		containers []ContainerInfo
		summary    RuntimeSummary
		err        string
	}
	type dbResult struct {
		names []string
		err   string
	}
	dockerCh := make(chan dockerResult, 1)
	mysqlCh := make(chan dbResult, 1)
	postgresCh := make(chan dbResult, 1)
	redisCh := make(chan RedisInfo, 1)

	go func() {
		result := dockerResult{containers: []ContainerInfo{}}
		spec := s.docker.DaemonInfo(ctx)
		result.spec = spec
		if !spec.Running {
			result.err = spec.Provider + " is offline"
			dockerCh <- result
			return
		}
		containers, err := s.docker.ListContainers(ctx, true)
		if err != nil {
			result.err = err.Error()
			dockerCh <- result
			return
		}
		result.containers = containers
		result.summary = s.docker.resourcesSnapshot(result.containers)
		dockerCh <- result
	}()

	go func() {
		queryCtx, queryCancel := context.WithTimeout(ctx, 650*time.Millisecond)
		defer queryCancel()
		names, err := dbClient.ListDatabasesContext(queryCtx)
		if err != nil {
			mysqlCh <- dbResult{names: []string{}, err: err.Error()}
			return
		}
		mysqlCh <- dbResult{names: names}
	}()

	go func() {
		queryCtx, queryCancel := context.WithTimeout(ctx, 650*time.Millisecond)
		defer queryCancel()
		names, err := pgClient.ListDatabasesContext(queryCtx)
		if err != nil {
			postgresCh <- dbResult{names: []string{}, err: err.Error()}
			return
		}
		postgresCh <- dbResult{names: names}
	}()

	go func() { redisCh <- GetRedisInfo(redisHost, redisPort) }()

	dk := <-dockerCh
	mysql := <-mysqlCh
	postgres := <-postgresCh
	redis := <-redisCh

	// Crucial MAMP parity: Always return registered projects even when Docker is stopped!
	projects, _ := s.config.ListProjectsWithContainers(dk.containers)
	if projects == nil {
		projects = []ProjectStatus{}
	}

	unifiedWorkloads, unifiedSummary := s.config.BuildUnifiedWorkloads(ctx, s.docker, dk.spec.Running, dk.containers, dk.summary)
	_, hasNativeWeb := s.config.RuntimeManager().PrimaryWebServer()

	hw := adaptive.ComputeHardware(adaptive.DetectHostRAM(), 0, dk.spec.MemTotal, dk.spec.NCPU, dk.spec.Provider)
	adaptiveStatus := adaptive.Evaluate(s.config.ConfiguredAdaptiveMode(), hw)

	tld := dampTLD()
	reqHost := stripHostPort(r.Host)
	dnsActive := strings.HasSuffix(reqHost, "."+tld) || s.config.HasHostWildcardDNS(tld)
	httpsActive := r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")

	status := map[string]interface{}{
		"version":            s.opts.Version,
		"host_mode":          true,
		"native_web_ready":   hasNativeWeb,
		"native_web_running": s.config.NativeSupervisor().IsRunning("native-web"),
		"port_forwarding":    native.HasPortForwarding(),
		"runtimes":           s.config.RuntimeManager().Discover(),
		"docker_running":     dk.spec.Running,
		"docker_provider":    dk.spec.Provider,
		"tld":                tld,
		"dns_active":         dnsActive,
		"https_active":       httpsActive,
		"migration":          s.config.EvaluateMigrationBanner(dk.spec.Running, dk.containers, projects),
		"adaptive":           adaptiveStatus,
		"containers":         unifiedWorkloads,
		"containers_error":   dk.err,
		"projects":           projects,
		"runtime":            unifiedSummary,
		"databases":          mysql.names,
		"databases_error":    mysql.err,
		"postgres_databases": postgres.names,
		"postgres_error":     postgres.err,
		"redis":              redis,
		"response_time_ms":   time.Since(started).Milliseconds(),
	}
	jsonResponse(w, status)
}

func (s *Server) handleStartDocker(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	provider, err := host.StartDockerDaemon()
	if err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.docker.ResetOfflineCache()
	jsonResponse(w, map[string]string{
		"status":   "starting",
		"provider": provider,
	})
}

func (s *Server) handleMigrate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	opts := MigrationOptions{
		MigrateDatabases: true,
		RetireContainers: true,
		PruneImages:      false,
		AutoStartDocker:  true,
	}
	_ = json.NewDecoder(r.Body).Decode(&opts)

	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Minute)
	defer cancel()

	rep, err := s.config.RunLegacyMigration(ctx, s.docker, opts, nil)
	if err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	jsonResponse(w, rep)
}

func (s *Server) handleMigrateDismiss(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := s.config.DismissMigrationBanner(); err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	jsonResponse(w, map[string]string{"status": "dismissed"})
}

func (s *Server) handleAdaptiveMode(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Mode string `json:"mode"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		jsonError(w, "Invalid JSON body", http.StatusBadRequest)
		return
	}
	mode := adaptive.ParseMode(body.Mode)
	hw := s.config.CurrentHardware(s.docker, r.Context())
	st := adaptive.Evaluate(mode, hw)

	if err := adaptive.ApplyToCoreFiles(s.config.CoreDir(), st); err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	_ = os.Setenv("DAMP_ADAPTIVE_MODE", string(mode))
	s.config.LoadEnvIntoProcess()

	// Dynamically resize running core containers in-place with zero downtime
	if s.docker.Ping(r.Context()) == nil {
		ctrs, _ := s.docker.ListContainers(r.Context(), true)
		running := make(map[string]bool)
		for _, c := range ctrs {
			if c.State == "running" {
				running[c.Name] = true
			}
		}
		adaptive.LiveResizeCoreContainers(st.Budget, running)
	}

	jsonResponse(w, st)
}

func (s *Server) handleAdaptivePark(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		KeepProject string `json:"keep_project"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)

	// 1. Park idle Native Node dev servers, Mailpit & active native virtualhosts + reload Native Web in 2-thread Eco mode
	nativeStopped, nativeFreed := s.config.NativeSupervisor().StopIdleProjects(body.KeepProject)
	parkedRoutes := s.config.ParkNativeProjects(body.KeepProject)
	if parkedRoutes > 0 && len(nativeStopped) == 0 {
		nativeStopped = append(nativeStopped, fmt.Sprintf("%d virtualhosts", parkedRoutes))
	}
	hw := s.config.CurrentHardware(s.docker, r.Context())
	st := adaptive.Evaluate(adaptive.ModeEco, hw)
	_ = adaptive.ApplyToCoreFiles(s.config.CoreDir(), st)
	_ = os.Setenv("DAMP_ADAPTIVE_MODE", "eco")
	_ = s.config.SyncNativeWeb(s.docker, false)

	// 2. Also park any idle Docker containers if Docker happens to be running
	res := ParkResult{
		Stopped:            nativeStopped,
		EstimatedFreedByte: nativeFreed,
		KeepProject:        body.KeepProject,
		ActiveTier:         "eco",
	}
	if s.docker.Ping(r.Context()) == nil {
		if dkRes, err := s.docker.ParkIdle(r.Context(), s.config, body.KeepProject); err == nil {
			res.Stopped = append(res.Stopped, dkRes.Stopped...)
			res.EstimatedFreedByte += dkRes.EstimatedFreedByte
		}
	}
	jsonResponse(w, res)
}

func (s *Server) handleNativeLogs(w http.ResponseWriter, r *http.Request, procID string) {
	if !validName.MatchString(procID) {
		jsonError(w, "Invalid process name", http.StatusBadRequest)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "Streaming not supported", http.StatusInternalServerError)
		return
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	ctx := r.Context()
	err := s.config.NativeSupervisor().StreamLogFile(ctx, procID, func(line string) error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
			fmt.Fprintf(w, "event: log-line\ndata: %s\n\n", line)
			flusher.Flush()
			return nil
		}
	})
	if err != nil && ctx.Err() == nil {
		fmt.Fprintf(w, "event: log-line\ndata: (%s)\n\n", strings.ReplaceAll(err.Error(), "\n", " "))
		flusher.Flush()
	}
}

func (s *Server) handleHybridSSEEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "Streaming not supported", http.StatusInternalServerError)
		return
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	ctx := r.Context()
	emit := func() {
		var dkCtrs []ContainerInfo
		alive := s.docker.Ping(ctx) == nil
		if alive {
			dkCtrs, _ = s.docker.ListContainers(ctx, true)
		}
		all, summary := s.config.BuildUnifiedWorkloads(ctx, s.docker, alive, dkCtrs, RuntimeSummary{})
		if all == nil {
			all = []ContainerInfo{}
		}
		data, _ := json.Marshal(all)
		fmt.Fprintf(w, "event: container-status\ndata: %s\n\n", data)

		projects, _ := s.config.ListProjectsWithContainers(dkCtrs)
		if projects == nil {
			projects = []ProjectStatus{}
		}
		statePayload, _ := json.Marshal(map[string]interface{}{
			"containers":         all,
			"runtime":            summary,
			"projects":           projects,
			"docker_running":     alive,
			"native_web_running": s.config.NativeSupervisor().IsRunning("native-web"),
		})
		fmt.Fprintf(w, "event: hybrid-state\ndata: %s\n\n", statePayload)
		flusher.Flush()
	}

	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	emit()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			emit()
		}
	}
}

func (s *Server) handleHostOpen(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Project string `json:"project"`
		Target  string `json:"target"` // "folder" | "editor" | "terminal" | "url" | "reveal"
		URL     string `json:"url,omitempty"`
		Path    string `json:"path,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		jsonError(w, "Invalid JSON body", http.StatusBadRequest)
		return
	}

	if body.Target == "url" {
		u, err := url.Parse(strings.TrimSpace(body.URL))
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			jsonError(w, "Valid http/https URL is required", http.StatusBadRequest)
			return
		}
		if err := host.OpenAppWindow(u.String(), false); err != nil {
			jsonError(w, err.Error(), http.StatusInternalServerError)
			return
		}
		jsonResponse(w, map[string]string{"status": "opened", "target": "url", "url": u.String()})
		return
	}

	if body.Target == "reveal" {
		home := hostHome()
		cleanFile := filepath.Clean(strings.TrimSpace(body.Path))
		downloadsDir := filepath.Join(home, "Downloads")
		exportsDir := filepath.Join(home, ".damp", "exports")
		backupsDir := filepath.Join(home, ".damp", "backups")
		sep := string(os.PathSeparator)
		allowed := home != "" && (strings.HasPrefix(cleanFile, downloadsDir+sep) ||
			strings.HasPrefix(cleanFile, exportsDir+sep) ||
			strings.HasPrefix(cleanFile, backupsDir+sep) ||
			cleanFile == backupsDir)
		if !allowed {
			jsonError(w, "Reveal path restricted to ~/Downloads, ~/.damp/exports, or ~/.damp/backups", http.StatusForbidden)
			return
		}
		if dirExists(cleanFile) {
			if err := host.OpenFolder(cleanFile); err != nil {
				jsonError(w, err.Error(), http.StatusInternalServerError)
				return
			}
			jsonResponse(w, map[string]string{"status": "revealed", "path": cleanFile})
			return
		}
		if !fileExists(cleanFile) {
			jsonError(w, "Exported file not found on disk", http.StatusNotFound)
			return
		}
		if err := host.RevealFile(cleanFile); err != nil {
			jsonError(w, err.Error(), http.StatusInternalServerError)
			return
		}
		jsonResponse(w, map[string]string{"status": "revealed", "path": cleanFile})
		return
	}

	name := normalizeProjectName(body.Project)
	if name == "" {
		jsonError(w, "project name is required", http.StatusBadRequest)
		return
	}
	// Security boundary: only open paths belonging to a registered DAMP project
	projectPath := s.config.GetProjectPath(name)
	if projectPath == "" || !dirExists(projectPath) {
		jsonError(w, "Project directory is not linked or does not exist on disk", http.StatusNotFound)
		return
	}
	cleanPath := filepath.Clean(projectPath)

	switch body.Target {
	case "folder":
		if err := host.OpenFolder(cleanPath); err != nil {
			jsonError(w, err.Error(), http.StatusInternalServerError)
			return
		}
		jsonResponse(w, map[string]string{"status": "opened", "target": "folder", "path": cleanPath})

	case "editor":
		editorName, err := host.OpenEditor(cleanPath)
		if err != nil {
			jsonError(w, err.Error(), http.StatusInternalServerError)
			return
		}
		jsonResponse(w, map[string]string{"status": "opened", "target": "editor", "editor": editorName, "path": cleanPath})

	case "terminal":
		if err := host.OpenTerminal(cleanPath); err != nil {
			jsonError(w, err.Error(), http.StatusInternalServerError)
			return
		}
		jsonResponse(w, map[string]string{"status": "opened", "target": "terminal", "path": cleanPath})

	default:
		jsonError(w, "Unknown target (expected folder, editor, or terminal)", http.StatusBadRequest)
	}
}

// ListenAddr returns the configured `<bind>:<port>` for the Host Control Plane.
func (s *Server) ListenAddr() string {
	s.config.LoadEnvIntoProcess()
	bind := firstNonEmpty(os.Getenv("DASHBOARD_BIND"), os.Getenv("DAMP_BIND"), "127.0.0.1")
	port := firstNonEmpty(os.Getenv("DASHBOARD_PORT"), "9200")
	return net.JoinHostPort(bind, port)
}

// DashboardURL returns the local HTTP URL to open the Host Control Plane.
func (s *Server) DashboardURL() string {
	s.config.LoadEnvIntoProcess()
	port := firstNonEmpty(os.Getenv("DASHBOARD_PORT"), "9200")
	return "http://127.0.0.1:" + port
}

// RunHTTP starts the Host Control Plane HTTP server and blocks until SIGINT/SIGTERM.
func (s *Server) RunHTTP() error {
	s.docker.RetireLegacyDashboardContainer(context.Background())

	addr := s.ListenAddr()
	httpSrv := &http.Server{
		Addr:              addr,
		Handler:           s.handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      0, // keep SSE streams alive indefinitely
		IdleTimeout:       60 * time.Second,
	}

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)

	errCh := make(chan error, 1)
	go func() {
		log.Printf("DAMP Control Panel (%s) listening on http://%s", s.opts.Version, addr)
		if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			errCh <- err
		}
	}()

	select {
	case err := <-errCh:
		return err
	case <-stop:
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return httpSrv.Shutdown(ctx)
	}
}
