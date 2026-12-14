//go:build !windows

package fileicons

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

func terminalNerdFont() bool {
	// A shell launched via SSH cannot read the terminal on the other host.
	// A local shell connected to a remote core still reads its local profile.
	if os.Getenv("SSH_TTY") != "" || os.Getenv("TMUX") != "" {
		return false
	}
	home := os.Getenv("HOME")
	if !filepath.IsAbs(home) {
		return false
	}
	config := os.Getenv("XDG_CONFIG_HOME")
	if !filepath.IsAbs(config) {
		config = filepath.Join(home, ".config")
	}
	data := os.Getenv("XDG_DATA_HOME")
	if !filepath.IsAbs(data) {
		data = filepath.Join(home, ".local", "share")
	}
	var family string
	program := strings.ToLower(os.Getenv("TERM_PROGRAM"))
	switch {
	case program == "ghostty" || os.Getenv("CRUDE_LAUNCHER") == "window":
		if os.Getenv("CRUDE_LAUNCHER") == "window" {
			// crude-window passes --config-default-files=false.
			family = ghosttyFamily(filepath.Join(data, "crude", "window", "ghostty.conf"))
		} else {
			dirs := []string{filepath.Join(config, "ghostty")}
			if runtime.GOOS == "darwin" {
				dirs = append(dirs, filepath.Join(home, "Library", "Application Support", "com.mitchellh.ghostty"))
			}
			var files []string
			for _, dir := range dirs {
				files = append(files, filepath.Join(dir, "config"), filepath.Join(dir, "config.ghostty"))
			}
			family = ghosttyFamily(files...)
		}
	case program == "alacritty":
		family = alacrittyFamily(config, home)
	default:
		switch {
		case os.Getenv("KITTY_PID") != "":
			dir := os.Getenv("KITTY_CONFIG_DIRECTORY")
			if !filepath.IsAbs(dir) {
				dir = filepath.Join(config, "kitty")
			}
			family = kittyFamily(filepath.Join(dir, "kitty.conf"))
		case os.Getenv("ALACRITTY_LOG") != "" || os.Getenv("TERM") == "alacritty":
			family = alacrittyFamily(config, home)
		}
	}
	return installedNerdFont(family, func(family string) []string {
		if runtime.GOOS == "darwin" {
			return macFontFiles(home, family)
		}
		// Fontconfig can return an unrelated fallback. Check the real family
		// in the selected file, even when the lookup succeeds.
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		defer cancel()
		cmd := exec.CommandContext(ctx, "/usr/bin/fc-match", "-f", "%{file}", "--", family)
		if out, err := cmd.Output(); err == nil && filepath.IsAbs(string(out)) {
			return []string{string(out)}
		}
		if family == "JetBrainsMono NF" {
			return []string{filepath.Join(data, "fonts", "JetBrainsMonoNerdFont", "JetBrainsMonoNerdFont-Regular.ttf")}
		}
		return nil
	})
}

func macFontFiles(home, family string) []string {
	// A file name is only a candidate, never proof of the font or version.
	var paths []string
	prefix := strings.ToLower(strings.Fields(family)[0])
	for _, dir := range []string{filepath.Join(home, "Library", "Fonts"), "/Library/Fonts"} {
		entries, _ := os.ReadDir(dir)
		for _, entry := range entries {
			if entry.Type().IsRegular() && strings.HasPrefix(strings.ToLower(entry.Name()), prefix) {
				paths = append(paths, filepath.Join(dir, entry.Name()))
			}
		}
	}
	return paths
}
