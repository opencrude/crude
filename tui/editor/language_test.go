package editor

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/alecthomas/chroma/v2/lexers"

	"crude/tui/theme"
	"crude/types/setting"
)

func openLanguageFile(t *testing.T, name, text string) (*Editor, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	e := New(theme.DefaultDark())
	if err := e.Open(path); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeSyntax(e) })
	return e, path
}

// A file whose name selects no language is highlighted as the language the
// user chose, in every linked view; its editing facts follow the choice, and
// Plain text or Automatic undo it.
func TestLanguageChoiceHighlightsTheFileInEveryView(t *testing.T) {
	e, path := openLanguageFile(t, "notes.txt", "def main():\n    return 1\n")
	if e.LanguageChoice() != "" || e.LanguageName() == "Python" {
		t.Fatalf("a text file starts as %q (choice %q)", e.LanguageName(), e.LanguageChoice())
	}
	plain := lineColors(t, e, "def main():", 11)
	if line := e.commentStyleAt(0).line; slices.Contains(line, "#") {
		t.Fatal("a text file already comments with #")
	}

	view := e.NewLinkedView()
	choices := map[string]string{setting.FileLanguageKey(path): "python"}
	e.SetLanguageChoices(choices)
	for _, v := range []*Editor{e, view} {
		if v.LanguageName() != "Python" || v.LanguageChoice() != "python" {
			t.Fatalf("a view shows %q after the Python choice", v.LanguageName())
		}
	}
	python := lineColors(t, e, "def main():", 11)
	if python[0] == "" || slices.Equal(python, plain) {
		t.Fatalf("the Python choice did not color the keyword: %q", python)
	}
	if line := e.commentStyleAt(0).line; !slices.Equal(line, []string{"#"}) {
		t.Fatalf("Python comments with %q", line)
	}

	e.SetLanguageChoices(map[string]string{setting.FileLanguageKey(path): setting.PlainTextLanguage})
	if colors := lineColors(t, e, "def main():", 11); slices.ContainsFunc(colors, func(c string) bool { return c != "" }) {
		t.Fatalf("Plain text still colors the line: %q", colors)
	}
	e.SetLanguageChoices(nil)
	if e.LanguageChoice() != "" || e.LanguageName() != e.DetectedLanguageName() {
		t.Fatalf("Automatic shows %q", e.LanguageName())
	}
}

// A language with a linked grammar is parsed natively even when the file name
// selects another language, and the core's syntax for the path is not used.
func TestLanguageChoiceUsesTheNativeGrammar(t *testing.T) {
	e, path := openLanguageFile(t, "main.txt", "fn main() {}\n")
	e.SetLanguageChoices(map[string]string{setting.FileLanguageKey(path): "rust"})
	if language, native := e.nativeLanguage(); !native || language != "rust" {
		t.Fatal("the Rust choice has no native grammar")
	}
	if e.sharedSyntax() {
		t.Fatal("a .txt file chosen as Rust used the core's syntax for its path")
	}
	if colors := lineColors(t, e, "fn main() {}", 12); colors[0] == "" {
		t.Fatalf("the Rust choice did not color the keyword: %q", colors)
	}
}

// A document without a path keeps its choice while it is open.
func TestPathlessDocumentLanguageChoice(t *testing.T) {
	e := New(theme.DefaultDark())
	e.SetPathlessLanguage("go")
	if e.LanguageName() != "Go" {
		t.Fatalf("a pathless document shows %q", e.LanguageName())
	}
	e.SetLanguageChoices(map[string]string{"/elsewhere.txt": "python"})
	if e.LanguageName() != "Go" {
		t.Fatalf("another file's choice replaced the pathless choice: %q", e.LanguageName())
	}
}

func TestLanguageChoicesCoverBundledHighlighters(t *testing.T) {
	choices := SyntaxChoices()
	names := make(map[string]bool)
	for _, choice := range choices {
		key := strings.ToLower(choice.Name)
		if names[key] || SyntaxChoiceName(choice.ID) != choice.Name {
			t.Errorf("duplicate or unresolved choice %q (%s)", choice.Name, choice.ID)
		}
		names[key] = true
	}
	for _, lexer := range lexers.GlobalLexerRegistry.Lexers {
		if !plainLexer(lexer) && !names[strings.ToLower(lexer.Config().Name)] {
			t.Errorf("missing bundled lexer %q", lexer.Config().Name)
		}
	}
	t.Logf("%d selectable highlighters", len(choices))
}

func TestExplicitLexicalLanguageOverridesAutomaticNativeSyntax(t *testing.T) {
	line := "class Greeter"
	e, path := openLanguageFile(t, "note.go", line)
	key := setting.FileLanguageKey(path)
	e.SetLanguageChoices(map[string]string{key: "crystal"})
	if _, native := e.nativeLanguage(); e.LanguageName() != "Crystal" || native || e.sharedSyntax() {
		t.Fatal("the lexical choice left the path's native syntax in charge")
	}
	if colors := lineColors(t, e, line, len(line)); colors[0] == "" {
		t.Fatalf("Crystal keyword has no ink: %q", colors)
	}
	e.SetLanguageChoices(map[string]string{key: "no-such-language"})
	if e.LanguageChoice() != "" || e.LanguageName() != "Go" || !e.sharedSyntax() {
		t.Fatal("an unsupported choice did not return to Automatic")
	}
}

func TestAutomaticLanguageChangesWithHeaderEditAndUndo(t *testing.T) {
	const declaration = "int greet(void);"
	e, _ := openLanguageFile(t, "Greeter.h", declaration+"\n")
	if e.LanguageName() != "C" {
		t.Fatalf("ordinary header selected %s", e.LanguageName())
	}
	const directive = "#import <Foundation/Foundation.h>"
	e.insertText(directive + "\n")
	if e.LanguageName() != "Objective-C" {
		t.Fatalf("adding Objective-C source selected %s", e.LanguageName())
	}
	settleSyntax(t, e)
	e.ensureChromaColors(0, 1)
	if colors := e.lineColorMap(0); len(colors) == 0 || colors[0] == "" {
		t.Fatal("the Objective-C import directive has no ink")
	}
	e.Undo()
	if e.LanguageName() != "C" || e.LineText(0) != declaration {
		t.Fatal("undo did not restore the C header and its language")
	}
}
