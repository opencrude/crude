package textsearch

import (
	"math/rand"
	"reflect"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"unicode"
)

func TestWholeWordRegexBoundedSearch(t *testing.T) {
	m, err := Compile(`(x)`, Options{Regex: true, WholeWord: true})
	if err != nil {
		t.Fatal(err)
	}
	text := "x " + strings.Repeat("x", 128<<10) + " x x"
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	hits := m.FindAll(text, 1)
	runtime.ReadMemStats(&after)
	if len(hits) != 1 || hits[0].Start != 0 || hits[0].End != 1 {
		t.Fatalf("lost first whole word: %+v", hits)
	}
	if allocated := after.TotalAlloc - before.TotalAlloc; allocated > 2<<20 {
		t.Fatalf("one whole word allocated %d bytes", allocated)
	}
}

func TestAutomaticRegexRetainsLineContext(t *testing.T) {
	m, err := CompileAutomatic(`^x`)
	if err != nil {
		t.Fatal(err)
	}
	if hits := m.FindAll("xxx\nx", 0); len(hits) != 2 || hits[1].Start != 4 {
		t.Fatalf("anchor moved past a previous hit: %+v", hits)
	}
}

func TestBoundedExpansionMatchesEditor(t *testing.T) {
	m, err := Compile(`(?P<word>\w+)(z)?`, Options{Regex: true})
	if err != nil {
		t.Fatal(err)
	}
	const text = "hello"
	hit := m.FindAll(text, 1)[0]
	for _, replacement := range []string{"${word}:$1st", "$1$$$1", "$$1$", "$0$2", "$x${missing}", "$a$1b$", "${$1}", "$$$$", "${word}"} {
		want := ">" + m.Expand(text, hit, replacement)
		if got, ok := m.AppendExpansion([]byte(">"), text, hit, replacement, len(want)); !ok || string(got) != want {
			t.Errorf("%q: got %q, want %q", replacement, got, want)
		}
		if _, ok := m.AppendExpansion([]byte(">"), text, hit, replacement, len(want)-1); ok {
			t.Errorf("%q exceeded the available output bytes", replacement)
		}
	}
}

func TestWholeWordRegexKeepsOriginalContext(t *testing.T) {
	for _, query := range []string{`^`, `$`, `\b`, `\A`, `x*`, `(\w+)|(\s)`, `\b(x+)`, `^x|x$`, `(?:^|$)|x+`, `(?:\B|x)+`, `(?s:.)`} {
		m, err := Compile(query, Options{Regex: true, WholeWord: true})
		if err != nil {
			t.Fatal(err)
		}
		for _, text := range []string{"", "\nx xx\nx\n", "a x xx ba\n", "é xx xx́ 界\n", "x\n\n\nx", " x!\xff x"} {
			var want []Match
			for _, indices := range m.re.FindAllStringSubmatchIndex(text, -1) {
				if wholeWord(text, indices[0], indices[1]) {
					want = append(want, Match{Start: indices[0], End: indices[1], Indices: indices})
				}
			}
			if got := m.FindAll(text, 50); !reflect.DeepEqual(got, want) {
				t.Fatalf("%q in %q: %+v, want %+v", query, text, got, want)
			}
		}
	}
}

func TestLiteralSearchPreservesEverySimpleFoldPair(t *testing.T) {
	for r := rune(0); r <= unicode.MaxRune; r++ {
		fold := unicode.SimpleFold(r)
		if fold == r {
			continue
		}
		matcher, err := Compile(string(fold), Options{})
		if err != nil {
			t.Fatal(err)
		}
		text := string(r)
		got := matcher.FindAll(text, 1)
		if len(got) != 1 || got[0].Start != 0 || got[0].End != len(text) {
			t.Fatalf("fold U+%04X/U+%04X: %+v", r, fold, got)
		}
	}
}

func TestLiteralSearchMatchesUnicodeRegexpSemantics(t *testing.T) {
	rng := rand.New(rand.NewSource(17))
	alphabet := []rune("aAkKsSİıKſé界 _-\n.")
	texts := []string{"İ foo KELVIN ſample", "FOO foo_food foo\nfoo", "é foo éfoo 界foo", "\xff foo \ufffd"}
	for range 100 {
		text := make([]rune, 80)
		for i := range text {
			text[i] = alphabet[rng.Intn(len(alphabet))]
		}
		texts = append(texts, string(text))
	}
	for _, query := range []string{"foo", "k", "s", "i", "a", " _", "\n", ".", "é", "界", "\ufffd"} {
		for _, caseSensitive := range []bool{false, true} {
			for _, wholeWord := range []bool{false, true} {
				opts := Options{CaseSensitive: caseSensitive, WholeWord: wholeWord}
				literal, err := Compile(query, opts)
				if err != nil {
					t.Fatal(err)
				}
				opts.Regex = true
				oracle, err := Compile(regexp.QuoteMeta(query), opts)
				if err != nil {
					t.Fatal(err)
				}
				for _, text := range texts {
					for _, limit := range []int{0, 1, 3} {
						got, want := literal.FindAll(text, limit), oracle.FindAll(text, limit)
						if !reflect.DeepEqual(got, want) {
							t.Fatalf("%q in %q options=%+v limit=%d: got %+v, want %+v", query, text, opts, limit, got, want)
						}
					}
				}
			}
		}
	}
}

func TestExactSourceMatches(t *testing.T) {
	for _, tc := range []struct {
		query, text string
		opts        Options
		want        [][2]int
	}{
		{"foo", "foo foo", Options{}, [][2]int{{0, 3}, {4, 7}}},
		{" foo ", "foo  foo x", Options{}, [][2]int{{4, 9}}},
		{"kelvin", "KELVIN kelvin", Options{}, [][2]int{{0, 8}, {9, 15}}},
		{"x", "é xé éx x", Options{WholeWord: true}, [][2]int{{12, 13}}},
		{"^", "ab\ncd", Options{Regex: true}, [][2]int{{0, 0}, {3, 3}}},
	} {
		m, err := Compile(tc.query, tc.opts)
		if err != nil {
			t.Fatal(err)
		}
		got := m.FindAll(tc.text, 0)
		if len(got) != len(tc.want) {
			t.Fatalf("%q in %q: %+v", tc.query, tc.text, got)
		}
		for i, w := range tc.want {
			if got[i].Start != w[0] || got[i].End != w[1] {
				t.Fatalf("%q match %d: %+v want %v", tc.query, i, got[i], w)
			}
		}
	}
}

func TestRegexExpansionUsesOriginalContext(t *testing.T) {
	m, err := Compile(`(?P<word>foo)(\d+)`, Options{Regex: true})
	if err != nil {
		t.Fatal(err)
	}
	text := "foo12 foo34"
	hits := m.FindAll(text, 0)
	if len(hits) != 2 {
		t.Fatal(hits)
	}
	if got := m.Expand(text, hits[1], `${word}:$2:$$`); got != "foo:34:$" {
		t.Fatal(got)
	}
	anchor, _ := Compile(`^`, Options{Regex: true})
	hits = anchor.FindAll("ab\ncd", 0)
	if got := anchor.Expand("ab\ncd", hits[1], "> "); got != "> " {
		t.Fatal(got)
	}
	literal, _ := Compile("foo", Options{})
	if got := literal.Expand("foo", literal.FindAll("foo", 1)[0], "$1"); got != "$1" {
		t.Fatal(got)
	}
	if _, err := Compile("[", Options{Regex: true}); err == nil {
		t.Fatal("invalid regex accepted")
	}
}

func TestIndexSpansAndExpansion(t *testing.T) {
	for _, tc := range []struct{ query, source string }{
		{`^(\w*)|(\b)|(\B)`, "aé word\na\n\n界 x"},
		{`(\A)|(?P<word>k)|(\b\w+)$`, "Kk\nK K\nk\n"},
		{`(x*)`, "éxxxxx中x\nx"},
		{`(x)|(z+)`, strings.Repeat("x", 300) + strings.Repeat(".", 70<<10) + "x" + strings.Repeat("z", 70<<10) + strings.Repeat("x", 512)},
	} {
		m, err := Compile(tc.query, Options{Regex: true})
		if err != nil {
			t.Fatal(err)
		}
		index := m.Index(tc.source)
		full := m.FindAll(tc.source, 0)
		if index.Len() != len(full) || index.Len() == 0 {
			t.Fatalf("%q: got %d spans, want %d", tc.query, index.Len(), len(full))
		}
		for i, hit := range full {
			span := index.At(i)
			if span.Start != hit.Start || span.End != hit.End || span.Indices != nil {
				t.Fatalf("%q at %d: span %+v for hit %+v", tc.query, i, span, hit)
			}
			const template = "$0:$1st:$2:${word}:$$"
			want := m.Expand(tc.source, hit, template)
			if got := m.Expand(tc.source, span, template); got != want {
				t.Fatalf("%q at %d: expanded %q, want %q", tc.query, i, got, want)
			}
			if got, ok := m.AppendExpansion(nil, tc.source, span, template, len(want)); !ok || string(got) != want {
				t.Fatalf("%q at %d: bounded expansion differs", tc.query, i)
			}
		}
	}
}

func TestExpandNumberedGroupBeforeText(t *testing.T) {
	m, err := Compile(`(\w+)-(\w+)`, Options{Regex: true})
	if err != nil {
		t.Fatal(err)
	}
	const text = "left-right"
	hit := m.FindAll(text, 0)[0]
	for replacement, want := range map[string]string{"$2th_$1x": "rightth_leftx", "${2}a": "righta", "$$1": "$1", "$0!": "left-right!"} {
		if got := m.Expand(text, hit, replacement); got != want {
			t.Errorf("%q gave %q, want %q", replacement, got, want)
		}
	}
}

// FuzzStreamingMatches compares early exit, assertion context and capture
// offsets with the regexp package's whole-input enumeration.
func FuzzStreamingMatches(f *testing.F) {
	f.Add(`^|\b(\w+)`, "é a\nword!", "$1st", false, uint8(4))
	f.Add(`(?P<word>x*)`, "x x\n", "$$:${word}", true, uint8(12))
	f.Add(`\B|.`, "a\xffb", "$0$$$1", false, uint8(9))
	f.Fuzz(func(t *testing.T, pattern, text, template string, whole bool, n uint8) {
		if len(pattern) > 80 || len(text) > 512 || len(template) > 64 {
			t.Skip()
		}
		m, err := Compile(pattern, Options{Regex: true, WholeWord: whole})
		if err != nil || m.re == nil {
			return
		}
		limit := int(n%16) + 1
		var want []Match
		for _, at := range m.re.FindAllStringSubmatchIndex(text, -1) {
			if whole && !wholeWord(text, at[0], at[1]) {
				continue
			}
			want = append(want, Match{Start: at[0], End: at[1], Indices: at})
			if len(want) == limit {
				break
			}
		}
		got := m.FindAll(text, limit)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("matches %v; want %v", got, want)
		}
		index := m.Index(text)
		if min(index.Len(), limit) != len(want) {
			t.Fatalf("indexed %d hits, want %d up to %d", index.Len(), len(want), limit)
		}
		for i, hit := range got {
			expansion := m.Expand(text, hit, template)
			span := index.At(i)
			if span.Start != hit.Start || span.End != hit.End || m.Expand(text, span, template) != expansion {
				t.Fatalf("indexed span %v differs from %v", span, hit)
			}
			if out, ok := m.AppendExpansion(nil, text, hit, template, len(expansion)); !ok || string(out) != expansion {
				t.Fatalf("got %q; want %q", out, expansion)
			}
			if _, ok := m.AppendExpansion(nil, text, hit, template, len(expansion)-1); ok {
				t.Fatal("expansion exceeded its budget")
			}
		}
	})
}
