package syntax

import (
	"strings"
	"testing"

	"crude/types/syntaxdata"
	ts "github.com/tree-sitter/go-tree-sitter"
)

func TestTagClosingOnlyEditsNativeOpenTags(t *testing.T) {
	for _, tc := range []struct {
		id          syntaxdata.LanguageID
		input, want string
	}{
		{"html", "<section>|", "</section>"},
		{"html", "<section>|</section>", ""},
		{"html", "<IMG src='photo.png'>|", ""},
		{"html", "<!-- <section>| -->", ""},
		{"xml", "<Root>|", "</Root>"},
		{"xml", "<Root/>|", ""},
		{TSX, "const page = <Card>|", "</Card>"},
		{TSX, "const math = 3 >| 2", ""},
		{JavaScript, "const left = '<Card>|';", ""},
	} {
		t.Run(string(tc.id)+"/"+tc.input, func(t *testing.T) {
			before, after, _ := strings.Cut(tc.input, "|")
			got, err := ClosingTag(t.Context(), tc.id, []byte(before+after), len(before))
			if err != nil || got != tc.want {
				t.Fatalf("closing suffix %q, want %q (%v)", got, tc.want, err)
			}
		})
	}
}

func TestTagSlashAndLinkedNamesUseTheSameNativePairs(t *testing.T) {
	open := "<outer><inner></inner><"
	suffix, err := CompleteTagSlash(t.Context(), "html", []byte(open), len(open))
	if err != nil || suffix != "outer>" {
		t.Fatalf("slash completion %q: %v", suffix, err)
	}
	source := "<outer><inner></inner></outer>"
	own, mate, ok, err := TagNameMate(t.Context(), "html", []byte(source), 9, 11)
	if err != nil || !ok || source[own.Start:own.End] != "inner" || source[mate.Start:mate.End] != "inner" || mate.Start <= own.Start {
		t.Fatalf("linked pair %+v %+v %t %v", own, mate, ok, err)
	}
}

func TestTagProfilesCompileAgainstPinnedGrammars(t *testing.T) {
	profiles, err := tagProfiles()
	if err != nil {
		t.Fatal(err)
	}
	for id, rule := range profiles {
		g, err := bundled(id)
		if err != nil {
			t.Fatal(id, err)
		}
		names := append([]string{rule.Start, rule.End, rule.Element}, rule.Names...)
		for _, kind := range names {
			query, err := ts.NewQuery(g.language, "("+kind+") @tag")
			if err != nil {
				t.Errorf("%s: %s is not in the pinned grammar: %v", id, kind, err)
				continue
			}
			query.Close()
		}
	}
}
