package rendering

import (
	"slices"
	"strings"
	"testing"
)

func TestWordWrapPreservesWordAndGraphemeBoundaries(t *testing.T) {
	for _, test := range []struct {
		text  string
		width int
		want  []string
	}{
		{"one two three", 8, []string{"one two", "three"}},
		{"abc   def", 4, []string{"abc", "def"}},
		{"  alpha beta", 8, []string{"  alpha", "beta"}},
		{"abcdefghij", 3, []string{"abc", "def", "ghi", "j"}},
		{"你好世界", 4, []string{"你好", "世界"}},
		{"éé 👩‍💻!", 3, []string{"éé", "👩‍💻!"}},
		{"", 3, []string{""}},
	} {
		got := WordWrap(test.text, test.width)
		if strings.Join(got, "|") != strings.Join(test.want, "|") {
			t.Errorf("WordWrap(%q,%d) = %#v, want %#v", test.text, test.width, got, test.want)
		}
	}
}

func TestWordWrapVeryLongSourceHasNoMissingTail(t *testing.T) {
	source := strings.Repeat("word ", 40000) + "TAIL"
	rows := WordWrap(source, 31)
	if len(rows) < 1000 || rows[len(rows)-1] != "TAIL" && !strings.HasSuffix(rows[len(rows)-1], "TAIL") {
		t.Fatal("long source lost its final text")
	}
	if strings.Join(strings.Fields(strings.Join(rows, " ")), " ") != strings.Join(strings.Fields(source), " ") {
		t.Fatal("wrapping lost or duplicated source words")
	}
}

func TestWordWrapRuneRangesMatchWordWrapBoundaries(t *testing.T) {
	cases := []struct {
		text  string
		width int
	}{
		{"", 3},
		{"one two three", 8},
		{"abc   def", 4},
		{"  alpha beta", 8},
		{"abcdefghij", 3},
		{"你好世界", 4},
		{"éé 👩‍💻!", 3},
		{strings.Repeat("word ", 400), 31},
		{strings.Repeat(" ", 40), 5},
		{"a\tb\tc", 3},
		{"trailing space ", 6},
		{"\x1b[31mred\x1b[0m text", 4},
		{"a\x1b[1mbold\x1b[0m c", 3},
	}
	// Deterministic pseudo-random word/space lines catch boundary differences
	// between the single-pass walk and WordWrap's own segment loop.
	seed := uint64(1)
	for range 200 {
		var line strings.Builder
		for range 60 {
			seed = seed*6364136223846793005 + 1442695040888963407
			switch seed % 5 {
			case 0:
				line.WriteString(" ")
			case 1:
				line.WriteString("ab")
			default:
				line.WriteString("word")
			}
		}
		cases = append(cases, struct {
			text  string
			width int
		}{line.String(), 1 + int(seed%20)})
	}

	for _, tc := range cases {
		runes := []rune(tc.text)
		segs := WordWrap(tc.text, tc.width)
		ranges := WordWrapRuneRows(runes, tc.width, nil)
		if len(ranges) != len(segs) {
			t.Fatalf("WordWrapRuneRows(%q,%d) returned %d ranges for %d segments",
				tc.text, tc.width, len(ranges), len(segs))
		}
		for i, seg := range segs {
			segRunes := []rune(seg)
			start := ranges[i].Start
			if start < 0 || ranges[i].End != start+len(segRunes) || ranges[i].End > len(runes) || string(runes[start:start+len(segRunes)]) != seg {
				t.Fatalf("segment %d of %q at width %d starts at %d, want the runes of %q",
					i, tc.text, tc.width, start, seg)
			}
			if got, want := ranges[i].Cells, VisibleWidth(seg); got != want {
				t.Fatalf("segment %q: width %d, want %d", seg, got, want)
			}
		}
	}
}

func BenchmarkWordWrapLong(b *testing.B) {
	source := strings.Repeat("A very long question about deployment choices and safe defaults. ", 1024)
	for b.Loop() {
		_ = WordWrap(source, 47)
	}
}

func BenchmarkNarrowWrapRanges(b *testing.B) {
	src := strings.Repeat("x", 64<<10)
	b.ReportAllocs()
	for b.Loop() {
		WordWrapRanges(src, 1)
	}
}

func TestWordWrapWindow(t *testing.T) {
	for _, s := range []string{"", "  abc  def ", "a  👩‍💻é שלום 界", "a\x1b[0mbc d", strings.Repeat("x y", 50)} {
		for width := 1; width <= 12; width++ {
			rows := WordWrapRanges(s, width)
			for _, limit := range []int{1, 2, 5, len(rows)} {
				for _, tail := range []bool{false, true} {
					got, cut := WordWrapWindow(s, width, limit, tail)
					want := rows[:min(limit, len(rows))]
					if tail {
						want = rows[len(rows)-len(want):]
					}
					if !slices.Equal(got, want) || cut != (len(rows) > limit) {
						t.Fatalf("%q at %d, limit %d, tail %t: got %v, cut %t; want %v", s, width, limit, tail, got, cut, want)
					}
				}
			}
		}
	}
}

func FuzzWordWrapWindow(f *testing.F) {
	for _, s := range []string{"", " \t ", "  👩‍💻é שלום 界", "a\x1b[0mbc d", strings.Repeat("x y", 50)} {
		f.Add(s, uint8(3), uint8(2))
	}
	f.Add("\xd8\xc10\xde0", uint8(3), uint8(2))
	f.Fuzz(func(t *testing.T, text string, widthByte, limitByte uint8) {
		width, limit := int(widthByte)+1, int(limitByte)+1
		lines := WordWrap(text, width)
		rows := WordWrapRanges(text, width)
		if len(rows) != len(lines) {
			t.Fatalf("got %d ranges for %d lines", len(rows), len(lines))
		}
		previous := 0
		for i, r := range rows {
			if r.Start < previous || r.End < r.Start || r.End > len(text) || strings.Trim(text[previous:r.Start], " ") != "" {
				t.Fatalf("invalid source range after %d: %+v", previous, r)
			}
			if text[r.Start:r.End] != lines[i] {
				t.Fatal("source range differs from painted text")
			}
			previous = r.End
		}
		if strings.Trim(text[previous:], " ") != "" {
			t.Fatal("lost the end of the line")
		}
		for _, tail := range []bool{false, true} {
			got, cut := WordWrapWindow(text, width, limit, tail)
			start := 0
			if tail {
				start = max(0, len(rows)-limit)
			}
			if !slices.Equal(got, rows[start:min(len(rows), start+limit)]) || cut != (len(rows) > limit) {
				t.Fatalf("incorrect window at width %d, limit %d, tail %t", width, limit, tail)
			}
		}
	})
}

func TestWordWrapRangesRetainRepeatedTextAndUnicodeOffsets(t *testing.T) {
	source := "  alpha   alpha 界 é"
	want := []WrapRange{{0, 7}, {10, 15}, {16, len(source)}}
	got := WordWrapRanges(source, 8)
	if len(got) != len(want) {
		t.Fatalf("source segments=%v", got)
	}
	for i, r := range got {
		if r != want[i] {
			t.Fatalf("segment %d=%v want %v", i, r, want[i])
		}
	}
	emoji := "👩‍💻"
	got = WordWrapRanges(emoji+emoji, 2)
	if len(got) != 2 || got[0] != (WrapRange{0, len(emoji)}) || got[1] != (WrapRange{len(emoji), 2 * len(emoji)}) {
		t.Fatalf("grapheme offsets=%v", got)
	}
}
