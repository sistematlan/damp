// Package host performs native desktop operations on the user's host OS:
// starting Docker/OrbStack when offline, opening project folders in Finder /
// Explorer, launching code editors (Cursor, VS Code, Zed, PhpStorm) or
// terminals, opening the Control Plane in chromeless `--app` window mode,
// and installing opt-in desktop launcher shortcuts.
package host

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// ErrShortcutNotFound is returned when removing a launcher shortcut that isn't installed.
var ErrShortcutNotFound = errors.New("damp shortcut not installed")

// DetectInstalledDockerProvider checks which container runtime is installed on the host
// even when the Docker daemon is currently stopped.
func DetectInstalledDockerProvider() string {
	switch runtime.GOOS {
	case "darwin":
		if dirExists("/Applications/OrbStack.app") {
			return "OrbStack"
		}
		if dirExists("/Applications/Docker.app") {
			return "Docker Desktop"
		}
		if _, err := exec.LookPath("colima"); err == nil {
			return "Colima"
		}
	case "windows":
		progFiles := os.Getenv("ProgramFiles")
		if progFiles == "" {
			progFiles = `C:\Program Files`
		}
		if fileExists(filepath.Join(progFiles, "Docker", "Docker", "Docker Desktop.exe")) {
			return "Docker Desktop"
		}
	case "linux":
		if _, err := exec.LookPath("docker"); err == nil {
			return "Docker Engine"
		}
	}
	return "Docker"
}

// StartDockerDaemon triggers the OS-native Docker runtime startup without blocking forever.
func StartDockerDaemon() (string, error) {
	provider := DetectInstalledDockerProvider()
	switch runtime.GOOS {
	case "darwin":
		if dirExists("/Applications/OrbStack.app") {
			if err := exec.Command("open", "-a", "OrbStack").Start(); err != nil {
				return provider, err
			}
			return "OrbStack", nil
		}
		if dirExists("/Applications/Docker.app") {
			if err := exec.Command("open", "-a", "Docker").Start(); err != nil {
				return provider, err
			}
			return "Docker Desktop", nil
		}
		if colima, err := exec.LookPath("colima"); err == nil {
			if err := exec.Command(colima, "start").Start(); err != nil {
				return "Colima", err
			}
			return "Colima", nil
		}
		return provider, fmt.Errorf("neither OrbStack nor Docker Desktop was found in /Applications")

	case "windows":
		progFiles := os.Getenv("ProgramFiles")
		if progFiles == "" {
			progFiles = `C:\Program Files`
		}
		exe := filepath.Join(progFiles, "Docker", "Docker", "Docker Desktop.exe")
		if fileExists(exe) {
			if err := exec.Command(exe).Start(); err != nil {
				return "Docker Desktop", err
			}
			return "Docker Desktop", nil
		}
		return provider, fmt.Errorf("Docker Desktop not found at %s", exe)

	case "linux":
		if systemctl, err := exec.LookPath("systemctl"); err == nil {
			// Try user/polkit non-blocking start; if root is required, return clear hint.
			if err := exec.Command(systemctl, "start", "--no-block", "docker").Run(); err != nil {
				return "Docker Engine", fmt.Errorf("run `sudo systemctl start docker` to start Docker Engine")
			}
			return "Docker Engine", nil
		}
		return provider, fmt.Errorf("start the Docker daemon manually (`sudo service docker start`)")
	}
	return provider, fmt.Errorf("unsupported OS %s", runtime.GOOS)
}

// OpenFolder reveals dir in Finder, Windows Explorer, or freedesktop file manager.
func OpenFolder(dir string) error {
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("open", dir).Start()
	case "windows":
		return exec.Command("explorer.exe", dir).Start()
	default:
		return exec.Command("xdg-open", dir).Start()
	}
}

// RevealFile opens the OS file manager and highlights filePath (or opens its folder).
func RevealFile(filePath string) error {
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("open", "-R", filePath).Start()
	case "windows":
		return exec.Command("explorer.exe", "/select,"+filePath).Start()
	default:
		return exec.Command("xdg-open", filepath.Dir(filePath)).Start()
	}
}

// OpenEditor opens dir in the user's preferred installed code editor
// (Cursor -> VS Code -> Zed -> PhpStorm -> Sublime -> fallback folder open).
func OpenEditor(dir string) (string, error) {
	if custom := strings.TrimSpace(os.Getenv("DAMP_EDITOR")); custom != "" {
		if bin, err := exec.LookPath(custom); err == nil {
			return custom, exec.Command(bin, dir).Start()
		}
	}

	cliCandidates := []struct {
		bin  string
		name string
	}{
		{"cursor", "Cursor"},
		{"code", "VS Code"},
		{"zed", "Zed"},
		{"phpstorm", "PhpStorm"},
		{"subl", "Sublime Text"},
	}
	for _, c := range cliCandidates {
		if bin, err := exec.LookPath(c.bin); err == nil {
			return c.name, exec.Command(bin, dir).Start()
		}
	}

	if runtime.GOOS == "darwin" {
		macApps := []struct {
			app  string
			name string
		}{
			{"/Applications/Cursor.app", "Cursor"},
			{"/Applications/Visual Studio Code.app", "VS Code"},
			{"/Applications/Zed.app", "Zed"},
			{"/Applications/PhpStorm.app", "PhpStorm"},
		}
		for _, a := range macApps {
			if dirExists(a.app) {
				return a.name, exec.Command("open", "-a", a.app, dir).Start()
			}
		}
	}

	if runtime.GOOS == "windows" {
		localApp := os.Getenv("LOCALAPPDATA")
		winApps := []struct {
			exe  string
			name string
		}{
			{filepath.Join(localApp, "Programs", "cursor", "Cursor.exe"), "Cursor"},
			{filepath.Join(localApp, "Programs", "Microsoft VS Code", "Code.exe"), "VS Code"},
		}
		for _, a := range winApps {
			if fileExists(a.exe) {
				return a.name, exec.Command(a.exe, dir).Start()
			}
		}
	}

	return "", fmt.Errorf("no supported editor detected (install Cursor / VS Code or set DAMP_EDITOR)")
}

// OpenTerminal launches a native terminal window rooted at dir.
func OpenTerminal(dir string) error {
	switch runtime.GOOS {
	case "darwin":
		if dirExists("/Applications/iTerm.app") {
			return exec.Command("open", "-a", "iTerm", dir).Start()
		}
		if dirExists("/Applications/Warp.app") {
			return exec.Command("open", "-a", "Warp", dir).Start()
		}
		return exec.Command("open", "-a", "Terminal", dir).Start()

	case "windows":
		if wt, err := exec.LookPath("wt.exe"); err == nil {
			return exec.Command(wt, "-d", dir).Start()
		}
		return exec.Command("cmd.exe", "/c", "start", "powershell.exe", "-NoExit", "-Command",
			fmt.Sprintf("Set-Location -LiteralPath '%s'", strings.ReplaceAll(dir, "'", "''"))).Start()

	default:
		for _, term := range []struct {
			bin  string
			args []string
		}{
			{" kitty", []string{"--directory", dir}},
			{"alacritty", []string{"--working-directory", dir}},
			{"wezterm", []string{"start", "--cwd", dir}},
			{"gnome-terminal", []string{"--working-directory=" + dir}},
			{"konsole", []string{"--workdir", dir}},
			{"xfce4-terminal", []string{"--working-directory=" + dir}},
			{"x-terminal-emulator", []string{}},
		} {
			name := strings.TrimSpace(term.bin)
			if bin, err := exec.LookPath(name); err == nil {
				cmd := exec.Command(bin, term.args...)
				cmd.Dir = dir
				return cmd.Start()
			}
		}
		return fmt.Errorf("no desktop terminal emulator found")
	}
}

// OpenAppWindow opens url in a dedicated chromeless `--app` window (desktop-like
// MAMP feel for `damp` Lite) if a Chromium-based browser is installed, falling
// back cleanly to the OS default browser.
func OpenAppWindow(url string, preferAppMode bool) error {
	if preferAppMode {
		if launched := tryOpenChromelessApp(url); launched {
			return nil
		}
	}
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("open", url).Start()
	case "windows":
		return exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", url).Start()
	default:
		return exec.Command("xdg-open", url).Start()
	}
}

func tryOpenChromelessApp(url string) bool {
	switch runtime.GOOS {
	case "darwin":
		candidates := []string{
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Brave Browser.app/Contents/MacOS/Brave Browser",
			"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
			"/Applications/Chromium.app/Contents/MacOS/Chromium",
		}
		for _, bin := range candidates {
			if fileExists(bin) {
				if exec.Command(bin, "--app="+url).Start() == nil {
					return true
				}
			}
		}
	case "windows":
		pf := os.Getenv("ProgramFiles")
		pf86 := os.Getenv("ProgramFiles(x86)")
		local := os.Getenv("LOCALAPPDATA")
		candidates := []string{
			filepath.Join(pf, "Microsoft", "Edge", "Application", "msedge.exe"),
			filepath.Join(pf86, "Microsoft", "Edge", "Application", "msedge.exe"),
			filepath.Join(pf, "Google", "Chrome", "Application", "chrome.exe"),
			filepath.Join(local, "Google", "Chrome", "Application", "chrome.exe"),
			filepath.Join(pf, "BraveSoftware", "Brave-Browser", "Application", "brave.exe"),
		}
		for _, bin := range candidates {
			if fileExists(bin) {
				if exec.Command(bin, "--app="+url).Start() == nil {
					return true
				}
			}
		}
	case "linux":
		for _, name := range []string{"google-chrome", "brave-browser", "chromium", "chromium-browser", "microsoft-edge"} {
			if bin, err := exec.LookPath(name); err == nil {
				if exec.Command(bin, "--app="+url).Start() == nil {
					return true
				}
			}
		}
	}
	return false
}

// InstallShortcut creates an opt-in desktop launcher (`~/Applications/DAMP.app`
// on macOS, Start Menu `DAMP.lnk` on Windows, `damp.desktop` on Linux) that
// launches `damp gui` directly.
func InstallShortcut(home, exePath, svgIcon string, includeDesktop bool) (string, error) {
	if strings.TrimSpace(home) == "" {
		var err error
		home, err = os.UserHomeDir()
		if err != nil {
			return "", err
		}
	}
	if strings.TrimSpace(exePath) == "" {
		var err error
		exePath, err = os.Executable()
		if err != nil {
			return "", err
		}
		if resolved, err := filepath.EvalSymlinks(exePath); err == nil {
			exePath = resolved
		}
	}

	switch runtime.GOOS {
	case "darwin":
		appPath := filepath.Join(home, "Applications", "DAMP.app")
		macOSDir := filepath.Join(appPath, "Contents", "MacOS")
		if err := os.MkdirAll(macOSDir, 0o755); err != nil {
			return "", err
		}
		plist := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CFBundleName</key>
	<string>DAMP</string>
	<key>CFBundleDisplayName</key>
	<string>DAMP</string>
	<key>CFBundleIdentifier</key>
	<string>com.sistematlan.damp.launcher</string>
	<key>CFBundleVersion</key>
	<string>1.0.0</string>
	<key>CFBundleShortVersionString</key>
	<string>1.0.0</string>
	<key>CFBundlePackageType</key>
	<string>APPL</string>
	<key>CFBundleExecutable</key>
	<string>DAMP</string>
	<key>LSUIElement</key>
	<false/>
</dict>
</plist>
`
		if err := os.WriteFile(filepath.Join(appPath, "Contents", "Info.plist"), []byte(plist), 0o644); err != nil {
			return "", err
		}
		quoted := "'" + strings.ReplaceAll(exePath, "'", `'\''`) + "'"
		script := fmt.Sprintf(`#!/bin/sh
export PATH="/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin:$PATH"
for candidate in %s "/opt/homebrew/bin/damp" "/usr/local/bin/damp"; do
	if [ -n "$candidate" ] && [ -x "$candidate" ]; then
		exec "$candidate" gui
	fi
done
exit 1
`, quoted)
		launcher := filepath.Join(macOSDir, "DAMP")
		if err := os.WriteFile(launcher, []byte(script), 0o755); err != nil {
			return "", err
		}
		if includeDesktop && dirExists(filepath.Join(home, "Desktop")) {
			desk := filepath.Join(home, "Desktop", "DAMP.app")
			_ = os.Remove(desk)
			_ = os.Symlink(appPath, desk)
		}
		return appPath, nil

	case "windows":
		appData := os.Getenv("APPDATA")
		if appData == "" {
			appData = filepath.Join(home, "AppData", "Roaming")
		}
		lnkPath := filepath.Join(appData, "Microsoft", "Windows", "Start Menu", "Programs", "DAMP.lnk")
		if err := os.MkdirAll(filepath.Dir(lnkPath), 0o755); err != nil {
			return "", err
		}
		ps := `$wsh = New-Object -ComObject WScript.Shell; ` +
			`$s = $wsh.CreateShortcut($env:DAMP_LNK); ` +
			`$s.TargetPath = $env:DAMP_EXE; ` +
			`$s.Arguments = "gui"; ` +
			`$s.WorkingDirectory = $env:DAMP_HOME_DIR; ` +
			`$s.Description = "DAMP Control Panel"; ` +
			`$s.Save()`
		cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", ps)
		cmd.Env = append(os.Environ(), "DAMP_LNK="+lnkPath, "DAMP_EXE="+exePath, "DAMP_HOME_DIR="+home)
		if out, err := cmd.CombinedOutput(); err != nil {
			return "", fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
		}
		return lnkPath, nil

	default:
		iconDir := filepath.Join(home, ".local", "share", "icons", "hicolor", "scalable", "apps")
		appsDir := filepath.Join(home, ".local", "share", "applications")
		_ = os.MkdirAll(iconDir, 0o755)
		if err := os.MkdirAll(appsDir, 0o755); err != nil {
			return "", err
		}
		iconPath := filepath.Join(iconDir, "damp.svg")
		if svgIcon != "" {
			_ = os.WriteFile(iconPath, []byte(svgIcon), 0o644)
		}
		entry := fmt.Sprintf(`[Desktop Entry]
Version=1.0
Type=Application
Name=DAMP
Comment=Dockerized Auto-SSL Modern Platform (Local Web Stack)
Exec="%s" gui
Icon=%s
Terminal=false
Categories=Development;WebDevelopment;
`, strings.ReplaceAll(exePath, `"`, `\"`), iconPath)
		deskFile := filepath.Join(appsDir, "damp.desktop")
		if err := os.WriteFile(deskFile, []byte(entry), 0o755); err != nil {
			return "", err
		}
		return deskFile, nil
	}
}

// RemoveShortcut deletes a previously installed DAMP launcher shortcut.
func RemoveShortcut(home string) ([]string, error) {
	if strings.TrimSpace(home) == "" {
		var err error
		home, err = os.UserHomeDir()
		if err != nil {
			return nil, err
		}
	}
	candidates := []string{
		filepath.Join(home, "Applications", "DAMP.app"),
		filepath.Join(home, "Desktop", "DAMP.app"),
		filepath.Join(home, ".local", "share", "applications", "damp.desktop"),
		filepath.Join(home, ".local", "share", "icons", "hicolor", "scalable", "apps", "damp.svg"),
		filepath.Join(home, "AppData", "Roaming", "Microsoft", "Windows", "Start Menu", "Programs", "DAMP.lnk"),
	}
	var removed []string
	for _, p := range candidates {
		if _, err := os.Lstat(p); err == nil {
			if err := os.RemoveAll(p); err != nil {
				return nil, err
			}
			removed = append(removed, p)
		}
	}
	if len(removed) == 0 {
		return nil, ErrShortcutNotFound
	}
	return removed, nil
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

func dirExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}
