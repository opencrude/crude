package fileio

import (
	"context"
	"crude/text/textsearch"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestSearchProjectFindsLiteralContentsAndFuzzyNames(t *testing.T) {
	root := t.TempDir()
	contentPath := filepath.Join(root, "handlers.go")
	if err := os.WriteFile(contentPath, []byte("package sample\n\nfunc HandleWorkspaceEvent() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	namePath := filepath.Join(root, "workspace_registry.md")
	if err := os.WriteFile(namePath, []byte("nothing relevant\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	content, err := SearchProject(context.Background(), root, "HandleWorkspaceEvent", ProjectSearchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(content) == 0 || content[0].Line != 3 || content[0].NameOnly {
		t.Fatalf("expected literal content match on line 3, got %+v", content)
	}
	if content[0].LineText != "func HandleWorkspaceEvent() {}" || content[0].Column != 5 {
		t.Fatalf("expected exact source location, got %+v", content[0])
	}

	byName, err := SearchProject(context.Background(), root, "wsreg", ProjectSearchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(byName) == 0 || !byName[0].NameOnly || byName[0].RelativePath != "workspace_registry.md" {
		t.Fatalf("expected filename-only fuzzy match, got %+v", byName)
	}
}

func TestSearchProjectRegexAndCase(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "main.go")
	if err := os.WriteFile(path, []byte("Alpha42\nalpha42\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	matches, err := SearchProject(context.Background(), root, `Alpha\d+`, ProjectSearchOptions{Regex: true, CaseSensitive: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 1 || matches[0].Line != 1 {
		t.Fatalf("case-sensitive regex matches=%+v", matches)
	}
	if _, err := SearchProject(context.Background(), root, "[", ProjectSearchOptions{Regex: true}); err == nil {
		t.Fatal("expected invalid regex error")
	}
}

func TestSearchProjectHonorsCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := SearchProject(ctx, t.TempDir(), "query", ProjectSearchOptions{})
	if err == nil {
		t.Fatal("expected cancellation error")
	}
}

func TestSearchProjectRejectsAccidentalSubsequence(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "main.txt"), []byte("nobody is ever expected to deliver a lovely example"), 0o600); err != nil {
		t.Fatal(err)
	}
	matches, err := SearchProject(context.Background(), root, "needle", ProjectSearchOptions{})
	if err != nil || len(matches) != 0 {
		t.Fatalf("junk query matches=%+v err=%v", matches, err)
	}
}

func TestSearchRelevanceRetainsUsefulAbbreviations(t *testing.T) {
	for _, tc := range []struct{ text, query string }{{"HandleWorkspaceEvent", "hwe"}, {"workspace_registry.md", "wsreg"}, {"tui/editor/render.go", "ter"}, {"needle here", "needle"}, {"界文件.go", "界文件"}} {
		if _, _, ok := textsearch.Fuzzy(tc.text, tc.query, false); !ok {
			t.Fatalf("useful abbreviation rejected: %q / %q", tc.text, tc.query)
		}
	}
	for _, tc := range []struct{ text, query string }{{"nobody is ever expected to deliver a lovely example", "needle"}, {"abcdefghijklmnopqrstuvwxyzz", "acegkqz"}} {
		if _, _, ok := textsearch.Fuzzy(tc.text, tc.query, false); ok {
			t.Fatalf("junk subsequence accepted: %q / %q", tc.text, tc.query)
		}
	}
}

func TestProjectSearchExactOccurrencesAndFuzzySuggestionsAreDistinct(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "source.txt")
	if err := os.WriteFile(path, []byte("hwe hwe\nHandleWorkspaceEvent\nnobody is ever expected to deliver a lovely example"), 0600); err != nil {
		t.Fatal(err)
	}
	hits, err := SearchProject(t.Context(), root, "hwe", ProjectSearchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 3 || hits[0].Column != 0 || hits[1].Column != 4 || !hits[2].FuzzyOnly {
		t.Fatalf("hits=%+v", hits)
	}
	if ReplaceableMatch(hits[2]) {
		t.Fatal("discovery suggestion became replaceable")
	}
	edits, skipped, err := PlanProjectReplace(hits, "hwe", "X", ProjectSearchOptions{})
	if err != nil || skipped != 1 || len(edits) != 1 || edits[0].Count != 2 || edits[0].NewContent != "X X\nHandleWorkspaceEvent\nnobody is ever expected to deliver a lovely example" {
		t.Fatalf("edits=%+v skipped=%d err=%v", edits, skipped, err)
	}
}

func TestProjectSearchRegexZeroWidthMultilineAndWhitespace(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "source.txt")
	if err := os.WriteFile(path, []byte(" foo \nfoo12\nfoo34"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		query, replacement, want string
		regex                    bool
		count                    int
	}{
		{" foo ", "Q", "Q\nfoo12\nfoo34", false, 1},
		{`^`, "> ", ">  foo \n> foo12\n> foo34", true, 3},
		{`foo(\d+)\nfoo(\d+)`, "$2/$1", " foo \n34/12", true, 1},
	} {
		hits, err := SearchProject(t.Context(), root, tc.query, ProjectSearchOptions{Regex: tc.regex})
		if err != nil {
			t.Fatal(err)
		}
		edits, _, err := PlanProjectReplace(hits, tc.query, tc.replacement, ProjectSearchOptions{Regex: tc.regex})
		if err != nil || len(edits) != 1 || edits[0].Count != tc.count || edits[0].NewContent != tc.want {
			t.Fatalf("%q: %+v err=%v", tc.query, edits, err)
		}
	}
}

// Go to File matches paths only. A file whose contents mention the query is
// not a result, and file contents are never read.
func TestSearchProjectNamesOnlyMatchesPathsOnly(t *testing.T) {
	root := t.TempDir()
	for name, text := range map[string]string{
		"core/client/files.go":      "package client\n",
		"core/port/remote/files.go": "package remote\n",
		"notes/mentions.md":         "see core/client/files.go and files.go\n",
	} {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	results, err := SearchProject(context.Background(), root, "files.go", ProjectSearchOptions{NamesOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, match := range results {
		if !match.NameOnly || match.Line != 0 || match.LineText != "" {
			t.Fatalf("names-only search returned a content match: %+v", match)
		}
		paths = append(paths, match.RelativePath)
	}
	if len(paths) != 2 || !slices.Contains(paths, "core/client/files.go") || !slices.Contains(paths, "core/port/remote/files.go") {
		t.Fatalf("names-only search = %v", paths)
	}
}

func TestGoToFileRanksNearbyMatchesBeforeDeeperPaths(t *testing.T) {
	files := []ProjectFile{
		{Rel: strings.Repeat("a/", 100) + "Down.md"},
		{Rel: "z/Down.md"},
		{Rel: "mydown.md"},
	}
	for _, query := range []string{"Down", "Down.md"} {
		matches, err := SearchProjectFiles(t.Context(), files, query, ProjectSearchOptions{NamesOnly: true})
		if err != nil {
			t.Fatal(err)
		}
		var paths []string
		for _, match := range matches {
			paths = append(paths, match.RelativePath)
		}
		if !slices.Equal(paths, []string{files[2].Rel, files[1].Rel, files[0].Rel}) {
			t.Fatalf("Go to File query %q returned %v, want the nearest matches first", query, paths)
		}
	}
}

func TestProjectSearchRequiresEvidenceInTheFileName(t *testing.T) {
	files := []ProjectFile{
		{Rel: "agent/capability/access.go", Text: []byte("unrelated")},
		{Rel: "agent/codexio/casegen_test.go", Text: []byte("unrelated")},
		{Rel: "agent/协作/agents.go", Text: []byte("unrelated")},
		{Rel: "agent/other.go", Text: []byte("agent")},
	}
	for _, opts := range []ProjectSearchOptions{{NamesOnly: true}, {NamesOnly: true, WholeWord: true}, {NamesOnly: true, Regex: true}, {}} {
		hits, err := SearchProjectFiles(t.Context(), files, "agent", opts)
		if err != nil {
			t.Fatal(err)
		}
		if !opts.NamesOnly {
			if len(hits) == 0 || !ReplaceableMatch(hits[0]) || hits[0].RelativePath != "agent/other.go" || hits[0].NameMatched {
				t.Fatalf("content hit must survive without a filename hit: %+v", hits)
			}
			hits = hits[1:]
		}
		if opts.WholeWord {
			if len(hits) != 0 {
				t.Errorf("whole word matched only the parent: %+v", hits)
			}
		} else if len(hits) != 1 || hits[0].RelativePath != files[2].Rel || !slices.Equal(hits[0].PathMatches, []int{9, 10, 11, 12, 13}) {
			t.Errorf("options %+v: want only agents.go with path-relative rune offsets, got %+v", opts, hits)
		}
	}
}

func TestProjectSearchShallowFirstBeforeResultLimit(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "a"), 0755); err != nil {
		t.Fatal(err)
	}
	files := []ProjectFile{
		{Rel: "a/deep.txt", Text: []byte(strings.Repeat("needle\n", maxProjectSearchResults))},
		{Rel: "z.txt", Text: []byte("needle")},
	}
	for i := range files {
		files[i].Path = filepath.Join(root, files[i].Rel)
		if err := os.WriteFile(files[i].Path, files[i].Text, 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, catalog := range []bool{false, true} {
		var hits []ProjectSearchMatch
		var err error
		if catalog {
			hits, err = SearchProjectFiles(t.Context(), files, "needle", ProjectSearchOptions{})
		} else {
			hits, err = SearchProject(t.Context(), root, "needle", ProjectSearchOptions{})
		}
		if err != nil || len(hits) != maxProjectSearchResults || hits[0].RelativePath != "z.txt" {
			t.Errorf("catalog=%t: deep matches crowded the root file out of %d results: %v", catalog, len(hits), err)
		}
	}
}

func TestProjectSearchShallowFirstKeepsReplacementSpans(t *testing.T) {
	files := []ProjectFile{
		{Rel: "a/b/needle.txt", Text: []byte("needle")},
		{Rel: "z.txt", Text: []byte("needle")},
	}
	hits, err := SearchProjectFiles(t.Context(), files, "needle", ProjectSearchOptions{})
	if err != nil || len(hits) != 2 || hits[0].RelativePath != "z.txt" {
		t.Fatalf("content order: %v, %v", hits, err)
	}
	files[0].Text = []byte(strings.Repeat("needle\n", maxProjectSearchResults))
	files[1] = ProjectFile{Rel: "needle.txt", Text: []byte("unrelated")}
	slices.Reverse(files)
	hits, err = SearchProjectFiles(t.Context(), files, "needle", ProjectSearchOptions{})
	if err != nil || len(hits) != maxProjectSearchResults {
		t.Fatalf("full discovery: %d, %v", len(hits), err)
	}
	for _, hit := range hits {
		if !ReplaceableMatch(hit) || hit.RelativePath != "a/b/needle.txt" {
			t.Fatalf("a suggestion displaced an exact span: %+v", hit)
		}
	}
}

func TestFileNameSearchFiltersAndLateExactMatch(t *testing.T) {
	files := []ProjectFile{{Rel: "Foo.go"}, {Rel: "foo-bar.go"}, {Rel: "myfoo.go"}}
	for _, tc := range []struct {
		q    string
		opts ProjectSearchOptions
		n    int
	}{{"foo", ProjectSearchOptions{NamesOnly: true, WholeWord: true}, 2}, {"foo", ProjectSearchOptions{NamesOnly: true, WholeWord: true, CaseSensitive: true}, 1}, {"^Foo", ProjectSearchOptions{NamesOnly: true, Regex: true, CaseSensitive: true}, 1}} {
		got, err := SearchProjectFiles(t.Context(), files, tc.q, tc.opts)
		if err != nil || len(got) != tc.n {
			t.Fatalf("%s %+v: got %d, err=%v", tc.q, tc.opts, len(got), err)
		}
	}
	files = nil
	for i := range 2 * maxProjectSearchResults {
		files = append(files, ProjectFile{Rel: fmt.Sprintf("000%d/foooo.go", i)})
	}
	files = append(files, ProjectFile{Rel: "z/foo.go"})
	hits, err := SearchProjectFiles(t.Context(), files, "foo.go", ProjectSearchOptions{NamesOnly: true})
	if err != nil || len(hits) != maxProjectSearchResults || hits[0].RelativePath != "z/foo.go" {
		t.Fatal("exact match after fuzzy limit was lost", err)
	}
}
