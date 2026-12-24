package fileindex

import (
	"bytes"
	"testing"
)

func BenchmarkIndexShortRecords(b *testing.B) {
	data := bytes.Repeat([]byte("23 x\n"), (16<<20)/5)
	r := bytes.NewReader(data)
	b.SetBytes(int64(len(data)))
	for b.Loop() {
		batch, err := Scan(b.Context(), r, 0, r.Size(), *NewScanner(Plain))
		if err != nil || batch.Next.Lines != int64(len(data)/5) {
			b.Fatal(err)
		}
	}
}

func TestScanAtPageAndBatchBoundaries(t *testing.T) {
	for _, syntax := range []Syntax{Plain, Markdown, Typst} {
		data := bytes.Repeat([]byte("a"), 16*PageSize+7)
		copy(data[PageSize-2:], "\n\n# Part\n\n")
		copy(data[len(data)-10:], "\n\n# End\n\n")
		r := bytes.NewReader(data)
		state := NewScanner(syntax)
		var prev int64 = -1
		for off := int64(0); off < r.Size(); {
			batch, err := Scan(t.Context(), r, off, r.Size(), *state)
			if err != nil {
				t.Fatal(err)
			}
			for _, p := range batch.Points {
				if p.Offset <= prev || p.Offset > 0 && data[p.Offset-1] != '\n' || p.Line != int64(bytes.Count(data[:p.Offset], []byte("\n"))) {
					t.Fatalf("bad point %+v", p)
				}
				prev = p.Offset
			}
			for _, n := range batch.Ends {
				off = min(r.Size(), off+PageSize)
				if n != int64(bytes.Count(data[:off], []byte("\n"))) {
					t.Fatal("wrong line count")
				}
			}
			state = &batch.Next
		}
		if prev < 16*PageSize-3 {
			t.Fatalf("lost distant checkpoint: %d", prev)
		}
	}
}

func TestSearchCrossesPagesAndReverses(t *testing.T) {
	data := bytes.Repeat([]byte("."), 3*PageSize)
	copy(data[PageSize-2:], "WoRd")
	copy(data[2*PageSize-1:], "WORD")
	for _, tc := range []struct {
		q           string
		back, exact bool
		want        int64
	}{{"word", false, false, PageSize - 2}, {"word", true, false, 2*PageSize - 1}, {"Word", false, false, PageSize - 2},
		{"Word", false, true, -1}, {"WORD", false, true, 2*PageSize - 1}} {
		got, err := Find(t.Context(), bytes.NewReader(data), 0, int64(len(data)), Search{Query: tc.q, Backward: tc.back, MatchCase: tc.exact, End: int64(len(data))})
		if err != nil || got != tc.want {
			t.Fatalf("%+v: %d %v", tc, got, err)
		}
	}
}

func TestWindowDefinitionsExcludeExamples(t *testing.T) {
	for _, tc := range []struct {
		syntax       Syntax
		source, want string
	}{
		{Markdown, "```\n[demo]: secret.md\n```\n\n[manual]: handbook.md\n", "handbook.md"},
		{Typst, "```\n#let demo = 2\n```\n\n#let scale = (\n  42\n)\n\n$scale$\n", "#let scale = (\n  42\n)"},
	} {
		data := []byte(tc.source)
		b, err := Scan(t.Context(), bytes.NewReader(data), 0, int64(len(data)), *NewScanner(tc.syntax))
		if err != nil {
			t.Fatal(err)
		}
		if len(b.Definitions) != 1 || b.Definitions[0].Rule+b.Definitions[0].Destination != tc.want {
			t.Fatalf("definitions: %+v", b.Definitions)
		}
	}
}
