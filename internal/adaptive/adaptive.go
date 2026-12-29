// Package adaptive inspects host and Docker VM hardware (RAM & CPU cores)
// and tunes DAMP's container budgets, MySQL buffer pool, and project limits
// across three tiers: Eco (<=10 GiB / Meet mode), Balanced (11-24 GiB), and
// Performance (>=25 GiB / Homelab Server).
package adaptive

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
)

// Mode identifies the configured or auto-resolved adaptive tier.
type Mode string

const (
	ModeAuto        Mode = "auto"
	ModeEco         Mode = "eco"
	ModeBalanced    Mode = "balanced"
	ModePerformance Mode = "performance"
)

const giB = 1024 * 1024 * 1024

// HardwareInfo describes detected host and Docker engine capacity.
type HardwareInfo struct {
	HostRAMBytes     uint64 `json:"host_ram_bytes"`
	HostCPUs         int    `json:"host_cpus"`
	DockerRAMBytes   uint64 `json:"docker_ram_bytes,omitempty"`
	DockerCPUs       int    `json:"docker_cpus,omitempty"`
	EffectiveRAM     uint64 `json:"effective_ram_bytes"`
	DockerProvider   string `json:"docker_provider,omitempty"`
	BottleneckNotice string `json:"bottleneck_notice,omitempty"`
}

// Budget defines container and project resource caps for a resolved tier.
type Budget struct {
	Tier                 Mode   `json:"tier"`
	RestartPolicy        string `json:"restart_policy"`
	MySQLMemory          string `json:"mysql_memory"`
	MySQLCPU             string `json:"mysql_cpu"`
	MySQLBufferPool      string `json:"mysql_buffer_pool"`
	MySQLMaxConnections  int    `json:"mysql_max_connections"`
	CaddyMemory          string `json:"caddy_memory"`
	CaddyCPU             string `json:"caddy_cpu"`
	PostgresMemory       string `json:"postgres_memory"`
	PostgresCPU          string `json:"postgres_cpu"`
	RedisMemory          string `json:"redis_memory"`
	RedisMaxMemory       string `json:"redis_maxmemory"`
	RedisCPU             string `json:"redis_cpu"`
	PMAMemory            string `json:"pma_memory"`
	PMACPU               string `json:"pma_cpu"`
	MailpitMemory        string `json:"mailpit_memory"`
	MailpitCPU           string `json:"mailpit_cpu"`
	ProjectPHPMemory     string `json:"project_php_memory"`
	ProjectPHPCPU        string `json:"project_php_cpu"`
	ProjectPHPMaxWorkers int    `json:"project_php_max_workers"`
	ProjectNodeMemory    string `json:"project_node_memory"`
	ProjectNodeCPU       string `json:"project_node_cpu"`
	ProjectNodeOldSpace  int    `json:"project_node_old_space_mb"`
	RecommendedProjects  int    `json:"recommended_active_projects"`
}

// Status combines hardware telemetry, user mode selection, and active budget.
type Status struct {
	ConfiguredMode Mode         `json:"configured_mode"`
	ResolvedTier   Mode         `json:"resolved_tier"`
	Hardware       HardwareInfo `json:"hardware"`
	Budget         Budget       `json:"budget"`
}

var (
	hostRAMOnce  sync.Once
	cachedHostMB uint64
)

// ParseMode normalizes a raw mode string; invalid values default to ModeAuto.
func ParseMode(raw string) Mode {
	switch Mode(strings.ToLower(strings.TrimSpace(raw))) {
	case ModeEco:
		return ModeEco
	case ModeBalanced:
		return ModeBalanced
	case ModePerformance:
		return ModePerformance
	default:
		return ModeAuto
	}
}

// DetectHostRAM returns total physical RAM in bytes on macOS, Linux, or Windows.
func DetectHostRAM() uint64 {
	hostRAMOnce.Do(func() {
		cachedHostMB = probeHostRAM()
	})
	return cachedHostMB
}

func probeHostRAM() uint64 {
	switch runtime.GOOS {
	case "darwin":
		sysctlBin := "/usr/sbin/sysctl"
		if _, err := os.Stat(sysctlBin); err != nil {
			sysctlBin = "sysctl"
		}
		if out, err := exec.Command(sysctlBin, "-n", "hw.memsize").Output(); err == nil {
			if v, err := strconv.ParseUint(strings.TrimSpace(string(out)), 10, 64); err == nil && v > 0 {
				return v
			}
		}
	case "linux":
		if data, err := os.ReadFile("/proc/meminfo"); err == nil {
			for _, ln := range strings.Split(string(data), "\n") {
				if strings.HasPrefix(ln, "MemTotal:") {
					fields := strings.Fields(ln)
					if len(fields) >= 2 {
						if kb, err := strconv.ParseUint(fields[1], 10, 64); err == nil && kb > 0 {
							return kb * 1024
						}
					}
				}
			}
		}
	case "windows":
		out, err := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command",
			"(Get-CimInstance Win32_ComputerSystem).TotalPhysicalMemory").Output()
		if err == nil {
			if v, err := strconv.ParseUint(strings.TrimSpace(string(out)), 10, 64); err == nil && v > 0 {
				return v
			}
		}
	}
	return 8 * giB // conservative fallback
}

// RecommendTier picks the ideal tier from effective RAM bytes.
func RecommendTier(effectiveRAMBytes uint64) Mode {
	switch {
	case effectiveRAMBytes <= 10*giB:
		return ModeEco
	case effectiveRAMBytes >= 25*giB:
		return ModePerformance
	default:
		return ModeBalanced
	}
}

// ComputeHardware combines host RAM/CPU with Docker daemon's reported VM limits.
func ComputeHardware(hostRAM uint64, hostCPUs int, dockerRAM uint64, dockerCPUs int, provider string) HardwareInfo {
	if hostCPUs <= 0 {
		hostCPUs = runtime.NumCPU()
	}
	eff := hostRAM
	notice := ""
	if dockerRAM > 0 && dockerRAM < eff {
		eff = dockerRAM
		// If host has >=16 GiB RAM, but Docker Desktop VM is capped <= 3.5 GiB, warn user!
		if hostRAM >= 15*giB && dockerRAM < 4*giB {
			notice = fmt.Sprintf("Docker VM is capped at %.1f GiB on a %.0f GiB host. Increase Docker memory or use OrbStack.",
				float64(dockerRAM)/float64(giB), float64(hostRAM)/float64(giB))
		}
	}
	return HardwareInfo{
		HostRAMBytes:     hostRAM,
		HostCPUs:         hostCPUs,
		DockerRAMBytes:   dockerRAM,
		DockerCPUs:       dockerCPUs,
		EffectiveRAM:     eff,
		DockerProvider:   provider,
		BottleneckNotice: notice,
	}
}

// BudgetFor returns the calibrated resource caps for a concrete tier.
func BudgetFor(tier Mode) Budget {
	switch tier {
	case ModeEco:
		return Budget{
			Tier:                 ModeEco,
			RestartPolicy:        "no",
			MySQLMemory:          "256m",
			MySQLCPU:             "0.75",
			MySQLBufferPool:      "64M",
			MySQLMaxConnections:  25,
			CaddyMemory:          "64m",
			CaddyCPU:             "0.50",
			PostgresMemory:       "192m",
			PostgresCPU:          "0.75",
			RedisMemory:          "64m",
			RedisMaxMemory:       "32mb",
			RedisCPU:             "0.50",
			PMAMemory:            "128m",
			PMACPU:               "0.50",
			MailpitMemory:        "64m",
			MailpitCPU:           "0.25",
			ProjectPHPMemory:     "256m",
			ProjectPHPCPU:        "1.0",
			ProjectPHPMaxWorkers: 3,
			ProjectNodeMemory:    "512m",
			ProjectNodeCPU:       "1.0",
			ProjectNodeOldSpace:  384,
			RecommendedProjects:  1,
		}
	case ModePerformance:
		return Budget{
			Tier:                 ModePerformance,
			RestartPolicy:        "unless-stopped",
			MySQLMemory:          "768m",
			MySQLCPU:             "2.50",
			MySQLBufferPool:      "384M",
			MySQLMaxConnections:  100,
			CaddyMemory:          "128m",
			CaddyCPU:             "1.00",
			PostgresMemory:       "512m",
			PostgresCPU:          "2.00",
			RedisMemory:          "192m",
			RedisMaxMemory:       "128mb",
			RedisCPU:             "1.00",
			PMAMemory:            "256m",
			PMACPU:               "1.00",
			MailpitMemory:        "128m",
			MailpitCPU:           "0.50",
			ProjectPHPMemory:     "1024m",
			ProjectPHPCPU:        "2.5",
			ProjectPHPMaxWorkers: 12,
			ProjectNodeMemory:    "1536m",
			ProjectNodeCPU:       "3.0",
			ProjectNodeOldSpace:  1024,
			RecommendedProjects:  8,
		}
	default:
		return Budget{
			Tier:                 ModeBalanced,
			RestartPolicy:        "unless-stopped",
			MySQLMemory:          "384m",
			MySQLCPU:             "1.50",
			MySQLBufferPool:      "128M",
			MySQLMaxConnections:  40,
			CaddyMemory:          "96m",
			CaddyCPU:             "0.50",
			PostgresMemory:       "256m",
			PostgresCPU:          "1.00",
			RedisMemory:          "96m",
			RedisMaxMemory:       "64mb",
			RedisCPU:             "0.50",
			PMAMemory:            "192m",
			PMACPU:               "1.00",
			MailpitMemory:        "96m",
			MailpitCPU:           "0.50",
			ProjectPHPMemory:     "512m",
			ProjectPHPCPU:        "1.5",
			ProjectPHPMaxWorkers: 5,
			ProjectNodeMemory:    "768m",
			ProjectNodeCPU:       "2.0",
			ProjectNodeOldSpace:  512,
			RecommendedProjects:  4,
		}
	}
}

// Evaluate computes the active Status given configured mode and hardware.
func Evaluate(configured Mode, hw HardwareInfo) Status {
	cfg := ParseMode(string(configured))
	tier := cfg
	if cfg == ModeAuto {
		tier = RecommendTier(hw.EffectiveRAM)
	}
	return Status{
		ConfiguredMode: cfg,
		ResolvedTier:   tier,
		Hardware:       hw,
		Budget:         BudgetFor(tier),
	}
}

// ApplyToCoreFiles updates `<coreDir>/.env` and `<coreDir>/mysql/low-memory.cnf`
// to match the evaluated status budget without clobbering user variables like DAMP_TLD.
func ApplyToCoreFiles(coreDir string, st Status) error {
	b := st.Budget
	updates := map[string]string{
		"DAMP_ADAPTIVE_MODE":    string(st.ConfiguredMode),
		"DAMP_RESTART_POLICY":   b.RestartPolicy,
		"MYSQL_MEMORY_LIMIT":    b.MySQLMemory,
		"MYSQL_CPU_LIMIT":       b.MySQLCPU,
		"CADDY_MEMORY_LIMIT":    b.CaddyMemory,
		"CADDY_CPU_LIMIT":       b.CaddyCPU,
		"POSTGRES_MEMORY_LIMIT": b.PostgresMemory,
		"POSTGRES_CPU_LIMIT":    b.PostgresCPU,
		"REDIS_MEMORY_LIMIT":    b.RedisMemory,
		"REDIS_CPU_LIMIT":       b.RedisCPU,
		"REDIS_MAXMEMORY":       b.RedisMaxMemory,
		"PMA_MEMORY_LIMIT":      b.PMAMemory,
		"PMA_CPU_LIMIT":         b.PMACPU,
		"MAILPIT_MEMORY_LIMIT":  b.MailpitMemory,
		"MAILPIT_CPU_LIMIT":     b.MailpitCPU,
	}

	envPath := filepath.Join(coreDir, ".env")
	if err := upsertEnvFile(envPath, filepath.Join(coreDir, ".env.example"), updates); err != nil {
		return err
	}

	myCnfDir := filepath.Join(coreDir, "mysql")
	if err := os.MkdirAll(myCnfDir, 0o755); err == nil {
		cnf := fmt.Sprintf(`# Auto-tuned by DAMP Adaptive Engine (tier: %s)
[mysqld]
performance_schema=OFF
innodb_buffer_pool_size=%s
innodb_log_buffer_size=16M
max_connections=%d
table_open_cache=512
table_definition_cache=512
temptable_max_ram=32M
skip_name_resolve=ON
`, b.Tier, b.MySQLBufferPool, b.MySQLMaxConnections)
		_ = os.WriteFile(filepath.Join(myCnfDir, "low-memory.cnf"), []byte(cnf), 0o644)
	}
	return nil
}

// LiveResizeCoreContainers updates cgroup memory & CPU limits on currently
// running DAMP core containers via `docker update` with zero downtime.
func LiveResizeCoreContainers(b Budget, runningNames map[string]bool) {
	specs := []struct {
		name string
		mem  string
		cpu  string
	}{
		{"damp-db", b.MySQLMemory, b.MySQLCPU},
		{"damp-caddy", b.CaddyMemory, b.CaddyCPU},
		{"damp-postgres", b.PostgresMemory, b.PostgresCPU},
		{"damp-redis", b.RedisMemory, b.RedisCPU},
		{"damp-phpmyadmin", b.PMAMemory, b.PMACPU},
		{"damp-mailpit", b.MailpitMemory, b.MailpitCPU},
	}
	for _, sp := range specs {
		if !runningNames[sp.name] {
			continue
		}
		_ = exec.Command("docker", "update",
			"--memory", sp.mem,
			"--memory-swap", sp.mem,
			"--cpus", sp.cpu,
			"--restart", b.RestartPolicy,
			sp.name).Run()
	}
}

func upsertEnvFile(envPath, examplePath string, kv map[string]string) error {
	raw, err := os.ReadFile(envPath)
	if err != nil {
		if os.IsNotExist(err) {
			raw, _ = os.ReadFile(examplePath)
		} else {
			return err
		}
	}

	seen := make(map[string]bool, len(kv))
	lines := strings.Split(string(raw), "\n")
	for i, ln := range lines {
		trimmed := strings.TrimSpace(ln)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		eq := strings.IndexByte(trimmed, '=')
		if eq <= 0 {
			continue
		}
		key := strings.TrimSpace(trimmed[:eq])
		if val, ok := kv[key]; ok {
			lines[i] = key + "=" + val
			seen[key] = true
		}
	}

	// Append any keys not present in legacy .env
	order := []string{
		"DAMP_ADAPTIVE_MODE", "DAMP_RESTART_POLICY",
		"MYSQL_MEMORY_LIMIT", "MYSQL_CPU_LIMIT",
		"CADDY_MEMORY_LIMIT", "CADDY_CPU_LIMIT",
		"POSTGRES_MEMORY_LIMIT", "POSTGRES_CPU_LIMIT",
		"REDIS_MEMORY_LIMIT", "REDIS_CPU_LIMIT", "REDIS_MAXMEMORY",
		"PMA_MEMORY_LIMIT", "PMA_CPU_LIMIT",
		"MAILPIT_MEMORY_LIMIT", "MAILPIT_CPU_LIMIT",
	}
	for _, k := range order {
		if !seen[k] {
			if val, ok := kv[k]; ok {
				lines = append(lines, k+"="+val)
			}
		}
	}

	out := strings.TrimRight(strings.Join(lines, "\n"), "\n") + "\n"
	return os.WriteFile(envPath, []byte(out), 0o644)
}
