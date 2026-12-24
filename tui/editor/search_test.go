package editor

import (
	"fmt"
	"strings"
	"testing"

	"crude/tui/cell"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"github.com/stretchr/testify/require"
)

func TestSearch_LiteralSubstring(t *testing.T) {
	th := theme.DefaultDark()
	ed := New(th)
	_ = ed.Open("") // no file; SetQuery uses internal buffer
	ed.buf.original = []byte("hello world hello")
	ed.buf.pieces = []piece{{buffer: originalBuffer, start: 0, length: len(ed.buf.original)}}
	ed.buf.invalidateCache()

	ed.SetQuery("hello")
	if got := ed.Search().MatchCount(); got != 2 {
		t.Fatalf("want 2 matches, got %d", got)
	}
	if got := ed.Search().matchAt(0).Start; got != (Position{Line: 0, Col: 0}) {
		t.Errorf("first match start = %v, want {0 0}", got)
	}
	if got := ed.Search().matchAt(1).Start; got != (Position{Line: 0, Col: 12}) {
		t.Errorf("second match start = %v, want {0 12}", got)
	}
}

func TestSearchUnicodeCaseFoldKeepsOriginalByteOffsets(t *testing.T) {
	ed := opsEditor(t, "unicode.txt", "Kelvin İST x éx")
	require.Equal(t, 1, ed.SetQuery("kelvin"))
	require.Equal(t, "Kelvin", ed.Search().matchAt(0).Matched)
	ed.SetReplace("temperature")
	ed.ReplaceCurrent()
	require.Equal(t, "temperature İST x éx", ed.Value())
	ed.Undo()
	require.Equal(t, "Kelvin İST x éx", ed.Value())
	require.Equal(t, 2, ed.SetQuery("x"), "a preceding UTF-8 case fold must not shift later matches")
	ed.SetReplace("z")
	ed.ReplaceAll()
	require.Equal(t, "Kelvin İST z éz", ed.Value())
}

func TestSearchReplaceCombiningMarkUsesSourceOffsets(t *testing.T) {
	ed := opsEditor(t, "unicode.txt", "éx éx")
	require.Equal(t, 2, ed.SetQuery("́"))
	ed.SetReplace("!")
	require.Equal(t, 2, ed.ReplaceAll())
	require.Equal(t, "e!x e!x", ed.Value())
	ed.Undo()
	require.Equal(t, "éx éx", ed.Value())
	ed.Redo()
	require.Equal(t, "e!x e!x", ed.Value())
}

func TestSearchReplaceAfterEditUndoDoesNotUseStaleRanges(t *testing.T) {
	ed := opsEditor(t, "search.txt", "foo end")
	ed.SetQuery("foo")
	ed.SetReplace("bar")
	ed.SetCursorPosition(0, 0)
	ed.InsertRune('X')
	ed.ReplaceCurrent()
	require.Equal(t, "Xbar end", ed.Value())
	ed.Undo()
	require.Equal(t, "Xfoo end", ed.Value())
	ed.Undo()
	require.Equal(t, "foo end", ed.Value())
	ed.ReplaceAll()
	require.Equal(t, "bar end", ed.Value())
}

func TestSearchWholeWordUsesUnicodeAndCombiningCharacters(t *testing.T) {
	ed := opsEditor(t, "search.txt", "é xé éx x")
	ed.SetQuery("x")
	ed.SetOptions(SearchOptions{WholeWord: true})
	require.Equal(t, 1, ed.Search().MatchCount())
	require.Equal(t, Position{Col: 8}, ed.Search().matchAt(0).Start)
}

func TestSearch_CaseSensitive(t *testing.T) {
	th := theme.DefaultDark()
	ed := New(th)
	_ = ed.Open("")
	ed.buf.original = []byte("Hello hello HELLO")
	ed.buf.pieces = []piece{{buffer: originalBuffer, start: 0, length: len(ed.buf.original)}}
	ed.buf.invalidateCache()

	ed.SetQuery("hello")
	// case-insensitive (default): all three match
	if got := ed.Search().MatchCount(); got != 3 {
		t.Fatalf("case-insensitive: want 3, got %d", got)
	}
	ed.SetOptions(SearchOptions{CaseSensitive: true})
	// case-sensitive: only the lowercase "hello" matches
	if got := ed.Search().MatchCount(); got != 1 {
		t.Fatalf("case-sensitive: want 1, got %d", got)
	}
}

func TestSearch_WholeWord(t *testing.T) {
	th := theme.DefaultDark()
	ed := New(th)
	_ = ed.Open("")
	ed.buf.original = []byte("foo foobar foo")
	ed.buf.pieces = []piece{{buffer: originalBuffer, start: 0, length: len(ed.buf.original)}}
	ed.buf.invalidateCache()

	ed.SetQuery("foo")
	ed.SetOptions(SearchOptions{WholeWord: true})
	if got := ed.Search().MatchCount(); got != 2 {
		t.Fatalf("whole word: want 2, got %d", got)
	}
}

func TestSearch_Regex(t *testing.T) {
	th := theme.DefaultDark()
	ed := New(th)
	_ = ed.Open("")
	ed.buf.original = []byte("a1 b22 c333 d4444")
	ed.buf.pieces = []piece{{buffer: originalBuffer, start: 0, length: len(ed.buf.original)}}
	ed.buf.invalidateCache()

	ed.SetQuery(`[a-z]\d+`)
	ed.SetOptions(SearchOptions{Regex: true})
	if got := ed.Search().MatchCount(); got != 4 {
		t.Fatalf("regex: want 4, got %d", got)
	}
}

func TestSearch_NextPrevWraps(t *testing.T) {
	th := theme.DefaultDark()
	ed := New(th)
	_ = ed.Open("")
	ed.buf.original = []byte("x x x")
	ed.buf.pieces = []piece{{buffer: originalBuffer, start: 0, length: len(ed.buf.original)}}
	ed.buf.invalidateCache()

	ed.SetQuery("x")
	if got := ed.Search().MatchCount(); got != 3 {
		t.Fatalf("want 3, got %d", got)
	}
	ed.Search().Next() // 0->1
	ed.Search().Next() // 1->2
	ed.Search().Next() // 2->0 (wrap)
	if got := ed.Search().CurrentIdx; got != 0 {
		t.Errorf("Next wrap: got idx %d, want 0", got)
	}
	ed.Search().Prev() // 0->2 (wrap backward)
	if got := ed.Search().CurrentIdx; got != 2 {
		t.Errorf("Prev wrap: got idx %d, want 2", got)
	}
}

func TestSearch_ReplaceCurrent(t *testing.T) {
	th := theme.DefaultDark()
	ed := New(th)
	_ = ed.Open("")
	ed.buf.original = []byte("foo bar foo")
	ed.buf.pieces = []piece{{buffer: originalBuffer, start: 0, length: len(ed.buf.original)}}
	ed.buf.invalidateCache()

	ed.SetQuery("foo")
	ed.SetReplace("BAZ")

	if got := ed.Search().MatchCount(); got != 2 {
		t.Fatalf("want 2 matches, got %d", got)
	}
	ed.Search().CurrentIdx = 0
	ed.ReplaceCurrent()

	// After replacing the first "foo" with "BAZ", the buffer becomes
	// "BAZ bar foo" and the search re-runs against this new content.
	// We expect the single remaining "foo" to still be findable.
	want := "BAZ bar foo"
	if got := string(ed.buf.Bytes()); got != want {
		t.Errorf("buffer after ReplaceCurrent: got %q, want %q", got, want)
	}
	if !ed.Modified() {
		t.Errorf("editor should be modified after replace")
	}
	if got := ed.Search().MatchCount(); got != 1 {
		t.Errorf("expected 1 remaining match, got %d", got)
	}
}

func TestSearch_ReplaceAll(t *testing.T) {
	th := theme.DefaultDark()
	ed := New(th)
	_ = ed.Open("")
	ed.buf.original = []byte("foo bar foo baz foo")
	ed.buf.pieces = []piece{{buffer: originalBuffer, start: 0, length: len(ed.buf.original)}}
	ed.buf.invalidateCache()

	ed.SetQuery("foo")
	ed.SetReplace("X")
	count := ed.ReplaceAll()
	if count != 3 {
		t.Errorf("ReplaceAll count: got %d, want 3", count)
	}
	want := "X bar X baz X"
	if got := string(ed.buf.Bytes()); got != want {
		t.Errorf("buffer: got %q, want %q", got, want)
	}
}

func TestSearch_MultilineMatches(t *testing.T) {
	th := theme.DefaultDark()
	ed := New(th)
	_ = ed.Open("")
	ed.buf.original = []byte("line one\nline two\nline one")
	ed.buf.pieces = []piece{{buffer: originalBuffer, start: 0, length: len(ed.buf.original)}}
	ed.buf.invalidateCache()

	ed.SetQuery("line one")
	if got := ed.Search().MatchCount(); got != 2 {
		t.Fatalf("want 2, got %d", got)
	}
	if got := ed.Search().matchAt(1).Start; got != (Position{Line: 2, Col: 0}) {
		t.Errorf("second match line: got %v, want {2 0}", got)
	}
}

func TestSearchVerbatimAndRegexReplacementTransactions(t *testing.T) {
	ed := opsEditor(t, "search.txt", "HandleWorkspaceEvent hwe\nfoo12 foo34\n foo ")
	require.Equal(t, 1, ed.SetQuery("hwe"), "document Find must never use fuzzy discovery")
	require.Equal(t, 1, ed.SetQuery(" foo "), "whitespace is source text")
	ed.ConfigureSearch(`(?P<word>foo)(\d+)`, `${word}:$2:$$`, SearchOptions{Regex: true})
	require.Equal(t, 2, ed.ReplaceAll())
	require.Equal(t, "HandleWorkspaceEvent hwe\nfoo:12:$ foo:34:$\n foo ", ed.Value())
	ed.Undo()
	require.Equal(t, "HandleWorkspaceEvent hwe\nfoo12 foo34\n foo ", ed.Value())
	ed.ConfigureSearch("[", "bad", SearchOptions{Regex: true})
	require.NotEmpty(t, ed.Search().Error)
	require.Zero(t, ed.ReplaceAll())
	ed.ConfigureSearch("^", "> ", SearchOptions{Regex: true})
	require.Empty(t, ed.Search().Error)
	require.Equal(t, 3, ed.ReplaceAll())
	require.Equal(t, "> HandleWorkspaceEvent hwe\n> foo12 foo34\n>  foo ", ed.Value())
}

func TestSearchReplaceCurrentAdvancesFromChosenHit(t *testing.T) {
	ed := opsEditor(t, "replace.txt", "x x x")
	ed.ConfigureSearch("x", "xx", SearchOptions{})
	ed.Search().CurrentIdx = 1
	ed.ReplaceCurrent()
	require.Equal(t, "x xx x", ed.Value())
	m, ok := ed.Search().CurrentMatch()
	require.True(t, ok)
	require.Equal(t, 5, m.Start.Col, "must advance beyond the replacement, not reset or match its own output")
	ed.Undo()
	require.Equal(t, "x x x", ed.Value())
}

func TestSearchClosedReadsAndReopen(t *testing.T) {
	ed := opsEditor(t, "find.txt", "a x x")
	ed.ConfigureSearch("(x)", "$1!", SearchOptions{Regex: true})
	ed.SetSearchOpen(false)
	last := ed.Search().LastCompute
	ed.InsertRune('x')
	state := ed.Search()
	require.False(t, state.Open)
	require.Zero(t, state.MatchCount())
	require.Equal(t, last, state.LastCompute)
	require.Equal(t, "(x)", state.Query)
	require.Equal(t, "$1!", state.Replace)
	require.True(t, state.Options.Regex)
	ed.ConfigureSearch(state.Query, state.Replace, state.Options)
	require.Equal(t, 3, state.MatchCount())
	require.Equal(t, 1, ed.CursorCol())
	count, found := ed.PrevMatch()
	require.True(t, found)
	require.Equal(t, 3, count)
	require.Equal(t, 5, ed.CursorCol())
	ed.NextMatch()
	require.Equal(t, 0, ed.CursorCol())
	ed.ReplaceCurrent()
	require.Equal(t, "x!a x x", ed.Value())
	ed.Undo()
	require.Equal(t, "xa x x", ed.Value())
	require.Equal(t, 3, ed.Search().MatchCount())
	ed.SetSearchOpen(false)
	ed.SetSearchOpen(true)
	require.Equal(t, 3, ed.Search().MatchCount(), "reopen without editing must restore the matches")
}

func TestSearchOrderedSourceEndpoints(t *testing.T) {
	const source = "\t界e\u0301\u0308👨‍👩‍👧\r\n\n\tKx\n"
	ed := opsEditor(t, "find.txt", source)
	for _, query := range []string{`(?s).`, `^|$`, `\r\n\n\t(k)`, `\pM`} {
		ed.ConfigureSearch(query, "", SearchOptions{Regex: true})
		require.True(t, ed.Search().HasMatches())
		for _, width := range []int{4, 8} {
			ed.setTabWidth(width)
			for i := range ed.Search().MatchCount() {
				hit := ed.Search().matchAt(i)
				span := ed.Search().spans.At(i)
				require.Equal(t, source[span.Start:span.End], hit.Matched)
				require.Equal(t, ed.buf.positionAtOffset(span.Start), hit.Start)
				require.Equal(t, ed.buf.positionAtOffset(span.End), hit.End)
			}
		}
	}
}

func BenchmarkSearchDense(b *testing.B) {
	for _, hits := range []int{512, 4096} {
		source := strings.Repeat("x,", hits) + "x"
		b.Run(fmt.Sprint(hits), func(b *testing.B) {
			ed := NewPreview(theme.DefaultDark(), "find.txt", source, 1)
			defer ed.Close()
			b.Run("open", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					ed.ConfigureSearch(",", "", SearchOptions{})
					if ed.Search().MatchCount() != hits {
						b.Fatal("incomplete search")
					}
					ed.SetSearchOpen(false)
				}
			})
			ed.ConfigureSearch(",", "", SearchOptions{})
			b.Run("tab-width", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					if ed.TabWidth() == 4 {
						ed.setTabWidth(2)
					} else {
						ed.setTabWidth(4)
					}
				}
			})
			b.Run("paint", func(b *testing.B) {
				surf := surface.NewSurface("ed", 80, 24, cell.TransparentBlank())
				ed.Render(surf, ui.PaintContext{})
				ed.PrevMatch()
				ed.Render(surf, ui.PaintContext{})
				b.ReportAllocs()
				for b.Loop() {
					ed.Render(surf, ui.PaintContext{})
				}
			})
		})
	}
	b.Run("one-grapheme", func(b *testing.B) {
		ed := NewPreview(theme.DefaultDark(), "find.txt", "a"+strings.Repeat("\u0301", 512), 1)
		defer ed.Close()
		b.ReportAllocs()
		for b.Loop() {
			ed.SetQuery("\u0301")
		}
	})
}
