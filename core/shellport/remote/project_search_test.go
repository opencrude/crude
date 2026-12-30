package remote

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"crude/types/usertext"
	"crude/workspace"
	"crude/workspace/eventbus"
	"crude/workspace/fileio"
)

func TestConnectedProjectSearchScope(t *testing.T) {
	t.Setenv("CRUDE_HOME", t.TempDir())
	cfg := settingsTestOptions(t)
	write := func(rel string) {
		t.Helper()
		p := filepath.Join(cfg.Root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("shared shared\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, rel := range []string{"src/nested/main.go", "src/nested/main_test.go", "src/main.txt", "else/main.go"} {
		write(rel)
	}
	w, err := Attach(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	events := make(chan any, 64)
	bus := eventbus.New()
	bus.SetSink(pushSink{events})
	w.SetEventBus(bus)
	w.StartReplica()
	search := func(query string, opts fileio.ProjectSearchOptions) workspace.ProjectSearchResult {
		t.Helper()
		id := w.StartProjectSearch(query, opts)
		timer := time.NewTimer(15 * time.Second)
		defer timer.Stop()
		for {
			select {
			case msg := <-events:
				if hit, ok := msg.(workspace.ProjectSearchCompletedMsg); ok && hit.Result.RequestID == id {
					return hit.Result
				}
			case <-timer.C:
				t.Fatal("project search did not return")
			}
		}
	}
	opts := fileio.ProjectSearchOptions{Folder: "src", Files: `**\*.go, !*_test.go`}
	found := search("shared", opts)
	if found.Err != nil || len(found.Matches) != 2 || found.Matches[0].RelativePath != "src/nested/main.go" || found.Matches[1].RelativePath != found.Matches[0].RelativePath {
		t.Fatal(found.Matches, found.Err)
	}
	// A new matching file is not part of the reviewed result set.
	write("src/late.go")
	edits, skipped, err := w.PlanProjectReplace(t.Context(), found.Matches[1:], "shared", "changed", opts)
	if err != nil || skipped != 0 || len(edits) != 1 || edits[0].RelativePath != "src/nested/main.go" || edits[0].NewContent != "shared changed\n" {
		t.Fatal(edits, skipped, err)
	}
	for _, path := range []string{"else/main.go", "src/late.go"} {
		stale := found.Matches[0]
		stale.Path = filepath.Join(cfg.Root, path)
		if edits, _, err := w.PlanProjectReplace(t.Context(), []fileio.ProjectSearchMatch{stale}, "shared", "changed", opts); err == nil || len(edits) != 0 {
			t.Fatalf("an old label substituted the unlisted file %s", path)
		}
	}
	changed := opts
	changed.Files = "*.txt"
	if edits, _, err := w.PlanProjectReplace(t.Context(), found.Matches, "shared", "changed", changed); err == nil || len(edits) != 0 {
		t.Fatal("replace ignored the changed mask")
	}
	opts.NamesOnly = true
	names := search("main", opts)
	if names.Err != nil || len(names.Matches) != 1 || !names.Matches[0].NameOnly || names.Matches[0].RelativePath != "src/nested/main.go" {
		t.Fatal(names.Matches, names.Err)
	}
	opts.Files = "*.go, bad["
	if bad := search("main", opts); bad.Err == nil || !strings.Contains(usertext.Reason(bad.Err), "bad[") || len(bad.Matches) != 0 {
		t.Fatal("mask error did not reach the shell", bad.Err)
	}
	opts.Files = ""
	opts.Folder = "missing"
	if bad := search("main", opts); bad.Err == nil || !strings.Contains(usertext.Reason(bad.Err), "missing") || len(bad.Matches) != 0 {
		t.Fatal("folder error did not reach the shell", bad.Err)
	}
}
