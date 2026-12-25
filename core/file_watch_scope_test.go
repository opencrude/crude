package core

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"crude/core/internal/filewatch"
	"crude/workspace/pathbrowse"

	"crude/core/coreprotocol"
	"crude/types/setting"
	"crude/types/statuscenter"
	"crude/workspace"
)

func attachTopLevelWatch(t *testing.T, root string) (*resourceWire, string, *workspace.Workspace) {
	t.Helper()
	setCoreTestHome(t, root)
	t.Setenv("CRUDE_HOME", t.TempDir())
	r, err := New(func(path string) (*workspace.Workspace, error) {
		w := workspace.NewWorkspace(path, "", "", setting.Settings{}, coreTestLogger{})
		w.SetAppDefaults(setting.App{})
		return w, nil
	}, filepath.Join(t.TempDir(), "receipts.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := r.Close(); err != nil {
			t.Error(err)
		}
	})
	wire := newResourceWire(t, r, "browser")
	var attached coreprotocol.AttachResult
	wire.call(t, "", coreprotocol.Attach, &coreprotocol.AttachRequest{Root: root, Entry: coreprotocol.EntryIntent{Explicit: true}}, &attached)
	return wire, attached.WorkspaceID, r.Workspaces()[0]
}

func TestTopLevelWatchUpdatesBrowsedFoldersAndBuildsIndexOnQuery(t *testing.T) {
	root := t.TempDir()
	shown := filepath.Join(root, "browse")
	hidden := filepath.Join(root, "other")
	for _, dir := range []string{shown, hidden} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	wire, id, owner := attachTopLevelWatch(t, root)
	updates := resourceTopic[coreprotocol.WorkspaceUpdate](t, wire.c, id, coreprotocol.TopicWorkspace)
	nextResourcePublication(t, updates, func(u coreprotocol.WorkspaceUpdate) bool { return u.Snapshot != nil })
	wire.call(t, id, coreprotocol.ClientFilesBrowse, &coreprotocol.FilePathRequest{Path: shown}, new(coreprotocol.ClientDirectoryEntries))
	outside := filepath.Join(hidden, "unopened.txt")
	visible := filepath.Join(shown, "appeared.txt")
	for _, p := range []string{outside, visible} {
		if err := os.WriteFile(p, []byte("uniqueSearchWord"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	nextResourcePublication(t, updates, func(u coreprotocol.WorkspaceUpdate) bool {
		for _, f := range u.Files {
			if f.Path == outside {
				t.Fatal("observed a file in an unread subtree")
			}
		}
		return slices.ContainsFunc(u.Files, func(f coreprotocol.FileChange) bool { return f.Path == visible })
	})
	var cat pathbrowse.Catalog
	wire.call(t, id, coreprotocol.FilesCatalog, &coreprotocol.FileCatalogRequest{}, &cat)
	found := false
	for _, entry := range cat.Entries {
		found = found || entry.Path == outside
	}
	if !found {
		t.Fatal("Go to File missed unopened subtree")
	}
	var hits coreprotocol.FileSearchResult
	wire.call(t, id, coreprotocol.FilesSearch, &coreprotocol.FileSearchRequest{Query: "uniqueSearchWord"}, &hits)
	if matches, err := hits.Matches(); err != nil || len(matches) != 2 {
		t.Fatalf("Find in Files returned %d matches: %v", len(matches), err)
	}
	if owner.TextIndex.Ready() || owner.LSPMgr.Assembly().FilesSeen != 0 {
		t.Fatal("browsing started an unsolicited index/assembly")
	}
	owner.TextIndex.Related("uniqueSearchWord", 1, nil)
	deadline := time.Now().Add(4 * time.Second)
	for !owner.TextIndex.Ready() && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if !owner.TextIndex.Ready() || owner.TextIndex.Stats().Files != 2 {
		t.Fatal("content query did not build the full index", owner.TextIndex.Stats())
	}
}

// Reach the real retained actor and status owner. A permission warning must
// name an affected directory, clear after recovery, and leave ranking usable.
func TestTopLevelWatchReportsAndResolvesDeniedCoverage(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "denied")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for name, token := range map[string]string{"visible.txt": "availableContent", filepath.Join("denied", "hidden.txt"): "restoredContent"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(token), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(dir, 0); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(dir, 0700) }()
	if _, err := os.ReadDir(dir); !os.IsPermission(err) {
		t.Skip("fixture needs an enforced directory permission denial")
	}
	_, _, ws := attachTopLevelWatch(t, root)
	idx := ws.TextIndex
	idx.Related("availableContent", 1, nil)
	issueAt := func(resolved bool) bool {
		return slices.ContainsFunc(ws.Status.Issues(), func(i statuscenter.IssueSnapshot) bool {
			return !i.ResolvedAt.IsZero() == resolved && strings.Contains(i.Detail, dir)
		})
	}
	watchAwait(t, "unreadable folder and readable ranking", func() bool { return issueAt(false) && len(idx.Related("availableContent", 1, nil)) == 1 })
	if idx.Complete() {
		t.Fatal("permission error reported complete content coverage")
	}
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	watchAwait(t, "resolved warning and previously unreadable content", func() bool {
		return issueAt(true) && idx.Complete() && len(idx.Related("restoredContent", 1, nil)) == 1
	})
}

// A moved build output large enough that the native observer must resync.
const oversizedWatchFixture = 1024

func startCoreFileWatch(root string, publish func(coreprotocol.FileChange), notify func(context.Context, string, int), reliable func(bool)) (*filewatch.Watch, error) {
	feed := filewatch.Feed{Publish: publish, Coverage: func(c filewatch.Coverage) { reliable(c.Complete()) }}
	if notify != nil {
		feed.Notify = func(ctx context.Context, changes []filewatch.Change) {
			for _, change := range changes {
				if ctx.Err() != nil {
					return
				}
				notify(ctx, change.Path, change.Kind)
			}
		}
	}
	return feed.Start(root, nil)
}
