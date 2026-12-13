// Package fileicons resolves file-type glyphs and the terminal font preference.
package fileicons

import (
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	devicons "github.com/epilande/go-devicons"
)

// Folder and OpenFolder are the paired directory glyphs in the shipped font.
const (
	Folder     = "\uf07b"
	OpenFolder = "\uf07c"
)

// NerdFont applies an explicit choice or uses the process-wide font probe.
func NerdFont(choice *bool) bool {
	if choice != nil {
		return *choice
	}
	return detectNerdFont()
}

// Base takes the last component of a path from any supported host.
func Base(path string) string { return path[strings.LastIndexAny(path, `/\`)+1:] }

// Glyph looks up a Nerd Font icon by basename without opening the file.
func Glyph(name string) string {
	// The upstream catalogue mixes exact names with lowercase names. Prefer the
	// normalized full name (LICENSE.md, Dockerfile) before extension fallback.
	icon := devicons.IconForInfo(iconFileInfo{name: strings.ToLower(name)}).Icon
	if icon == "\uf15b" {
		icon = devicons.IconForInfo(iconFileInfo{name: name}).Icon
	}
	return icon
}

// IconForPath would add a stat to paint.
// Only the basename is read by IconForInfo for these regular-file lookups.
type iconFileInfo struct{ name string }

func (i iconFileInfo) Name() string     { return i.name }
func (iconFileInfo) Size() int64        { return 0 }
func (iconFileInfo) Mode() os.FileMode  { return 0 }
func (iconFileInfo) ModTime() time.Time { return time.Time{} }
func (iconFileInfo) IsDir() bool        { return false }
func (iconFileInfo) Sys() any           { return nil }

var detectNerdFont = sync.OnceValue(probeNerdFont)

func probeNerdFont() bool {
	termProgram := os.Getenv("TERM_PROGRAM")

	// Known NerdFont-friendly terminal programs.
	switch termProgram {
	case "iTerm.app", "iTerm2", "kitty", "WezTerm", "Ghostty",
		"warp", "tmux", "alacritty", "foot", "contour", "rio":
		return true
	}

	// Check for NerdFont-specific environment variables set by some
	// terminal emulators or font configurations.
	if os.Getenv("NERD_FONT") == "1" ||
		os.Getenv("NERD_ICONS") == "1" ||
		os.Getenv("NERDFONT") == "1" {
		return true
	}

	// TERM_PROGRAM_VERSION exists in many modern terminals.
	if termProgram != "" {
		return true
	}

	// On macOS, the default Terminal.app doesn't support NerdFonts,
	// but most popular terminals do. Check if we're on a platform
	// where NerdFont support is the norm.
	if _, ok := os.LookupEnv("ITERM_SESSION_ID"); ok {
		return true
	}
	if _, ok := os.LookupEnv("WEZTERM_PANE"); ok {
		return true
	}
	if _, ok := os.LookupEnv("KITTY_PID"); ok {
		return true
	}
	if _, ok := os.LookupEnv("ALACRITTY_LOG"); ok {
		return true
	}
	if _, ok := os.LookupEnv("FOOT_TERMINFO"); ok {
		return true
	}

	// If TERM is set to something modern, assume NerdFont.
	// On Windows, be conservative; most users don't have NerdFonts installed
	// even if TERM indicates modern capabilities (e.g., Windows Terminal).
	term := os.Getenv("TERM")
	if strings.Contains(term, "truecolor") || strings.Contains(term, "256color") {
		return runtime.GOOS != "windows"
	}

	// On Windows, default to false to avoid rendering NerdFont codepoints
	// that appear as "?" in the terminal.
	if runtime.GOOS == "windows" {
		return false
	}

	// Default to true: most modern terminals support NerdFonts.
	return true
}
