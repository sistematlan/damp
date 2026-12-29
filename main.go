package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/sistematlan/damp/internal/adaptive"
	"github.com/sistematlan/damp/internal/controlplane"
	"github.com/sistematlan/damp/internal/host"
)

var (
	version = "1.0.0"
	commit  = "dev"
	date    = "unknown"
)

const (
	cGreen  = "\033[0;32m"
	cYellow = "\033[0;33m"
	cRed    = "\033[0;31m"
	cBold   = "\033[1m"
	cDim    = "\033[2m"
	cReset  = "\033[0m"
)

func main() {
	coreDir, err := ResolveCoreDir()
	if err != nil {
		fmt.Fprintf(os.Stderr, "%sError resolving DAMP core:%s %v\n", cRed, cReset, err)
		os.Exit(1)
	}

	srv := controlplane.NewServer(controlplane.Options{
		CoreDir: coreDir,
		Version: version,
	})

	args := os.Args[1:]
	if len(args) == 0 {
		// Zero-arg MAMP experience: launch Host Control Panel & open desktop app window
		if err := runGUI(srv, false, true); err != nil {
			fmt.Fprintf(os.Stderr, "%sError:%s %v\n", cRed, cReset, err)
			os.Exit(1)
		}
		return
	}

	cmd := args[0]
	rest := args[1:]

	switch cmd {
	case "gui", "open":
		headless := hasFlag(rest, "--headless")
		preferApp := !hasFlag(rest, "--browser")
		if err := runGUI(srv, headless, preferApp); err != nil {
			fatalErr(err)
		}

	case "serve":
		if err := srv.RunHTTP(); err != nil {
			fatalErr(err)
		}

	case "stop-gui":
		stopBackgroundDaemon()

	case "up":
		profile := firstArg(rest)
		if err := runUp(srv, profile, hasFlag(rest, "--docker")); err != nil {
			fatalErr(err)
		}

	case "down":
		stopAll := hasFlag(rest, "--all")
		fmt.Printf("%sStopping DAMP servers & workloads...%s\n", cYellow, cReset)
		if _, err := srv.Config().EngineDown(srv.Docker()); err != nil {
			fatalErr(err)
		}
		if stopAll {
			stopBackgroundDaemon()
		}
		fmt.Printf("%s✔ All DAMP native servers & containers stopped (0 MB RAM).%s\n", cGreen, cReset)

	case "restart":
		_, _ = srv.Config().EngineDown(srv.Docker())
		if err := runUp(srv, firstArg(rest), hasFlag(rest, "--docker")); err != nil {
			fatalErr(err)
		}

	case "runtime", "runtimes":
		if err := runRuntimeCmd(srv, rest); err != nil {
			fatalErr(err)
		}

	case "exec-mode":
		if len(rest) < 2 {
			fatalErr(fmt.Errorf("usage: damp exec-mode <project-name> <native|docker>"))
		}
		entry, err := srv.Config().SwitchProjectRuntime(context.Background(), rest[0], "", "", rest[1], srv.Docker(), true)
		if err != nil {
			fatalErr(err)
		}
		fmt.Printf("%s✔ %s execution mode switched to %s%s\n", cGreen, entry.Name, strings.ToUpper(entry.ExecutionMode), cReset)

	case "mode":
		if err := runMode(srv, firstArg(rest)); err != nil {
			fatalErr(err)
		}

	case "park", "eco":
		keep := firstArg(rest)
		if err := runPark(srv, keep); err != nil {
			fatalErr(err)
		}

	case "migrate":
		if err := runMigrate(srv, rest); err != nil {
			fatalErr(err)
		}

	case "status":
		runStatus(srv)

	case "doctor":
		runDoctor(srv)

	case "list", "ls":
		runListProjects(srv)

	case "init", "adopt":
		if err := runAdoptOrInit(srv, rest); err != nil {
			fatalErr(err)
		}

	case "new":
		if err := runNewProject(srv, rest); err != nil {
			fatalErr(err)
		}

	case "php":
		if len(rest) < 2 {
			fatalErr(fmt.Errorf("usage: damp php <project-name> <5.6|7.4|8.1|8.2|8.3|8.4>"))
		}
		entry, err := srv.Config().SwitchProjectRuntime(context.Background(), rest[0], rest[1], "", "", srv.Docker(), true)
		if err != nil {
			fatalErr(err)
		}
		fmt.Printf("%s✔ %s switched to PHP %s (%s · %s)%s\n", cGreen, entry.Name, entry.PHPVersion, entry.Template, entry.ExecutionMode, cReset)

	case "eject":
		proj := firstArg(rest)
		if proj == "" {
			cwd, _ := os.Getwd()
			proj = filepath.Base(cwd)
		}
		dir, err := srv.Config().EjectProject(context.Background(), proj, srv.Docker())
		if err != nil {
			fatalErr(err)
		}
		fmt.Printf("%s✔ Exported Docker & Dampfile runtime files into %s%s\n", cGreen, dir, cReset)

	case "start":
		proj := firstArg(rest)
		if proj == "" {
			fatalErr(fmt.Errorf("usage: damp start <project-name>"))
		}
		if _, err := srv.Config().HybridProjectAction(context.Background(), proj, "start", srv.Docker(), defaultMySQLClient(srv)); err != nil {
			fatalErr(err)
		}
		fmt.Printf("%s✔ Started %s%s\n", cGreen, proj, cReset)

	case "stop":
		proj := firstArg(rest)
		if proj == "" {
			fatalErr(fmt.Errorf("usage: damp stop <project-name>"))
		}
		if _, err := srv.Config().HybridProjectAction(context.Background(), proj, "stop", srv.Docker(), nil); err != nil {
			fatalErr(err)
		}
		fmt.Printf("%s✔ Stopped %s%s\n", cYellow, proj, cReset)

	case "logs":
		target := firstArg(rest)
		var c *exec.Cmd
		if target != "" {
			c = exec.Command("docker", "logs", "-f", "--tail", "150", target)
		} else {
			c = exec.Command("docker", "compose", "--project-directory", coreDir, "logs", "-f", "--tail", "100")
		}
		c.Stdout = os.Stdout
		c.Stderr = os.Stderr
		_ = c.Run()

	case "exec":
		proj := firstArg(rest)
		if proj == "" {
			fatalErr(fmt.Errorf("usage: damp exec <project-or-container>"))
		}
		c := exec.Command("docker", "exec", "-it", proj, "sh")
		c.Stdin = os.Stdin
		c.Stdout = os.Stdout
		c.Stderr = os.Stderr
		if err := c.Run(); err != nil {
			fatalErr(err)
		}

	case "databases", "dbs":
		runDatabases(srv)

	case "create-db":
		name := firstArg(rest)
		if name == "" {
			fatalErr(fmt.Errorf("usage: damp create-db <db_name>"))
		}
		db := defaultMySQLClient(srv)
		if err := db.CreateDatabase(name); err != nil {
			fatalErr(err)
		}
		fmt.Printf("%s✔ Database '%s' created.%s\n", cGreen, name, cReset)

	case "drop-db":
		name := firstArg(rest)
		if name == "" {
			fatalErr(fmt.Errorf("usage: damp drop-db <db_name>"))
		}
		fmt.Printf("%sPermanently delete database '%s'? [y/N]: %s", cRed, name, cReset)
		sc := bufio.NewScanner(os.Stdin)
		if !sc.Scan() || !strings.HasPrefix(strings.ToLower(strings.TrimSpace(sc.Text())), "y") {
			fmt.Println("Cancelled.")
			return
		}
		if err := defaultMySQLClient(srv).DropDatabase(name); err != nil {
			fatalErr(err)
		}
		fmt.Printf("%s✔ Database '%s' dropped.%s\n", cGreen, name, cReset)

	case "export":
		if len(rest) < 1 {
			fatalErr(fmt.Errorf("usage: damp export <db_name> [output.sql]"))
		}
		out := ""
		if len(rest) >= 2 {
			out = rest[1]
		} else {
			out = fmt.Sprintf("%s-%s.sql", rest[0], time.Now().Format("20060102"))
		}
		if err := defaultMySQLClient(srv).DumpDatabase(rest[0], out); err != nil {
			fatalErr(err)
		}
		fmt.Printf("%s✔ Exported '%s' → %s%s\n", cGreen, rest[0], out, cReset)

	case "import":
		if len(rest) < 2 {
			fatalErr(fmt.Errorf("usage: damp import <db_name> <file.sql>"))
		}
		if err := defaultMySQLClient(srv).ImportDatabase(rest[0], rest[1]); err != nil {
			fatalErr(err)
		}
		fmt.Printf("%s✔ Imported '%s' → '%s'%s\n", cGreen, rest[1], rest[0], cReset)

	case "shortcut":
		if hasFlag(rest, "--remove") {
			removed, err := host.RemoveShortcut("")
			if err != nil {
				if errors.Is(err, host.ErrShortcutNotFound) {
					fmt.Println("No DAMP launcher shortcut was installed.")
					return
				}
				fatalErr(err)
			}
			fmt.Printf("%s✔ Removed shortcut:%s %s\n", cGreen, cReset, strings.Join(removed, ", "))
			return
		}
		p, err := host.InstallShortcut("", "", controlplane.FaviconSVG(), hasFlag(rest, "--desktop"))
		if err != nil {
			fatalErr(err)
		}
		fmt.Printf("%s✔ Installed DAMP desktop launcher:%s %s\n", cGreen, cReset, p)

	case "trust":
		runHelperScript(coreDir, "trust-cert.sh")

	case "setup-dns":
		runHelperScript(coreDir, "setup-dns.sh")

	case "reload":
		_ = exec.Command("docker", "exec", "damp-caddy", "caddy", "reload", "--config", "/etc/caddy/Caddyfile").Run()
		fmt.Printf("%s✔ Caddy reloaded.%s\n", cGreen, cReset)

	case "update":
		runLegacyScriptCommand(coreDir, "update")

	case "version", "--version", "-v":
		fmt.Printf("damp v%s (%s, %s)\n", version, commit, date)

	case "help", "--help", "-h":
		printHelp()

	default:
		fmt.Fprintf(os.Stderr, "%sUnknown command:%s %s\n\n", cRed, cReset, cmd)
		printHelp()
		os.Exit(1)
	}
}

func ensureBackgroundDaemon(srv *controlplane.Server) error {
	url := srv.DashboardURL()
	client := &http.Client{Timeout: 450 * time.Millisecond}
	if resp, err := client.Get(url + "/api/status"); err == nil {
		resp.Body.Close()
		return nil
	}

	exe, err := os.Executable()
	if err != nil {
		return err
	}
	home, _ := os.UserHomeDir()
	stateDir := filepath.Join(home, ".damp")
	_ = os.MkdirAll(stateDir, 0o755)
	logFile, err := os.OpenFile(filepath.Join(stateDir, "controlplane.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}

	bg := exec.Command(exe, "serve")
	bg.Env = append(os.Environ(), "DAMP_DIR="+srv.Config().CoreDir())
	bg.Stdout = logFile
	bg.Stderr = logFile
	if err := bg.Start(); err != nil {
		logFile.Close()
		return err
	}
	_ = os.WriteFile(filepath.Join(stateDir, "controlplane.pid"), []byte(fmt.Sprintf("%d", bg.Process.Pid)), 0o644)
	_ = bg.Process.Release()
	logFile.Close()

	for i := 0; i < 20; i++ {
		time.Sleep(150 * time.Millisecond)
		if resp, err := client.Get(url + "/api/status"); err == nil {
			resp.Body.Close()
			return nil
		}
	}
	return nil
}

func stopBackgroundDaemon() {
	home, _ := os.UserHomeDir()
	pidFile := filepath.Join(home, ".damp", "controlplane.pid")
	data, err := os.ReadFile(pidFile)
	if err != nil {
		fmt.Println("Host Control Panel is not running in background.")
		return
	}
	var pid int
	if _, err := fmt.Sscanf(strings.TrimSpace(string(data)), "%d", &pid); err == nil && pid > 1 {
		if proc, err := os.FindProcess(pid); err == nil {
			_ = proc.Signal(os.Interrupt)
		}
	}
	_ = os.Remove(pidFile)
	fmt.Printf("%s✔ Host Control Panel daemon stopped.%s\n", cGreen, cReset)
}

func runGUI(srv *controlplane.Server, headless, preferApp bool) error {
	if headless {
		return srv.RunHTTP()
	}
	if err := ensureBackgroundDaemon(srv); err != nil {
		return err
	}
	url := srv.DashboardURL()
	fmt.Printf("%s✔ DAMP Control Panel active:%s %s%s%s\n", cGreen, cReset, cBold, url, cReset)
	return host.OpenAppWindow(url, preferApp)
}

func runUp(srv *controlplane.Server, profile string, forceDocker bool) error {
	_ = ensureBackgroundDaemon(srv)

	ctx := context.Background()
	_, hasNativeWeb := srv.Config().RuntimeManager().PrimaryWebServer()

	// Only start Docker if explicitly requested (--docker) OR no native web runtime is installed yet!
	if (forceDocker || !hasNativeWeb) && srv.Docker().Ping(ctx) != nil {
		provider, startErr := host.StartDockerDaemon()
		if startErr != nil {
			if !hasNativeWeb {
				return fmt.Errorf("no native web engine found and Docker could not start (%v); run `damp runtime install frankenphp` to run without Docker", startErr)
			}
		} else {
			fmt.Printf("%sStarting %s...%s", cDim, provider, cReset)
			for i := 0; i < 25; i++ {
				time.Sleep(1500 * time.Millisecond)
				fmt.Print(".")
				if srv.Docker().Ping(ctx) == nil {
					break
				}
			}
			fmt.Println()
		}
	}

	st := srv.Config().ActiveAdaptiveStatus(srv.Docker(), ctx)
	modeLabel := "Zero-Docker Native"
	if !hasNativeWeb {
		modeLabel = "Docker"
	}
	fmt.Printf("%sStarting DAMP (%s · %s tier)...%s\n", cBold, modeLabel, strings.ToUpper(string(st.ResolvedTier)), cReset)
	note, err := srv.Config().EngineUp(srv.Docker(), profile)
	if err != nil {
		return err
	}
	fmt.Printf("%s✔ DAMP is running!%s %s(%s)%s\n", cGreen, cReset, cDim, note, cReset)
	fmt.Printf("  Control Panel → %s%s%s  (or %s%s%s)\n",
		cBold, srv.DashboardURL(), cReset, cBold, srv.Config().NativeSupervisor().FormatURL("damp.localhost"), cReset)
	return nil
}

func runRuntimeCmd(srv *controlplane.Server, args []string) error {
	sub := firstArg(args)
	mgr := srv.Config().RuntimeManager()
	if sub == "" || sub == "list" || sub == "ls" {
		fmt.Printf("%sDAMP Native Host Runtimes (Zero-Docker)%s\n\n", cBold, cReset)
		for _, it := range mgr.Discover() {
			if it.Installed {
				extra := it.Version
				if it.EmbeddedPHP != "" && it.ID == "frankenphp" {
					extra += " (Caddy SSL + PHP " + it.EmbeddedPHP + ")"
				}
				fmt.Printf("  %s✔%s %-14s %-34s %s[%s: %s]%s\n",
					cGreen, cReset, it.ID, extra, cDim, it.Source, it.BinaryPath, cReset)
			} else if it.Installable {
				fmt.Printf("  %s○%s %-14s %-34s %s→ damp runtime install %s%s\n",
					cDim, cReset, it.ID, "not installed", cDim, it.ID, cReset)
			}
		}
		return nil
	}
	if sub == "install" {
		if len(args) < 2 {
			return fmt.Errorf("usage: damp runtime install <frankenphp|caddy|mailpit|php@8.4|php@8.3|php@8.2|php@8.1|php@7.4>")
		}
		id := args[1]
		fmt.Printf("Downloading standalone static runtime %s%s%s into %s...\n", cBold, id, cReset, mgr.RootDir())
		item, err := mgr.Install(context.Background(), id)
		if err != nil {
			return err
		}
		_ = srv.Config().SyncNativeWeb(srv.Docker(), false)
		fmt.Printf("%s✔ Installed %s %s → %s%s\n", cGreen, item.Label, item.Version, item.BinaryPath, cReset)
		return nil
	}
	return fmt.Errorf("unknown runtime command %q (use: list, install)", sub)
}

func runMode(srv *controlplane.Server, rawMode string) error {
	ctx := context.Background()
	if rawMode == "" {
		st := srv.Config().ActiveAdaptiveStatus(srv.Docker(), ctx)
		hw := st.Hardware
		fmt.Printf("%sDAMP Adaptive Hardware Engine%s\n", cBold, cReset)
		fmt.Printf("  Host Hardware : %.1f GiB RAM · %d CPUs\n", float64(hw.HostRAMBytes)/1073741824.0, hw.HostCPUs)
		if hw.DockerRAMBytes > 0 {
			fmt.Printf("  Docker Engine : %s (%.1f GiB VM limit · %d CPUs)\n", hw.DockerProvider, float64(hw.DockerRAMBytes)/1073741824.0, hw.DockerCPUs)
		} else {
			fmt.Printf("  Docker Engine : %s (currently stopped)\n", hw.DockerProvider)
		}
		fmt.Printf("  Configured    : %s%s%s → Active Tier: %s%s%s\n",
			cBold, st.ConfiguredMode, cReset, cGreen, strings.ToUpper(string(st.ResolvedTier)), cReset)
		fmt.Printf("  Budgets       : MySQL %s (BufferPool %s) · PHP App %s · Node App %s · Restart=%s\n",
			st.Budget.MySQLMemory, st.Budget.MySQLBufferPool, st.Budget.ProjectPHPMemory, st.Budget.ProjectNodeMemory, st.Budget.RestartPolicy)
		if hw.BottleneckNotice != "" {
			fmt.Printf("  %s⚠ %s%s\n", cYellow, hw.BottleneckNotice, cReset)
		}
		return nil
	}

	m := adaptive.ParseMode(rawMode)
	hw := srv.Config().CurrentHardware(srv.Docker(), ctx)
	st := adaptive.Evaluate(m, hw)
	if err := adaptive.ApplyToCoreFiles(srv.Config().CoreDir(), st); err != nil {
		return err
	}
	if srv.Docker().Ping(ctx) == nil {
		ctrs, _ := srv.Docker().ListContainers(ctx, true)
		running := make(map[string]bool)
		for _, c := range ctrs {
			if c.State == "running" {
				running[c.Name] = true
			}
		}
		adaptive.LiveResizeCoreContainers(st.Budget, running)
	}
	fmt.Printf("%s✔ Adaptive profile set to %s (active tier: %s · MySQL %s · App %s)%s\n",
		cGreen, st.ConfiguredMode, strings.ToUpper(string(st.ResolvedTier)), st.Budget.MySQLMemory, st.Budget.ProjectPHPMemory, cReset)
	return nil
}

func runPark(srv *controlplane.Server, keepProject string) error {
	ctx := context.Background()
	nativeStopped, nativeFreed := srv.Config().NativeSupervisor().StopIdleProjects(keepProject)
	hw := srv.Config().CurrentHardware(srv.Docker(), ctx)
	st := adaptive.Evaluate(adaptive.ModeEco, hw)
	_ = adaptive.ApplyToCoreFiles(srv.Config().CoreDir(), st)
	_ = srv.Config().SyncNativeWeb(srv.Docker(), false)

	totalStopped := len(nativeStopped)
	totalFreed := nativeFreed
	if srv.Docker().Ping(ctx) == nil {
		if res, err := srv.Docker().ParkIdle(ctx, srv.Config(), keepProject); err == nil {
			totalStopped += len(res.Stopped)
			totalFreed += res.EstimatedFreedByte
		}
	}
	fmt.Printf("%s⚡ Eco / Meet Mode applied:%s %d workload(s) parked (~%d MiB freed), Eco limits active.\n",
		cGreen, cReset, totalStopped, totalFreed/(1024*1024))
	return nil
}

func runMigrate(srv *controlplane.Server, args []string) error {
	opts := controlplane.MigrationOptions{
		MigrateDatabases: !hasFlag(args, "--skip-db"),
		RetireContainers: !hasFlag(args, "--keep-containers"),
		PruneImages:      hasFlag(args, "--prune-images"),
		AutoStartDocker:  !hasFlag(args, "--no-docker-start"),
	}

	fmt.Printf("%sDAMP v1.0 Migration Assistant (Docker v0.8/v0.9 → Zero-Docker Hybrid Native)%s\n\n", cBold, cReset)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	rep, err := srv.Config().RunLegacyMigration(ctx, srv.Docker(), opts, func(step string) {
		fmt.Printf("  %s→%s %s\n", cDim, cReset, step)
	})
	if err != nil {
		return err
	}

	fmt.Println()
	if rep.BackupDir != "" {
		fmt.Printf("  %s✔ SQL safety backups:%s %s\n", cGreen, cReset, rep.BackupDir)
	}
	if len(rep.ImportedDatabases) > 0 {
		fmt.Printf("  %s✔ Migrated to Native MySQL (%d):%s %s\n", cGreen, len(rep.ImportedDatabases), cReset, strings.Join(rep.ImportedDatabases, ", "))
	} else if len(rep.DumpedDatabases) > 0 {
		fmt.Printf("  %s✔ Backed up Docker DBs (%d):%s %s\n", cGreen, len(rep.DumpedDatabases), cReset, strings.Join(rep.DumpedDatabases, ", "))
	}
	if len(rep.RetiredContainers) > 0 {
		fmt.Printf("  %s✔ Retired legacy containers (%d):%s %s\n", cGreen, len(rep.RetiredContainers), cReset, strings.Join(rep.RetiredContainers, ", "))
	}
	if len(rep.PrunedImages) > 0 {
		fmt.Printf("  %s✔ Removed legacy project images (%d):%s %s\n", cGreen, len(rep.PrunedImages), cReset, strings.Join(rep.PrunedImages, ", "))
	}
	for _, w := range rep.Warnings {
		fmt.Printf("  %s⚠ %s%s\n", cYellow, w, cReset)
	}

	fmt.Printf("\n%s✔ %s%s\n", cGreen, rep.Summary, cReset)
	fmt.Printf("  %sTip: You can now quit OrbStack / Docker Desktop to free 1–2 GB of VM RAM (or run `mistah` to reclaim disk caches).%s\n", cDim, cReset)
	return nil
}

func runStatus(srv *controlplane.Server) {
	ctx := context.Background()
	st := srv.Config().ActiveAdaptiveStatus(srv.Docker(), ctx)
	dkRunning := srv.Docker().Ping(ctx) == nil
	var dkCtrs []controlplane.ContainerInfo
	if dkRunning {
		dkCtrs, _ = srv.Docker().ListContainers(ctx, true)
	}
	workloads, summary := srv.Config().BuildUnifiedWorkloads(ctx, srv.Docker(), dkRunning, dkCtrs, controlplane.RuntimeSummary{})

	fmt.Printf("%sDAMP v%s%s · Hybrid Engine · Tier: %s%s%s · Host RAM: %.0f GiB\n\n",
		cBold, version, cReset, cGreen, strings.ToUpper(string(st.ResolvedTier)), cReset,
		float64(st.Hardware.HostRAMBytes)/1073741824.0)

	if len(workloads) == 0 {
		fmt.Printf("  %s○ All servers & containers are parked (0 MB RAM)%s\n", cDim, cReset)
		fmt.Printf("  %sRun `damp up` or `damp gui` to start Zero-Docker Native servers.%s\n\n", cDim, cReset)
	} else {
		fmt.Printf("%sActive Workloads (%d · %.1f MiB native/measured):%s\n",
			cBold, len(workloads), float64(summary.MemoryUsage)/(1024*1024), cReset)
		for _, c := range workloads {
			dot := cDim + "○" + cReset
			if c.State == "running" {
				dot = cGreen + "●" + cReset
			}
			drv := "docker"
			if c.ExecutionMode == "native" {
				drv = "native"
			}
			fmt.Printf("  %s %-20s [%-6s] %-10s %s%s%s\n", dot, c.Name, drv, c.State, cDim, c.Image, cReset)
		}
		fmt.Println()
	}

	runListProjects(srv)
}

func runListProjects(srv *controlplane.Server) {
	projects, err := srv.Config().ListProjectsFromCaddy(srv.Docker())
	if err != nil || len(projects) == 0 {
		fmt.Printf("%sProjects:%s none registered yet (`cd your-app && damp adopt`)\n", cBold, cReset)
		return
	}
	fmt.Printf("%sProjects (%d):%s\n", cBold, len(projects), cReset)
	for _, p := range projects {
		dot := cDim + "○" + cReset
		if p.Status == "running" {
			dot = cGreen + "●" + cReset
		}
		rt := p.Template
		if p.PHPVersion != "" {
			rt += " (PHP " + p.PHPVersion + ")"
		}
		drv := "⚡ native"
		if p.ExecutionMode == "docker" {
			drv = "🐳 docker"
		}
		fmt.Printf("  %s %-18s [%-9s] %-23s %s\n", dot, p.Name, drv, rt, p.PrimaryURL)
	}
}

func runDoctor(srv *controlplane.Server) {
	fmt.Printf("%sDAMP System Doctor%s\n\n", cBold, cReset)
	checks := srv.Config().RunDoctor(context.Background(), srv.Docker())
	for _, ch := range checks {
		badge := cGreen + "✔" + cReset
		if ch.Status == "warning" {
			badge = cYellow + "⚠" + cReset
		} else if ch.Status == "error" {
			badge = cRed + "✖" + cReset
		} else if ch.Status == "info" {
			badge = cBold + "ℹ" + cReset
		}
		fmt.Printf("  %s %s%s%s — %s\n", badge, cBold, ch.Label, cReset, ch.Detail)
		if ch.FixHint != "" {
			fmt.Printf("      %s→ %s%s\n", cDim, ch.FixHint, cReset)
		}
	}
}

func runAdoptOrInit(srv *controlplane.Server, args []string) error {
	targetDir, err := os.Getwd()
	if err != nil {
		return err
	}
	writeInRepo := hasFlag(args, "--in-repo")
	phpOverride := flagValue(args, "--php")
	tplOverride := flagValue(args, "--template")
	nameOverride := flagValue(args, "--name")

	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--php" || a == "--template" || a == "--name" {
			i++
			continue
		}
		if strings.HasPrefix(a, "-") {
			continue
		}
		abs, err := filepath.Abs(a)
		if err == nil {
			targetDir = abs
		}
		break
	}

	info := controlplane.InspectFolder(targetDir, nameOverride, tplOverride)
	dbClient := defaultMySQLClient(srv)
	res, err := srv.Config().CreateProject(controlplane.CreateProjectRequest{
		Name:        info.Name,
		Template:    info.Template,
		PHPVersion:  phpOverride,
		Path:        targetDir,
		WriteInRepo: writeInRepo,
	}, srv.Docker(), dbClient, true)
	if err != nil {
		return err
	}

	fmt.Printf("%s✔ Registered '%s' (%s mode)%s\n", cGreen, res.Name, res.RuntimeMode, cReset)
	fmt.Printf("  Zero-Sudo URL → %shttps://%s%s\n", cBold, res.LocalDomain, cReset)
	fmt.Printf("  Custom DNS    → %shttps://%s%s\n", cDim, res.Domain, cReset)
	fmt.Printf("  Folder        → %s\n", res.Path)
	return nil
}

func runNewProject(srv *controlplane.Server, args []string) error {
	var tpl, name string
	clean := nonFlagArgs(args)
	switch len(clean) {
	case 0:
		return fmt.Errorf("usage: damp new [template] <project-name>")
	case 1:
		tpl = "frankenphp"
		name = clean[0]
	default:
		tpl = clean[0]
		name = clean[1]
	}
	cwd, _ := os.Getwd()
	target := filepath.Join(cwd, name)
	res, err := srv.Config().CreateProject(controlplane.CreateProjectRequest{
		Name:        name,
		Template:    tpl,
		Path:        target,
		WriteInRepo: hasFlag(args, "--in-repo"),
	}, srv.Docker(), defaultMySQLClient(srv), true)
	if err != nil {
		return err
	}
	fmt.Printf("%s✔ Created '%s' (%s) → %s%s\n", cGreen, res.Name, res.Template, res.PrimaryURL, cReset)
	return nil
}

func runDatabases(srv *controlplane.Server) {
	dbs, err := defaultMySQLClient(srv).ListDatabases()
	if err != nil {
		fmt.Printf("%sMySQL is stopped.%s Start it with `damp up`.\n", cYellow, cReset)
		return
	}
	fmt.Printf("%sMySQL Databases (%d):%s\n", cBold, len(dbs), cReset)
	for _, db := range dbs {
		fmt.Printf("  • %s\n", db)
	}
}

func defaultMySQLClient(srv *controlplane.Server) *controlplane.DatabaseClient {
	srv.Config().LoadEnvIntoProcess()
	bind := os.Getenv("DAMP_BIND")
	if bind == "" {
		bind = "127.0.0.1"
	}
	port := os.Getenv("DB_PORT")
	if port == "" {
		port = "3306"
	}
	pass := os.Getenv("DB_ROOT_PASSWORD")
	if pass == "" {
		pass = "root"
	}
	return controlplane.NewDatabaseClient(bind, port, pass)
}

func runHelperScript(coreDir, scriptName string) {
	script := filepath.Join(coreDir, "bin", scriptName)
	if !fileExists(script) {
		fatalErr(fmt.Errorf("helper script %s not found", script))
	}
	c := exec.Command("bash", script)
	c.Stdin = os.Stdin
	c.Stdout = os.Stdout
	c.Stderr = os.Stderr
	if err := c.Run(); err != nil {
		os.Exit(1)
	}
}

func runLegacyScriptCommand(coreDir, subcmd string) {
	script := filepath.Join(coreDir, "bin", "damp")
	if !fileExists(script) {
		fatalErr(fmt.Errorf("update via git is only used on git clone installs; use brew/scoop or GitHub Releases for binary installs"))
	}
	c := exec.Command("bash", script, subcmd)
	c.Stdin = os.Stdin
	c.Stdout = os.Stdout
	c.Stderr = os.Stderr
	if err := c.Run(); err != nil {
		os.Exit(1)
	}
}

func hasFlag(args []string, flag string) bool {
	for _, a := range args {
		if a == flag {
			return true
		}
	}
	return false
}

func flagValue(args []string, flag string) string {
	for i := 0; i < len(args); i++ {
		if args[i] == flag && i+1 < len(args) {
			return args[i+1]
		}
		if strings.HasPrefix(args[i], flag+"=") {
			return strings.TrimPrefix(args[i], flag+"=")
		}
	}
	return ""
}

func nonFlagArgs(args []string) []string {
	var out []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--php" || a == "--template" || a == "--name" {
			i++
			continue
		}
		if strings.HasPrefix(a, "-") {
			continue
		}
		out = append(out, a)
	}
	return out
}

func firstArg(args []string) string {
	clean := nonFlagArgs(args)
	if len(clean) == 0 {
		return ""
	}
	return clean[0]
}

func fatalErr(err error) {
	fmt.Fprintf(os.Stderr, "%sError:%s %v\n", cRed, cReset, err)
	os.Exit(1)
}

func printHelp() {
	fmt.Printf(`%sDAMP%s %sv%s%s — Hybrid Zero-Docker Native + Optional Container Web Stack
%sDynamic Auto-SSL Modern Platform (Open-Source MAMP & Herd Alternative).%s

%sDesktop & Control Panel:%s
  damp                         Launch Control Panel & open desktop app window
  damp gui [--browser]         Open Control Panel (--headless to serve without window)
  damp shortcut                Install DAMP desktop icon (--desktop, --remove)
  damp doctor                  Diagnose Native Engine, ports, SSL, DNS & optional Docker

%sNative Runtimes & Hybrid Engine:%s
  damp up [profile]            Start Zero-Docker Native servers (pass --docker to force Docker)
  damp down [--all]            Stop all servers & containers to 0 MB RAM
  damp runtime list            List detected & downloadable native runtimes
  damp runtime install <id>    Download static runtime (frankenphp, php@8.3, mailpit...)
  damp migrate [--prune-images] Migrate v0.9 Docker DBs to Native MySQL & retire old containers
  damp mode [tier]             Inspect or set hardware tier (auto | eco | balanced | performance)
  damp park [keep-app]         ⚡ Eco/Meet mode: park idle workloads to free RAM fast
  damp status                  Show active native processes, containers, and projects

%sProjects (Zero-Docker Native by Default):%s
  damp adopt [path]            Register folder without adding Dockerfiles to git repo
  damp new [tpl] <name>        Scaffold & start a new project
  damp php <app> <ver>         Switch PHP version (5.6 | 7.4 | 8.1 | 8.2 | 8.3 | 8.4)
  damp exec-mode <app> <mode>  Switch project between 'native' (0 VM) and 'docker'
  damp start | stop <app>      Start or stop a project
  damp list                    List registered projects, engine mode & HTTPS URLs
  damp eject [app]             Export generated Dockerfile & docker-compose.yml into repo

%sDatabases & SSL:%s
  damp databases               List MySQL databases
  damp create-db | drop-db     Manage MySQL databases
  damp import | export         Import or dump .sql files
  damp trust                   Trust local HTTPS CA & enable port-free 80/443 redirect
  damp setup-dns               Optional wildcard *.test DNS (*.localhost works out-of-the-box)
`, cBold, cReset, cDim, version, cReset, cDim, cReset,
		cBold, cReset, cBold, cReset, cBold, cReset, cBold, cReset)
}
