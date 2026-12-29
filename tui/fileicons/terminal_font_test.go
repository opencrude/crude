package fileicons

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/image/font/gofont/goregular"
)

func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestNerdFontRequiresVersionThreeGlyphs(t *testing.T) {
	for version, want := range map[string]int{
		"Version 2.304; ttfautohint (v1.8.4.7-5d5b);Nerd Fonts 3.3.0": 3,
		"Version 2.304;Nerd Fonts 3.5.1":                              3,
		"Version 1.0; Nerd Fonts 2.3.3":                               2,
		"Version 4.00":                                                0,
	} {
		if got := nerdFontsVersion(version); got != want {
			t.Errorf("nerdFontsVersion(%q) = %d, want %d", version, got, want)
		}
	}
}

// A real font file that is not a Nerd Font never turns the icons on, even
// when its family is the configured one.
func TestInstalledNerdFontReadsTheFontFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Go-Regular.ttf")
	if err := os.WriteFile(path, goregular.TTF, 0o600); err != nil {
		t.Fatal(err)
	}
	files := func(string) []string { return []string{path} }
	if installedNerdFont("Go", files, false).nerd {
		t.Fatal("Go Regular counted as a Nerd Font")
	}
	if installedNerdFont("", files, false).nerd || installedNerdFont("Go", func(string) []string { return nil }, false).nerd {
		t.Fatal("a missing family counted as a Nerd Font")
	}
	if found := installedNerdFont("Go", files, true); found.nerd || found.sixelAspect <= 1 {
		t.Fatalf("the selected face's pixel aspect is independent of Nerd Font support: %+v", found)
	}
}

func TestTerminalProgramDoesNotProveFontSupport(t *testing.T) {
	for _, key := range []string{"WT_SESSION", "NERDFONT", "NERD_ICONS", "NERD_FONT", "KITTY_PID", "ALACRITTY_LOG", "CRUDE_LAUNCHER"} {
		t.Setenv(key, "")
	}
	t.Setenv("TERM_PROGRAM", "tmux")
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("WSL_DISTRO_NAME", "test") // the fonts of this computer do not count
	if probeFonts().nerd {
		t.Fatal("color or terminal name enabled icons without a font")
	}
	t.Setenv("NERD_FONT", "1")
	if !probeFonts().nerd {
		t.Fatal("explicit hint was ignored")
	}
	for _, choice := range []bool{false, true} {
		if NerdFont(&choice) != choice {
			t.Fatal("explicit setting was ignored")
		}
	}
}
