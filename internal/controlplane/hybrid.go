package controlplane

import (
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/sistematlan/damp/internal/adaptive"
	"github.com/sistematlan/damp/internal/native"
	"github.com/sistematlan/damp/internal/runtimes"
)

// DockerBridgePort assigns a deterministic loopback port in 16100..16899 so a
// Docker-isolated project can be reverse-proxied seamlessly by Native FrankenPHP/Caddy
// without needing a second Caddy container on port 80/443.
func DockerBridgePort(projectName string) int {
	h := fnv.New32a()
	_, _ = h.Write([]byte(projectName))
	return 16100 + int(h.Sum32()%800)
}

func defaultExecutionModeForTemplate(tpl string) string {
	if tpl == "php-ancient" {
		return "docker" // PHP 5.6 requires legacy Debian container
	}
	return "native"
}

func normalizeExecutionMode(mode, tpl string) string {
	m := strings.ToLower(strings.TrimSpace(mode))
	if m == "docker" {
		return "docker"
	}
	if m == "native" {
		if tpl == "php-ancient" {
			return "docker"
		}
		return "native"
	}
	return defaultExecutionModeForTemplate(tpl)
}

// BuildNativeRoutes constructs the live virtualhost table for Native FrankenPHP/Caddy
// across all enabled native projects AND any hybrid Docker-mode projects.
func (c *ConfigClient) BuildNativeRoutes(dc *DockerClient) []native.Route {
	var containers []ContainerInfo
	if dc != nil && dc.Ping(context.Background()) == nil {
		containers, _ = dc.GetAllContainers()
	}
	projects, _ := c.ListProjectsWithContainers(containers)

	var routes []native.Route
	for _, p := range projects {
		if !p.Active || p.Disabled || p.Health == "broken_path" || p.Health == "unlinked" {
			continue
		}
		execMode := normalizeExecutionMode(p.ExecutionMode, p.Template)
		rt := native.Route{
			Name:          p.Name,
			Domain:        p.Domain,
			LocalDomain:   p.LocalDomain,
			ExecutionMode: execMode,
			Template:      p.Template,
			PHPVersion:    p.PHPVersion,
			Path:          p.Path,
			DocumentRoot:  p.DocumentRoot,
		}

		if execMode == "docker" {
			rt.UpstreamAddr = fmt.Sprintf("127.0.0.1:%d", DockerBridgePort(p.Name))
		} else if p.Template == "node" {
			port := p.NativePort
			if port <= 0 {
				port = native.DeterministicProjectPort(p.Name)
			}
			rt.UpstreamAddr = fmt.Sprintf("127.0.0.1:%d", port)
		}
		routes = append(routes, rt)
	}
	return routes
}

// SyncNativeWeb writes the master native Caddyfile and starts (if startIfStopped)
// or hot-reloads Native FrankenPHP/Caddy.
func (c *ConfigClient) SyncNativeWeb(dc *DockerClient, startIfStopped bool) error {
	c.LoadEnvIntoProcess()
	bind := normalizeLoopbackHost(os.Getenv("DAMP_BIND"))
	tld := dampTLD()
	dashPort, _ := strconv.Atoi(firstNonEmpty(os.Getenv("DASHBOARD_PORT"), "9200"))
	if dashPort <= 0 {
		dashPort = 9200
	}
	eco := c.ActiveAdaptiveStatus(dc, context.Background()).ResolvedTier == adaptive.ModeEco
	routes := c.BuildNativeRoutes(dc)

	if startIfStopped {
		return c.nativeSup.SyncAndStartWeb(routes, bind, tld, dashPort, eco)
	}
	c.nativeSup.SyncWebIfRunning(routes, bind, tld, dashPort, eco)
	return nil
}

// BuildUnifiedWorkloads merges active Zero-Docker Native processes (`native-web`,
// `native-php-*`, `native-mailpit`, `proj-*`, and native host DBs) with any
// DAMP Docker containers into a single unified list + memory summary.
func (c *ConfigClient) BuildUnifiedWorkloads(ctx context.Context, dc *DockerClient, dockerRunning bool, dockerCtrs []ContainerInfo, dockerSummary RuntimeSummary) ([]ContainerInfo, RuntimeSummary) {
	var all []ContainerInfo
	var nativeMem uint64
	var nativeRunning int

	// 1. Supervised native processes (FrankenPHP/Caddy, PHP-FPM pools, Mailpit, Node apps)
	for _, proc := range c.nativeSup.ListProcesses() {
		isCore := proc.Role == "core"
		img := "native host process"
		switch {
		case proc.Name == "native-web":
			if web, ok := c.runtimeMgr.PrimaryWebServer(); ok {
				if web.EmbeddedPHP != "" {
					img = fmt.Sprintf("FrankenPHP %s (PHP %s · Native)", web.Version, web.EmbeddedPHP)
				} else {
					img = fmt.Sprintf("Caddy %s (Native)", web.Version)
				}
			}
		case strings.HasPrefix(proc.Name, "native-php-"):
			img = "PHP-FPM " + strings.TrimPrefix(proc.Name, "native-php-") + " (ondemand · Native)"
		case proc.Name == "native-mailpit":
			img = "Mailpit SMTP (Native)"
		case proc.Project != "":
			img = "Node.js dev server (Native)"
		}

		nativeMem += proc.MemoryBytes
		nativeRunning++
		all = append(all, ContainerInfo{
			Name:          proc.Name,
			Project:       proc.Project,
			Status:        fmt.Sprintf("Up (PID %d · Native)", proc.PID),
			State:         "running",
			Image:         img,
			IsDamp:        isCore,
			Managed:       true,
			ExecutionMode: "native",
			Resources: &ContainerResources{
				MemoryUsage:   proc.MemoryBytes,
				MemoryLimit:   0,
				MemoryLimited: false,
				PIDs:          1,
				Pressure:      "ok",
			},
		})
	}

	// 2. Native Host DBs listening on loopback when NOT owned by a running Docker container
	dockerRunningMap := make(map[string]bool)
	for _, ctr := range dockerCtrs {
		if ctr.State == "running" {
			dockerRunningMap[ctr.Name] = true
		}
	}

	bind := normalizeLoopbackHost(os.Getenv("DAMP_BIND"))
	dbPort, _ := strconv.Atoi(firstNonEmpty(os.Getenv("DB_PORT"), "3306"))
	pgPort, _ := strconv.Atoi(firstNonEmpty(os.Getenv("PG_PORT"), "5432"))
	redisPort, _ := strconv.Atoi(firstNonEmpty(os.Getenv("REDIS_PORT"), "6379"))

	if !dockerRunningMap["damp-db"] && native.IsTCPListening(bind, dbPort) {
		nativeRunning++
		all = append(all, ContainerInfo{
			Name:          "native-mysql",
			Status:        fmt.Sprintf("Listening :%d (Native Host)", dbPort),
			State:         "running",
			Image:         "MySQL / MariaDB (Native Host)",
			IsDamp:        true,
			Managed:       true,
			ExecutionMode: "native",
		})
	}
	if !dockerRunningMap["damp-postgres"] && native.IsTCPListening(bind, pgPort) {
		nativeRunning++
		all = append(all, ContainerInfo{
			Name:          "native-postgres",
			Status:        fmt.Sprintf("Listening :%d (Native Host)", pgPort),
			State:         "running",
			Image:         "PostgreSQL (Native Host)",
			IsDamp:        true,
			Managed:       true,
			ExecutionMode: "native",
		})
	}
	if !dockerRunningMap["damp-redis"] && native.IsTCPListening(bind, redisPort) {
		nativeRunning++
		all = append(all, ContainerInfo{
			Name:          "native-redis",
			Status:        fmt.Sprintf("Listening :%d (Native Host)", redisPort),
			State:         "running",
			Image:         "Redis (Native Host)",
			IsDamp:        true,
			Managed:       true,
			ExecutionMode: "native",
		})
	}

	// 3. Append Docker containers
	all = append(all, dockerCtrs...)

	mergedSummary := dockerSummary
	mergedSummary.MemoryUsage += nativeMem
	mergedSummary.RunningContainers += nativeRunning
	return all, mergedSummary
}

// HybridEngineUp starts DAMP Native-First (zero Docker required when FrankenPHP/Caddy
// is available!), falling back to Docker only for missing host services.
func (c *ConfigClient) HybridEngineUp(dc *DockerClient, profile string) (string, error) {
	var notes []string
	_, hasNativeWeb := c.runtimeMgr.PrimaryWebServer()
	dockerAlive := dc != nil && dc.Ping(context.Background()) == nil

	if hasNativeWeb {
		// Retire Docker damp-caddy if it was occupying 80/443 so Native Web owns routing cleanly
		if dockerAlive {
			_ = dc.StopContainer(context.Background(), "damp-caddy")
			dc.RetireLegacyDashboardContainer(context.Background())
		}
		if err := c.SyncNativeWeb(dc, true); err != nil {
			return "", err
		}
		notes = append(notes, "Native FrankenPHP/Caddy started")

		// Resume any explicitly active native Node dev servers from the user's working set
		if entries, err := c.loadRegistry(); err == nil {
			for _, e := range entries {
				if e.Active && !e.Disabled && e.Template == "node" && normalizeExecutionMode(e.ExecutionMode, e.Template) == "native" && dirExists(e.Path) {
					if _, nErr := c.nativeSup.StartNodeProject(e.Name, e.Path, e.NativePort); nErr == nil {
						notes = append(notes, e.Name+" resumed")
					}
				}
			}
		}
	} else if dockerAlive {
		c.syncAdaptiveBudgetsBeforeUp(dc)
		dc.RetireLegacyDashboardContainer(context.Background())
		out, err := c.composeServiceUp(dc, managedServices["caddy"])
		if err != nil {
			return "", err
		}
		notes = append(notes, "Docker Caddy started: "+strings.TrimSpace(out))
	} else {
		return "", fmt.Errorf("no web runtime installed yet — click 'Install FrankenPHP' in Runtimes (or run `damp runtime install frankenphp`) to run 100%% without Docker")
	}

	// Start MySQL: Native Host MySQL first (zero Docker VM!), Docker damp-db fallback
	bind := normalizeLoopbackHost(os.Getenv("DAMP_BIND"))
	dbPort, _ := strconv.Atoi(firstNonEmpty(os.Getenv("DB_PORT"), "3306"))
	if !native.IsTCPListening(bind, dbPort) {
		if err := c.nativeSup.ControlHostDB("mysql", "start"); err == nil {
			notes = append(notes, "Native Host MySQL started")
		} else if dockerAlive {
			if _, dErr := c.composeServiceUp(dc, managedServices["mysql"]); dErr == nil {
				notes = append(notes, "Docker MySQL started")
			}
		}
	} else {
		notes = append(notes, "MySQL already active")
	}

	// Optional profile services
	switch profile {
	case "mail", "full":
		if err := c.nativeSup.StartMailpit(); err == nil {
			notes = append(notes, "Native Mailpit started")
		} else if dockerAlive {
			_, _ = c.composeServiceUp(dc, managedServices["mailpit"])
		}
	}
	if profile == "postgres" || profile == "full" {
		if err := c.nativeSup.ControlHostDB("postgres", "start"); err != nil && dockerAlive {
			_, _ = c.composeServiceUp(dc, managedServices["postgres"])
		}
	}
	if profile == "cache" || profile == "full" {
		if err := c.nativeSup.ControlHostDB("redis", "start"); err != nil && dockerAlive {
			_, _ = c.composeServiceUp(dc, managedServices["redis"])
		}
	}
	if (profile == "tools" || profile == "full") && dockerAlive {
		_, _ = c.composeServiceUp(dc, managedServices["phpmyadmin"])
	}

	return strings.Join(notes, " · "), nil
}

// HybridEngineDown stops all Native DAMP processes AND any running Docker DAMP containers.
func (c *ConfigClient) HybridEngineDown(dc *DockerClient) (string, error) {
	c.nativeSup.StopAll(true)

	if dc != nil && dc.Ping(context.Background()) == nil {
		ctrs, _ := dc.ListContainers(context.Background(), true)
		for _, ctr := range ctrs {
			if ctr.State == "running" {
				_ = dc.StopContainer(context.Background(), ctr.Name)
			}
		}
		cmd := c.composeCommand("--profile", "full", "stop")
		_, _ = cmd.CombinedOutput()
	}
	return "All native processes and containers stopped", nil
}

// HybridServiceAction handles Start / Stop / Restart on individual Overview cards
// (`caddy`, `mysql`, `postgres`, `redis`, `mailpit`, `phpmyadmin`) Native-First!
func (c *ConfigClient) HybridServiceAction(ctx context.Context, dc *DockerClient, svcID, action string) (string, error) {
	dockerAlive := dc != nil && dc.Ping(ctx) == nil

	switch svcID {
	case "caddy":
		if _, hasNativeWeb := c.runtimeMgr.PrimaryWebServer(); hasNativeWeb {
			switch action {
			case "start":
				if dockerAlive {
					_ = dc.StopContainer(ctx, "damp-caddy")
				}
				return "native-web started", c.SyncNativeWeb(dc, true)
			case "stop":
				c.nativeSup.StopAll(false)
				return "native-web stopped", nil
			case "restart":
				c.nativeSup.StopAll(false)
				return "native-web restarted", c.SyncNativeWeb(dc, true)
			}
		}

	case "mailpit":
		for _, it := range c.runtimeMgr.Discover() {
			if it.Kind == runtimes.KindMailpit && it.Installed {
				switch action {
				case "start":
					return "native-mailpit started", c.nativeSup.StartMailpit()
				case "stop":
					c.nativeSup.StopMailpit()
					return "native-mailpit stopped", nil
				case "restart":
					c.nativeSup.StopMailpit()
					return "native-mailpit restarted", c.nativeSup.StartMailpit()
				}
			}
		}

	case "mysql", "postgres", "redis":
		// Prefer Native Host DB when installed on host (unless corresponding Docker container is already running)
		svcDef := managedServices[svcID]
		dockerCtrRunning := false
		if dockerAlive {
			ctrs, _ := dc.ListContainers(ctx, true)
			for _, ctr := range ctrs {
				if ctr.Name == svcDef.ContainerName && ctr.State == "running" {
					dockerCtrRunning = true
					break
				}
			}
		}
		if !dockerCtrRunning {
			if err := c.nativeSup.ControlHostDB(svcID, action); err == nil {
				return "native-" + svcID + " " + action, nil
			}
		}
	}

	// Fallback to Docker service
	if !dockerAlive {
		if svcID == "mailpit" {
			return "", fmt.Errorf("install Native Mailpit in 1 click from Runtimes (or start Docker)")
		}
		return "", fmt.Errorf("no native %s runtime installed and Docker is offline", svcID)
	}

	svcDef, ok := managedServices[svcID]
	if !ok {
		return "", fmt.Errorf("unknown service %s", svcID)
	}
	switch action {
	case "start":
		return c.composeServiceUp(dc, svcDef)
	case "stop":
		return "stopped", dc.StopContainer(ctx, svcDef.ContainerName)
	case "restart":
		if err := dc.RestartContainer(ctx, svcDef.ContainerName); err != nil {
			return c.composeServiceUp(dc, svcDef)
		}
		return "restarted", nil
	default:
		return "", fmt.Errorf("unknown action %s", action)
	}
}

// HybridProjectAction starts, stops, or restarts a single project in either
// Native Zero-Docker mode or Docker Container mode.
func (c *ConfigClient) HybridProjectAction(ctx context.Context, name, action string, dc *DockerClient, dbClient *DatabaseClient) (string, error) {
	entry, ok := c.GetProjectEntry(name)
	if !ok || entry.Path == "" {
		if autoDir := c.discoverWorkspaceProjectFolder(name); autoDir != "" {
			_ = c.RegisterProject(name, autoDir, "")
			entry, ok = c.GetProjectEntry(name)
		}
	}
	if !ok || entry.Path == "" {
		return "", errProjectPathRequired
	}
	if st, err := os.Stat(entry.Path); err == nil && !st.IsDir() {
		entry.Path = filepath.Dir(entry.Path)
		_ = c.RegisterProject(name, entry.Path, entry.Template)
	}
	if entry.Template == "" {
		info := InspectFolder(entry.Path, name, "")
		entry.Template = info.Template
		entry.PHPVersion = info.PHPVersion
		entry.DocumentRoot = info.DocumentRoot
	}

	execMode := normalizeExecutionMode(entry.ExecutionMode, entry.Template)
	if execMode == "native" {
		switch action {
		case "start", "restart":
			entry.Active = true
			entry.Disabled = false
			entry.ExecutionMode = "native"
			if entry.Template == "node" && entry.NativePort <= 0 {
				entry.NativePort = native.DeterministicProjectPort(name)
			}
			_ = c.upsertProjectEntry(entry)

			if (isPHPTemplate(entry.Template) || entry.Template == "wordpress" || entry.Database != "") && os.Getenv("DAMP_SKIP_HOST_DB") != "1" {
				bind := normalizeLoopbackHost(os.Getenv("DAMP_BIND"))
				dbPort, _ := strconv.Atoi(firstNonEmpty(os.Getenv("DB_PORT"), "3306"))
				if !native.IsTCPListening(bind, dbPort) {
					_ = c.nativeSup.ControlHostDB("mysql", "start")
				}
			}
			if dbClient != nil {
				if dbName := c.ProjectDatabaseName(entry.Path, name); dbName != "" {
					_ = dbClient.CreateDatabase(dbName)
				}
			}

			if entry.Template == "node" {
				if action == "restart" {
					c.nativeSup.StopNodeProject(name)
				}
				if _, err := c.nativeSup.StartNodeProject(name, entry.Path, entry.NativePort); err != nil {
					return "", err
				}
			}
			if err := c.SyncNativeWeb(dc, true); err != nil {
				return "", err
			}
			return "running", nil

		case "stop":
			if entry.Template == "node" {
				c.nativeSup.StopNodeProject(name)
			}
			entry.Active = false
			entry.Disabled = true
			_ = c.upsertProjectEntry(entry)
			_ = c.SyncNativeWeb(dc, false)
			return "stopped", nil
		}
	}

	// Docker Execution Mode
	if dc == nil || dc.Ping(ctx) != nil {
		return "", fmt.Errorf("project %q is set to Docker mode, but Docker is offline (switch it to ⚡ Native or click Start Docker)", name)
	}
	if action == "start" || action == "restart" {
		entry.Active = true
		entry.Disabled = false
		_ = c.upsertProjectEntry(entry)
		_ = c.RecordStartRequest(name)
	} else if action == "stop" {
		entry.Active = false
		entry.Disabled = true
		_ = c.upsertProjectEntry(entry)
		_ = c.SyncNativeWeb(dc, false)
	}
	affected, err := dc.ProjectAction(ctx, name, action)
	if action == "start" && affected == 0 && err == nil {
		composeDir, err := c.EnsureProjectCompose(ctx, name, dc)
		if err != nil {
			return "", err
		}
		if dbClient != nil {
			if dbName := c.ProjectDatabaseName(entry.Path, name); dbName != "" {
				_ = dbClient.CreateDatabase(dbName)
			}
		}
		_ = c.SyncNativeWeb(dc, false)
		go func() {
			_ = exec.Command("docker", "network", "create", NetworkName).Run()
			cmd := exec.Command("docker", "compose", "--project-directory", composeDir, "up", "-d", "--build", "--remove-orphans")
			cmd.Dir = composeDir
			_, _ = cmd.CombinedOutput()
		}()
		return "starting", nil
	}
	return "ok", err
}

var errProjectPathRequired = fmt.Errorf("path_required")

// ── Runtime Manager HTTP Handlers (`/api/runtimes`) ──────

func HandleRuntimes(w http.ResponseWriter, r *http.Request, cc *ConfigClient) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	jsonResponse(w, map[string]interface{}{
		"runtimes":        cc.RuntimeManager().Discover(),
		"port_forwarding": native.HasPortForwarding(),
	})
}

func HandleRuntimeInstall(w http.ResponseWriter, r *http.Request, cc *ConfigClient, dc *DockerClient) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.ID) == "" {
		jsonError(w, "runtime id is required", http.StatusBadRequest)
		return
	}
	item, err := cc.RuntimeManager().Install(r.Context(), body.ID)
	if err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// If FrankenPHP/Caddy or a PHP pool was installed while native web is active, hot-sync routes
	_ = cc.SyncNativeWeb(dc, false)
	jsonResponse(w, item)
}
