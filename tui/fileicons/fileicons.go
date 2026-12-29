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

// Crude RTL (assets/fonts, built by scripts/build_rtl_font.py) also carries
// Crude's own symbols. The Errand usage ring has three cells per state: the
// glyph of one cell is CrudeRing + (star*3 + cell)*CrudeRingStride + percent,
// where star 1 is the outline star and cell 0 is left of the star.
const (
	CrudeRing       rune = 0x10C000
	CrudeRingStride      = 128
	crudeRingLast        = CrudeRing + 5*CrudeRingStride + 100
	crudeFamily          = "Crude RTL"
)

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

// SixelCellAspect is the nominal display height/width of a cell when a
// terminal advertises a virtual Sixel canvas. Zero means no estimate. It is
// only for pixel artwork, never for character advances or layout.
func SixelCellAspect() float64 {
	if f := detected.Load(); f != nil {
		return f.sixelAspect
	}
	return 0
}

// RailIconCenter returns the optical center of the terminal's rail icons,
// measured from their origin in cell units. Zero means no measured face.
// This affects only pixel artwork, never text width or hit geometry.
func RailIconCenter() float64 {
	if f := detected.Load(); f != nil {
		return f.railCenter
	}
	return 0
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
	sixelAspect float64
	railCenter  float64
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
