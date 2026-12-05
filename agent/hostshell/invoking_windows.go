//go:build windows

package hostshell

import (
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

func invocationPlatform() string { return "windows" }

func invokingShell() string {
	pid := os.Getppid()
	if pid <= 0 {
		return ""
	}
	parent, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return ""
	}
	defer func() { _ = windows.CloseHandle(parent) }()
	var parentStart, start, exit, kernel, user windows.Filetime
	if windows.GetProcessTimes(parent, &parentStart, &exit, &kernel, &user) != nil ||
		windows.GetProcessTimes(windows.CurrentProcess(), &start, &exit, &kernel, &user) != nil ||
		parentStart.Nanoseconds() > start.Nanoseconds() {
		return ""
	}
	var image [32768]uint16
	size := uint32(len(image))
	if err := windows.QueryFullProcessImageName(parent, 0, &image[0], &size); err != nil {
		return ""
	}
	return classifyWindowsShell(windows.UTF16ToString(image[:size]))
}

func classifyWindowsShell(image string) string {
	switch name := strings.ToLower(filepath.Base(image)); name {
	case "pwsh.exe", "powershell.exe", "cmd.exe":
		return strings.TrimSuffix(name, ".exe")
	case "bash.exe":
		dir := filepath.Dir(image)
		if isFile(filepath.Join(dir, "cygwin1.dll")) {
			return "cygwin"
		}
		// Git for Windows' top-level wrapper and real MSYS Bash live in
		// bin/ and usr/bin/. Require the matching Git installation too,
		// not just an MSYS runtime or an inherited MSYSTEM value.
		gitRoot := filepath.Dir(dir)
		if strings.EqualFold(filepath.Base(gitRoot), "usr") {
			gitRoot = filepath.Dir(gitRoot)
		}
		if strings.EqualFold(filepath.Base(dir), "bin") &&
			isFile(filepath.Join(gitRoot, "cmd", "git.exe")) &&
			isFile(filepath.Join(gitRoot, "usr", "bin", "msys-2.0.dll")) {
			return "git-bash"
		}
		return "bash"
	default:
		return unixShellID(strings.TrimSuffix(name, ".exe"))
	}
}
