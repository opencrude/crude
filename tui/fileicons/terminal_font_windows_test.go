package fileicons

import (
	"path/filepath"
	"testing"
)

// The tests can run in a Windows Terminal with a Nerd Font.
func init() { findConsoleHost = func() consoleHost { return hostUnknown } }

const crudeProfile = "{9f2b6c53-6a1e-4c31-9f0a-2b7d5c8e4a11}"

// Windows Terminal layers a profile's font as SettingsLoader::FinalizeLayering
// does: the profile entry, then profiles.defaults, then fragments that update
// the profile, then the fragment that defines it, then Cascadia Mono. Its
// settings allow comments and trailing commas.
func TestWindowsTerminalFaceFollowsTerminalLayering(t *testing.T) {
	dir := t.TempDir()
	settings := filepath.Join(dir, "settings.json")
	fragments := filepath.Join(dir, "Fragments")
	writeFile(t, filepath.Join(fragments, "Crude", "crude.json"), `{"profiles": [{"guid": "`+crudeProfile+`", "name": "Crude", "font": {"face": "JetBrainsMono NF, Crude RTL"}}]}`)
	write := func(defaults, entry string) {
		writeFile(t, settings, `// Windows Terminal settings
{
    "defaultProfile": "`+crudeProfile+`",
    "profiles": {
        "defaults": {`+defaults+`},
        "list": [
            {"guid": "{574e775e-4f2a-5b96-ac1e-a2962a402336}", "name": "PowerShell",},
            {"guid": "`+crudeProfile+`", "source": "Crude", `+entry+`},
        ],
    },
}`)
	}
	for _, tt := range []struct {
		name, defaults, entry, id, want string
	}{
		{"fragment defines the face", ``, `"hidden": false`, crudeProfile, "JetBrainsMono NF, Crude RTL"},
		{"defaults beat the fragment", `"font": {"face": "Consolas"}`, `"hidden": false`, crudeProfile, "Consolas"},
		{"the profile entry beats defaults", `"font": {"face": "Consolas"}`, `"font": {"face": "Hack Nerd Font"}`, crudeProfile, "Hack Nerd Font"},
		{"legacy fontFace key", ``, `"fontFace": "Fira Code"`, crudeProfile, "Fira Code"},
		{"defaults apply to every profile", `"font": {"face": "JetBrainsMono NF, Crude RTL"}`, `"hidden": false`, "{574e775e-4f2a-5b96-ac1e-a2962a402336}", "JetBrainsMono NF, Crude RTL"},
		{"built-in face", ``, `"hidden": false`, "{574e775e-4f2a-5b96-ac1e-a2962a402336}", defaultTerminalFace},
	} {
		write(tt.defaults, tt.entry)
		got, ok := windowsTerminalFace(tt.id, []string{settings}, []string{fragments})
		if !ok || got != tt.want {
			t.Errorf("%s: face = %q, %v; want %q", tt.name, got, ok, tt.want)
		}
	}
	// A fragment that updates the profile sits between defaults and the
	// fragment that defines it.
	write(``, `"hidden": false`)
	if _, ok := windowsTerminalFace("", []string{settings}, []string{fragments}); ok {
		t.Fatal("an unknown session took the default profile's font")
	}
	if got, ok := windowsTerminalFace(crudeProfile, nil, []string{fragments}); !ok || got != "JetBrainsMono NF, Crude RTL" {
		t.Fatalf("newly installed fragment = %q, %v", got, ok)
	}
	writeFile(t, filepath.Join(fragments, "Other", "update.json"), `{"profiles": [{"updates": "`+crudeProfile+`", "font": {"face": "Iosevka"}}]}`)
	if got, _ := windowsTerminalFace(crudeProfile, []string{settings}, []string{fragments}); got != "Iosevka" {
		t.Errorf("updating fragment: face = %q, want Iosevka", got)
	}
}

// Another Windows Terminal build (Preview, Canary, unpackaged) can be
// installed. Only the settings that define the session's profile apply.
func TestWindowsTerminalFaceUsesTheBuildThatOwnsTheProfile(t *testing.T) {
	dir := t.TempDir()
	stable := filepath.Join(dir, "stable.json")
	preview := filepath.Join(dir, "preview.json")
	writeFile(t, stable, `{"profiles": {"defaults": {"font": {"face": "Consolas"}}, "list": [{"guid": "{1}"}]}}`)
	writeFile(t, preview, `{"profiles": [{"guid": "{2}", "font": {"face": "CaskaydiaCove NF"}}]}`)
	if got, ok := windowsTerminalFace("{2}", []string{stable, preview}, nil); !ok || got != "CaskaydiaCove NF" {
		t.Fatalf("face = %q, %v", got, ok)
	}
	if _, ok := windowsTerminalFace("{3}", []string{stable, preview}, nil); ok {
		t.Fatal("an unknown profile resolved a face")
	}
}

func TestWindowsFontRegistrationNames(t *testing.T) {
	for _, tt := range []struct {
		name, family string
		want         bool
	}{
		{"JetBrainsMono NF Regular (TrueType)", "JetBrainsMono NF", true},
		{"JetBrainsMonoNerdFont-Regular (TrueType)", "JetBrainsMono NF", true},
		{"JetBrainsMono NF (TrueType)", "jetbrainsmono nf", true},
		{"JetBrainsMono NFM Regular (TrueType)", "JetBrainsMono NF", false},
		{"Cambria & Cambria Math (TrueType)", "Cambria Math", true},
		{"CrudeRTL-Regular (TrueType)", "Crude RTL", true},
		{"CrudeRTL-Bold (TrueType)", "JetBrainsMono NF", false},
	} {
		if got := fontValueNamesFamily(tt.name, tt.family); got != tt.want {
			t.Errorf("fontValueNamesFamily(%q, %q) = %v", tt.name, tt.family, got)
		}
	}
	if got := firstFamily(` "JetBrainsMono NF" , Crude RTL`); got != "JetBrainsMono NF" {
		t.Errorf("firstFamily = %q", got)
	}
}

// Windows opens a new console in the default terminal: a double-click on
// crude.exe, or a shell from the Start menu. Such a session has no WT_PROFILE_ID.
func TestHandoverTakesTheProfileOfTheProgram(t *testing.T) {
	dir := t.TempDir()
	settings := filepath.Join(dir, "settings.json")
	fragments := filepath.Join(dir, "Fragments")
	t.Setenv("CRUDE_TEST_BIN", `C:\Tools`)
	writeFile(t, filepath.Join(fragments, "Crude", "crude.json"), `{"profiles": [{"guid": "`+crudeProfile+`", "commandline": "%CRUDE_TEST_BIN%\\crude.exe", "font": {"face": "JetBrainsMono NF, Crude RTL"}}]}`)
	write := func(defaults string) {
		writeFile(t, settings, `{
    "defaultProfile": "{574e775e-4f2a-5b96-ac1e-a2962a402336}",
    "profiles": {
        "defaults": {`+defaults+`},
        "list": [
            {"guid": "{574e775e-4f2a-5b96-ac1e-a2962a402336}", "source": "Windows.Terminal.PowershellCore", "font": {"face": "Hack Nerd Font"}},
            {"guid": "{2ece5bfe-50ed-5f3a-ab87-5cd4baafed2b}", "commandline": "\"C:\\Program Files\\Git\\bin\\bash.exe\" -i -l", "font": {"face": "Iosevka NF"}},
            {"guid": "{11111111-50ed-5f3a-ab87-5cd4baafed2b}", "commandline": "nu", "font": {"face": "FiraCode NF"}},
            {"guid": "`+crudeProfile+`", "source": "Crude"}
        ]
    }
}`)
	}
	write(``)
	for program, want := range map[string]string{
		`C:\Tools\crude.exe`:                     "JetBrainsMono NF, Crude RTL",
		`C:\Program Files\PowerShell\7\pwsh.exe`: "Hack Nerd Font",
		`C:\Program Files\Git\bin\bash.exe`:      "Iosevka NF",
		`D:\nu\nu.exe`:                           "FiraCode NF",
		`C:\Windows\System32\cmd.exe`:            defaultTerminalFace, // not the default profile
		`C:\Other\crude.exe`:                     defaultTerminalFace,
		"":                                       defaultTerminalFace,
	} {
		if got := handoverFace(program, []string{filepath.Join(dir, "none.json"), settings}, []string{fragments}); got != want {
			t.Errorf("%s: %q, want %q", program, got, want)
		}
	}
	write(`"font": {"face": "Consolas"}`)
	if got := handoverFace(`C:\Other\crude.exe`, []string{settings}, []string{fragments}); got != "Consolas" {
		t.Errorf("profiles.defaults: %q", got)
	}
	files := terminalSettingsFiles(`C:\Local`)
	if got := terminalPackage(files, "Microsoft.WindowsTerminalPreview"); got[0] != files[1] || len(got) != len(files) || got[1] != files[0] {
		t.Errorf("settings of the default terminal: %q", got)
	}
	if got := terminalPackage(files, "Microsoft.WindowsTerminal"); got[0] != files[0] {
		t.Errorf("settings of the stable terminal: %q", got)
	}
}
