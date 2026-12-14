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
	if got := ghosttyFamily(path); got != "JetBrainsMono NF" {
		t.Fatalf("Crude window family = %q", got)
	}
	override := filepath.Join(dir, "config.ghostty")
	writeFile(t, override, "font-family = \nfont-family = \"Monospace\"\n")
	if got := ghosttyFamily(path, override); got != "Monospace" {
		t.Fatalf("overridden family = %q", got)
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
