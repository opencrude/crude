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
	if plain.Close != "x" || nerd.Close != "\uea76" {
		t.Fatal("chrome did not follow the font change")
	}
	if plain.Errand != "✦" || plain.ErrandWorking != "✧" || nerd.Errand != "\U000f0ae2" || nerd.ErrandWorking != "\U000f0ae3" {
		t.Fatal("Errand did not switch between the Unicode and Nerd Font stars")
	}
	if plain.FoldExpanded != "⌄" || plain.FoldCollapsed != "›" || plain.TreeExpanded != "▾" {
		t.Fatalf("plain fold glyphs %q %q", plain.FoldExpanded, plain.FoldCollapsed)
	}
	// Trees open with the same chevrons. A theme with marks of its own keeps them.
	if nerd.TreeExpanded != nerd.FoldExpanded || nerd.TreeCollapsed != nerd.FoldCollapsed || plain.TreeCollapsed != "▸" {
		t.Fatalf("tree glyphs %q %q, plain %q", nerd.TreeExpanded, nerd.TreeCollapsed, plain.TreeCollapsed)
	}
	own := DefaultGlyphs()
	own.TreeExpanded, own.TreeCollapsed = "-", "+"
	if own = WithFontGlyphs(own, true); own.TreeExpanded != "-" || own.TreeCollapsed != "+" {
		t.Fatalf("the marks of the theme became %q %q", own.TreeExpanded, own.TreeCollapsed)
	}
	// Accordions end with a chevron that points down while closed and up
	// while open: codicons with a Nerd Font, geometric triangles otherwise.
	if nerd.AccordionClosed != "\ueab4" || nerd.AccordionOpen != "\ueab7" || plain.AccordionClosed != "▾" || plain.AccordionOpen != "▴" {
		t.Fatalf("accordion glyphs %q %q, plain %q %q", nerd.AccordionClosed, nerd.AccordionOpen, plain.AccordionClosed, plain.AccordionOpen)
	}
}
