package editor

import (
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"testing"

	"crude/tui/theme"
	"crude/workspace/document"
)

func TestDenseFindMemoryAndNavigation(t *testing.T) {
	const hits = 128 << 10
	// With -race, sync.Pool deliberately drops 1 in 4 puts. That measures
	// regexp machine reconstruction, not the normal index allocation cost.
	// Still check retained memory and all navigation in both builds.
	build, ok := debug.ReadBuildInfo()
	race := ok && slices.Contains(build.Settings, debug.BuildSetting{Key: "-race", Value: "true"})
	ed := opsEditor(t, "dense.txt", strings.Repeat(strings.Repeat("x", 128)+"\n", hits/128))
	for _, query := range []string{"x", "((x))"} {
		ed.SetSearchOpen(false)
		var before, after runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&before)
		ed.ConfigureSearch(query, "y", SearchOptions{Regex: query != "x"})
		runtime.GC()
		runtime.ReadMemStats(&after)
		allocated := after.TotalAlloc - before.TotalAlloc
		retained := int64(after.HeapAlloc) - int64(before.HeapAlloc)
		t.Logf("%q: allocated %d B, retained %d B", query, allocated, retained)
		if (!race || query == "x") && allocated > 8<<20 || retained > 3<<20 {
			t.Errorf("%q: excessive memory for %d hits", query, hits)
		}
		if count, ok := ed.PrevMatch(); !ok || count != hits || ed.CursorLine() != hits/128-1 || ed.CursorCol() != 127 {
			t.Fatalf("last of %d hits: %d:%d", count, ed.CursorLine(), ed.CursorCol())
		}
		if count, ok := ed.NextMatch(); !ok || count != hits || ed.CursorLine() != 0 || ed.CursorCol() != 0 {
			t.Fatal("Next did not wrap to the first hit")
		}
	}
}

func TestDenseReplaceAllMemoryAndUndo(t *testing.T) {
	const hits = document.MaxEdits + 1
	text := strings.Repeat("x,", hits)
	want := strings.Repeat("yy,", hits)
	ed := opsEditor(t, "dense.txt", text)
	ed.ConfigureSearch("x", "yy", SearchOptions{})
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	count := ed.ReplaceAll()
	runtime.GC()
	runtime.ReadMemStats(&after)
	allocated := after.TotalAlloc - before.TotalAlloc
	t.Logf("allocated %d B, retained %d B", allocated, int64(after.HeapAlloc)-int64(before.HeapAlloc))
	if allocated > 4<<20 {
		t.Errorf("excessive memory for %d replacements", hits)
	}
	if count != hits || ed.Value() != want {
		t.Fatal("Replace All did not change every hit")
	}
	ed.Undo()
	if ed.Value() != text {
		t.Fatal("one Undo did not restore the original text")
	}
	ed.Redo()
	if ed.Value() != want {
		t.Fatal("one Redo did not restore every replacement")
	}
}

func TestDenseReplaceAllShared(t *testing.T) {
	const hits = document.MaxEdits*4 + 1
	ed, snapshot := projectionEditor(t, strings.Repeat("x,", hits))
	linked := ed.NewLinkedView()
	defer linked.Close()
	linked.SetCursorPosition(0, 3)
	ed.ConfigureSearch(`(x)`, "$1!", SearchOptions{Regex: true})
	if count := ed.ReplaceAll(); count != hits {
		t.Fatalf("replaced %d/%d", count, hits)
	}
	if linked.CursorCol() != 5 {
		t.Errorf("linked caret moved from the second comma to column %d", linked.CursorCol())
	}
	change, err := ed.CaptureDocumentEdits(projectionOwner, "replace", "")
	if err != nil {
		t.Fatal(err)
	}
	if change.GroupID == "" || len(change.Following) != 0 {
		t.Fatal("Replace All must publish one group")
	}
	out, inverse, err := document.Apply(snapshot.Text, change.Edits)
	if err != nil || string(out) != strings.Repeat("x!,", hits) || string(out) != ed.Value() {
		t.Fatalf("shared text disagrees with editor: %v", err)
	}
	restored, _, err := document.Apply(out, inverse)
	if err != nil || string(restored) != string(snapshot.Text) {
		t.Fatalf("shared inverse did not restore the source: %v", err)
	}
}

func TestDenseReplaceZeroWidth(t *testing.T) {
	const lines = document.MaxEdits * 2
	source := strings.Repeat("x\n", lines)
	ed := opsEditor(t, "dense.txt", source)
	ed.ConfigureSearch(`^`, "> ", SearchOptions{Regex: true})
	want := strings.Repeat("> x\n", lines) + "> "
	if n := ed.ReplaceAll(); n != lines+1 || ed.Value() != want {
		t.Fatalf("replaced %d of %d line starts", n, lines+1)
	}
	ed.Undo()
	if ed.Value() != source {
		t.Fatal("one Undo did not restore all line starts")
	}
}

func TestSharedReplaceRejectsOversizeBeforeMutation(t *testing.T) {
	const n = 4096
	source := strings.Repeat("x", n) + "!"
	for _, all := range []bool{false, true} {
		ed, _ := projectionEditor(t, source)
		rev := ed.Revision()
		ed.ConfigureSearch(`(x+)`, strings.Repeat("$1\n", document.MaxBytes/n), SearchOptions{Regex: true})
		if all {
			ed.ReplaceAll()
		} else {
			ed.ReplaceCurrent()
		}
		if ed.Revision() != rev || ed.DocumentState().PendingEdits != 0 || ed.Value() != source {
			t.Fatal("oversized replacement mutated shared text")
		}
		if ed.Search().Status == "" {
			t.Fatal("missing replacement error")
		}
		ed.SetReplace("ok")
		if ed.Search().Status != "" || ed.ReplaceAll() != 1 || ed.Value() != "ok!" {
			t.Fatal("retry did not replace the original match")
		}
	}
}

func BenchmarkDenseFind(b *testing.B) {
	ed := NewPreview(theme.DefaultDark(), "dense.txt", strings.Repeat("x", 128<<10), 1)
	defer ed.Close()
	b.ReportAllocs()
	for b.Loop() {
		if ed.SetQuery("x") != 128<<10 {
			b.Fatal("incomplete search")
		}
	}
}
