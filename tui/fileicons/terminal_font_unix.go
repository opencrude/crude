//go:build !windows

package fileicons

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/image/font/sfnt"
)

// terminalFonts reads the profile of the terminal this shell runs in, once
// for Nerd Font icons and Crude's own symbols.
func terminalFonts() fontSupport {
	// A shell launched via SSH cannot read the terminal on the other host.
	// A local shell connected to a remote core still reads its local profile.
	if os.Getenv("SSH_TTY") != "" || os.Getenv("TMUX") != "" {
		return fontSupport{}
	}
	home := os.Getenv("HOME")
	if !filepath.IsAbs(home) {
		return fontSupport{}
	}
	config := os.Getenv("XDG_CONFIG_HOME")
	if !filepath.IsAbs(config) {
		config = filepath.Join(home, ".config")
	}
	data := os.Getenv("XDG_DATA_HOME")
	if !filepath.IsAbs(data) {
		data = filepath.Join(home, ".local", "share")
	}
	fontFiles := func(family string) []string {
		if runtime.GOOS == "darwin" {
			return macFontFiles(home, family)
		}
		// Fontconfig can return an unrelated fallback. Check the real family
		// in the selected file, even when the lookup succeeds.
		if file := fontconfigMatch(family); file != "" {
			return []string{file}
		}
		if family == "JetBrainsMono NF" {
			return []string{filepath.Join(data, "fonts", "JetBrainsMonoNerdFont", "JetBrainsMonoNerdFont-Regular.ttf")}
		}
		return nil
	}
	alacritty := func() []string {
		return []string{alacrittyFamily(
			filepath.Join(config, "alacritty", "alacritty.toml"), filepath.Join(config, "alacritty.toml"),
			filepath.Join(home, ".config", "alacritty", "alacritty.toml"), filepath.Join(home, ".alacritty.toml"),
			"/etc/alacritty/alacritty.toml",
		)}
	}
	var families []string
	var bundledSymbols bool
	var fonts fontSupport
	program := strings.ToLower(os.Getenv("TERM_PROGRAM"))
	ghostty := program == "ghostty" || os.Getenv("CRUDE_LAUNCHER") == "window"
	switch {
	case ghostty:
		var files []string
		if os.Getenv("CRUDE_LAUNCHER") == "window" {
			// crude-window passes --config-default-files=false.
			files = []string{filepath.Join(data, "crude", "window", "ghostty.conf")}
		} else {
			dirs := []string{filepath.Join(config, "ghostty")}
			if runtime.GOOS == "darwin" {
				dirs = append(dirs, filepath.Join(home, "Library", "Application Support", "com.mitchellh.ghostty"))
			}
			for _, dir := range dirs {
				files = append(files, filepath.Join(dir, "config"), filepath.Join(dir, "config.ghostty"))
			}
		}
		families, bundledSymbols = ghosttyProfile(files...)
		// Such a profile can map these glyphs to another font.
		fonts.known = !bundledSymbols
	case program == "alacritty":
		families = alacritty()
	case program == "vscode" && os.Getenv("SSH_CONNECTION") == "":
		root := config
		if runtime.GOOS == "darwin" {
			root = filepath.Join(home, "Library", "Application Support")
		}
		fonts = firstNerdFont(vscodeFamilies(root), fontFiles)
	default:
		switch {
		case os.Getenv("KITTY_PID") != "":
			dir := os.Getenv("KITTY_CONFIG_DIRECTORY")
			if !filepath.IsAbs(dir) {
				dir = filepath.Join(config, "kitty")
			}
			families = []string{kittyFamily(filepath.Join(dir, "kitty.conf"))}
		case os.Getenv("ALACRITTY_LOG") != "" || os.Getenv("TERM") == "alacritty":
			families = alacritty()
		}
	}
	if len(families) > 0 {
		known := fonts.known
		fonts = installedNerdFont(families[0], fontFiles, false)
		fonts.known = known
	}
	// Ghostty 1.2 added a built-in Nerd Fonts 3 symbols face, independent
	// of the primary font. Do not infer metrics or Crude RTL from it.
	direct := os.Getenv("SSH_CONNECTION") == "" && os.Getenv("STY") == "" && os.Getenv("ZELLIJ") == ""
	if direct && bundledSymbols && program == "ghostty" && os.Getenv("TERM") == "xterm-ghostty" &&
		bundlesNerdFont("ghostty "+os.Getenv("TERM_PROGRAM_VERSION")) {
		fonts.nerd = true
	}
	// On Linux and BSD a terminal draws a glyph that its font lacks from the
	// font that Fontconfig selects for it. On macOS only Ghostty, with Crude
	// RTL among its fallback families, is known to use an installed face.
	if runtime.GOOS == "darwin" {
		fonts.crude = ghostty && slices.ContainsFunc(families, func(family string) bool { return listsFamily(family, crudeFamily) }) &&
			installedCrudeFont(func(family string) []string { return macFontFiles(home, family) })
	} else if os.Getenv("TERM") != "linux" && os.Getenv("WSL_DISTRO_NAME") == "" {
		// The console of the kernel and Windows draw with other fonts.
		fonts.crude = installedCrudeFont(func(string) []string {
			if file := fontconfigMatch(":charset=" + strconv.FormatInt(int64(CrudeRing), 16)); file != "" {
				return []string{file}
			}
			return nil
		})
		if direct && !fonts.nerd && !fonts.known {
			fonts.nerd = fontFileHas(fontconfigMatch(":charset=f07b ea9c f06a9"), "", func(face *sfnt.Font) bool {
				version, _ := face.Name(nil, sfnt.NameIDVersion)
				return hasNerdIcons(face, version)
			})
		}
	}
	return fonts
}

// fontconfigMatch returns the file that Fontconfig selects for pattern.
func fontconfigMatch(pattern string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/fc-match", "-f", "%{file}", "--", pattern)
	if out, err := cmd.Output(); err == nil && filepath.IsAbs(string(out)) {
		return string(out)
	}
	return ""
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
