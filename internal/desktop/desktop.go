// Package desktop provides the native Desktop GUI shell (native OS WebView window +
// Menubar / System Tray icon) around DAMP's shared Host Control Plane (`internal/controlplane`).
package desktop

import (
	"context"
	_ "embed"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sistematlan/damp/internal/adaptive"
	"github.com/sistematlan/damp/internal/controlplane"
)

//go:embed assets/tray_icon.png
var trayIconPNG []byte

//go:embed assets/DAMP.icns
var AppIconICNS []byte

// TrayAction represents a quick action triggered from the OS Menubar / System Tray.
type TrayAction int

const (
	ActionStartServers TrayAction = 1
	ActionEcoPark      TrayAction = 2
	ActionStopServers  TrayAction = 3
)

var (
	activeMu  sync.Mutex
	activeApp *App
)

// App coordinates the in-process Control Plane HTTP server and the native OS desktop UI.
type App struct {
	Server   *controlplane.Server
	Version  string
	LocalURL string
	httpSrv  *http.Server
	stopPoll chan struct{}
}

// New constructs a Desktop App wrapping the shared Control Plane Server.
func New(srv *controlplane.Server, version string) *App {
	if version == "" {
		version = "1.0.0"
	}
	return &App{
		Server:   srv,
		Version:  version,
		LocalURL: srv.DashboardURL(),
		stopPoll: make(chan struct{}),
	}
}

// StartControlPlane starts the local Control Plane HTTP listener in-process.
// If an older background `damp serve` daemon is holding :9200, DAMP Desktop stops
// that stale daemon (or binds a fresh ephemeral loopback port) so the Desktop
// WebView is guaranteed to run its own embedded UI and handlers.
func (a *App) StartControlPlane() error {
	a.Server.Docker().RetireLegacyDashboardContainer(context.Background())
	stopStaleControlPlaneDaemon()

	addr := a.Server.ListenAddr()
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		// Fallback ephemeral loopback port if 9200 is busy with another service
		ln, err = net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return fmt.Errorf("listen control plane: %w", err)
		}
		a.LocalURL = "http://" + ln.Addr().String()
	}

	a.httpSrv = &http.Server{
		Handler:           a.Server.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      0,
		IdleTimeout:       60 * time.Second,
	}
	go func() {
		if err := a.httpSrv.Serve(ln); err != nil && err != http.ErrServerClosed {
			log.Printf("control plane server stopped: %v", err)
		}
	}()
	return nil
}

func stopStaleControlPlaneDaemon() {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return
	}
	pidPath := filepath.Join(home, ".damp", "controlplane.pid")
	raw, err := os.ReadFile(pidPath)
	if err != nil {
		return
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || pid <= 1 || pid == os.Getpid() {
		return
	}
	if proc, err := os.FindProcess(pid); err == nil {
		_ = proc.Signal(os.Interrupt)
		time.Sleep(180 * time.Millisecond)
	}
	_ = os.Remove(pidPath)
}

func (a *App) Shutdown() {
	select {
	case <-a.stopPoll:
	default:
		close(a.stopPoll)
	}
	if a.httpSrv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = a.httpSrv.Shutdown(ctx)
	}
}

func (a *App) CurrentStatusSummary() string {
	ctx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
	defer cancel()

	dkAlive := a.Server.Docker().Ping(ctx) == nil
	var dkCtrs []controlplane.ContainerInfo
	if dkAlive {
		dkCtrs, _ = a.Server.Docker().ListContainers(ctx, true)
	}
	workloads, summary := a.Server.Config().BuildUnifiedWorkloads(ctx, a.Server.Docker(), dkAlive, dkCtrs, controlplane.RuntimeSummary{})

	running := 0
	for _, w := range workloads {
		if w.State == "running" {
			running++
		}
	}
	if running == 0 {
		return fmt.Sprintf("DAMP v%s — ○ Servers Parked (0 MB)", a.Version)
	}
	mb := float64(summary.MemoryUsage) / (1024 * 1024)
	if mb >= 1 {
		return fmt.Sprintf("DAMP v%s — ● %d active (%.0f MiB)", a.Version, running, mb)
	}
	return fmt.Sprintf("DAMP v%s — ● %d active (Zero-Docker)", a.Version, running)
}

func (a *App) HandleTrayAction(act TrayAction) {
	go func() {
		ctx := context.Background()
		switch act {
		case ActionStartServers:
			if _, err := a.Server.Config().EngineUp(a.Server.Docker(), ""); err != nil {
				log.Printf("Tray StartServers error: %v", err)
			}
		case ActionEcoPark:
			_, _ = a.Server.Config().NativeSupervisor().StopIdleProjects("")
			_ = a.Server.Config().ParkNativeProjects("")
			hw := a.Server.Config().CurrentHardware(a.Server.Docker(), ctx)
			st := adaptive.Evaluate(adaptive.ModeEco, hw)
			_ = adaptive.ApplyToCoreFiles(a.Server.Config().CoreDir(), st)
			_ = a.Server.Config().SyncNativeWeb(a.Server.Docker(), false)
			if a.Server.Docker().Ping(ctx) == nil {
				_, _ = a.Server.Docker().ParkIdle(ctx, a.Server.Config(), "")
			}
		case ActionStopServers:
			if _, err := a.Server.Config().EngineDown(a.Server.Docker()); err != nil {
				log.Printf("Tray StopServers error: %v", err)
			}
		}
		notifyPlatformRefresh(a.CurrentStatusSummary())
	}()
}

func dispatchGlobalAction(act int) {
	activeMu.Lock()
	app := activeApp
	activeMu.Unlock()
	if app != nil {
		app.HandleTrayAction(TrayAction(act))
	}
}
