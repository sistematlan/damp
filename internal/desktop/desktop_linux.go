//go:build linux

package desktop

import (
	"os"
	"os/signal"
	"syscall"

	"github.com/sistematlan/damp/internal/host"
)

func notifyPlatformRefresh(statusText string) {}

// Run starts the in-process Control Plane and opens the dedicated chromeless desktop window on Linux.
func (a *App) Run() error {
	if err := a.StartControlPlane(); err != nil {
		return err
	}
	defer a.Shutdown()

	_ = host.OpenAppWindow(a.LocalURL, true)

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop
	return nil
}
