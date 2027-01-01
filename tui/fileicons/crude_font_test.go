package fileicons

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/sfnt"
)

// The shipped faces must carry every symbol that Crude can paint, one cell
// wide, or a terminal that uses them shows missing glyphs.
func TestShippedCrudeRTLCarriesEverySymbol(t *testing.T) {
	for _, style := range []string{"Regular", "Bold"} {
		path := filepath.Join("..", "..", "assets", "fonts", "CrudeRTL-"+style+".ttf")
		if !installedCrudeFont(func(family string) []string { return []string{path} }) {
			t.Fatalf("%s: not detected as Crude RTL with Crude's symbols", style)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		font, err := sfnt.Parse(data)
		if err != nil {
			t.Fatal(err)
		}
		var buf sfnt.Buffer
		cellAdvance := func(r rune) (sfnt.GlyphIndex, int) {
			index, err := font.GlyphIndex(&buf, r)
			if err != nil {
				t.Fatal(err)
			}
			advance, err := font.GlyphAdvance(&buf, index, 2048, 0)
			if err != nil {
				t.Fatal(err)
			}
			return index, int(advance)
		}
		_, cell := cellAdvance(0x0628) // Arabic beh: the font's cell
		for _, symbols := range [][2]rune{{crudeLogo, crudeLogoLast}, {crudeAway, crudeAwayLast}, {crudeBar, crudeBarLast}} {
			for r := symbols[0]; r <= symbols[1]; r++ {
				if index, advance := cellAdvance(r); index == 0 || advance != cell {
					t.Fatalf("%s: U+%X has glyph %d, advance %d; want one cell (%d)", style, r, index, advance, cell)
				}
			}
		}
	}
}

// Every place in a thumb has its own part, and all parts are in the font.
func TestScrollThumbParts(t *testing.T) {
	seen := map[rune]bool{ScrollTrack: true}
	for _, horizontal := range []bool{false, true} {
		for _, thick := range []bool{false, true} {
			for _, cell := range [][2]int{{0, 3}, {1, 3}, {2, 3}, {0, 1}} {
				glyph := ScrollThumb(horizontal, thick, cell[0], cell[1])
				if glyph < crudeBar || glyph > crudeBarLast || seen[glyph] {
					t.Fatalf("horizontal %t, thick %t, cell %v: U+%X is not a part of its own", horizontal, thick, cell, glyph)
				}
				seen[glyph] = true
			}
		}
	}
}

func TestCrudeFontNeedsCrudeRTLWithItsSymbols(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Go-Regular.ttf")
	if err := os.WriteFile(path, goregular.TTF, 0o600); err != nil {
		t.Fatal(err)
	}
	if installedCrudeFont(func(string) []string { return []string{path} }) || installedCrudeFont(func(string) []string { return nil }) {
		t.Fatal("a font without Crude's symbols turned them on")
	}
	for face, want := range map[string]bool{
		"JetBrainsMono NF, Crude RTL":    true,
		`"Crude RTL"`:                    true,
		"JetBrainsMono NF":               false,
		"JetBrainsMono NF, Crude RTL Ex": false,
	} {
		if listsFamily(face, crudeFamily) != want {
			t.Errorf("listsFamily(%q) = %v", face, !want)
		}
	}
}

func TestCrudeFontHintOverridesTheProbe(t *testing.T) {
	t.Setenv("NERD_FONT", "0")
	for value, want := range map[string]bool{"1": true, "0": false} {
		t.Setenv("CRUDE_FONT", value)
		if got := probeFonts(); got.crude != want || got.nerd {
			t.Fatalf("CRUDE_FONT=%s: %+v", value, got)
		}
	}
	for _, choice := range []bool{false, true} {
		if CrudeFont(&choice) != choice {
			t.Fatal("explicit choice was ignored")
		}
	}
}
