package theme

import "testing"

// Fold headers use chevrons: codicons with a Nerd Font, Unicode otherwise.
// Switching the font back restores the Unicode pair.
func TestWithFontGlyphsChoosesFoldChevrons(t *testing.T) {
	nerd := WithFontGlyphs(DefaultGlyphs(), true)
	if nerd.FoldExpanded != "\ueab4" || nerd.FoldCollapsed != "\ueab6" {
		t.Fatalf("Nerd Font fold glyphs %q %q", nerd.FoldExpanded, nerd.FoldCollapsed)
	}
	plain := WithFontGlyphs(nerd, false)
	if plain.Close != "x" || plain.Errand != "E" || plain.ErrandWorking != "*" || nerd.Close != "\uea76" || nerd.Errand != "\uf0d0" || nerd.ErrandWorking != "\uf085" {
		t.Fatal("chrome did not follow the font change")
	}
	if plain.FoldExpanded != "⌄" || plain.FoldCollapsed != "›" || plain.TreeExpanded != "▾" {
		t.Fatalf("plain fold glyphs %q %q", plain.FoldExpanded, plain.FoldCollapsed)
	}
}
