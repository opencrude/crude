//go:build !js

package sessionimport

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"crude/internal/fileuri"
)

func piCatalog(t testing.TB, n int) *Catalog {
	t.Helper()
	home := t.TempDir()
	writePiSessions(t, home, n)
	return NewCatalog(Environment{Home: home, GOOS: "linux", Getenv: func(string) string { return "" }})
}

func TestIndexRefreshRestartAndRemoval(t *testing.T) {
	ctx := t.Context()
	c := piCatalog(t, 81)
	dir := t.TempDir()
	idx := NewIndex(dir)
	result, err := idx.Refresh(ctx, c)
	if err != nil || result.Changed != 81 || len(result.Problems) != 0 {
		t.Fatal(result, err)
	}
	page, err := idx.Browse(ctx, Query{Limit: 12, Workspace: "/work", Text: "TASK"})
	if err != nil || len(page.Entries) != 12 || page.Next == "" || len(page.Counts) != 1 || page.Counts[0].Matching != 81 {
		t.Fatal(page, err)
	}
	next, err := idx.Browse(ctx, Query{After: page.Next, Limit: 100})
	if err != nil || len(next.Entries) != 69 || next.Next != "" || !entryBefore(page.Entries[11], next.Entries[0]) {
		t.Fatal(next, err)
	}
	folders, err := idx.Folders(ctx, Query{})
	if err != nil || len(folders.Folders) != 1 || folders.Folders[0].Count != 81 || folders.Folders[0].Path != "/work" {
		t.Fatal(folders, err)
	}
	result, err = idx.Refresh(ctx, c)
	if err != nil || result.Changed != 0 || result.Scanned != 81 {
		t.Fatal(result, err)
	}
	entry := page.Entries[0]
	_, _, path, err := splitLocator(entry.Locator)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}
	idx = NewIndex(dir)
	old, err := idx.Browse(ctx, Query{Limit: 1})
	if err != nil || len(old.Entries) != 1 || old.Entries[0].ID != entry.ID || old.Refreshed.IsZero() {
		t.Fatal(old, err)
	}
	result, err = idx.Refresh(ctx, c)
	if err != nil || result.Removed != 1 || result.Changed != 0 {
		t.Fatal(result, err)
	}
	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err = idx.Refresh(cancelCtx, c); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestIndexedFixtures(t *testing.T) {
	for _, want := range fixtures {
		t.Run(want.source, func(t *testing.T) {
			c, root := fixtureCatalog(t, want.source)
			before := checksums(t, root)
			idx := NewIndex(t.TempDir())
			result, err := idx.Refresh(t.Context(), c)
			if err != nil || len(result.Problems) != 0 {
				t.Fatal(result, err)
			}
			page, err := idx.Browse(t.Context(), Query{})
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, entry := range page.Entries {
				if entry.Source == want.source && entry.ID == want.sessionID && entry.Home != "" && entry.Store != "" && !entry.Modified.IsZero() && entry.Title != "" {
					found = true
				}
			}
			if !found {
				t.Fatalf("missing %s: %+v", want.sessionID, page)
			}
			again, err := idx.Refresh(t.Context(), c)
			if err != nil || again.Changed != 0 {
				t.Fatal(again, err)
			}
			if !reflect.DeepEqual(before, checksums(t, root)) {
				t.Fatal("source changed")
			}
		})
	}
}

func BenchmarkHistoryIndex(b *testing.B) {
	c := piCatalog(b, 5000)
	ctx := b.Context()
	dir := b.TempDir()
	idx := NewIndex(dir)
	result, err := idx.Refresh(ctx, c)
	if err != nil || result.Changed != 5000 {
		b.Fatal(result, err)
	}
	for _, cold := range []bool{false, true} {
		name := "List"
		if cold {
			name = "Restart"
		}
		b.Run(name, func(b *testing.B) {
			for b.Loop() {
				i := idx
				if cold {
					i = NewIndex(dir)
				}
				page, err := i.Browse(ctx, Query{Text: "task", Workspace: "/work"})
				if err != nil || len(page.Entries) != 50 || page.Counts[0].Matching != 5000 {
					b.Fatal(err)
				}
			}
			checkIndexBudget(b, 50*time.Millisecond)
		})
	}
	b.Run("FirstPage", func(b *testing.B) {
		d := b.TempDir()
		for b.Loop() {
			i := NewIndex(d)
			run, cancel := context.WithCancel(ctx)
			done := make(chan error, 1)
			go func() { _, err := i.Refresh(run, c); done <- err }()
			for {
				p, err := i.Browse(ctx, Query{})
				if err != nil {
					b.Fatal(err)
				}
				if len(p.Entries) == 50 {
					break
				}
				select {
				case err := <-done:
					b.Fatalf("ended before first page: %v", err)
				case <-time.After(time.Millisecond):
				}
			}
			b.StopTimer()
			cancel()
			if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
				b.Fatal(err)
			}
			if err := os.RemoveAll(d); err != nil {
				b.Fatal(err)
			}
			b.StartTimer()
		}
		checkIndexBudget(b, 200*time.Millisecond)
	})
	b.Run("Changed", func(b *testing.B) {
		page, _ := idx.Browse(ctx, Query{Limit: 1})
		_, _, path, _ := splitLocator(page.Entries[0].Locator)
		if !filepath.IsAbs(path) {
			b.Fatal(path)
		}
		for b.Loop() {
			b.StopTimer()
			now := time.Now()
			if err := os.Chtimes(path, now, now); err != nil {
				b.Fatal(err)
			}
			b.StartTimer()
			r, err := idx.Refresh(ctx, c)
			if err != nil || r.Changed != 1 {
				b.Fatal(r, err)
			}
		}
		checkIndexBudget(b, 20*time.Millisecond)
	})
}
func checkIndexBudget(b *testing.B, budget time.Duration) {
	b.Helper()
	if elapsed := b.Elapsed() / time.Duration(b.N); elapsed >= budget {
		b.Fatalf("%s per operation, want under %s", elapsed, budget)
	}
}

func TestIndexSmallUpdateSurvivesRestartAndTornCacheRebuilds(t *testing.T) {
	ctx := t.Context()
	c := piCatalog(t, 20)
	dir := t.TempDir()
	idx := NewIndex(dir)
	if _, err := idx.Refresh(ctx, c); err != nil {
		t.Fatal(err)
	}
	page, err := idx.Browse(ctx, Query{})
	if err != nil {
		t.Fatal(err)
	}
	e := page.Entries[19]
	_, _, path, _ := splitLocator(e.Locator)
	now := e.Modified.Add(time.Hour)
	if err = os.Chtimes(path, now, now); err != nil {
		t.Fatal(err)
	}
	result, err := idx.Refresh(ctx, c)
	if err != nil || result.Changed != 1 {
		t.Fatal(result, err)
	}
	page, err = NewIndex(dir).Browse(ctx, Query{})
	if err != nil || len(page.Entries) != 20 || page.Entries[0].ID != e.ID || !page.Entries[0].Modified.Equal(now) {
		t.Fatal(page, err)
	}
	info, err := os.Stat(idx.file)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Truncate(idx.file, info.Size()-1); err != nil {
		t.Fatal(err)
	}
	idx = NewIndex(dir)
	page, err = idx.Browse(ctx, Query{})
	if err != nil || len(page.Entries) != 0 {
		t.Fatal(page, err)
	}
	result, err = idx.Refresh(ctx, c)
	if err != nil || result.Changed != 20 {
		t.Fatal(result, err)
	}
}

// OpenCode keeps its subagents as sessions beside the one that started them.
func TestIndexNamesTheParentOfAnOpenCodeSubagent(t *testing.T) {
	catalog, root := fixtureCatalog(t, "opencode")
	db, err := sql.Open("sqlite", fileuri.SQLiteDSN(filepath.Join(root, "home", ".local", "share", "opencode", "opencode.db"), ""))
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		`INSERT INTO session (id, parent_id, project_id, slug, directory, title, version, time_created, time_updated)
		SELECT 'ses_child', id, project_id, 'child', directory, 'Explore the code', version, 1798143100000, 1798143100003 FROM session LIMIT 1`,
		`INSERT INTO session_message (id, session_id, type, seq, time_created, time_updated, data) VALUES ('m1', 'ses_child', 'user', 1, 1798143100000, 1798143100000, '{"text":"Explore"}')`,
	} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if _, err := NewIndex(dir).Refresh(t.Context(), catalog); err != nil {
		t.Fatal(err)
	}
	page, err := NewIndex(dir).Browse(t.Context(), Query{}) // also after a restart
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range page.Entries {
		if entry.ID == "ses_child" {
			if entry.Parent == "" || entry.Parent == entry.ID || strings.Contains(entry.Parent, ":") {
				t.Fatalf("the parent is %q", entry.Parent)
			}
			return
		}
	}
	t.Fatalf("no subagent in %+v", page.Entries)
}
