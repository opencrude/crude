package fileicons

import (
	"os"
	"strconv"
	"strings"

	"golang.org/x/image/font"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
)

// installedNerdFont reports whether family is an installed Nerd Font with
// the version 3 glyph layout that Crude's icons use. Version 3 moved the
// Material Design icons, so an older Nerd Font would show wrong symbols.
func installedNerdFont(family string, files func(string) []string, virtualPixels bool) fontSupport {
	var found fontSupport
	found.nerd = installedFont(family, files, func(face *sfnt.Font) bool {
		// Measure ink, not terminal advance. Some patched faces draw icons
		// beyond a single cell; their Mono variants fit the exact same symbols
		// inside it. Measure the two fixed ends of the rail at the font's em.
		var buf sfnt.Buffer
		em := fixed.I(int(face.UnitsPerEm()))
		zero, lookup := face.GlyphIndex(&buf, '0')
		advance, width := face.GlyphAdvance(&buf, zero, em, font.HintingNone)
		if lookup == nil && width == nil && zero != 0 && advance > 0 {
			if virtualPixels {
				// Virtual Sixel pixels scale with the display cell. Do not round
				// both dimensions to an arbitrary point size before taking the ratio.
				if m, err := face.Metrics(&buf, em, font.HintingNone); err == nil {
					found.sixelAspect = float64(m.Height) / float64(advance)
				}
			}
			var sum float64
			var count int
			for _, r := range Folder + SettingsGear {
				index, err := face.GlyphIndex(&buf, r)
				if err != nil || index == 0 {
					continue
				}
				bounds, _, err := face.GlyphBounds(&buf, index, em, font.HintingNone)
				if err != nil || bounds.Max.X <= bounds.Min.X {
					continue
				}
				center := float64(bounds.Min.X+bounds.Max.X) / (2 * float64(advance))
				if center >= .45 && center <= 1 {
					sum += center
					count++
				}
			}
			if count > 0 {
				found.railCenter = sum / float64(count)
			}
		}
		version, _ := face.Name(nil, sfnt.NameIDVersion)
		return hasNerdIcons(face, version)
	})
	return found
}

// hasNerdIcons reports whether face draws the icons of Nerd Fonts 3. The patcher
// writes its version into the font. A font that has the icons from its maker,
// as Cascadia Code NF, names no version, so look for one icon of each set.
func hasNerdIcons(face *sfnt.Font, version string) bool {
	if major := nerdFontsVersion(version); major != 0 {
		return major == 3
	}
	var buf sfnt.Buffer
	for _, r := range Folder + "\uea9c\U000f06a9" {
		if index, err := face.GlyphIndex(&buf, r); err != nil || index == 0 {
			return false
		}
	}
	return true
}

// firstNerdFont is the support of the first family that draws the icons. The
// terminal takes a glyph that one family lacks from the next.
func firstNerdFont(families []string, files func(string) []string) fontSupport {
	for _, family := range families {
		if found := installedNerdFont(family, files, false); found.nerd {
			return found
		}
	}
	return fontSupport{}
}

// installedCrudeFont reports whether an installed Crude RTL face carries
// Crude's own symbols. Faces before revision 5 have only right-to-left text,
// and those before revision 6 have no logos.
func installedCrudeFont(files func(string) []string) bool {
	return installedFont(crudeFamily, files, func(font *sfnt.Font) bool {
		var buf sfnt.Buffer
		for _, r := range []rune{CrudeRing, crudeRingLast, crudeLogo, crudeLogoLast} {
			if index, err := font.GlyphIndex(&buf, r); err != nil || index == 0 {
				return false
			}
		}
		return true
	})
}

// installedFont reports whether a file that files lists for family is that
// family and carries what has asks for. A file name is never proof.
func installedFont(family string, files func(string) []string, has func(*sfnt.Font) bool) bool {
	if strings.TrimSpace(family) == "" {
		return false
	}
	for _, path := range files(family) {
		if fontFileHas(path, family, has) {
			return true
		}
	}
	return false
}

// fontFileHas checks the faces of family in a font file, or all of them when
// family is empty.
func fontFileHas(path, family string, has func(*sfnt.Font) bool) bool {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	collection, err := sfnt.ParseCollectionReaderAt(f)
	if err != nil {
		return false
	}
	for i := range collection.NumFonts() {
		font, err := collection.Font(i)
		if err != nil {
			continue
		}
		name, _ := font.Name(nil, sfnt.NameIDFamily)
		typographic, _ := font.Name(nil, sfnt.NameIDTypographicFamily)
		if family != "" && !strings.EqualFold(name, family) && !strings.EqualFold(typographic, family) {
			continue
		}
		if has(font) {
			return true
		}
	}
	return false
}

// listsFamily reports whether a face list such as "JetBrainsMono NF, Crude
// RTL" names family, as the primary face or as a fallback.
func listsFamily(face, family string) bool {
	for part := range strings.SplitSeq(face, ",") {
		if strings.EqualFold(strings.Trim(strings.TrimSpace(part), `"'`), family) {
			return true
		}
	}
	return false
}

// nerdFontsVersion reads the major version from a version string such as
// "Version 2.304; ttfautohint (v1.8.4.7-5d5b);Nerd Fonts 3.3.0". It is 0
// when the font is not a Nerd Font.
func nerdFontsVersion(version string) int {
	_, after, found := strings.Cut(version, "Nerd Fonts ")
	if !found {
		return 0
	}
	major, minor, ok := strings.Cut(after, ".")
	if !ok || minor == "" || minor[0] < '0' || minor[0] > '9' {
		return 0
	}
	n, err := strconv.Atoi(strings.TrimSpace(major))
	if err != nil {
		return 0
	}
	return n
}
