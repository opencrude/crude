//go:build !windows && !darwin

package desktop

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func testDesktop(t *testing.T) (installation, string) {
	t.Helper()
	home := t.TempDir()
	data := filepath.Join(home, "custom $data %F")
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", data)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("PATH", filepath.Join(home, "tools"))
	dir, err := desktopDir()
	if err != nil {
		t.Fatal(err)
	}
	program := filepath.Join(home, "Crude's $tools %F", "crude")
	writeProgram(t, program, `printf '%s\0' "$@" > "$HOME/args"`)
	return installation{dir, program, "v1.0.0"}, data
}

func writeProgram(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0755); err != nil {
		t.Fatal(err)
	}
}

func contents(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestDesktopFirstLaunchUpdateAndOptOut(t *testing.T) {
	i, data := testDesktop(t)
	ctx := t.Context()
	app := filepath.Join(data, "applications", entryName)
	apply := func(mode Mode) {
		t.Helper()
		if err := i.apply(ctx, mode); err != nil {
			t.Fatal(err)
		}
	}
	i.version = "dev"
	apply(Launch)
	if _, err := os.Stat(i.dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("an unregistered development build changed the desktop")
	}
	i.version = "v1.0.0"
	apply(Launch)
	before := contents(t, app)
	if !bytes.Contains(before, []byte(`custom \\$data %%F/crude/open-selection" %F`)) || bytes.Contains(before, []byte("inode/directory")) {
		t.Fatalf("unsafe Exec or folder association:\n%s", before)
	}
	for _, path := range []string{"kio/servicemenus/" + entryName, "kservices5/ServiceMenus/" + entryName, "Thunar/sendto/" + entryName, "file-manager/actions/" + entryName, "nemo/scripts/Open with Crude", "nautilus/scripts/Open with Crude"} {
		action := contents(t, filepath.Join(data, path))
		if !bytes.Contains(action, []byte("--desktop-open")) && !bytes.Contains(action, []byte(`open-selection" %F`)) {
			t.Fatalf("missing action %s", path)
		}
	}
	for _, name := range slices.Concat(bundledLicenses, []string{"CrudeRTL-Regular.ttf", "CrudeRTL-Bold.ttf"}) {
		if !bytes.Equal(contents(t, filepath.Join(data, "fonts", "CrudeRTL", name)), bundled("fonts/"+name)) {
			t.Fatalf("wrong installed %s", name)
		}
	}
	stamp := time.Unix(1600000000, 0)
	if err := os.Chtimes(app, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	apply(Sync)
	if info, err := os.Stat(app); err != nil || !info.ModTime().Equal(stamp) {
		t.Fatal("a repeat rewrote an identical application entry")
	}
	old := i
	i.program, i.version = filepath.Join(t.TempDir(), "crude"), "v2.0.0"
	writeProgram(t, i.program, "exit 0")
	apply(Launch)
	if err := old.apply(ctx, Launch); err != nil || !bytes.Contains(contents(t, filepath.Join(i.dir, "open-selection")), []byte(i.program)) {
		t.Fatalf("the old installation stole the new action: %v", err)
	}
	apply(Remove)
	apply(Sync)
	apply(Launch)
	if _, err := os.Stat(app); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("update undid the user's opt-out")
	}
	apply(Install)
	if err := os.WriteFile(app, []byte("my own launcher"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []Mode{Sync, Remove} {
		if err := i.apply(ctx, mode); err == nil || string(contents(t, app)) != "my own launcher" {
			t.Fatal("overwrote a changed launcher")
		}
	}
}

func TestDesktopFileManagerPassesLiteralSelections(t *testing.T) {
	i, data := testDesktop(t)
	if err := i.apply(t.Context(), Install); err != nil {
		t.Fatal(err)
	}
	home := os.Getenv("HOME")
	names := []string{"--core-stop", "a ' \" $HOME ; $(touch oops) %f", "line\nbreak", "資料 سلام"}
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(home, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command(filepath.Join(data, "nautilus/scripts/Open with Crude"), names...)
	cmd.Dir = home
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("script: %v: %s", err, out)
	}
	if got := string(contents(t, filepath.Join(home, "args"))); got != "--desktop-open\x00"+strings.Join(names, "\x00")+"\x00" {
		t.Fatalf("selected paths changed: %q", got)
	}
	if _, err := os.Stat("/usr/bin/gio"); err == nil {
		file := filepath.Join(home, names[1])
		cmd = exec.Command("/usr/bin/gio", "launch", filepath.Join(data, "applications", entryName), file)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("GIO: %v: %s", err, out)
		}
		awaitArgs(t, filepath.Join(home, "args"), "--desktop-open\x00"+file+"\x00")
	}
	// Now follow the desktop-open route to a real process boundary.
	terminal := filepath.Join(os.Getenv("PATH"), "x-terminal-emulator")
	writeProgram(t, terminal, `printf '%s\0' "$@" > "$HOME/terminal"`)
	target := filepath.Join(home, names[2])
	if err := Open(t.Context(), i.program, []string{target}); err != nil {
		t.Fatal(err)
	}
	awaitArgs(t, filepath.Join(home, "terminal"), "-e\x00"+i.program+"\x00--\x00"+target+"\x00")
	launcher := filepath.Join(filepath.Dir(i.program), "crude-window")
	writeProgram(t, launcher, `printf '%s\0' "$@" > "$HOME/window"`)
	if term, _, _ := terminalCommand(i.program); term != terminal {
		t.Fatal("trusted a stray executable beside the portable binary")
	}
	entry := filepath.Join(data, "applications", "io.github.opencrude.Crude.desktop")
	if err := os.WriteFile(entry, []byte("original menu"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := i.apply(t.Context(), SyncWindow); err != nil {
		t.Fatal(err)
	}
	if err := i.apply(t.Context(), checkWindow); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(entry, []byte("custom menu"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := i.apply(t.Context(), checkWindow); err == nil {
		t.Fatal("allowed an update to overwrite a modified menu")
	}
	if err := os.Remove(entry); err != nil {
		t.Fatal(err)
	}
	if err := Open(t.Context(), i.program, []string{home}); err != nil {
		t.Fatal(err)
	}
	awaitArgs(t, filepath.Join(home, "window"), "--\x00"+home+"\x00")
	writeProgram(t, launcher, "exit 1")
	if term, _, _ := terminalCommand(i.program); term != terminal {
		t.Fatal("used a replaced window launcher")
	}
	if err := i.apply(t.Context(), checkWindow); err == nil {
		t.Fatal("allowed an update to overwrite a modified launcher")
	}
}

func TestDesktopRepairRefusesLinksAndConflictingHelpers(t *testing.T) {
	i, data := testDesktop(t)
	if err := os.MkdirAll(i.dir, 0700); err != nil {
		t.Fatal(err)
	}
	helper := filepath.Join(i.dir, "open-selection")
	if err := os.Symlink(i.program, helper); err != nil {
		t.Fatal(err)
	}
	if err := i.apply(t.Context(), Sync); err == nil {
		t.Fatal("accepted a link in place of the desktop helper")
	}
	if _, err := os.Stat(filepath.Join(data, "applications", entryName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("registered a launcher pointing to an unverified script")
	}
	if err := os.Remove(helper); err != nil {
		t.Fatal(err)
	}
	if err := i.apply(t.Context(), Launch); err != nil {
		t.Fatal(err)
	}
	face := filepath.Join(data, "fonts", "CrudeRTL", "CrudeRTL-Bold.ttf")
	if err := os.Remove(face); err != nil {
		t.Fatal(err)
	}
	if err := i.apply(t.Context(), Launch); err != nil || !bytes.Equal(contents(t, face), bundled("fonts/CrudeRTL-Bold.ttf")) {
		t.Fatalf("missing face not repaired on launch: %v", err)
	}
}

// A build that soon goes away keeps the installed fonts current and touches
// nothing else. An older copy never takes the newer symbols away.
func TestTemporaryBuildUpdatesOnlyTheFonts(t *testing.T) {
	i, data := testDesktop(t)
	face := filepath.Join(data, "fonts", "CrudeRTL", "CrudeRTL-Regular.ttf")
	temporary := filepath.Join(t.TempDir(), "go-build1", "crude")
	writeProgram(t, temporary, "exit 0")
	if err := Apply(t.Context(), temporary, Launch); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(i.dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a temporary build installed something by itself")
	}
	if err := i.apply(t.Context(), Install); err != nil {
		t.Fatal(err)
	}
	record, helper := filepath.Join(i.dir, "desktop.json"), filepath.Join(i.dir, "open-selection")
	actions := contents(t, helper)
	old := withRevision(t, bundled("fonts/CrudeRTL-Regular.ttf"), "5")
	if err := os.WriteFile(face, old, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(record, bytes.ReplaceAll(contents(t, record), []byte(digest(bundled("fonts/CrudeRTL-Regular.ttf"))), []byte(digest(old))), 0600); err != nil {
		t.Fatal(err)
	}
	// A build of an agent has a release version and lies in a temporary folder.
	for _, program := range []string{temporary, filepath.Join(t.TempDir(), "crude")} {
		writeProgram(t, program, "exit 0")
		if err := Apply(t.Context(), program, Launch); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(contents(t, face), bundled("fonts/CrudeRTL-Regular.ttf")) {
			t.Fatal("the old face stayed")
		}
		if !bytes.Equal(contents(t, helper), actions) || bytes.Contains(contents(t, record), []byte(program)) {
			t.Fatal("a temporary build took over the desktop actions")
		}
	}
	newer := withRevision(t, bundled("fonts/CrudeRTL-Regular.ttf"), "99")
	if err := os.WriteFile(face, newer, 0600); err != nil {
		t.Fatal(err)
	}
	if err := i.apply(t.Context(), Sync); err != nil || !bytes.Equal(contents(t, face), newer) {
		t.Fatalf("an older copy replaced a newer face: %v", err)
	}
}

// withRevision is face with other digits at the start of its version, which the
// font has once for each platform.
func withRevision(t *testing.T, face []byte, digits string) []byte {
	t.Helper()
	wide := func(text string) []byte {
		var out []byte
		for _, c := range []byte(text) {
			out = append(out, 0, c)
		}
		return out
	}
	const now = "Version 9.00"
	next := "Version " + digits + now[len("Version ")+len(digits):]
	out := bytes.ReplaceAll(bytes.ReplaceAll(face, []byte(now), []byte(next)), wide(now), wide(next))
	if faceRevision(out) == faceRevision(face) {
		t.Fatalf("the revision is still %v", faceRevision(out))
	}
	return out
}

func TestDesktopAccountsHaveIndependentActionsAndFonts(t *testing.T) {
	owner, first := testDesktop(t)
	if err := owner.apply(t.Context(), Install); err != nil {
		t.Fatal(err)
	}
	second, data := testDesktop(t)
	second.program = owner.program // one system package, two OS home folders
	if err := second.apply(t.Context(), Launch); err != nil {
		t.Fatal(err)
	}
	if err := second.apply(t.Context(), Remove); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(data, "applications", entryName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("second user's opt-out did not take effect")
	}
	contents(t, filepath.Join(first, "applications", entryName))
	for _, root := range []string{first, data} {
		contents(t, filepath.Join(root, "fonts", "CrudeRTL", "CrudeRTL-Regular.ttf"))
	}
}

func TestDesktopDoesNotRegisterVanishedProgram(t *testing.T) {
	i, data := testDesktop(t)
	if err := os.Remove(i.program); err != nil {
		t.Fatal(err)
	}
	if err := Apply(t.Context(), i.program, Install); err == nil {
		t.Fatal("installed a menu for a missing program")
	}
	if _, err := os.Stat(filepath.Join(data, "applications", entryName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("dangling desktop entry")
	}
}

func awaitArgs(t *testing.T, path, want string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		data, err := os.ReadFile(path)
		if err == nil && string(data) == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("received %q (%v), want %q", data, err, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
