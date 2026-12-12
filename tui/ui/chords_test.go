package ui

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/theme"
)

func withKeyboardProfile(t *testing.T, profile KeyboardProfile) {
	t.Helper()
	previous := CurrentKeyboardProfile()
	SetKeyboardProfile(profile)
	t.Cleanup(func() { SetKeyboardProfile(previous) })
}

// Every caption names a chord the matcher accepts and the terminal delivers:
// tmux and legacy terminals send Ctrl+Enter and Shift+Enter as plain Enter,
// and Windows Terminal consumes Alt+Enter for fullscreen.
func TestChordLabelsNameDeliverableKeys(t *testing.T) {
	cases := []struct {
		name    string
		profile KeyboardProfile
		want    map[string]string
	}{
		{"tmux/legacy unix", KeyboardProfile{}, map[string]string{
			CommitChord: "Alt+Enter", CodeActionsChord: "Alt+Enter", NewlineChord: "Alt+Enter", PreviousMatchChord: "Shift+F3", ReplaceAllChord: "Alt+Enter",
			RunCellChord: "Alt+Enter",
		}},
		{"windows console", DetectKeyboardProfile("windows", func(string) string { return "" }), map[string]string{
			CommitChord: "Ctrl+Enter", CodeActionsChord: "Ctrl+Enter", NewlineChord: "Shift+Enter", PreviousMatchChord: "Shift+Enter", ReplaceAllChord: "Ctrl+Alt+Enter",
			RunCellChord: "Shift+Enter",
		}},
		{"kitty protocol", KeyboardProfile{ModifiedEnter: true}, map[string]string{
			CommitChord: "Ctrl+Enter", CodeActionsChord: "Ctrl+Enter", NewlineChord: "Shift+Enter", PreviousMatchChord: "Shift+Enter", ReplaceAllChord: "Ctrl+Alt+Enter",
		}},
		{"windows terminal hosting a unix shell", DetectKeyboardProfile("linux", func(k string) string {
			if k == "WT_SESSION" {
				return "1"
			}
			return ""
		}), map[string]string{
			CodeActionsChord: "Ctrl+Enter", NewlineChord: "Ctrl+J", RunCellChord: "Ctrl+J",
		}},
	}
	keys := map[string]tea.KeyPressMsg{
		"Alt+Enter":      {Code: tea.KeyEnter, Mod: tea.ModAlt},
		"Ctrl+Enter":     {Code: tea.KeyEnter, Mod: tea.ModCtrl},
		"Shift+Enter":    {Code: tea.KeyEnter, Mod: tea.ModShift},
		"Ctrl+J":         {Code: 'j', Mod: tea.ModCtrl},
		"Shift+F3":       {Code: tea.KeyF3, Mod: tea.ModShift},
		"Ctrl+Alt+Enter": {Code: tea.KeyEnter, Mod: tea.ModCtrl | tea.ModAlt},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withKeyboardProfile(t, tc.profile)
			for token, want := range tc.want {
				got := FormatShortcut(token)
				if got != want {
					t.Errorf("%s caption = %q, want %q", token, got, want)
				}
				if !MatchesShortcut(keys[got], token) {
					t.Errorf("%s caption %q is not accepted by its matcher", token, got)
				}
			}
		})
	}
}

// Without modified Enter, Shift+Enter arrives as a plain Enter, so Alt+Enter
// and Ctrl+J run a notebook cell instead. With it, only Shift+Enter does, and
// Alt+Enter keeps Jupyter's run-and-insert meaning.
func TestRunCellChordFollowsKeyboardProfile(t *testing.T) {
	alt := tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModAlt}
	ctrlJ := tea.KeyPressMsg{Code: 'j', Mod: tea.ModCtrl}
	shift := tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModShift}
	plain := tea.KeyPressMsg{Code: tea.KeyEnter}
	withKeyboardProfile(t, KeyboardProfile{})
	if !IsRunCellChord(alt) || !IsRunCellChord(ctrlJ) || !IsRunCellChord(shift) || IsRunCellChord(plain) {
		t.Fatal("legacy terminals must run a cell with Alt+Enter or Ctrl+J, never with plain Enter")
	}
	withKeyboardProfile(t, KeyboardProfile{ModifiedEnter: true})
	if IsRunCellChord(alt) || IsRunCellChord(ctrlJ) || !IsRunCellChord(shift) {
		t.Fatal("with modified Enter only Shift+Enter runs and selects the next cell")
	}
}

func TestNewlineAndCommitChordsStayDistinctFromEnter(t *testing.T) {
	plain := tea.KeyPressMsg{Code: tea.KeyEnter}
	if IsNewlineChord(plain) || IsCommitChord(plain) {
		t.Fatal("plain Enter must stay the send/newline key of its field")
	}
	if !IsNewlineChord(tea.KeyPressMsg{Code: 'j', Mod: tea.ModCtrl}) {
		t.Fatal("Ctrl+J (LF) must break the line in every terminal")
	}
	if IsNewlineChord(tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModCtrl}) {
		t.Fatal("Ctrl+Enter commits; it must not be a newline chord")
	}
	if IsCommitChord(tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModCtrl | tea.ModAlt}) {
		t.Fatal("Ctrl+Alt+Enter stays a distinct chord")
	}
}

func TestMatchesShortcutIsCaseInsensitive(t *testing.T) {
	if !MatchesShortcut(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl}, "Ctrl+S") {
		t.Fatal(`"Ctrl+S" shortcut must match ctrl+s`)
	}
}

// A keyboard profile change (the terminal answers the keyboard query after the
// bar was built) re-resolves button captions; key routing never changes.
func TestActionBarShortcutCaptionFollowsKeyboardProfile(t *testing.T) {
	withKeyboardProfile(t, KeyboardProfile{})
	bar := NewActionBar("bar", NewTokenSet(theme.DefaultDark()),
		ActionBarButton{Label: "Commit", Action: "commit", Shortcut: CommitChord, Enabled: true},
		ActionBarButton{Label: "Save", Action: "save", Shortcut: "Ctrl+S", Enabled: true},
	)
	host := NewHost(theme.DefaultDark(), bar)
	host.Resize(60, 1)
	host.Layout()
	if got := bar.ButtonLabelsForTest(); got[0] != "Commit (Alt+Enter)" || got[1] != "Save (Ctrl+S)" {
		t.Fatalf("labels = %q", got)
	}
	SetKeyboardProfile(KeyboardProfile{ModifiedEnter: true})
	host.Resize(61, 1)
	host.Layout()
	if got := bar.ButtonLabelsForTest(); got[0] != "Commit (Ctrl+Enter)" {
		t.Fatalf("label after profile change = %q", got[0])
	}
	host.Focus(bar.ID())
	for _, key := range []tea.KeyPressMsg{{Code: tea.KeyEnter, Mod: tea.ModCtrl}, {Code: tea.KeyEnter, Mod: tea.ModAlt}} {
		if res := host.Handle(key); res.Action == nil || res.Action.ID != "commit" {
			t.Fatalf("%s did not commit: %+v", key.String(), res.Action)
		}
	}
	if res := host.Handle(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl}); res.Action == nil || res.Action.ID != "save" {
		t.Fatalf(`"Ctrl+S" button did not fire on ctrl+s: %+v`, res.Action)
	}
}

// Captions for modified Enter come only from the chord tokens: a hard-coded
// "Ctrl+Enter"/"Alt+Enter"/"Shift+Enter" string names a key that some terminal
// does not deliver. Key-matching code compares Bubble Tea key strings in
// switch cases, which the scan allows.
func TestNoHardCodedModifiedEnterCaptions(t *testing.T) {
	caption := regexp.MustCompile(`(?i)(ctrl|alt|shift)\+(alt\+)?enter`)
	root := filepath.Join("..")
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") ||
			filepath.Base(path) == "chords.go" {
			return nil
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		matchKeys := map[*ast.BasicLit]bool{}
		ast.Inspect(file, func(n ast.Node) bool {
			if clause, ok := n.(*ast.CaseClause); ok {
				for _, expr := range clause.List {
					if lit, ok := expr.(*ast.BasicLit); ok {
						matchKeys[lit] = true
					}
				}
			}
			return true
		})
		ast.Inspect(file, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING || matchKeys[lit] {
				return true
			}
			value, _ := strconv.Unquote(lit.Value)
			if caption.MatchString(value) {
				t.Errorf("%s: hard-coded modified-Enter caption %q; use a chord token (ui.CommitChord, ui.NewlineChord, …) with FormatShortcut", fset.Position(lit.Pos()), value)
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestNormalizeKeyMsgKeepsShortcutsOnEveryLayout(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   tea.KeyPressMsg
		want string
	}{
		// Ghostty with Num Lock on reports the lock on every modified key.
		{"num lock", tea.KeyPressMsg{Code: 'k', Mod: tea.ModCtrl | tea.ModNumLock}, "ctrl+k"},
		{"caps lock", tea.KeyPressMsg{Code: 'f', Mod: tea.ModCtrl | tea.ModCapsLock}, "ctrl+f"},
		// A Persian layout reports the Persian letter and the US key.
		{"persian ctrl+a", tea.KeyPressMsg{Code: 'ش', BaseCode: 'a', Mod: tea.ModCtrl}, "ctrl+a"},
		{"russian ctrl+shift+c", tea.KeyPressMsg{Code: 'с', ShiftedCode: 'С', BaseCode: 'c', Mod: tea.ModCtrl | tea.ModShift}, "ctrl+shift+c"},
		{"persian alt+f", tea.KeyPressMsg{Code: 'ب', BaseCode: 'f', Mod: tea.ModAlt}, "alt+f"},
		// A Latin layout keeps the key the user pressed, not its US position.
		{"azerty ctrl+a", tea.KeyPressMsg{Code: 'a', BaseCode: 'q', Mod: tea.ModCtrl}, "ctrl+a"},
		// Typing text on any layout is never changed.
		{"persian text", tea.KeyPressMsg{Code: 'ش', Text: "ش", BaseCode: 'a'}, "ش"},
		{"shifted persian text", tea.KeyPressMsg{Code: 'ش', Text: "ؤ", ShiftedCode: 'ؤ', BaseCode: 'a', Mod: tea.ModShift}, "ؤ"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := NormalizeKeyMsg(tc.in).(tea.KeyPressMsg)
			if !ok {
				t.Fatalf("normalized message is not a key press")
			}
			if got.String() != tc.want {
				t.Fatalf("key = %q, want %q", got.String(), tc.want)
			}
			if got.Mod&lockModifiers != 0 || got.BaseCode != 0 {
				t.Fatalf("key kept lock or layout state: %+v", got)
			}
		})
	}
	release, ok := NormalizeKeyMsg(tea.KeyReleaseMsg{Code: 'ز', BaseCode: 'c', Mod: tea.ModCtrl | tea.ModNumLock}).(tea.KeyReleaseMsg)
	if !ok || release.String() != "ctrl+c" {
		t.Fatalf("release = %+v, want ctrl+c", release)
	}
	if copyKey := NormalizeKeyMsg(tea.KeyPressMsg{Code: 'ز', BaseCode: 'c', Mod: tea.ModCtrl}).(tea.KeyPressMsg); !IsCopyChord(copyKey) {
		t.Fatalf("Ctrl+C on a Persian layout is not copy: %+v", copyKey)
	}
	if !KeyboardEnhancements().ReportAlternateKeys {
		t.Fatal("the terminal is not asked for US-layout keys")
	}
}

// Kitty keyboard protocol terminals report keypad keys as separate keys.
// Numpad Enter must submit like Enter, Num Lock-off keypad arrows must move,
// and keypad digits must stay the digits the layout typed.
func TestNormalizeKeyMsgTreatsKeypadKeysAsMainKeys(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   tea.KeyPressMsg
		want tea.KeyPressMsg
	}{
		{"enter", tea.KeyPressMsg{Code: tea.KeyKpEnter}, tea.KeyPressMsg{Code: tea.KeyEnter}},
		{"enter with num lock", tea.KeyPressMsg{Code: tea.KeyKpEnter, BaseCode: tea.KeyKpEnter, Mod: tea.ModNumLock}, tea.KeyPressMsg{Code: tea.KeyEnter}},
		{"shift+enter", tea.KeyPressMsg{Code: tea.KeyKpEnter, Mod: tea.ModShift}, tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModShift}},
		{"ctrl+enter", tea.KeyPressMsg{Code: tea.KeyKpEnter, Mod: tea.ModCtrl}, tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModCtrl}},
		{"arrow", tea.KeyPressMsg{Code: tea.KeyKpLeft}, tea.KeyPressMsg{Code: tea.KeyLeft}},
		{"page down", tea.KeyPressMsg{Code: tea.KeyKpPgDown, Mod: tea.ModShift}, tea.KeyPressMsg{Code: tea.KeyPgDown, Mod: tea.ModShift}},
		{"delete", tea.KeyPressMsg{Code: tea.KeyKpDelete}, tea.KeyPressMsg{Code: tea.KeyDelete}},
		{"digit", tea.KeyPressMsg{Code: tea.KeyKp7, Text: "7"}, tea.KeyPressMsg{Code: '7', Text: "7"}},
		{"ctrl+digit", tea.KeyPressMsg{Code: tea.KeyKp1, Mod: tea.ModCtrl}, tea.KeyPressMsg{Code: '1', Mod: tea.ModCtrl}},
		{"layout decimal", tea.KeyPressMsg{Code: tea.KeyKpDecimal, Text: ","}, tea.KeyPressMsg{Code: ',', Text: ","}},
		{"plus", tea.KeyPressMsg{Code: tea.KeyKpPlus, Text: "+"}, tea.KeyPressMsg{Code: '+', Text: "+"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := NormalizeKeyMsg(tc.in).(tea.KeyPressMsg)
			if !ok {
				t.Fatal("normalized message is not a key press")
			}
			if tea.Key(got) != tea.Key(tc.want) || got.String() != tc.want.String() {
				t.Fatalf("key = %+v (%q), want %+v (%q)", tea.Key(got), got.String(), tea.Key(tc.want), tc.want.String())
			}
		})
	}
	release, ok := NormalizeKeyMsg(tea.KeyReleaseMsg{Code: tea.KeyKpEnter}).(tea.KeyReleaseMsg)
	if !ok || release.Code != tea.KeyEnter {
		t.Fatalf("release = %+v, want enter", release)
	}
	if !MatchesShortcut(NormalizeKeyMsg(tea.KeyPressMsg{Code: tea.KeyKpEnter, Mod: tea.ModCtrl}).(tea.KeyPressMsg), CommitChord) {
		t.Fatal("Ctrl+numpad Enter does not commit like Ctrl+Enter")
	}
}

func TestNormalizeKeyMsgDoesNotTurnAltGrTextIntoAnEditorShortcut(t *testing.T) {
	key := tea.KeyPressMsg{Code: 'ø', BaseCode: 'o', Text: "ø", Mod: tea.ModCtrl | tea.ModAlt}
	got := NormalizeKeyMsg(key).(tea.KeyPressMsg)
	if got.Text != "ø" || got.Code != 'ø' || MatchesShortcut(got, EditorLineBelowChord) {
		t.Fatalf("AltGr input became a shortcut: %+v", tea.Key(got))
	}
}
