// Package desktop installs the user's file-manager actions and bundled fonts.
// The executable, not an installer or a detached core, owns their contents.
package desktop

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/gofrs/flock"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/mod/semver"

	"crude/assets"
	"crude/internal/buildinfo"
)

// Mode distinguishes a deliberate choice from an update or a normal launch.
type Mode string

const (
	// Install enables the actions, even after an explicit removal.
	Install Mode = "install"
	// Remove removes only Crude's own actions. Fonts remain available.
	Remove Mode = "remove"
	// Sync is the installer path. An update preserves an explicit opt-out.
	Sync Mode = "sync"
	// SyncWindow records the launcher the Linux installer just published.
	SyncWindow  Mode = "sync-window"
	checkWindow Mode = "check-window"
	// Launch repairs releases and explicitly enrolled source builds.
	Launch Mode = "launch"
	// fontsOnly is the launch of a build that soon goes away: it updates the
	// fonts that Crude installed before and registers nothing.
	fontsOnly Mode = "fonts"
)

type installation struct {
	dir     string
	program string
	version string
}

// A manifest belongs to the desktop user, independently of CLI profiles,
// projects and the selected core. Never take a path to delete from this file.
type manifest struct {
	Program  string            `json:"program"`
	Version  string            `json:"version"`
	Disabled bool              `json:"disabled,omitempty"`
	Files    map[string]string `json:"files,omitempty"`
}

// Apply reconciles a published executable with this desktop. No PATH change,
// package update enrollment, network call or core startup is involved.
func Apply(ctx context.Context, program string, mode Mode) error {
	if !filepath.IsAbs(program) || strings.ContainsAny(program, "\r\n\x00") {
		return errors.New("use an installed Crude executable")
	}
	// A temporary go run image disappears on exit. Detached core images
	// also have a different lifetime from the user's desktop launcher.
	if strings.HasPrefix(filepath.Base(program), "crude-core-") || strings.Contains(filepath.ToSlash(program), "/go-build") {
		if mode != Launch {
			return errors.New("build a standalone copy of Crude before installing desktop actions")
		}
		mode = fontsOnly
	} else if mode == Launch && inTemporaryFolder(program) {
		mode = fontsOnly
	}
	if mode == fontsOnly && runtime.GOOS == "windows" {
		return nil
	}
	if mode != Remove {
		info, err := os.Stat(program)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || runtime.GOOS != "windows" && info.Mode()&0111 == 0 {
			return errors.New("use an installed Crude executable")
		}
	}
	dir, err := desktopDir()
	if err != nil {
		return err
	}
	return (installation{dir, program, buildinfo.Version}).apply(ctx, mode)
}

// inTemporaryFolder reports a build that an agent or a test made for a while.
// Its file is gone when the person opens something with Crude later.
func inTemporaryFolder(program string) bool {
	folders := []string{os.TempDir()}
	if home, err := buildinfo.Home(); err == nil {
		folders = append(folders, filepath.Join(home, buildinfo.DataDir(), "workspaces"))
	}
	for _, folder := range folders {
		if rel, err := filepath.Rel(folder, program); err == nil && filepath.IsLocal(rel) {
			return true
		}
	}
	return false
}

func (i installation) apply(ctx context.Context, mode Mode) error {
	windowMode := runtime.GOOS == "linux" && (mode == SyncWindow || mode == checkWindow)
	if !windowMode && mode != Install && mode != Remove && mode != Sync && mode != Launch && mode != fontsOnly {
		return errors.New("use crude --desktop install or crude --desktop remove")
	}
	path := filepath.Join(i.dir, "desktop.json")
	if mode == fontsOnly || mode == Launch && i.version == "dev" {
		if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
			return nil
		}
	}
	if err := os.MkdirAll(i.dir, 0700); err != nil {
		return err
	}
	lock := flock.New(path + ".lock")
	var locked bool
	var err error
	if mode == Launch || mode == fontsOnly {
		// Another launching window or installer is already doing the work.
		locked, err = lock.TryLock()
		if !locked && err == nil {
			return nil
		}
	} else {
		locked, err = lock.TryLockContext(ctx, 50*time.Millisecond)
	}
	if err != nil {
		return err
	}
	if !locked {
		return errors.New("another Crude desktop installation is in progress")
	}
	defer func() { _ = lock.Unlock() }()
	var state manifest
	before, err := readRegular(path)
	if err == nil {
		if json.Unmarshal(before, &state) != nil || !filepath.IsAbs(state.Program) {
			return fmt.Errorf("check the Crude desktop record at %s", path)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if mode == Launch && state.Program != i.program {
		// A temporary build or a second copy must not steal an installed
		// copy's actions. A relocated or versioned package can replace it.
		if i.version == "dev" {
			return nil
		}
		if state.Program != "" && semver.Compare(i.version, state.Version) <= 0 {
			if _, err := os.Stat(state.Program); !errors.Is(err, os.ErrNotExist) {
				return nil
			}
		}
	}
	switch mode {
	case Install:
		state.Disabled = false
	case Remove:
		state.Disabled = true
	}
	if state.Files == nil {
		state.Files = make(map[string]string)
	}
	save := func() error {
		after, err := json.MarshalIndent(state, "", "  ")
		if err == nil && !bytes.Equal(before, after) {
			err = publish(path, after, 0600)
		}
		return err
	}
	if mode == fontsOnly {
		return errors.Join(i.fonts(ctx, &state), save())
	}
	old := state.Program
	if old != i.program {
		delete(state.Files, "window")
	}
	if windowMode {
		if err := i.windowFiles(&state, mode); err != nil || mode == checkWindow {
			return err
		}
	}
	state.Program, state.Version = i.program, i.version
	var fontErr error
	if mode != Remove {
		fontErr = i.fonts(ctx, &state)
	}
	actionErr := i.actions(ctx, &state, old)
	return errors.Join(fontErr, actionErr, save())
}

// windowFiles compares the optional Linux launchers before the installer
// replaces them. Only successful publication enrolls their new contents.
func (i installation) windowFiles(state *manifest, mode Mode) error {
	const entry = "io.github.opencrude.Crude.desktop"
	for key, path := range map[string]string{
		"window":      filepath.Join(filepath.Dir(i.program), "crude-window"),
		"window-menu": filepath.Join(filepath.Dir(i.dir), "applications", entry),
	} {
		data, err := readRegular(path)
		if errors.Is(err, os.ErrNotExist) && mode == checkWindow {
			continue
		}
		if err != nil {
			return err
		}
		sum := digest(data)
		if mode == SyncWindow {
			state.Files[key] = sum
			continue
		}
		if prior := state.Files[key]; prior == sum || prior == "" && earlierWindowFile(key, string(data)) {
			continue
		}
		return fmt.Errorf("preserved a different launcher at %s", path)
	}
	return nil
}

func earlierWindowFile(key, data string) bool {
	if key == "window-menu" {
		return strings.HasPrefix(data, "[Desktop Entry]\nType=Application\nName=Crude\nComment=Editor, terminals and AI agents in one window\nExec=\"") &&
			strings.HasSuffix(data, "\nTerminal=false\nCategories=Development;IDE;\nStartupWMClass=io.github.opencrude.Crude\n")
	}
	if strings.HasPrefix(data, "#!/bin/sh\n# Open Crude in its own window.\nexec \"") {
		return strings.Count(data, "\n") == 3 && strings.HasSuffix(data, "/wezterm.lua\" start --always-new-process --class crude\n")
	}
	// Before desktop.json, the four-line Ghostty header contained the
	// user's absolute paths. The executable body was identical on all hosts.
	lines := strings.SplitN(data, "\n", 5)
	return len(lines) == 5 && lines[0] == "#!/usr/bin/env bash" && lines[1] == "# Open Crude in its own window. Written by the Crude installer." &&
		strings.HasPrefix(lines[2], "export GHOSTTY_RESOURCES_DIR=") && strings.HasPrefix(lines[3], "ghostty=") &&
		digest([]byte(lines[4])) == "7a9c591215952ebd60ea359a2935bf913f37e701ed7b471f3162fc0c7f143d62"
}

func readRegular(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > 4<<20 {
		return nil, fmt.Errorf("cannot replace %s", path)
	}
	return os.ReadFile(path)
}

// olderFace reports whether face is an earlier revision of the font than
// installed. An older copy of Crude that starts later must not take away the
// symbols that a newer one draws.
func olderFace(face, installed []byte) bool {
	was, now := faceRevision(installed), faceRevision(face)
	return now > 0 && was > now
}

// faceRevision is the number in a name such as "Version 9.00", or 0.
func faceRevision(data []byte) float64 {
	font, err := sfnt.Parse(data)
	if err != nil {
		return 0
	}
	name, err := font.Name(nil, sfnt.NameIDVersion)
	if err != nil {
		return 0
	}
	number, _, _ := strings.Cut(strings.TrimPrefix(name, "Version "), ";")
	revision, err := strconv.ParseFloat(strings.TrimSpace(number), 64)
	if err != nil {
		return 0
	}
	return revision
}

func digest(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

// file repairs missing resources and updates only a known preimage. Keys
// are stable across relocations; paths come from the platform, not the record.
func (s *manifest) file(key, path string, data []byte, mode os.FileMode, remove bool) (bool, error) {
	before, err := readRegular(path)
	missing := errors.Is(err, os.ErrNotExist)
	if err != nil && !missing {
		return false, err
	}
	if !missing && !bytes.Equal(before, data) && digest(before) != s.Files[key] {
		return false, fmt.Errorf("preserved a different file at %s", path)
	}
	if remove {
		if s.Files[key] == "" {
			return false, nil
		}
		if !missing {
			if err := os.Remove(path); err != nil {
				return false, err
			}
		}
		delete(s.Files, key)
		return !missing, nil
	}
	changed := missing || !bytes.Equal(before, data)
	if !changed && mode&0111 != 0 {
		info, err := os.Stat(path)
		if err != nil {
			return false, err
		}
		changed = info.Mode()&0100 == 0
	}
	if changed {
		if err := publish(path, data, mode); err != nil {
			return false, err
		}
	}
	s.Files[key] = digest(data)
	return changed, nil
}

func publish(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	temp, err := os.CreateTemp(dir, ".crude-desktop-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	if _, err = temp.Write(data); err == nil {
		err = temp.Chmod(mode)
	}
	if err = errors.Join(err, temp.Close()); err != nil {
		return err
	}
	return os.Rename(temp.Name(), path)
}

// bundledLicenses are the notices of the drawings in Crude RTL.
var bundledLicenses = []string{"LICENSE-DejaVu", "LICENSE-Lobe-Icons", "LICENSE-Vazir-Code"}

func bundled(name string) []byte {
	data, err := assets.Desktop.ReadFile(name)
	if err != nil {
		panic(err) // fixed, compile-time embed list
	}
	return data
}
