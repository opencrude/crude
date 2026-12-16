package pdfdoc

import (
	"errors"
	"testing"
)

func find(t *testing.T, q Query, text string) []string {
	t.Helper()
	m, err := Compile(q)
	if err != nil {
		t.Fatalf("Compile(%+v): %v", q, err)
	}
	runes := []rune(text)
	var out []string
	for _, s := range m.Find(runes) {
		out = append(out, string(runes[s.Start:s.End]))
	}
	return out
}

func same(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestFindNormalizesPDFText(t *testing.T) {
	cases := []struct {
		name string
		q    Query
		text string
		want []string
	}{
		{"case", Query{Text: "hello"}, "Hello HELLO hello", []string{"Hello", "HELLO", "hello"}},
		{"case sensitive", Query{Text: "Hello", CaseSensitive: true}, "Hello HELLO hello", []string{"Hello"}},
		{"line break", Query{Text: "brown fox"}, "the brown\r\nfox jumps", []string{"brown\r\nfox"}},
		{"hyphenated", Query{Text: "information"}, "infor-\r\nmation age", []string{"infor-\r\nmation"}},
		{"soft hyphen", Query{Text: "sunlight"}, "sun\u00adlight", []string{"sun\u00adlight"}},
		{"ligature", Query{Text: "office"}, "the oﬃce", []string{"oﬃce"}},
		{"ligature in query", Query{Text: "oﬃce"}, "the office", []string{"office"}},
		{"quotes", Query{Text: "it's"}, "it’s here", []string{"it’s"}},
		{"dashes", Query{Text: "1-2"}, "pages 1–2", []string{"1–2"}},
		{"spaces", Query{Text: "a  b"}, "a \t b", []string{"a \t b"}},
		{"whole word", Query{Text: "cat", WholeWord: true}, "cat concat cats cat.", []string{"cat", "cat"}},
		{"overlap", Query{Text: "aa"}, "aaaa", []string{"aa", "aa"}},
		{"regex", Query{Text: `p\w+e`, Regex: true}, "page Pile pure", []string{"page", "Pile", "pure"}},
		{"regex case", Query{Text: `P\w+e`, Regex: true, CaseSensitive: true}, "page Pile", []string{"Pile"}},
		{"regex across lines", Query{Text: `brown fox`, Regex: true}, "brown\r\nfox", []string{"brown\r\nfox"}},
		{"unicode", Query{Text: "straße"}, "STRASSE Straße", []string{"Straße"}},
		{"none", Query{Text: "zebra"}, "no animals", nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := find(t, c.q, c.text); !same(got, c.want) {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

func TestCompileRejects(t *testing.T) {
	if _, err := Compile(Query{Text: "   "}); !errors.Is(err, ErrEmptyQuery) {
		t.Errorf("blank: %v", err)
	}
	if _, err := Compile(Query{Text: "(", Regex: true}); err == nil {
		t.Error("bad pattern compiled")
	}
}

func TestFindStopsAtLimit(t *testing.T) {
	text := make([]rune, MaxPageMatches*3)
	for i := range text {
		text[i] = 'x'
	}
	m, _ := Compile(Query{Text: "x"})
	if n := len(m.Find(text)); n != MaxPageMatches {
		t.Fatalf("matches = %d", n)
	}
}

func FuzzFind(f *testing.F) {
	f.Add("infor-\r\nmation oﬃce", "office", false, false, false)
	f.Add("aaaa", "aa", true, true, false)
	f.Add("x.y", `\w+`, false, false, true)
	f.Fuzz(func(t *testing.T, text, query string, caseSensitive, whole, regex bool) {
		m, err := Compile(Query{Text: query, CaseSensitive: caseSensitive, WholeWord: whole, Regex: regex})
		if err != nil {
			return
		}
		runes := []rune(text)
		last := 0
		for _, s := range m.Find(runes) {
			if s.Start < last || s.End <= s.Start || s.End > len(runes) {
				t.Fatalf("bad span %+v after %d in %d runes", s, last, len(runes))
			}
			last = s.Start
		}
	})
}

func BenchmarkFindPage(b *testing.B) {
	var text []rune
	for range 60 {
		text = append(text, []rune("The quick brown fox jumps over the lazy dog, and the oﬃce is closed.\r\n")...)
	}
	m, _ := Compile(Query{Text: "lazy dog"})
	b.ResetTimer()
	for range b.N {
		m.Find(text)
	}
}
