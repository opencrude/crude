package filetree

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/third_party/fastwalk"
	"crude/workspace/pathbrowse"
)

func TestTreeSearchAgentShowsOnlyMatchingBranches(t *testing.T) {
	root := t.TempDir()
	for _, rel := range []string{
		"agent/capability/acquisition_preview.go", "agent/codexio/casegen_test.go",
		"agent/collaboration/agents.go", "agent/collaboration/claims.go", "agent/NOTICE",
		"workspace/agent_display.go", "workspace/usage_integrity_test.go", "AGENTS.md",
	} {
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	catalog, err := pathbrowse.Scan(t.Context(), pathbrowse.Request{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	hits := RankPathEntries(catalog.Entries, "agent")
	var names []string
	for _, hit := range hits {
		names = append(names, hit.Entry.Name)
	}
	if !slices.Equal(names, []string{"agent", "AGENTS.md", "agent_display.go", "agents.go"}) {
		t.Errorf("ranked matches: %v", names)
	}
	live := NewSearchModelFromBase(NewRemoteModel(root, nil), hits)
	local := NewFileTreeModel(root)
	local.SetFilter("agent")
	for _, model := range []*Model{live, local, NewSearchModel(root, ModelOptions{}, hits)} {
		var rows []string
		for _, node := range model.VisibleNodes() {
			rows = append(rows, node.Name)
		}
		if !slices.Equal(rows, []string{"agent", "AGENTS.md", "workspace", "agent_display.go", "agent", "collaboration", "agents.go"}) {
			t.Errorf("expected ranked hits with only the required parent rows, got %v", rows)
		}
		if got := model.SelectedNode(); got == nil || got.Name != "agent" {
			t.Errorf("exact top-level folder not selected: %v", got)
		}
	}
	for _, query := range []string{"codexio/casegen", `codexio\casegen`, `^agent/codexio/.*\.go$`, "codexio casegen"} {
		if got := RankPathEntries(catalog.Entries, query); len(got) != 1 || got[0].Entry.Name != "casegen_test.go" {
			t.Errorf("explicit path search %q: %v", query, got)
		}
	}
	for _, query := range []string{"codexio", "agent/codexio", "agent codexio"} {
		if got := RankPathEntries(catalog.Entries, query); len(got) != 1 || got[0].Entry.Name != "codexio" {
			t.Errorf("folder search %q also admitted its contents: %v", query, got)
		}
	}
	local.SetFilter("capability")
	capability := filepath.Join(root, "agent", "capability")
	if got := local.VisibleRows(); !slices.Equal(got, []string{filepath.Dir(capability), capability}) ||
		local.SelectedNode().Path != capability || local.SelectedNode().IsExpanded {
		t.Fatalf("matching a folder must not open it or admit its contents: %v", got)
	}
	local.SetFilter("")
	if local.NodeByPath(filepath.Dir(capability)).IsExpanded {
		t.Fatal("clearing the query left a search-only branch open")
	}
}

func TestTreeSearchShallowFirstAcrossBranches(t *testing.T) {
	root := t.TempDir()
	var entries []fastwalk.Entry
	for _, rel := range []string{"a/main.go", "a/sub/main.go", "b/main.go", "zmain.go"} {
		entries = append(entries, fastwalk.Entry{Path: filepath.Join(root, rel), Relative: rel, Name: filepath.Base(rel)})
	}
	for _, query := range []string{"main", `main\.go$`} {
		matches := RankPathEntries(entries, query)
		if len(matches) != 4 || matches[0].Entry.Relative != "zmain.go" || matches[1].Entry.Relative != "a/main.go" ||
			matches[2].Entry.Relative != "b/main.go" || matches[3].Entry.Relative != "a/sub/main.go" {
			t.Errorf("%s ranked %v", query, matches)
		}
		model := NewSearchModelFromBase(NewRemoteModel(root, nil), matches)
		a, b := filepath.Join(root, "a"), filepath.Join(root, "b")
		want := []string{entries[3].Path, a, entries[0].Path, b, entries[2].Path, a, filepath.Join(a, "sub"), entries[1].Path}
		if got := model.VisibleRows(); !slices.Equal(got, want) || model.SelectedNode().Path != want[0] {
			t.Fatalf("%s tree %v, want %v with first match selected", query, got, want)
		}
		model.SetCursorIndex(6)
		model.CollapseOrParent()
		if model.CursorIndex() != 6 {
			t.Fatal("Left should first collapse the expanded subfolder")
		}
		model.CollapseOrParent()
		if model.CursorIndex() != 5 {
			t.Fatal("Left jumped to an earlier occurrence of the parent")
		}
		model.Expand(filepath.Join(a, "sub"))
		model.Collapse(a)
		if got := model.VisibleRows(); !slices.Equal(got, []string{entries[3].Path, a, b, entries[2].Path, a}) {
			t.Fatalf("collapsing a should hide only that branch: %v", got)
		}
		model.Expand(a)
		if got := model.VisibleRows(); !slices.Equal(got, want) {
			t.Fatalf("reopened tree: %v", got)
		}
	}
}

func TestTreeSearchNewQueryMovesToShallowestLoadedMatch(t *testing.T) {
	m, paths := filterFixture(t)
	m.SetFilter("target")
	m.SetFilter(`\.go$`)
	want := []string{paths["alpha"], paths["deep"], paths["nested"], paths["target"]}
	if got := m.VisibleRows(); !slices.Equal(got, want) || m.CursorIndex() != 0 {
		t.Fatalf("new query: rows=%v cursor=%d", got, m.CursorIndex())
	}
}

func TestRankPathEntriesPrefersTypedCaseWithinDepth(t *testing.T) {
	entries := []fastwalk.Entry{{Relative: "a/Agent"}, {Relative: "b/agent"}, {Relative: "AGENT"}, {Relative: "c/d/agent"}}
	for query, want := range map[string]string{"Agent": "a/Agent", "agent": "b/agent", "^ag.nt$": "b/agent"} {
		hits := RankPathEntries(entries, query)
		if len(hits) != 4 || hits[0].Entry.Relative != "AGENT" || hits[1].Entry.Relative != want ||
			hits[1].Score <= hits[2].Score || hits[3].Entry.Relative != "c/d/agent" {
			t.Errorf("%q: expected shallow hit, then %s, then other case, then deep hit; got %v", query, want, hits)
		}
	}
}

func TestRankPathEntriesPrefersBasenameAndBoundaries(t *testing.T) {
	root := t.TempDir()
	entries := []fastwalk.Entry{
		{Path: filepath.Join(root, "docs", "tree_rows.go"), Relative: "docs/tree_rows.go", Name: "tree_rows.go"},
		{Path: filepath.Join(root, "src", "tree.go"), Relative: "src/tree.go", Name: "tree.go"},
		{Path: filepath.Join(root, "src", "other.go"), Relative: "src/other.go", Name: "other.go"},
	}
	matches := RankPathEntries(entries, "tr")
	if len(matches) != 2 {
		t.Fatalf("matches=%d, want two meaningful matches (not other.go)", len(matches))
	}
	if matches[0].Entry.Name != "tree_rows.go" {
		t.Fatalf("first match=%q, want tree_rows.go", matches[0].Entry.Name)
	}
	if len(matches[0].NamePositions) != 2 {
		t.Fatalf("name positions=%v, want two highlighted runes", matches[0].NamePositions)
	}
}

func TestRankPathEntriesRegexAndHighlight(t *testing.T) {
	entries := []fastwalk.Entry{{Relative: "src/猫2.go", Name: "猫2.go"}, {Relative: "src/a2.go", Name: "a2.go"}}
	m := RankPathEntries(entries, `^猫\d\.go$`)
	if len(m) != 1 || len(m[0].NamePositions) != 5 || m[0].NamePositions[4] != 4 {
		t.Fatalf("match and rune offsets: %+v", m)
	}
	if got := RankPathEntries(entries, `^src/.*\.go$`); len(got) != 2 {
		t.Fatalf("relative paths: %v", got)
	}
}

func TestAsyncSearchEnterOpensRankedMatchWithoutTreeNavigation(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "workspace", "git_editor.go")
	base := NewFileTreeModelWithOptions(root, ModelOptions{InitialLoad: false})
	model := NewSearchModelFromBase(base, []PathMatch{{Entry: fastwalk.Entry{Path: file, Name: "git_editor.go"}}})
	if selected := model.SelectedNode(); selected == nil || selected.Path != file {
		t.Fatalf("selected=%+v, want matching file", selected)
	}
	cmd := model.Update(TreeKeyPressMsg{Key: tea.KeyPressMsg{Code: tea.KeyEnter}})
	if cmd == nil {
		t.Fatal("Enter did not produce file activation")
	}
	msg, ok := cmd().(FileSelectedMsg)
	if !ok || msg.Path != file {
		t.Fatalf("Enter returned %#v", msg)
	}
}

func TestRankPathEntriesExactNameWithRepeatedLetters(t *testing.T) {
	entry := fastwalk.Entry{Path: "/repo/README.md", Relative: "README.md", Name: "README.md"}
	matches := RankPathEntries([]fastwalk.Entry{entry}, "README.md")
	if len(matches) != 1 || matches[0].Entry.Path != entry.Path {
		t.Fatalf("exact filename did not match: %+v", matches)
	}
}

func TestWorkspaceSearchModelMaterializesAncestorsWithoutIO(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "src", "nested", "main.go")
	matches := []PathMatch{{
		Entry: fastwalk.Entry{
			Path: file, Relative: "src/nested/main.go", Name: "main.go",
		},
		NamePositions: []int{0, 1, 2},
	}}
	model := NewSearchModel(root, ModelOptions{}, matches)
	nodes := model.VisibleNodes()
	if len(nodes) != 3 || nodes[0].Name != "src" || nodes[1].Name != "nested" || nodes[2].Path != file ||
		nodes[1].Parent != nodes[0] || nodes[2].Parent != nodes[1] || model.SelectedNode() != nodes[2] {
		t.Fatalf("want src → nested → main.go with the file selected, got %v", model.VisibleRows())
	}
	for _, path := range []string{
		filepath.Join(root, "src"),
		filepath.Join(root, "src", "nested"),
		file,
	} {
		if model.NodeByPath(path) == nil {
			t.Fatalf("missing projected path %q", path)
		}
	}
	if got := model.FilterMatchPositions(file); len(got) != 3 {
		t.Fatalf("file match positions=%v", got)
	}
}

func TestPickerFileTreeDoesNotSynchronouslyLoadUnloadedChildOnFilter(t *testing.T) {
	root := t.TempDir()
	model := NewPickerFileTreeModel(root, false)
	model.SetDirectoryEntries(root, []DirectoryEntry{{Name: "src", Path: filepath.Join(root, "src"), IsDir: true}})
	model.SetDirectoryLoader(func(context.Context, string) tea.Cmd { return nil })
	model.SetFilter("src")
	if node := model.NodeByPath(filepath.Join(root, "src")); node == nil || !node.IsDir {
		t.Fatal("filter removed loaded picker directory")
	}
}
