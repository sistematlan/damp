//go:build windows

package native

import (
	"os/exec"
	"strconv"
	"strings"
)

func configureDetachedProcess(cmd *exec.Cmd) {
	// Default process attributes on Windows
}

// IsProcessAlive checks whether a Windows PID exists via tasklist.
func IsProcessAlive(pid int) bool {
	if pid <= 1 {
		return false
	}
	out, err := exec.Command("tasklist.exe", "/FI", "PID eq "+strconv.Itoa(pid), "/NH").Output()
	if err != nil {
		return false
	}
	return strings.Contains(string(out), strconv.Itoa(pid))
}

// TerminateProcessGroup terminates pid and its child tree on Windows.
func TerminateProcessGroup(pid int) {
	if pid <= 1 {
		return
	}
	_ = exec.Command("taskkill.exe", "/PID", strconv.Itoa(pid), "/T").Run()
}

// ForceKillProcessGroup forces termination of pid and its child tree on Windows.
func ForceKillProcessGroup(pid int) {
	if pid <= 1 {
		return
	}
	_ = exec.Command("taskkill.exe", "/F", "/PID", strconv.Itoa(pid), "/T").Run()
}

// ProcessRSSBytes returns approximate resident memory in bytes for pid on Windows.
func ProcessRSSBytes(pid int) uint64 {
	return 0
}
