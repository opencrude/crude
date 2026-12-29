package fileicons

import (
	"os"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// consoleHost is the kind of program that draws this console.
type consoleHost int

const (
	hostUnknown  consoleHost = iota // another terminal, or no console at all
	hostTerminal                    // Windows Terminal, which started the first program
	hostHandover                    // Windows Terminal, as the default terminal of Windows
	hostConsole                     // the classic console window
)

var (
	kernel32                = windows.NewLazySystemDLL("kernel32.dll")
	procGetConsoleWindow    = kernel32.NewProc("GetConsoleWindow")
	procGetConsoleProcesses = kernel32.NewProc("GetConsoleProcessList")
	procGetCurrentFont      = kernel32.NewProc("GetCurrentConsoleFontEx")
	procGetWindow           = windows.NewLazySystemDLL("user32.dll").NewProc("GetWindow")
	findConsoleHost         = readConsoleHost // the tests replace it
)

// readConsoleHost looks at the window of the console and at the program that
// serves it. A pseudoconsole has a hidden window, and a terminal starts its
// server with --headless. Windows Terminal makes its own window the owner of
// the hidden one. When Windows opens a new console in the default terminal, the
// conhost.exe that Windows started, without --headless, stays in between.
func readConsoleHost() consoleHost {
	window, _, _ := procGetConsoleWindow.Call()
	switch windowClass(window) {
	case "ConsoleWindowClass":
		return hostConsole
	case "PseudoConsoleWindow":
		if line := consoleServer(); line != "" && !strings.Contains(line, "--headless") {
			return hostHandover
		}
		const owner = 4 // GW_OWNER
		if window, _, _ = procGetWindow.Call(window, owner); windowClass(window) == "CASCADIA_HOSTING_WINDOW_CLASS" {
			return hostTerminal
		}
	}
	return hostUnknown
}

// consoleServer is the command line of the conhost.exe or OpenConsole.exe that
// serves the console of this process.
func consoleServer() string {
	var id uintptr // the lowest two bits are flags
	if windows.NtQueryInformationProcess(windows.CurrentProcess(), windows.ProcessConsoleHostProcess, unsafe.Pointer(&id), uint32(unsafe.Sizeof(id)), nil) != nil {
		return ""
	}
	process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(id&^3))
	if err != nil {
		return ""
	}
	defer func() { _ = windows.CloseHandle(process) }()
	line := make([]windows.NTUnicodeString, windows.MAX_LONG_PATH/4) // the text comes after the first of them
	if windows.NtQueryInformationProcess(process, windows.ProcessCommandLineInformation, unsafe.Pointer(&line[0]), uint32(len(line))*uint32(unsafe.Sizeof(line[0])), nil) != nil {
		return ""
	}
	return line[0].String()
}

// defaultTerminal is the name of the Windows Terminal package that a person
// chose as the default terminal of Windows. Windows itself chooses the stable
// one. The class IDs are from the package manifests of Windows Terminal.
func defaultTerminal() string {
	key, err := registry.OpenKey(registry.CURRENT_USER, `Console\%%Startup`, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer func() { _ = key.Close() }()
	switch id, _, _ := key.GetStringValue("DelegationTerminal"); strings.ToUpper(id) {
	case "{86633F1F-6454-40EC-89CE-DA4EBA977EE2}":
		return "Microsoft.WindowsTerminalPreview"
	case "{1706609C-A4CE-4C0D-B7D2-C19BF66398A5}":
		return "Microsoft.WindowsTerminalCanary"
	}
	return "Microsoft.WindowsTerminal"
}

func windowClass(window uintptr) string {
	if window == 0 {
		return ""
	}
	var name [128]uint16
	n, _ := windows.GetClassName(windows.HWND(window), &name[0], int32(len(name)))
	return windows.UTF16ToString(name[:max(n, 0)])
}

func processPath(pid uint32) string {
	process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return ""
	}
	defer func() { _ = windows.CloseHandle(process) }()
	path := make([]uint16, windows.MAX_LONG_PATH)
	size := uint32(len(path))
	if windows.QueryFullProcessImageName(process, 0, &path[0], &size) != nil {
		return ""
	}
	return windows.UTF16ToString(path[:size])
}

// firstProgram is the path of the oldest program in this console, for which
// Windows opened it.
func firstProgram() string {
	var ids [64]uint32
	n, _, _ := procGetConsoleProcesses.Call(uintptr(unsafe.Pointer(&ids[0])), uintptr(len(ids)))
	if n == 0 || n > uintptr(len(ids)) {
		return ""
	}
	return processPath(ids[n-1])
}

// consoleFace is the font of the classic console window. It draws all
// characters above U+FFFF, as many icons are, only since Windows 11 24H2.
func consoleFace() string {
	const windows11v24H2 = 26100
	if windows.RtlGetVersion().BuildNumber < windows11v24H2 {
		return ""
	}
	output, err := os.OpenFile("CONOUT$", os.O_RDWR, 0)
	if err != nil {
		return ""
	}
	defer func() { _ = output.Close() }()
	var font struct { // CONSOLE_FONT_INFOEX
		size, index    uint32
		width, height  int16
		family, weight uint32
		face           [32]uint16
	}
	font.size = uint32(unsafe.Sizeof(font))
	if ok, _, _ := procGetCurrentFont.Call(output.Fd(), 0, uintptr(unsafe.Pointer(&font))); ok == 0 {
		return ""
	}
	return windows.UTF16ToString(font.face[:])
}
