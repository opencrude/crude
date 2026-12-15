package filetree

import (
	"context"
	"path/filepath"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/third_party/fastwalk"
)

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
	if len(nodes) != 3 {
		t.Fatalf("visible nodes=%d, want ancestors plus file", len(nodes))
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
