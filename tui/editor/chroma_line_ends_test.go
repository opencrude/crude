package editor

import (
	"strings"
	"testing"

	"github.com/alecthomas/chroma/v2"

	"crude/tui/theme"
)

// A file with Windows line ends has the colors of the same file without them.
func TestWindowsLineEndsKeepTheColorsOfAFence(t *testing.T) {
	source := "# Title\n\n```go\nfunc a() string { return \"x\" }\n```\n\nText **b**\n"
	kinds := func(source string) map[string]chroma.TokenType {
		t.Helper()
		e := NewPreview(theme.DefaultDark(), "a.md", source, 0)
		document, err := lexSyntax(t.Context(), e.syntaxLexer(), e.buf.snapshotText())
		if err != nil {
			t.Fatal(err)
		}
		found, at := map[string]chroma.TokenType{}, 0
		for _, span := range document.spans {
			found[strings.ReplaceAll(document.text[at:span.end], "\r\n", "\n")] = span.kind
			at = span.end
		}
		if at != len(document.text) {
			t.Fatalf("the colors end at %d of %d", at, len(document.text))
		}
		return found
	}
	want, got := kinds(source), kinds(strings.ReplaceAll(source, "\n", "\r\n"))
	if want["func"] != chroma.KeywordDeclaration {
		t.Fatalf("the fence has no Go colors: %v", want)
	}
	for text, kind := range want {
		if got[text] != kind {
			t.Errorf("%q has %v with Windows line ends, want %v", text, got[text], kind)
		}
	}
}
