package internal

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"
)

const NetworkName = "damp"

func dialDocker() (net.Conn, error) {
	if runtime.GOOS == "windows" {
		return net.Dial("unix", "//./pipe/docker_engine")
	}
	return net.Dial("unix", "/var/run/docker.sock")
}

type DockerClient struct {
	httpClient     *http.Client
	resourceMu     sync.RWMutex
	resourceCache  map[string]*ContainerResources
	runtimeSummary RuntimeSummary
	refreshing     bool
}

type ContainerInfo struct {
	Name      string              `json:"name"`
	Project   string              `json:"project,omitempty"`
	Status    string              `json:"status"`
	State     string              `json:"state"`
	Image     string              `json:"image"`
	IsDamp    bool                `json:"is_damp"`
	Managed   bool                `json:"managed"`
	HostPath  string              `json:"host_path,omitempty"`
	Resources *ContainerResources `json:"resources,omitempty"`
}

type ContainerResources struct {
	MemoryUsage   uint64  `json:"memory_usage"`
	MemoryLimit   uint64  `json:"memory_limit"`
	MemoryPercent float64 `json:"memory_percent"`
	CPUPercent    float64 `json:"cpu_percent"`
	PIDs          uint64  `json:"pids"`
	MemoryLimited bool    `json:"memory_limited"`
	SwapLimited   bool    `json:"swap_limited"`
	Pressure      string  `json:"pressure"`
}

type RuntimeSummary struct {
	MemoryUsage       uint64    `json:"memory_usage"`
	MemoryLimit       uint64    `json:"memory_limit"`
	RunningContainers int       `json:"running_containers"`
	LimitedContainers int       `json:"limited_containers"`
	Warnings          int       `json:"warnings"`
	SampledAt         time.Time `json:"sampled_at"`
}

func effectiveMemoryUsage(usage, inactiveFile, cache uint64) uint64 {
	reclaimable := inactiveFile
	if reclaimable == 0 {
		reclaimable = cache
	}
	if reclaimable < usage {
		return usage - reclaimable
	}
	return usage
}

func memoryPressure(memoryPercent float64, limited bool) string {
	if !limited {
		return "unbounded"
	}
	if memoryPercent >= 90 {
		return "critical"
	}
	if memoryPercent >= 75 {
		return "warning"
	}
	return "ok"
}

func NewDockerClient() (*DockerClient, error) {
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialDocker()
		},
	}
	client := &http.Client{Transport: transport, Timeout: 10 * time.Second}

	resp, err := client.Get("http://localhost/version")
	if err != nil {
		return nil, fmt.Errorf("cannot connect to Docker: %w", err)
	}
	resp.Body.Close()

	return &DockerClient{httpClient: client, resourceCache: make(map[string]*ContainerResources)}, nil
}

func (d *DockerClient) dockerGet(path string) ([]byte, error) {
	return d.dockerGetContext(context.Background(), path)
}

func (d *DockerClient) dockerGetContext(ctx context.Context, path string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://localhost"+path, nil)
	if err != nil {
		return nil, err
	}
	resp, err := d.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("docker API error %d: %s", resp.StatusCode, string(body))
	}
	return io.ReadAll(resp.Body)
}

func (d *DockerClient) containerResources(ctx context.Context, name string) (*ContainerResources, error) {
	statsData, err := d.dockerGetContext(ctx, "/containers/"+name+"/stats?stream=false")
	if err != nil {
		return nil, err
	}
	var stats struct {
		MemoryStats struct {
			Usage uint64 `json:"usage"`
			Limit uint64 `json:"limit"`
			Stats struct {
				InactiveFile uint64 `json:"inactive_file"`
				Cache        uint64 `json:"cache"`
			} `json:"stats"`
		} `json:"memory_stats"`
		CPUStats struct {
			CPUUsage struct {
				TotalUsage  uint64   `json:"total_usage"`
				PercpuUsage []uint64 `json:"percpu_usage"`
			} `json:"cpu_usage"`
			SystemCPUUsage uint64 `json:"system_cpu_usage"`
			OnlineCPUs     uint64 `json:"online_cpus"`
		} `json:"cpu_stats"`
		PreCPUStats struct {
			CPUUsage struct {
				TotalUsage uint64 `json:"total_usage"`
			} `json:"cpu_usage"`
			SystemCPUUsage uint64 `json:"system_cpu_usage"`
		} `json:"precpu_stats"`
		PidsStats struct {
			Current uint64 `json:"current"`
		} `json:"pids_stats"`
	}
	if err := json.Unmarshal(statsData, &stats); err != nil {
		return nil, fmt.Errorf("decode stats for %s: %w", name, err)
	}

	inspectData, err := d.dockerGetContext(ctx, "/containers/"+name+"/json")
	if err != nil {
		return nil, err
	}
	var inspect struct {
		HostConfig struct {
			Memory     int64 `json:"Memory"`
			MemorySwap int64 `json:"MemorySwap"`
		} `json:"HostConfig"`
	}
	if err := json.Unmarshal(inspectData, &inspect); err != nil {
		return nil, fmt.Errorf("decode limits for %s: %w", name, err)
	}

	usage := effectiveMemoryUsage(stats.MemoryStats.Usage, stats.MemoryStats.Stats.InactiveFile, stats.MemoryStats.Stats.Cache)
	limit := uint64(0)
	if inspect.HostConfig.Memory > 0 {
		limit = uint64(inspect.HostConfig.Memory)
	}
	memoryPercent := float64(0)
	if limit > 0 {
		memoryPercent = float64(usage) / float64(limit) * 100
	}
	cpuPercent := float64(0)
	cpuDelta := stats.CPUStats.CPUUsage.TotalUsage - stats.PreCPUStats.CPUUsage.TotalUsage
	systemDelta := stats.CPUStats.SystemCPUUsage - stats.PreCPUStats.SystemCPUUsage
	cores := stats.CPUStats.OnlineCPUs
	if cores == 0 {
		cores = uint64(len(stats.CPUStats.CPUUsage.PercpuUsage))
	}
	if systemDelta > 0 && cpuDelta > 0 && cores > 0 {
		cpuPercent = float64(cpuDelta) / float64(systemDelta) * float64(cores) * 100
	}
	pressure := memoryPressure(memoryPercent, limit > 0)
	return &ContainerResources{
		MemoryUsage: usage, MemoryLimit: limit, MemoryPercent: memoryPercent,
		CPUPercent: cpuPercent, PIDs: stats.PidsStats.Current,
		MemoryLimited: limit > 0,
		SwapLimited:   inspect.HostConfig.Memory > 0 && inspect.HostConfig.MemorySwap == inspect.HostConfig.Memory,
		Pressure:      pressure,
	}, nil
}

func (d *DockerClient) attachResources(ctx context.Context, containers []ContainerInfo) RuntimeSummary {
	summary := RuntimeSummary{SampledAt: time.Now().UTC()}
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 6)
	for i := range containers {
		if containers[i].State != "running" {
			continue
		}
		summary.RunningContainers++
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			resources, err := d.containerResources(ctx, containers[index].Name)
			if err != nil {
				return
			}
			containers[index].Resources = resources
			mu.Lock()
			defer mu.Unlock()
			summary.MemoryUsage += resources.MemoryUsage
			if resources.MemoryLimited {
				summary.MemoryLimit += resources.MemoryLimit
				summary.LimitedContainers++
			}
			if resources.Pressure == "warning" || resources.Pressure == "critical" {
				summary.Warnings++
			}
		}(i)
	}
	wg.Wait()
	return summary
}

func (d *DockerClient) resourcesSnapshot(containers []ContainerInfo) RuntimeSummary {
	d.resourceMu.RLock()
	for i := range containers {
		if resource := d.resourceCache[containers[i].Name]; resource != nil {
			containers[i].Resources = resource
		}
	}
	summary := d.runtimeSummary
	stale := summary.SampledAt.IsZero() || time.Since(summary.SampledAt) >= 5*time.Second
	refreshing := d.refreshing
	d.resourceMu.RUnlock()

	if stale && !refreshing {
		d.resourceMu.Lock()
		if !d.refreshing {
			d.refreshing = true
			copyForSample := append([]ContainerInfo(nil), containers...)
			go d.refreshResourceCache(copyForSample)
		}
		d.resourceMu.Unlock()
	}
	return summary
}

func (d *DockerClient) refreshResourceCache(containers []ContainerInfo) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	summary := d.attachResources(ctx, containers)
	cache := make(map[string]*ContainerResources)
	for i := range containers {
		if containers[i].Resources != nil {
			cache[containers[i].Name] = containers[i].Resources
		}
	}
	d.resourceMu.Lock()
	d.resourceCache = cache
	d.runtimeSummary = summary
	d.refreshing = false
	d.resourceMu.Unlock()
}

func (d *DockerClient) dockerPost(path string) error {
	resp, err := d.httpClient.Post("http://localhost"+path, "", nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("docker API error %d: %s", resp.StatusCode, string(body))
	}
	return nil
}

func isContainerDampManaged(name string, labels map[string]string, networks map[string]json.RawMessage) bool {
	if strings.HasPrefix(name, "damp-") {
		return true
	}
	if labels != nil && labels["com.damp.managed"] == "true" {
		return true
	}
	if networks != nil {
		if _, onDampNet := networks[NetworkName]; onDampNet {
			return true
		}
	}
	return false
}

// ListContainers returns containers, optionally filtered to DAMP-managed ones.
// Unlike querying /networks/damp (which omits stopped containers), inspecting
// container labels + NetworkSettings.Networks preserves stopped/exited containers.
func (d *DockerClient) ListContainers(ctx context.Context, onlyDamp bool) ([]ContainerInfo, error) {
	data, err := d.dockerGetContext(ctx, "/containers/json?all=true")
	if err != nil {
		return nil, fmt.Errorf("list containers: %w", err)
	}

	var rawContainers []struct {
		Names           []string          `json:"Names"`
		State           string            `json:"State"`
		Status          string            `json:"Status"`
		Image           string            `json:"Image"`
		Labels          map[string]string `json:"Labels"`
		NetworkSettings struct {
			Networks map[string]json.RawMessage `json:"Networks"`
		} `json:"NetworkSettings"`
		Mounts []struct {
			Source      string `json:"Source"`
			Destination string `json:"Destination"`
			Type        string `json:"Type"`
		} `json:"Mounts"`
	}
	if err := json.Unmarshal(data, &rawContainers); err != nil {
		return nil, fmt.Errorf("decode containers: %w", err)
	}

	var result []ContainerInfo
	for _, c := range rawContainers {
		if len(c.Names) == 0 {
			continue
		}
		name := strings.TrimPrefix(c.Names[0], "/")
		managed := isContainerDampManaged(name, c.Labels, c.NetworkSettings.Networks)
		if onlyDamp && !managed {
			continue
		}

		isCore := strings.HasPrefix(name, "damp-") || (c.Labels != nil && c.Labels["com.damp.role"] == "core")
		project := ""
		if c.Labels != nil {
			project = c.Labels["com.damp.project"]
			if project == "" && !isCore {
				project = c.Labels["com.docker.compose.project"]
			}
		}

		hostPath := ""
		if c.Labels != nil && c.Labels["com.docker.compose.project.working_dir"] != "" {
			hostPath = c.Labels["com.docker.compose.project.working_dir"]
		}
		if hostPath == "" {
			for _, m := range c.Mounts {
				if m.Type == "bind" &&
					(m.Destination == "/app" || m.Destination == "/var/www/html") &&
					!strings.Contains(m.Source, "/.damp/") &&
					!strings.Contains(m.Source, "/caddy") {
					hostPath = m.Source
					break
				}
			}
		}

		result = append(result, ContainerInfo{
			Name:     name,
			Project:  project,
			Status:   c.Status,
			State:    c.State,
			Image:    c.Image,
			IsDamp:   isCore,
			Managed:  managed,
			HostPath: hostPath,
		})
	}
	return result, nil
}

func (d *DockerClient) GetAllContainers() ([]ContainerInfo, error) {
	return d.ListContainers(context.Background(), true)
}

func (d *DockerClient) StartContainer(ctx context.Context, name string) error {
	return d.dockerPost("/containers/" + name + "/start")
}

func (d *DockerClient) StopContainer(ctx context.Context, name string) error {
	return d.dockerPost("/containers/" + name + "/stop")
}

func (d *DockerClient) RestartContainer(ctx context.Context, name string) error {
	return d.dockerPost("/containers/" + name + "/restart")
}

func belongsToProject(containerName, projectName string) bool {
	return containerName == projectName || strings.HasPrefix(containerName, projectName+"-")
}

func containerMatchesProject(c ContainerInfo, projectName string) bool {
	if c.Project == projectName {
		return true
	}
	return belongsToProject(c.Name, projectName)
}

func (d *DockerClient) ProjectAction(ctx context.Context, projectName string, action string) (int, error) {
	containers, err := d.ListContainers(ctx, true)
	if err != nil {
		return 0, err
	}

	affected := 0
	var actionErrors []string
	for _, rc := range containers {
		if rc.IsDamp || !containerMatchesProject(rc, projectName) {
			continue
		}
		var actionErr error
		switch action {
		case "start":
			actionErr = d.StartContainer(ctx, rc.Name)
		case "stop":
			actionErr = d.StopContainer(ctx, rc.Name)
		case "restart":
			actionErr = d.RestartContainer(ctx, rc.Name)
		}
		if actionErr != nil {
			actionErrors = append(actionErrors, rc.Name+": "+actionErr.Error())
			continue
		}
		affected++
	}
	if len(actionErrors) > 0 {
		return affected, fmt.Errorf("project action partially failed: %s", strings.Join(actionErrors, "; "))
	}
	return affected, nil
}

func HandleProjectAction(w http.ResponseWriter, r *http.Request, dc *DockerClient, cc *ConfigClient) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	path := strings.TrimPrefix(r.URL.Path, "/api/projects/")
	parts := strings.SplitN(path, "/", 2)
	if len(parts) < 2 {
		jsonError(w, "Invalid path", http.StatusBadRequest)
		return
	}

	name := parts[0]
	action := parts[1]

	if !validName.MatchString(name) {
		jsonError(w, "Invalid project name format", http.StatusBadRequest)
		return
	}

	if action != "start" && action != "stop" && action != "restart" {
		jsonError(w, "Unknown action: "+action, http.StatusBadRequest)
		return
	}

	if action == "start" || action == "restart" {
		_ = cc.RecordStartRequest(name)
	}

	affected, err := dc.ProjectAction(r.Context(), name, action)

	// Smart Start: If start requested and no containers exist yet, bring up compose stack
	if action == "start" && affected == 0 && err == nil {
		projectPath := cc.GetProjectPath(name)

		if projectPath == "" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusPreconditionRequired)
			_ = json.NewEncoder(w).Encode(map[string]string{
				"error":   "path_required",
				"message": "Project path unknown. Please link a folder.",
			})
			return
		}

		dbHost := os.Getenv("DB_HOST")
		if dbHost == "" {
			dbHost = "damp-db"
		}
		dbPass := os.Getenv("DB_ROOT_PASSWORD")
		dbClient := NewDatabaseClient(dbHost, dbPass)

		dbName := cc.ProjectDatabaseName(projectPath, name)
		if dbName != "" {
			dbs, _ := dbClient.ListDatabases()
			exists := false
			for _, d := range dbs {
				if d == dbName {
					exists = true
					break
				}
			}
			if !exists {
				log.Printf("SmartStart: Creating missing database %s for project %s", dbName, name)
				_ = dbClient.CreateDatabase(dbName)
			}
		}

		go func() {
			cmd := exec.Command("docker", "compose", "--project-directory", projectPath, "up", "-d", "--build", "--remove-orphans")
			cmd.Dir = projectPath
			out, err := cmd.CombinedOutput()
			if err != nil {
				log.Printf("SmartStart: Auto-start project %s failed: %v\nOutput: %s", name, err, string(out))
			} else {
				log.Printf("SmartStart: Auto-start project %s successful", name)
			}
		}()

		jsonResponse(w, map[string]interface{}{"status": "starting", "action": action, "info": "environment ensured and project starting"})
		return
	}

	if err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	jsonResponse(w, map[string]interface{}{"status": "ok", "action": action, "containers": affected})
}

func (d *DockerClient) Ping(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, "GET", "http://localhost/_ping", nil)
	if err != nil {
		return err
	}
	resp, err := d.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("ping failed: %d", resp.StatusCode)
	}
	return nil
}

func (d *DockerClient) StreamLogs(ctx context.Context, name string) (io.ReadCloser, error) {
	client := &http.Client{
		Transport: d.httpClient.Transport,
		Timeout:   0,
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://localhost/containers/"+name+"/logs?stdout=true&stderr=true&follow=true&tail=150", nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("docker logs error %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return resp.Body, nil
}

// demuxDockerLogs parses either Docker's 8-byte multiplexed log stream
// ([stream_type, 0, 0, 0, uint32_be_len][payload]) or raw TTY log lines,
// emitting clean lines without truncating characters on multi-line output.
func demuxDockerLogs(r io.Reader, emit func(string) error) error {
	br := bufio.NewReaderSize(r, 32*1024)
	peek, err := br.Peek(8)
	if err != nil && len(peek) == 0 {
		if err == io.EOF {
			return nil
		}
		return err
	}

	isMultiplexed := len(peek) == 8 && peek[0] <= 2 && peek[1] == 0 && peek[2] == 0 && peek[3] == 0
	if !isMultiplexed {
		scanner := bufio.NewScanner(br)
		scanner.Buffer(make([]byte, 64*1024), 1024*1024)
		for scanner.Scan() {
			line := strings.TrimRight(scanner.Text(), "\r")
			if err := emit(line); err != nil {
				return err
			}
		}
		return scanner.Err()
	}

	var partial bytes.Buffer
	header := make([]byte, 8)
	for {
		if _, err := io.ReadFull(br, header); err != nil {
			if partial.Len() > 0 {
				_ = emit(strings.TrimRight(partial.String(), "\r"))
			}
			if err == io.EOF || err == io.ErrUnexpectedEOF {
				return nil
			}
			return err
		}
		frameLen := binary.BigEndian.Uint32(header[4:8])
		if frameLen == 0 {
			continue
		}
		payload := make([]byte, frameLen)
		if _, err := io.ReadFull(br, payload); err != nil {
			if err == io.EOF || err == io.ErrUnexpectedEOF {
				return nil
			}
			return err
		}

		for len(payload) > 0 {
			idx := bytes.IndexByte(payload, '\n')
			if idx < 0 {
				partial.Write(payload)
				break
			}
			partial.Write(payload[:idx])
			line := strings.TrimRight(partial.String(), "\r")
			partial.Reset()
			if err := emit(line); err != nil {
				return err
			}
			payload = payload[idx+1:]
		}
	}
}

// HTTP Handlers

func HandleContainers(w http.ResponseWriter, r *http.Request, dc *DockerClient) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	containers, err := dc.ListContainers(r.Context(), true)
	if err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	jsonResponse(w, containers)
}

func HandleContainerAction(w http.ResponseWriter, r *http.Request, dc *DockerClient) {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/containers/"), "/")
	if len(parts) < 2 {
		http.Error(w, "Invalid path", http.StatusBadRequest)
		return
	}

	name := parts[0]
	action := parts[1]
	if !validName.MatchString(name) {
		jsonError(w, "Invalid container name", http.StatusBadRequest)
		return
	}
	containers, err := dc.ListContainers(r.Context(), true)
	if err != nil {
		jsonError(w, "Unable to verify managed container", http.StatusServiceUnavailable)
		return
	}
	managed := false
	for _, container := range containers {
		if container.Name == name {
			managed = true
			break
		}
	}
	if !managed {
		jsonError(w, "Container is not managed by DAMP", http.StatusForbidden)
		return
	}

	if action == "logs" {
		handleContainerLogs(w, r, dc, name)
		return
	}

	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	ctx := r.Context()
	switch action {
	case "start":
		err = dc.StartContainer(ctx, name)
	case "stop":
		err = dc.StopContainer(ctx, name)
	case "restart":
		err = dc.RestartContainer(ctx, name)
	default:
		jsonError(w, "Unknown action: "+action, http.StatusBadRequest)
		return
	}

	if err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	jsonResponse(w, map[string]string{"status": "ok"})
}

func handleContainerLogs(w http.ResponseWriter, r *http.Request, dc *DockerClient, name string) {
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
	reader, err := dc.StreamLogs(ctx, name)
	if err != nil {
		fmt.Fprintf(w, "event: error\ndata: %s\n\n", strings.ReplaceAll(err.Error(), "\n", " "))
		flusher.Flush()
		return
	}
	defer reader.Close()

	_ = demuxDockerLogs(reader, func(line string) error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
			fmt.Fprintf(w, "event: log-line\ndata: %s\n\n", line)
			flusher.Flush()
			return nil
		}
	})
}

func HandleSSEEvents(w http.ResponseWriter, r *http.Request, dc *DockerClient) {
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
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()

	sendContainerStatus(w, flusher, dc, ctx)

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			sendContainerStatus(w, flusher, dc, ctx)
		}
	}
}

func sendContainerStatus(w http.ResponseWriter, flusher http.Flusher, dc *DockerClient, ctx context.Context) {
	containers, err := dc.ListContainers(ctx, true)
	if err != nil {
		fmt.Fprintf(w, "event: error\ndata: %s\n\n", strings.ReplaceAll(err.Error(), "\n", " "))
		flusher.Flush()
		return
	}
	data, _ := json.Marshal(containers)
	fmt.Fprintf(w, "event: container-status\ndata: %s\n\n", data)
	flusher.Flush()
}

func HandleStatus(w http.ResponseWriter, r *http.Request, dc *DockerClient, db *DatabaseClient, pg *PostgresClient, redisHost string, cc *ConfigClient) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	started := time.Now()
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()

	type dockerResult struct {
		running    bool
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
		if err := dc.Ping(ctx); err != nil {
			result.err = err.Error()
			dockerCh <- result
			return
		}
		result.running = true
		containers, err := dc.ListContainers(ctx, true)
		if err != nil {
			result.err = err.Error()
			dockerCh <- result
			return
		}
		result.containers = containers
		result.summary = dc.resourcesSnapshot(result.containers)
		dockerCh <- result
	}()
	go func() {
		queryCtx, queryCancel := context.WithTimeout(ctx, 750*time.Millisecond)
		defer queryCancel()
		names, err := db.ListDatabasesContext(queryCtx)
		if err != nil {
			mysqlCh <- dbResult{names: []string{}, err: err.Error()}
			return
		}
		mysqlCh <- dbResult{names: names}
	}()
	go func() {
		queryCtx, queryCancel := context.WithTimeout(ctx, 750*time.Millisecond)
		defer queryCancel()
		names, err := pg.ListDatabasesContext(queryCtx)
		if err != nil {
			postgresCh <- dbResult{names: []string{}, err: err.Error()}
			return
		}
		postgresCh <- dbResult{names: names}
	}()
	go func() { redisCh <- GetRedisInfo(redisHost) }()

	docker := <-dockerCh
	mysql := <-mysqlCh
	postgres := <-postgresCh
	redis := <-redisCh

	var projects []ProjectStatus
	if cc != nil && docker.running {
		projects, _ = cc.ListProjectsWithContainers(docker.containers)
	}
	if projects == nil {
		projects = []ProjectStatus{}
	}

	tld := dampTLD()
	reqHost := strings.ToLower(r.Host)
	if idx := strings.IndexByte(reqHost, ':'); idx >= 0 {
		reqHost = reqHost[:idx]
	}
	dnsActive := strings.HasSuffix(reqHost, "."+tld) || cc.HasHostWildcardDNS(tld)
	httpsActive := r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")

	status := map[string]interface{}{
		"docker_running":     docker.running,
		"tld":                tld,
		"dns_active":         dnsActive,
		"https_active":       httpsActive,
		"containers":         docker.containers,
		"containers_error":   docker.err,
		"projects":           projects,
		"runtime":            docker.summary,
		"databases":          mysql.names,
		"databases_error":    mysql.err,
		"postgres_databases": postgres.names,
		"postgres_error":     postgres.err,
		"redis":              redis,
		"response_time_ms":   time.Since(started).Milliseconds(),
	}
	jsonResponse(w, status)
}
