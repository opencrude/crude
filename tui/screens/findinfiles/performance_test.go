package findinfiles

import (
	"fmt"
	"runtime"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/editor"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/workspace/fileio"
)

// Keep the reproducer small: expanding a 4 MiB line per occurrence would
// allocate gigabytes before the first preview.
func minifiedResults() []fileio.ProjectSearchMatch {
	const n = 32
	block := "needle" + strings.Repeat("x", 2048-6)
	line := "\t" + strings.Repeat(block, n) + "אב"
	results := make([]fileio.ProjectSearchMatch, n)
	for i := range results {
		at := 1 + i*len(block)
		results[i] = fileio.ProjectSearchMatch{
			Path: "one.txt", RelativePath: "one.txt", Line: 1, Column: at, EndColumn: at + 6, LineText: line,
		}
	}
	return results
}

func TestMinifiedResultScroll(t *testing.T) {
	results := minifiedResults()
	for _, phone := range []bool{false, true} {
		t.Run(fmt.Sprintf("phone=%t", phone), func(t *testing.T) {
			var s *Screen
			var host *ui.Host
			w, h := 80, 24
			if phone {
				s, host = phoneSearch(t, ModeReplace, results, nil)
				w, h = phoneCols, phoneRows
			} else {
				s, host = searchHost(t)
				s.SetQuery("needle")
				s.ApplySearchResults(s.Generation(), results, nil, 0)
			}
			t.Cleanup(s.Close)
			host.Layout()
			host.Focus(ListID)
			buf := surface.NewCellBuffer(w, h)
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			host.Paint(buf)
			host.Handle(tea.KeyPressMsg{Code: tea.KeyEnd})
			host.Paint(buf)
			runtime.ReadMemStats(&after)
			if s.Selected() != len(results)-1 || !strings.Contains(bufferText(buf), "needlexxx") {
				t.Fatalf("scroll missed the last hit: selected %d\n%s", s.Selected(), bufferText(buf))
			}
			if n := after.TotalAlloc - before.TotalAlloc; n > 1<<20 {
				t.Fatalf("two list paints allocated %d bytes for one shared 64 KiB line", n)
			}
		})
	}
}

func TestMinifiedPreviewRanges(t *testing.T) {
	results := minifiedResults()
	doc, err := editor.PreparePreview(t.Context(), results[0].Path, []byte(results[0].LineText), editor.DefaultTabWidth)
	if err != nil {
		t.Fatal(err)
	}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	p, err := PrepareFilePreview(t.Context(), doc, results[0].Path, results)
	runtime.ReadMemStats(&after)
	if err != nil {
		t.Fatal(err)
	}
	for i, r := range results {
		idx, ok := p.hits[i]
		if !ok || p.matches[idx].Start.Col != r.Column+3 || p.matches[idx].End.Col != r.EndColumn+3 {
			t.Fatalf("lost or moved hit %d", i)
		}
	}
	if n := after.TotalAlloc - before.TotalAlloc; n > 1<<20 {
		t.Fatalf("preview ranges allocated %d bytes for one shared 64 KiB line", n)
	}
}

func TestSharedPreviewLineChecksEachChangedRange(t *testing.T) {
	// Two hits have traded places. A third has become ambiguous. Do not
	// trust the cached line's old columns or the order of relocated hits.
	const old = "red blue gold"
	s, _ := searchHost(t)
	t.Cleanup(s.Close)
	s.SetQuery("red|blue|gold")
	s.ApplySearchResults(s.Generation(), []fileio.ProjectSearchMatch{
		{Path: "a", Line: 1, Column: 0, EndColumn: 3, LineText: old},
		{Path: "a", Line: 1, Column: 4, EndColumn: 8, LineText: old},
		{Path: "a", Line: 1, Column: 9, EndColumn: 13, LineText: old},
	}, nil, 0)
	mountPreview(t, s, "\tblue red gold gold")
	hits := s.SyntaxEditor().Search().PreviewMatches
	if len(hits) != 2 || hits[0].Start.Col != 9 || hits[1].Start.Col != 4 {
		t.Fatalf("changed preview matched the wrong ranges: %+v", hits)
	}
}

func BenchmarkMinifiedResults(b *testing.B) {
	hits := minifiedResults()
	b.Run("preview", func(b *testing.B) {
		doc, err := editor.PreparePreview(b.Context(), hits[0].Path, []byte(hits[0].LineText), editor.DefaultTabWidth)
		if err != nil {
			b.Fatal(err)
		}
		b.ReportAllocs()
		for b.Loop() {
			if _, err := PrepareFilePreview(b.Context(), doc, hits[0].Path, hits); err != nil {
				b.Fatal(err)
			}
		}
	})
	for _, mounted := range []bool{false, true} {
		b.Run(fmt.Sprintf("mounted=%t", mounted), func(b *testing.B) {
			s, host := searchHostForBench()
			b.Cleanup(s.Close)
			s.ApplySearchResults(s.Generation(), hits, nil, 0)
			if mounted {
				mountPreview(b, s, hits[0].LineText)
			}
			host.MarkLayout()
			host.Layout()
			host.Focus(ListID)
			frame := surface.NewCellBuffer(120, 40)
			host.Paint(frame)
			if !strings.Contains(bufferText(frame), "needlexxx") {
				b.Fatal("the results were not painted")
			}
			b.ReportAllocs()
			for b.Loop() {
				if s.Selected() == len(hits)-1 {
					host.Handle(tea.KeyPressMsg{Code: tea.KeyHome})
				} else {
					host.Handle(tea.KeyPressMsg{Code: tea.KeyEnd})
				}
				host.Paint(frame)
			}
		})
	}
}

func TestResultNavigationKeepsListStructureAndUpdatesPreview(t *testing.T) {
	screen, host := groupedHost(t)
	items := screen.list.list.Items()
	source := screen.SyntaxEditor()
	host.Focus(ListID)
	host.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
	host.Layout()
	buffer := surface.NewCellBuffer(80, 24)
	host.Paint(buffer)
	if screen.Selected() != 1 || screen.SelectedRow() != 2 || !strings.Contains(bufferText(buffer), "needle second") {
		t.Fatal("navigation did not select and paint the next match")
	}
	if source != screen.SyntaxEditor() {
		t.Fatal("another hit in the same file replaced its full source")
	}
	if next := screen.list.list.Items(); len(next) != len(items) || &next[0] != &items[0] {
		t.Fatal("moving the selection rebuilt unchanged result rows")
	}
}

func denseSearchResults(n int) []fileio.ProjectSearchMatch {
	results := make([]fileio.ProjectSearchMatch, n)
	for i := range results {
		results[i] = fileio.ProjectSearchMatch{
			Path: fmt.Sprintf("/project/source%04d.go", i/10), RelativePath: fmt.Sprintf("source%04d.go", i/10),
			Line: i%10 + 1, EndLine: i%10 + 1, Column: 0, EndColumn: 6, LineText: "needle",
		}
	}
	return results
}

func BenchmarkProjectSearchSelection(b *testing.B) {
	for _, count := range []int{10, 1000} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			screen := New(theme.DefaultDark())
			screen.Open("/project")
			screen.ApplySearchResults(screen.Generation(), denseSearchResults(count), nil, 0)
			b.Cleanup(screen.Close)
			b.ReportAllocs()
			row := 1
			for b.Loop() {
				row++
				if row >= len(screen.rows) {
					row = 1
				}
				screen.selectRow(row)
				if screen.SelectedRow() != row {
					b.Fatal("selection did not move")
				}
			}
		})
	}
}

// Measure the mounted source, not an empty list or a result snippet.
func BenchmarkWholeFilePreviewViewport(b *testing.B) {
	screen, host := searchHostForBench()
	defer screen.Close()
	source := strings.Repeat("needle and source bytes\n", 100000)
	hits := make([]fileio.ProjectSearchMatch, 1000)
	for i := range hits {
		hits[i] = fileio.ProjectSearchMatch{Path: "large.txt", Line: i*100 + 1, EndColumn: 6, LineText: "needle and source bytes"}
	}
	screen.ApplySearchResults(screen.Generation(), hits, nil, 0)
	mountPreview(b, screen, source)
	host.Layout()
	frame := surface.NewCellBuffer(120, 40)
	host.Paint(frame)
	b.ReportAllocs()
	for b.Loop() {
		host.Paint(frame)
	}
}
func searchHostForBench() (*Screen, *ui.Host) {
	th := theme.DefaultDark()
	s := New(th)
	s.Open(".")
	s.SetQuery("needle")
	host := ui.NewHost(th, s)
	host.Resize(120, 40)
	host.Layout()
	return s, host
}
