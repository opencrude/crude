package fileicons

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/sfnt"
)

// The shipped faces must carry every ring cell that the header can paint,
// one cell wide, or a terminal that uses them shows missing glyphs.
func TestShippedCrudeRTLCarriesEveryRingCell(t *testing.T) {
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
		for star := range 2 {
			for position := range 3 {
				for percent := range 101 {
					r := CrudeRing + rune((star*3+position)*CrudeRingStride+percent)
					if index, advance := cellAdvance(r); index == 0 || advance != cell {
						t.Fatalf("%s: U+%X has glyph %d, advance %d; want one cell (%d)", style, r, index, advance, cell)
					}
				}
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
		t.Fatal("a font without Crude's symbols turned the ring on")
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
