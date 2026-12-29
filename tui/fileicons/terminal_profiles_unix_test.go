//go:build !windows

package fileicons

import (
	"path/filepath"
	"testing"
)

func TestGhosttyBundledNerdFont(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	for _, key := range []string{"SSH_TTY", "SSH_CONNECTION", "TMUX", "STY", "ZELLIJ", "CRUDE_LAUNCHER", "NERD_FONT", "NERD_ICONS", "NERDFONT", "CRUDE_FONT"} {
		t.Setenv(key, "")
	}
	t.Setenv("WSL_DISTRO_NAME", "test") // the fonts of this computer do not count
	t.Setenv("TERM_PROGRAM", "ghostty")
	t.Setenv("TERM_PROGRAM_VERSION", "1.4.0")
	t.Setenv("TERM", "xterm-ghostty")
	found := probeFonts()
	if !found.nerd {
		t.Fatal("default Ghostty profile lost its built-in Nerd Font icons")
	}
	old := detected.Swap(&found)
	t.Cleanup(func() { detected.Store(old) })
	if !NerdFont(nil) || NerdFont(new(false)) {
		t.Fatal("automatic icons must respect an explicit Off")
	}
	for _, tc := range []struct {
		key, value string
		want       bool
	}{
		{"TERM_PROGRAM_VERSION", "1.2.0", true},
		{"TERM_PROGRAM_VERSION", "1.3.2-main+abc", true},
		{"TERM_PROGRAM_VERSION", "1.1.3", false},
		{"TERM_PROGRAM_VERSION", "", false},
		{"TERM_PROGRAM_VERSION", "unknown", false},
		{"TERM_PROGRAM", "crude", false},
		{"TERM", "screen-256color", false},
		{"SSH_TTY", "/dev/ttys001", false},
		{"SSH_CONNECTION", "remote", false},
		{"TMUX", "session", false},
		{"STY", "screen", false},
		{"ZELLIJ", "1", false},
		{"NERD_FONT", "0", false},
		{"NERD_ICONS", "0", false},
		{"NERDFONT", "0", false},
	} {
		t.Run(tc.key+"="+tc.value, func(t *testing.T) {
			t.Setenv(tc.key, tc.value)
			if got := probeFonts().nerd; got != tc.want {
				t.Fatalf("Nerd Font = %t, want %t", got, tc.want)
			}
		})
	}
	path := filepath.Join(home, ".config", "ghostty", "config.ghostty")
	writeFile(t, path, "font-family = Menlo\n")
	if !probeFonts().nerd {
		t.Fatal("a regular primary font still has the bundled fallback")
	}
	for _, config := range []string{"config-file = other.conf", "font-codepoint-map = U+F07B=Custom"} {
		writeFile(t, path, config)
		if probeFonts().nerd {
			t.Errorf("assumed bundled symbols with %q", config)
		}
	}
	if _, ok := ghosttyProfile(home); ok {
		t.Fatal("treated a non-regular profile as the default")
	}
	reset := filepath.Join(home, "reset")
	writeFile(t, reset, "font-codepoint-map =\n")
	if _, ok := ghosttyProfile(path, reset); !ok {
		t.Fatal("ignored a later reset of the codepoint map")
	}
}

func TestTerminalProfilesUseOnlyTheSelectedFamily(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "ghostty.conf")
	writeFile(t, path, "font-family = JetBrainsMono NF\nfont-family = Crude RTL\n")
	if got, _ := ghosttyProfile(path); len(got) != 2 || got[0] != "JetBrainsMono NF" || got[1] != "Crude RTL" {
		t.Fatalf("Crude window families = %q", got)
	}
	override := filepath.Join(dir, "config.ghostty")
	writeFile(t, override, "font-family = \nfont-family = \"Monospace\"\n")
	if got, _ := ghosttyProfile(path, override); len(got) != 1 || got[0] != "Monospace" {
		t.Fatalf("overridden families = %q", got)
	}
	kitty := filepath.Join(dir, "kitty.conf")
	writeFile(t, kitty, "font_family family=\"JetBrainsMono NF\"\nbold_font auto\n")
	if got := kittyFamily(kitty); got != "JetBrainsMono NF" {
		t.Fatalf("kitty family = %q", got)
	}
	writeFile(t, filepath.Join(dir, "alacritty.toml"), "[font.normal]\nfamily = 'JetBrainsMono NF'\n")
	if got := alacrittyFamily(filepath.Join(dir, "none.toml"), filepath.Join(dir, "alacritty.toml")); got != "JetBrainsMono NF" {
		t.Fatalf("Alacritty family = %q", got)
	}
}
