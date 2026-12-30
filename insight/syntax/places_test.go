package syntax

import (
	"errors"
	"strings"
	"testing"

	"crude/insight/catalog"
	"crude/types/syntaxdata"
)

// The catalog and the queries are data: each name in them must lead somewhere.
func TestPlacesNameLinkedGrammarsAndKnownLanguages(t *testing.T) {
	if _, err := New(Go); errors.Is(err, ErrNoParser) {
		t.Skip("no parser in this build")
	}
	c := catalog.Current()
	for _, language := range c.Languages() {
		if !HasPlaces(language) {
			continue
		}
		if language.FrontMatter != "" {
			if _, ok := c.Language(language.FrontMatter); !ok {
				t.Errorf("%s: front matter language %q", language.ID, language.FrontMatter)
			}
		}
		if id := language.Places; id != "" && id != MarkdownPlaces && grammars[syntaxdata.LanguageID(id)].places == "" {
			t.Errorf("%s: grammar %q finds no places", language.ID, id)
		}
	}
	for id, spec := range grammars {
		if spec.places == "" {
			continue
		}
		session, err := New(id)
		if err != nil {
			t.Fatal(err)
		}
		for _, rule := range session.places.rules {
			if _, ok := c.Language(rule.language); rule.language != "" && !ok {
				t.Errorf("%s: a rule names the unknown language %q", id, rule.language)
			}
			if (rule.open == "") != (rule.close == "") {
				t.Errorf("%s: a rule has one mark of a pair", id)
			}
		}
		session.Close()
	}
}

func TestPlacesOfAPageInsideAnotherLanguage(t *testing.T) {
	session := newTestSession(t, "php")
	source := "<p>\n<?php $a = 1; ?>\n<script>\nlet b;\n</script>\n"
	result := parseTest(t, session, 1, source)
	at := func(text string) string {
		offset := uint32(strings.Index(source, text))
		for _, place := range result.Places {
			if place.Start <= offset && offset < place.End {
				return result.PlaceStyles[place.Style].Language
			}
		}
		return ""
	}
	for text, want := range map[string]string{"<p>": "html", "$a": "", "<script>": "html", "let b": "javascript", "</script>": "html"} {
		if got := at(text); got != want {
			t.Errorf("%s is in %q, want %q: %+v", text, got, want, result.Places)
		}
	}
}

func BenchmarkPlacesOfLargeJSX(b *testing.B) {
	var text strings.Builder
	text.WriteString("export const a = (\n<ul>\n")
	for range 3000 {
		text.WriteString("  <Item name=\"a\" icon={<Icon />} on={() => go(1)}>\n    words {value}\n  </Item>\n")
	}
	text.WriteString("</ul>\n);\n")
	source := []byte(text.String())
	b.SetBytes(int64(len(source)))
	for b.Loop() {
		session, err := New(TSX)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := session.Parse(b.Context(), 1, source); err != nil {
			b.Fatal(err)
		}
		session.Close()
	}
}
