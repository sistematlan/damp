//go:build windows

package desktop

import (
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/sistematlan/damp/internal/host"
)

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	shell32  = syscall.NewLazyDLL("shell32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")

	procGetModuleHandleW   = kernel32.NewProc("GetModuleHandleW")
	procRegisterClassExW   = user32.NewProc("RegisterClassExW")
	procCreateWindowExW    = user32.NewProc("CreateWindowExW")
	procDefWindowProcW     = user32.NewProc("DefWindowProcW")
	procDestroyWindow      = user32.NewProc("DestroyWindow")
	procGetMessageW        = user32.NewProc("GetMessageW")
	procTranslateMessage   = user32.NewProc("TranslateMessage")
	procDispatchMessageW   = user32.NewProc("DispatchMessageW")
	procPostQuitMessage    = user32.NewProc("PostQuitMessage")
	procLoadIconW          = user32.NewProc("LoadIconW")
	procLoadCursorW        = user32.NewProc("LoadCursorW")
	procCreatePopupMenu    = user32.NewProc("CreatePopupMenu")
	procAppendMenuW        = user32.NewProc("AppendMenuW")
	procTrackPopupMenu     = user32.NewProc("TrackPopupMenu")
	procDestroyMenu        = user32.NewProc("DestroyMenu")
	procGetCursorPos       = user32.NewProc("GetCursorPos")
	procSetForegroundWin   = user32.NewProc("SetForegroundWindow")
	procShellNotifyIconW   = shell32.NewProc("Shell_NotifyIconW")
)

const (
	wmDestroy       = 0x0002
	wmCommand       = 0x0111
	wmUser          = 0x0400
	wmTrayCallback  = wmUser + 1
	wmLButtonUp     = 0x0202
	wmLButtonDblClk = 0x0203
	wmRButtonUp     = 0x0205
	wmContextMenu   = 0x007B

	nimAdd    = 0x00000000
	nimModify = 0x00000001
	nimDelete = 0x00000002

	nifMessage = 0x00000001
	nifIcon    = 0x00000002
	nifTip     = 0x00000004

	mfString    = 0x00000000
	mfGrayed    = 0x00000001
	mfSeparator = 0x00000800
	tpmBottom   = 0x0020
	tpmLeft     = 0x0000

	cmdOpenUI       = 1001
	cmdStartServers = 1002
	cmdEcoMode      = 1003
	cmdStopServers  = 1004
	cmdQuit         = 1005
)

type wndClassExW struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   syscall.Handle
	Icon       syscall.Handle
	Cursor     syscall.Handle
	Background syscall.Handle
	MenuName   *uint16
	ClassName  *uint16
	IconSm     syscall.Handle
}

type notifyIconDataW struct {
	Size            uint32
	Wnd             syscall.Handle
	ID              uint32
	Flags           uint32
	CallbackMessage uint32
	Icon            syscall.Handle
	Tip             [128]uint16
}

type point struct {
	X, Y int32
}

type winMsg struct {
	Hwnd    syscall.Handle
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      point
}

var (
	winMu        sync.Mutex
	winNID       notifyIconDataW
	winStatusStr = "DAMP — Control Panel"
)

func setTip(nid *notifyIconDataW, text string) {
	u16, err := syscall.UTF16FromString(text)
	if err != nil {
		return
	}
	for i := range nid.Tip {
		nid.Tip[i] = 0
	}
	for i := 0; i < len(u16) && i < len(nid.Tip)-1; i++ {
		nid.Tip[i] = u16[i]
	}
}

func notifyPlatformRefresh(statusText string) {
	winMu.Lock()
	winStatusStr = statusText
	if winNID.Wnd != 0 {
		setTip(&winNID, statusText)
		nidCopy := winNID
		_, _, _ = procShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&nidCopy)))
	}
	winMu.Unlock()
}

func showWin32TrayMenu(hwnd syscall.Handle) {
	hMenu, _, _ := procCreatePopupMenu.Call()
	if hMenu == 0 {
		return
	}
	defer procDestroyMenu.Call(hMenu)

	winMu.Lock()
	hdr := winStatusStr
	winMu.Unlock()

	appendItem := func(flags, id uintptr, label string) {
		var ptr uintptr
		if label != "" {
			u, _ := syscall.UTF16PtrFromString(label)
			ptr = uintptr(unsafe.Pointer(u))
		}
		_, _, _ = procAppendMenuW.Call(hMenu, flags, id, ptr)
	}

	appendItem(mfString|mfGrayed, 0, hdr)
	appendItem(mfSeparator, 0, "")
	appendItem(mfString, cmdOpenUI, "Open Control Panel")
	appendItem(mfString, cmdStartServers, "Start Native Servers")
	appendItem(mfString, cmdEcoMode, "Eco / Meet Mode (Free RAM)")
	appendItem(mfString, cmdStopServers, "Stop All Servers")
	appendItem(mfSeparator, 0, "")
	appendItem(mfString, cmdQuit, "Quit DAMP")

	var pt point
	_, _, _ = procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	_, _, _ = procSetForegroundWin.Call(uintptr(hwnd))
	_, _, _ = procTrackPopupMenu.Call(hMenu, tpmLeft|tpmBottom, uintptr(pt.X), uintptr(pt.Y), 0, uintptr(hwnd), 0)
}

func trayWndProc(hwnd syscall.Handle, msg uint32, wParam, lParam uintptr) uintptr {
	switch msg {
	case wmTrayCallback:
		switch uint32(lParam) {
		case wmLButtonUp, wmLButtonDblClk:
			activeMu.Lock()
			app := activeApp
			activeMu.Unlock()
			if app != nil {
				_ = host.OpenAppWindow(app.LocalURL, true)
			}
		case wmRButtonUp, wmContextMenu:
			showWin32TrayMenu(hwnd)
		}
		return 0

	case wmCommand:
		id := uint32(wParam & 0xffff)
		switch id {
		case cmdOpenUI:
			activeMu.Lock()
			app := activeApp
			activeMu.Unlock()
			if app != nil {
				_ = host.OpenAppWindow(app.LocalURL, true)
			}
		case cmdStartServers:
			dispatchGlobalAction(int(ActionStartServers))
		case cmdEcoMode:
			dispatchGlobalAction(int(ActionEcoPark))
		case cmdStopServers:
			dispatchGlobalAction(int(ActionStopServers))
		case cmdQuit:
			_, _, _ = procDestroyWindow.Call(uintptr(hwnd))
		}
		return 0

	case wmDestroy:
		_, _, _ = procPostQuitMessage.Call(0)
		return 0
	}
	ret, _, _ := procDefWindowProcW.Call(uintptr(hwnd), uintptr(msg), wParam, lParam)
	return ret
}

// Run starts the Host Control Plane, installs the native Win32 System Tray icon
// (using the embedded axolotl icon resource), and opens the native Edge WebView2 app window.
func (a *App) Run() error {
	runtime.LockOSThread()

	if err := a.StartControlPlane(); err != nil {
		return err
	}
	defer a.Shutdown()

	activeMu.Lock()
	activeApp = a
	activeMu.Unlock()

	hInst, _, _ := procGetModuleHandleW.Call(0)
	// Load embedded RT_GROUP_ICON ID 1 from rsrc_windows_amd64.syso
	hIcon, _, _ := procLoadIconW.Call(hInst, 1)
	if hIcon == 0 {
		hIcon, _, _ = procLoadIconW.Call(0, 32512) // IDI_APPLICATION fallback
	}
	hCursor, _, _ := procLoadCursorW.Call(0, 32512)

	clsName, _ := syscall.UTF16PtrFromString("DampDesktopTrayClass")
	wc := wndClassExW{
		Size:      uint32(unsafe.Sizeof(wndClassExW{})),
		WndProc:   syscall.NewCallback(trayWndProc),
		Instance:  syscall.Handle(hInst),
		Icon:      syscall.Handle(hIcon),
		Cursor:    syscall.Handle(hCursor),
		ClassName: clsName,
		IconSm:    syscall.Handle(hIcon),
	}
	_, _, _ = procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	winTitle, _ := syscall.UTF16PtrFromString("DAMP Control Panel")
	hwnd, _, _ := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(clsName)),
		uintptr(unsafe.Pointer(winTitle)),
		0,
		0, 0, 0, 0,
		0, 0, hInst, 0,
	)

	initial := a.CurrentStatusSummary()
	winMu.Lock()
	winStatusStr = initial
	winNID = notifyIconDataW{
		Size:            uint32(unsafe.Sizeof(notifyIconDataW{})),
		Wnd:             syscall.Handle(hwnd),
		ID:              1,
		Flags:           nifMessage | nifIcon | nifTip,
		CallbackMessage: wmTrayCallback,
		Icon:            syscall.Handle(hIcon),
	}
	setTip(&winNID, initial)
	nidCopy := winNID
	winMu.Unlock()

	_, _, _ = procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&nidCopy)))
	defer func() {
		winMu.Lock()
		del := winNID
		winNID.Wnd = 0
		winMu.Unlock()
		_, _, _ = procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&del)))
	}()

	// Open chromeless WebView2 / Edge app window on launch
	_ = host.OpenAppWindow(a.LocalURL, true)

	go func() {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-a.stopPoll:
				return
			case <-ticker.C:
				notifyPlatformRefresh(a.CurrentStatusSummary())
			}
		}
	}()

	var m winMsg
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
	return nil
}
