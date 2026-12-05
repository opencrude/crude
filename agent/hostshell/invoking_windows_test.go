//go:build windows

package hostshell

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestWindowsLaunchEvidenceDoesNotGuessFromInstalledShells(t *testing.T) {
	t.Setenv("MSYSTEM", "MINGW64") // May have been inherited from an outer shell.
	for image, want := range map[string]string{
		`C:\Users\me\scoop\apps\pwsh\7.6.1\pwsh.exe`:                 "pwsh",
		`C:\Program Files\WindowsApps\Microsoft.PowerShell\pwsh.exe`: "pwsh",
		`C:\ProgramData\chocolatey\bin\pwsh.exe`:                     "pwsh",
		`C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`:  "powershell",
		`C:\Windows\System32\cmd.exe`:                                "cmd",
		`C:\Windows\System32\WindowsTerminal.exe`:                    "",
		`C:\Windows\explorer.exe`:                                    "",
		`C:\Other\bash.exe`:                                          "bash",
	} {
		if got := classifyWindowsShell(image); got != want {
			t.Errorf("%q identified as %q, want %q", image, got, want)
		}
	}
	cygwin, git := t.TempDir(), t.TempDir()
	for _, dir := range []string{filepath.Join(git, "cmd"), filepath.Join(git, "usr", "bin")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	fakeExecutable(t, cygwin, "cygwin1.dll")
	fakeExecutable(t, filepath.Join(git, "cmd"), "git.exe")
	fakeExecutable(t, filepath.Join(git, "usr", "bin"), "msys-2.0.dll")
	if got := classifyWindowsShell(filepath.Join(cygwin, "bash.exe")); got != "cygwin" {
		t.Fatal("Cygwin launcher identified as", got)
	}
	if got := classifyWindowsShell(filepath.Join(git, "usr", "bin", "bash.exe")); got != "git-bash" {
		t.Fatal("Git Bash launcher identified as", got)
	}
}

func TestInvokingWindowsShellProcess(t *testing.T) {
	if want := os.Getenv("CRUDE_TEST_INVOKING_SHELL"); want != "" {
		if host, got := Invocation(); host != "windows" || got != want {
			t.Fatalf("launch = %s/%s; want windows/%s", host, got, want)
		}
		return
	}
	image, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for id, args := range map[string][]string{
		"pwsh":     {"-NoProfile", "-NonInteractive", "-Command", `& $env:CRUDE_TEST_INVOKING_IMAGE '-test.run=^TestInvokingWindowsShellProcess$'; exit $LASTEXITCODE`},
		"git-bash": {"--noprofile", "--norc", "-c", `"$CRUDE_TEST_INVOKING_IMAGE" '-test.run=^TestInvokingWindowsShellProcess$'; exit $?`},
	} {
		t.Run(id, func(t *testing.T) {
			shell := ResolveAgent(id)
			if !shell.Usable() {
				t.Skipf("%s is not installed", id)
			}
			t.Setenv("CRUDE_TEST_INVOKING_SHELL", id)
			t.Setenv("CRUDE_TEST_INVOKING_IMAGE", filepath.ToSlash(image))
			cmd := exec.CommandContext(t.Context(), shell.Path, args...)
			if out, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(out), "PASS") {
				t.Fatalf("native shell evidence test: %v\n%s", err, out)
			}
		})
	}
}
