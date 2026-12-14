// Package fileicons resolves file-type glyphs and the shell's terminal font.
package fileicons

import (
	"os"
	"strings"
	"sync"
	"sync/atomic"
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
	return detected.Load()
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

var detected atomic.Bool
var warm = sync.OnceFunc(func() { detected.Store(probeNerdFont()) })

// Warm resolves this terminal's font once, before the shell starts Bubble Tea.
// Neither the core nor a paint or input callback should read terminal files.
func Warm() { warm() }

func probeNerdFont() bool {
	// A terminal name or color depth says nothing about installed glyphs.
	// Explicit font hints still work in terminals without a readable profile.
	for _, key := range []string{"NERD_FONT", "NERD_ICONS", "NERDFONT"} {
		switch os.Getenv(key) {
		case "1":
			return true
		case "0":
			return false
		}
	}
	return terminalNerdFont()
}
