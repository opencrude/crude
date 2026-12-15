//go:build !windows

package fileicons

import (
	"path/filepath"
	"testing"
)

func TestTerminalProfilesUseOnlyTheSelectedFamily(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "ghostty.conf")
	writeFile(t, path, "font-family = JetBrainsMono NF\nfont-family = Crude RTL\n")
	if got := ghosttyFamilies(path); len(got) != 2 || got[0] != "JetBrainsMono NF" || got[1] != "Crude RTL" {
		t.Fatalf("Crude window families = %q", got)
	}
	override := filepath.Join(dir, "config.ghostty")
	writeFile(t, override, "font-family = \nfont-family = \"Monospace\"\n")
	if got := ghosttyFamilies(path, override); len(got) != 1 || got[0] != "Monospace" {
		t.Fatalf("overridden families = %q", got)
	}
	kitty := filepath.Join(dir, "kitty.conf")
	writeFile(t, kitty, "font_family family=\"JetBrainsMono NF\"\nbold_font auto\n")
	if got := kittyFamily(kitty); got != "JetBrainsMono NF" {
		t.Fatalf("kitty family = %q", got)
	}
	writeFile(t, filepath.Join(dir, "alacritty.toml"), "[font.normal]\nfamily = 'JetBrainsMono NF'\n")
	if got := alacrittyFamily(dir, dir); got != "JetBrainsMono NF" {
		t.Fatalf("Alacritty family = %q", got)
	}
}
