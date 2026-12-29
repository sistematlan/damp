//go:build darwin && cgo

package desktop

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework Cocoa -framework WebKit

#include <stdlib.h>
#include "cocoa_darwin.h"
*/
import "C"

import (
	"runtime"
	"time"
	"unsafe"
)

//export goDampTrayAction
func goDampTrayAction(action C.int) {
	dispatchGlobalAction(int(action))
}

func notifyPlatformRefresh(statusText string) {
	cs := C.CString(statusText)
	defer C.free(unsafe.Pointer(cs))
	C.dampUpdateCocoaTrayAndRefresh(cs, 1)
}

// Run launches the native macOS Cocoa window (`WKWebView`) + Menubar icon (`NSStatusItem`).
// Must be called from `main()` on the main goroutine.
func (a *App) Run() error {
	runtime.LockOSThread()

	if err := a.StartControlPlane(); err != nil {
		return err
	}
	defer a.Shutdown()

	activeMu.Lock()
	activeApp = a
	activeMu.Unlock()

	go func() {
		ticker := time.NewTicker(4 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-a.stopPoll:
				return
			case <-ticker.C:
				txt := a.CurrentStatusSummary()
				cs := C.CString(txt)
				C.dampUpdateCocoaTrayAndRefresh(cs, 0)
				C.free(unsafe.Pointer(cs))
			}
		}
	}()

	cURL := C.CString(a.LocalURL)
	defer C.free(unsafe.Pointer(cURL))

	cStatus := C.CString(a.CurrentStatusSummary())
	defer C.free(unsafe.Pointer(cStatus))

	var pngPtr unsafe.Pointer
	var pngLen C.int
	if len(trayIconPNG) > 0 {
		pngPtr = unsafe.Pointer(&trayIconPNG[0])
		pngLen = C.int(len(trayIconPNG))
	}

	C.dampRunCocoaDesktop(cURL, pngPtr, pngLen, cStatus)
	return nil
}
