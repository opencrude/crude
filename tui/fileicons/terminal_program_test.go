package fileicons

import (
	"path/filepath"
	"slices"
	"testing"
)

func TestTerminalVersionTurnsTheIconsOn(t *testing.T) {
	KeepForTest(t)
	t.Setenv("TERM_PROGRAM", "")
	for name, want := range map[string]bool{
		"kitty(0.36.0)":                    true,
		"kitty(0.50.0)":                    true,
		"kitty(0.35.2)":                    false,
		"WezTerm 20230712-072601-f4abf8fd": true,
		"WezTerm 20240203-110809-5046fc22": true,
		"WezTerm 20230408-112425-69ae8472": false,
		"WezTerm":                          false,
		"ghostty 1.2.0":                    true,
		"ghostty 1.1.3":                    false,
		"tmux 3.5a":                        false,
		"XTerm(390)":                       false,
		"Kwi (libghostty 1.0.1)":           false,
		"iTerm2 3.5.10":                    false,
		"":                                 false,
	} {
		detected.Store(&fontSupport{railCenter: .7})
		if got := UseTerminalVersion(name); got != want || NerdFont(nil) != want {
			t.Errorf("%q: %t, icons %t, want %t", name, got, NerdFont(nil), want)
		}
		if RailIconCenter() != .7 {
			t.Errorf("%q lost the measures of the font", name)
		}
	}
	// NERD_FONT=0 and a font map in the profile stay in effect.
	detected.Store(&fontSupport{known: true})
	if UseTerminalVersion("ghostty 1.3.0") || NerdFont(nil) {
		t.Error("the terminal's name replaced the choice of the person")
	}
	detected.Store(nil)
	t.Setenv("TERM_PROGRAM", "crude")
	if UseTerminalVersion("ghostty 1.3.0") {
		t.Error("a terminal inside Crude has the font of the outer terminal")
	}
}

func TestVisualStudioCodeFontList(t *testing.T) {
	root := t.TempDir()
	write := func(product, text string) {
		writeFile(t, filepath.Join(root, product, "User", "settings.json"), text)
	}
	t.Setenv("VSCODE_GIT_ASKPASS_NODE", "")
	if got := vscodeFamilies(root); got != nil {
		t.Fatalf("without settings: %q", got)
	}
	write("Code", `{ // comments and trailing commas
		"editor.fontFamily": "Consolas, 'Hack Nerd Font', monospace",
	}`)
	write("Cursor", `{"editor.fontFamily": "Consolas", "terminal.integrated.fontFamily": "\"JetBrainsMono NF\""}`)
	for node, want := range map[string][]string{
		"": {"Consolas", "Hack Nerd Font", "monospace"},
		`C:\Users\a\AppData\Local\Programs\Microsoft VS Code\Code.exe`: {"Consolas", "Hack Nerd Font", "monospace"},
		`/usr/share/code/code`: {"Consolas", "Hack Nerd Font", "monospace"},
		`/Applications/Cursor.app/Contents/Frameworks/Cursor Helper (Plugin).app/Contents/MacOS/Cursor Helper (Plugin)`: {"JetBrainsMono NF"},
	} {
		t.Setenv("VSCODE_GIT_ASKPASS_NODE", node)
		if got := vscodeFamilies(root); !slices.Equal(got, want) {
			t.Errorf("%q: %q, want %q", node, got, want)
		}
	}
}
