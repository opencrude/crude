package fileicons

import (
	"os"
	"strconv"
	"strings"

	"golang.org/x/image/font/sfnt"
)

// installedNerdFont reports whether family is an installed Nerd Font with
// the version 3 glyph layout that Crude's icons use. Version 3 moved the
// Material Design icons, so an older Nerd Font would show wrong symbols.
func installedNerdFont(family string, files func(string) []string) bool {
	if strings.TrimSpace(family) == "" {
		return false
	}
	for _, path := range files(family) {
		if fontFileIsNerdFont(path, family) {
			return true
		}
	}
	return false
}

func fontFileIsNerdFont(path, family string) bool {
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
		if !strings.EqualFold(name, family) && !strings.EqualFold(typographic, family) {
			continue
		}
		version, _ := font.Name(nil, sfnt.NameIDVersion)
		if nerdFontsVersion(version) == 3 {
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
