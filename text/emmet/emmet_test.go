package emmet

import (
	"errors"
	"strings"
	"testing"

	"crude/text/snippet"
)

func TestEmbeddedExpansionMatchesUpstream(t *testing.T) {
	if err := VerifyBundle(); err != nil {
		t.Fatal(err)
	}
	engine := new(Engine)
	t.Cleanup(engine.Close)
	for _, test := range []struct{ typ, syntax, abbr, want string }{
		{"markup", "html", "ul>li*3", "<ul>\n\t<li></li>\n\t<li></li>\n\t<li></li>\n</ul>"},
		{"markup", "html", "a:link", `<a href="http://"></a>`},
		{"markup", "xml", "root>item[id=x]", "<root>\n\t<item id=\"x\"></item>\n</root>"},
		{"stylesheet", "css", "m10-20", "margin: 10px 20px;"},
		{"stylesheet", "css", "df", "display: flex;"},
		{"stylesheet", "scss", "m0-a", "margin: 0 auto;"},
		{"stylesheet", "less", "p10", "padding: 10px;"},
	} {
		t.Run(test.syntax+"/"+test.abbr, func(t *testing.T) {
			got, err := engine.Expand(t.Context(), Request{Type: test.typ, Syntax: test.syntax, Line: test.abbr, Cursor: len(test.abbr), Indent: "\t", Newline: "\n"})
			if err != nil {
				t.Fatal(err)
			}
			if got.Text != test.want || got.Start != 0 || got.End != len(test.abbr) {
				t.Fatalf("expansion = %+v, want %q", got, test.want)
			}
			if got.Snippet != nil {
				if err := snippet.Validate(got.Text, got.Snippet); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestEmbeddedExpansionKeepsByteRangesFieldsAndWrap(t *testing.T) {
	engine := new(Engine)
	t.Cleanup(engine.Close)
	line := "😊 !"
	boilerplate, err := engine.Expand(t.Context(), Request{Type: "markup", Syntax: "html", Line: line, Cursor: len(line), Indent: "  ", Newline: "\r\n"})
	if err != nil {
		t.Fatal(err)
	}
	if boilerplate.Start != len("😊 ") || boilerplate.End != len(line) || !strings.HasPrefix(boilerplate.Text, "<!DOCTYPE html>\r\n") || boilerplate.Snippet == nil || len(boilerplate.Snippet.Occurrences) < 2 {
		t.Fatalf("boilerplate = %+v", boilerplate)
	}
	wrapped, err := engine.Expand(t.Context(), Request{Type: "markup", Syntax: "html", Abbreviation: "p", Selection: "café", Indent: "  ", Newline: "\n"})
	if err != nil || wrapped.Text != "<p>café</p>" {
		t.Fatalf("wrap = %+v: %v", wrapped, err)
	}
}

func TestEmbeddedExpansionRejectsHugeRepetition(t *testing.T) {
	engine := new(Engine)
	t.Cleanup(engine.Close)
	request := Request{Type: "markup", Syntax: "html", Abbreviation: "(p*1000000000)*1000000000", Indent: "\t", Newline: "\n"}
	if _, err := engine.Expand(t.Context(), request); err == nil {
		t.Fatal("unbounded abbreviation was accepted")
	}
	request.Abbreviation = ""
	if _, err := engine.Expand(t.Context(), request); !errors.Is(err, ErrNoAbbreviation) {
		t.Fatalf("empty abbreviation: %v", err)
	}
}

func BenchmarkEmbeddedExpansionColdStylesheet(b *testing.B) {
	request := Request{Type: "stylesheet", Syntax: "css", Line: "m10-20", Cursor: 6, Indent: "\t", Newline: "\n"}
	b.ReportAllocs()
	for b.Loop() {
		var engine Engine
		got, err := engine.Expand(b.Context(), request)
		engine.Close()
		if err != nil || got.Text != "margin: 10px 20px;" {
			b.Fatalf("cold stylesheet = %q: %v", got.Text, err)
		}
	}
}
