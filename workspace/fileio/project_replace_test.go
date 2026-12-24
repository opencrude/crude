package fileio

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestProjectReplacementDenseSelection(t *testing.T) {
	line := strings.Repeat("é", 8192) + strings.Repeat("x", 32<<10)
	data := []byte(line)
	hits, err := SearchProjectFiles(t.Context(), []ProjectFile{{Rel: "file", Text: data}}, "x", ProjectSearchOptions{})
	if err != nil || len(hits) != MaxProjectSearchResults {
		t.Fatal(len(hits), err)
	}
	selected := []ProjectSearchMatch{hits[999], hits[0], hits[0], hits[600]}
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	edits, _, err := PlanProjectReplaceWithReader(selected, "x", "z", ProjectSearchOptions{}, func(string) ([]byte, error) { return data, nil })
	runtime.ReadMemStats(&after)
	if err != nil || len(edits) != 1 || edits[0].Count != 3 {
		t.Fatalf("got %d edits: %v", len(edits), err)
	}
	want := []byte(line)
	for _, i := range []int{999, 0, 600} {
		want[2*8192+i] = 'z'
	}
	if edits[0].NewContent != string(want) || edits[0].OldContent != line {
		t.Fatal("replacement affected unselected text")
	}
	if allocated := after.TotalAlloc - before.TotalAlloc; allocated > 4<<20 {
		t.Fatalf("planning three hits in %d bytes allocated %d bytes", len(data), allocated)
	}
}

func TestProjectReplacementChecksEverySelectedLine(t *testing.T) {
	const query = `start\r?\n([^\r\n]+)\r?\nend`
	const original = "αstart\r\n青山\r\nend tail\r\n"
	opts := ProjectSearchOptions{Regex: true}
	search := func(text string) ProjectSearchMatch {
		t.Helper()
		hits, err := SearchProjectFiles(t.Context(), []ProjectFile{{Path: "file", Rel: "file", Text: []byte(text)}}, query, opts)
		if err != nil || len(hits) != 1 || hits[0].Line != 1 || hits[0].EndLine != 3 {
			t.Fatalf("multiline search: %+v, %v", hits, err)
		}
		return hits[0]
	}
	hit := search(original)
	plan := func(current string, hits ...ProjectSearchMatch) ([]ProjectFileReplacement, error) {
		edits, _, err := PlanProjectReplaceWithReader(hits, query, "$1", opts, func(string) ([]byte, error) {
			return []byte(current), nil
		})
		return edits, err
	}
	for _, replacement := range []string{"白山", "longer text"} {
		changed := strings.Replace(original, "青山", replacement, 1)
		for _, hits := range [][]ProjectSearchMatch{{hit}, {hit, search(changed)}} {
			if edits, err := plan(changed, hits...); err == nil || len(edits) != 0 {
				t.Fatalf("accepted stale selection: %+v, %v", edits, err)
			}
		}
	}
	edits, err := plan(original+"unrelated", hit, hit)
	if err != nil || len(edits) != 1 || edits[0].Count != 1 || edits[0].NewContent != "α青山 tail\r\nunrelated" {
		t.Fatalf("valid replacement: %+v, %v", edits, err)
	}
}

func TestProjectReplacementRejectsExcessGrowth(t *testing.T) {
	for _, regex := range []bool{false, true} {
		line, query, replacement := "xx", "x", strings.Repeat("z", 600<<10)
		if regex {
			line, query, replacement = strings.Repeat("x", 1024), "(x+)", strings.Repeat("$1", 1100)
		}
		data := []byte(line)
		opts := ProjectSearchOptions{Regex: regex}
		hits, err := SearchProjectFiles(t.Context(), []ProjectFile{{Rel: "file", Text: data}}, query, opts)
		if err != nil || len(hits) == 0 {
			t.Fatal(len(hits), err)
		}
		edits, _, err := PlanProjectReplaceWithin(hits, query, replacement, opts, func(string) ([]byte, error) { return data, nil }, 1<<20)
		if err == nil || !strings.Contains(err.Error(), "Narrow") || len(edits) != 0 {
			t.Errorf("regex=%t: planned %d edits beyond the result budget: %v", regex, len(edits), err)
		}
	}
}

func TestProjectReplacementBudgetCountsEncodedChangesOnce(t *testing.T) {
	data := []byte{0xff, 0xfe, 'a', 0}
	read := func(string) ([]byte, error) { return data, nil }
	hits := []ProjectSearchMatch{
		{Path: "one", Line: 1, LineText: "a", EndColumn: 1},
		{Path: "two", Line: 1, LineText: "a", EndColumn: 1},
	}
	if edits, _, err := PlanProjectReplaceWithin(hits, "a", "a", ProjectSearchOptions{}, read, 0); err != nil || len(edits) != 0 {
		t.Fatal("no-op counted against output budget", err)
	}
	if edits, _, err := PlanProjectReplaceWithin(hits, "a", "界界", ProjectSearchOptions{}, read, 20); err != nil || len(edits) != 2 || len(edits[1].NewContent) != 6 {
		t.Fatal("valid encoded replacement did not fit", err)
	}
	if edits, _, err := PlanProjectReplaceWithin(hits, "a", "界界", ProjectSearchOptions{}, read, 19); err == nil || len(edits) != 0 {
		t.Fatal("returned a partial or oversized replacement")
	}
}

func BenchmarkProjectReplacementDense(b *testing.B) {
	data := []byte(strings.Repeat("x", 32<<10))
	hits, err := SearchProjectFiles(b.Context(), []ProjectFile{{Rel: "file", Text: data}}, "x", ProjectSearchOptions{})
	if err != nil || len(hits) != MaxProjectSearchResults {
		b.Fatal(len(hits), err)
	}
	b.ReportAllocs()
	for b.Loop() {
		edits, _, err := PlanProjectReplaceWithReader(hits[:32], "x", "z", ProjectSearchOptions{}, func(string) ([]byte, error) { return data, nil })
		if err != nil || len(edits) != 1 || edits[0].Count != 32 {
			b.Fatal(len(edits), err)
		}
	}
}

func TestReplaceableMatchRejectsFuzzyAndNameOnly(t *testing.T) {
	if ReplaceableMatch(ProjectSearchMatch{NameOnly: true, Line: 1, Column: 0, EndColumn: 3}) {
		t.Fatal("name-only must not be replaceable")
	}
	if ReplaceableMatch(ProjectSearchMatch{Line: 1, Column: 0, EndColumn: 3, TextMatches: []int{0, 2}}) {
		t.Fatal("scattered fuzzy match must not be replaceable")
	}
	if !ReplaceableMatch(ProjectSearchMatch{Line: 1, Column: 0, EndColumn: 3, TextMatches: []int{0, 1, 2}}) {
		t.Fatal("contiguous span should be replaceable")
	}
}

func TestPlanProjectReplaceLiteralAndRegex(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "main.go")
	if err := os.WriteFile(path, []byte("alpha\nalpha beta\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	matches := []ProjectSearchMatch{
		{Path: path, RelativePath: "main.go", Line: 1, Column: 0, EndColumn: 5, LineText: "alpha", TextMatches: []int{0, 1, 2, 3, 4}},
		{Path: path, RelativePath: "main.go", Line: 2, Column: 0, EndColumn: 5, LineText: "alpha beta", TextMatches: []int{0, 1, 2, 3, 4}},
	}
	edits, skipped, err := PlanProjectReplace(matches, "alpha", "omega", ProjectSearchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if skipped != 0 || len(edits) != 1 || edits[0].Count != 2 {
		t.Fatalf("edits=%+v skipped=%d", edits, skipped)
	}
	if edits[0].NewContent != "omega\nomega beta\n" {
		t.Fatalf("new=%q", edits[0].NewContent)
	}

	rePath := filepath.Join(root, "re.go")
	if err := os.WriteFile(rePath, []byte("Alpha42\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	reMatches := []ProjectSearchMatch{
		{Path: rePath, RelativePath: "re.go", Line: 1, Column: 0, EndColumn: 7, LineText: "Alpha42", TextMatches: []int{0, 1, 2, 3, 4, 5, 6}},
	}
	edits, _, err = PlanProjectReplace(reMatches, `Alpha(\d+)`, "N$1", ProjectSearchOptions{Regex: true, CaseSensitive: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(edits) != 1 || edits[0].NewContent != "N42\n" {
		t.Fatalf("regex replace=%+v", edits)
	}
}

func TestPlanProjectReplaceSkipsNameOnly(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "skip.go")
	if err := os.WriteFile(path, []byte("keep\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	edits, skipped, err := PlanProjectReplace([]ProjectSearchMatch{{
		Path: path, RelativePath: "skip.go", NameOnly: true, Line: 0,
	}}, "keep", "gone", ProjectSearchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if skipped != 1 || len(edits) != 0 {
		t.Fatalf("edits=%d skipped=%d", len(edits), skipped)
	}
}

func TestProjectReplacementRejectsWrongQueryAndDeduplicates(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "source.txt")
	if err := os.WriteFile(path, []byte("alpha alpha"), 0600); err != nil {
		t.Fatal(err)
	}
	hit := ProjectSearchMatch{Path: path, RelativePath: "source.txt", Line: 1, Column: 0, EndColumn: 5, LineText: "alpha alpha"}
	if edits, _, err := PlanProjectReplace([]ProjectSearchMatch{hit}, "bravo", "X", ProjectSearchOptions{}); err == nil || len(edits) != 0 {
		t.Fatal("same-sized unrelated query allowed")
	}
	edits, _, err := PlanProjectReplace([]ProjectSearchMatch{hit, hit}, "alpha", "X", ProjectSearchOptions{})
	if err != nil || len(edits) != 1 || edits[0].Count != 1 || edits[0].NewContent != "X alpha" {
		t.Fatalf("duplicate hit=%+v %v", edits, err)
	}
	hit.LineText = "alpha omega"
	if _, _, err = PlanProjectReplace([]ProjectSearchMatch{hit}, "alpha", "X", ProjectSearchOptions{}); err == nil {
		t.Fatal("stale source accepted")
	}
}
