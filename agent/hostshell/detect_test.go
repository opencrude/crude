package hostshell

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func fakeExecutable(t *testing.T, dir, name string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// Windows PowerShell 5.1 is installed on every Windows machine, so finding it
// first used to hide an installed PowerShell 7 forever.
func TestDetectPrefersModernShells(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	if runtime.GOOS == "windows" {
		for _, key := range []string{"ProgramFiles", "ProgramW6432", "ProgramFiles(x86)", "LOCALAPPDATA", "SystemRoot", "ComSpec"} {
			t.Setenv(key, "")
		}
		fakeExecutable(t, dir, "powershell.exe")
		fakeExecutable(t, dir, "cmd.exe")
		pwsh := fakeExecutable(t, dir, "pwsh.exe")
		shells := Detect()
		ids := make([]string, len(shells))
		for i, shell := range shells {
			ids[i] = shell.ID
		}
		if !slices.Equal(ids, []string{"pwsh", "powershell", "cmd"}) || !strings.EqualFold(shells[0].Path, pwsh) {
			t.Fatalf("detected %v (%+v); want PowerShell 7 first", ids, shells)
		}
		return
	}
	login := fakeExecutable(t, dir, "fish")
	fakeExecutable(t, dir, "bash")
	fakeExecutable(t, dir, "zsh")
	t.Setenv("SHELL", login)
	shells := Detect()
	if len(shells) < 3 || shells[0].ID != "fish" || shells[0].Path != login || !slices.Equal(shells[0].LoginArgs, []string{"-l"}) {
		t.Fatalf("detected %+v; want the login shell first", shells)
	}
}

// PATH bash.exe on Windows is the WSL launcher, which runs in a separate file
// system. "bash" must resolve to Git Bash, or fail clearly when it is absent.
func TestRequestedBashIsNeverTheWSLLauncher(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows shells")
	}
	dir, programs := t.TempDir(), t.TempDir()
	for _, key := range []string{"ProgramW6432", "ProgramFiles(x86)", "LOCALAPPDATA", "SystemRoot", "ComSpec"} {
		t.Setenv(key, "")
	}
	t.Setenv("PATH", dir)
	t.Setenv("ProgramFiles", programs)
	fakeExecutable(t, dir, "bash.exe") // the WSL launcher's name on PATH
	if shell, err := Requested("bash"); err == nil {
		t.Fatalf("bash resolved to %q without Git Bash", shell.Path)
	}
	// A new installation location is a new environment, so it is detected at
	// once rather than after the inventory expires.
	programs = t.TempDir()
	t.Setenv("ProgramFiles", programs)
	if err := os.MkdirAll(filepath.Join(programs, "Git", "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	gitBash := fakeExecutable(t, filepath.Join(programs, "Git", "bin"), "bash.exe")
	shell, err := Requested("bash")
	if err != nil || !strings.EqualFold(shell.Path, gitBash) || shell.ID != "git-bash" {
		t.Fatalf("bash = %+v, %v; want Git Bash %q", shell, err, gitBash)
	}
	if auto := ResolveAgent(""); auto.ID != "git-bash" {
		t.Fatalf("Auto agent shell = %+v; want Git Bash when no native shell is available", auto)
	}
}

// The Windows installer installs Git Bash inside the user's own profile when
// the machine has none. Crude must find it there without a PATH entry, or the
// shell the user just paid for would be invisible.
func TestInstallerGitBashIsDetected(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows shells")
	}
	dir, programs := t.TempDir(), t.TempDir()
	for _, key := range []string{"ProgramW6432", "ProgramFiles(x86)", "SystemRoot", "ComSpec"} {
		t.Setenv(key, "")
	}
	t.Setenv("PATH", dir)
	t.Setenv("ProgramFiles", programs)
	t.Setenv("LOCALAPPDATA", t.TempDir())
	fakeExecutable(t, dir, "bash.exe") // the WSL launcher's name on PATH
	if shell, err := Requested("bash"); err == nil {
		t.Fatalf("bash resolved to %q without Git Bash", shell.Path)
	}
	local := t.TempDir()
	t.Setenv("LOCALAPPDATA", local)
	fakeExecutable(t, dir, "pwsh.exe")
	bin := filepath.Join(local, "Crude", "git", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	gitBash := fakeExecutable(t, bin, "bash.exe")
	shell, err := Requested("bash")
	if err != nil || !strings.EqualFold(shell.Path, gitBash) || shell.ID != "git-bash" {
		t.Fatalf("bash = %+v, %v; want the installer's Git Bash %q", shell, err, gitBash)
	}
	if auto := ResolveAgent(""); auto.ID != "git-bash" {
		t.Fatalf("Auto agent shell = %+v; want the installer's Git Bash", auto)
	}
}

func TestGitBashDetectedFromGitExecutableLayouts(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows shells")
	}
	for _, layout := range []string{"cmd", "bin", "mingw32/bin", "mingw64/bin", "MiNgW64/BIN"} {
		t.Run(layout, func(t *testing.T) {
			root := t.TempDir()
			gitDir := filepath.Join(root, filepath.FromSlash(layout))
			bashDir := filepath.Join(root, "bin")
			for _, dir := range []string{gitDir, bashDir} {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			fakeExecutable(t, gitDir, "git.exe")
			gitBash := fakeExecutable(t, bashDir, "bash.exe")
			for _, key := range []string{"ProgramFiles", "ProgramW6432", "ProgramFiles(x86)", "LOCALAPPDATA", "SystemRoot", "ComSpec"} {
				t.Setenv(key, "")
			}
			t.Setenv("PATH", gitDir)
			shell, err := Requested("bash")
			if err != nil || shell.ID != "git-bash" || !strings.EqualFold(shell.Path, gitBash) {
				t.Fatalf("Git at %s: bash = %+v, %v; want Git Bash %q", layout, shell, err, gitBash)
			}
			if selected := ResolveAgent("git-bash"); !selected.Usable() || !strings.EqualFold(selected.Path, gitBash) {
				t.Fatalf("configured Git Bash = %+v, want %q", selected, gitBash)
			}
		})
	}
}

func TestInventoryUsesBoundEnvironmentAndReusesUnchangedSearch(t *testing.T) {
	old, updated := t.TempDir(), t.TempDir()
	name, second, key := "bash", "sh", "PATH"
	if runtime.GOOS == "windows" {
		name, second, key = "pwsh.exe", "cmd.exe", "Path"
	}
	t.Setenv("PATH", old)
	t.Setenv("SHELL", "")
	oldPath := fakeExecutable(t, old, name)
	newPath := fakeExecutable(t, updated, name)
	var owner Inventory
	first := SearchEnvironmentFrom([]string{"PATH=" + old})
	secondEnv := SearchEnvironmentFrom([]string{key + "=" + updated, "SOME_SETTING=opaque"})
	if got := owner.Detect(first); len(got) != 1 || got[0].Path != oldPath {
		t.Fatalf("first observation = %+v; want %s", got, oldPath)
	}
	if got := owner.Detect(secondEnv); len(got) != 1 || got[0].Path != newPath {
		t.Fatalf("changed PATH = %+v; want %s", got, newPath)
	}
	if got := Detect(); len(got) == 0 || got[0].Path != oldPath {
		t.Fatalf("local attachment changed the core process's choices: %+v", got)
	}
	fakeExecutable(t, updated, second)
	if got := owner.Detect(secondEnv); len(got) != 1 {
		t.Fatalf("unchanged environment repeated host discovery: %+v", got)
	}
	owner.at = owner.at.Add(-detectionTTL) // Observe expiry without a timer wait.
	if got := owner.Detect(secondEnv); len(got) != 2 || got[0].Path != newPath {
		t.Fatalf("expired observation did not find the new shell: %+v", got)
	}
}
