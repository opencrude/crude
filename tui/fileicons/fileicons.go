// Package fileicons resolves file-type glyphs and the shell's terminal font.
package fileicons

import (
	"os"
	"path/filepath"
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
	// SettingsGear is the filled Font Awesome gear, paired with Folder
	// when measuring the activity rail's painted icon axis.
	SettingsGear = "\uf013"
)

// NerdFont applies an explicit choice or uses the process-wide font probe.
func NerdFont(choice *bool) bool {
	if choice != nil {
		return *choice
	}
	f := detected.Load()
	return f != nil && f.nerd
}

// crudeFamily is Crude RTL (assets/fonts, built by scripts/build_rtl_font.py).
// It also carries Crude's own symbols: agent_logo.go and scrollbar.go.
const crudeFamily = "Crude RTL"

// CrudeFont applies an explicit choice or reports whether the terminal draws
// Crude's own symbols: the probe found Crude RTL with them as a font or
// fallback of this terminal.
func CrudeFont(choice *bool) bool {
	if choice != nil {
		return *choice
	}
	f := detected.Load()
	return f != nil && f.crude
}

// Base takes the last component of a path from any supported host.
func Base(path string) string { return path[strings.LastIndexAny(path, `/\`)+1:] }

// Glyph looks up a Nerd Font icon by basename without opening the file.
func Glyph(name string) string {
	// The catalogue knows .ply but not the other point clouds.
	switch strings.ToLower(filepath.Ext(name)) {
	case ".pcd", ".las", ".xyz", ".xyzrgb", ".pts", ".3mf":
		name = "cloud.ply"
	}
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

var detected atomic.Pointer[fontSupport]
var warm = sync.OnceFunc(func() {
	fonts := probeFonts()
	detected.Store(&fonts)
})

// Warm resolves this terminal's font once, before the shell starts Bubble Tea.
// Neither the core nor a paint or input callback should read terminal files.
func Warm() { warm() }

// fontSupport is what the terminal's fonts draw: Nerd Font icons, and
// Crude's own symbols from Crude RTL.
type fontSupport struct {
	nerd, crude bool
	known       bool // nerd comes from the font of this terminal or from the person
}

// probeFonts reads the terminal's profile once for both. A terminal name or
// color depth says nothing about installed glyphs. Explicit font hints still
// work in terminals without a readable profile.
func probeFonts() fontSupport {
	nerd, nerdSet := fontHint("NERD_FONT", "NERD_ICONS", "NERDFONT")
	crude, crudeSet := fontHint("CRUDE_FONT")
	var found fontSupport
	if !nerdSet || !crudeSet {
		found = terminalFonts()
	}
	if nerdSet {
		found.nerd, found.known = nerd, true
	}
	if crudeSet {
		found.crude = crude
	}
	return found
}

func fontHint(keys ...string) (on, set bool) {
	for _, key := range keys {
		switch os.Getenv(key) {
		case "1":
			return true, true
		case "0":
			return false, true
		}
	}
	return false, false
}
