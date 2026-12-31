//go:build !js

package sessionimport

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestOpeningUsesExactIndexedSource(t *testing.T) {
	for _, want := range fixtures {
		t.Run(want.source, func(t *testing.T) {
			ctx := t.Context()
			catalog, home := fixtureCatalog(t, want.source)
			before := checksums(t, home)
			idx := NewIndex(t.TempDir())
			if _, err := idx.Refresh(ctx, catalog); err != nil {
				t.Fatal(err)
			}
			page, err := idx.Browse(ctx, Query{})
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range page.Entries {
				if e.ID != want.sessionID {
					continue
				}
				opening, err := idx.Latest(ctx, catalog, e)
				if err != nil || len(opening.Record.Messages) == 0 || opening.Version == "" {
					t.Fatal(e.ID, err)
				}
				whole, err := idx.Complete(ctx, catalog, e, opening.Version)
				if err != nil || whole.ID != e.ID {
					t.Fatal(e.ID, err)
				}
				checkFixture(t, want, whole)
				if !reflect.DeepEqual(before, checksums(t, home)) {
					t.Fatal("source changed")
				}
				if _, err = idx.Complete(ctx, catalog, e, opening.Version+"X"); err == nil {
					t.Fatal("wrong version accepted")
				}
				e.Store = "other"
				if _, err = idx.Latest(ctx, catalog, e); err == nil {
					t.Fatal("wrong store accepted")
				}
				return
			}
			t.Fatal("fixture not found")
		})
	}
}

func largeOpening(t testing.TB, size int64) (*Index, *Catalog, Entry, string) {
	t.Helper()
	c := piCatalog(t, 1)
	dir := filepath.Join(c.Env.Home, ".pi", "agent", "sessions", "--work--")
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, files[0].Name())
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	w := bufio.NewWriterSize(f, 1<<20)
	body := strings.Repeat("q", 4096)
	var n int64
	for k := 0; n < size; k++ {
		count, err := fmt.Fprintf(w, `{"type":"message","id":"m%d","timestamp":"2026-12-01T00:00:01Z","message":{"role":"user","content":[{"type":"text","text":"%s"}]}}`+"\n", k, body)
		if err != nil {
			t.Fatal(err)
		}
		n += int64(count)
	}
	fmt.Fprintln(w, `{"type":"message","id":"last","timestamp":"2026-12-01T00:00:02Z","message":{"role":"user","content":[{"type":"text","text":"Newest turn"}]}}`)
	if err = w.Flush(); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	idx := NewIndex(t.TempDir())
	if _, err := idx.Refresh(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	page, err := idx.Browse(t.Context(), Query{})
	if err != nil || len(page.Entries) != 1 {
		t.Fatal(page, err)
	}
	return idx, c, page.Entries[0], path
}

func TestOpeningNeverSavesATailOrAMixedRecord(t *testing.T) {
	idx, c, e, path := largeOpening(t, 2<<20)
	ctx := t.Context()
	o, err := idx.Latest(ctx, c, e)
	if err != nil || !o.Partial {
		t.Fatal(err)
	}
	full, err := idx.Complete(ctx, c, e, o.Version)
	if err != nil || len(full.Messages) <= len(o.Record.Messages) || full.Messages[0].Text() != "Task 0" || full.Messages[len(full.Messages)-1].Text() != "Newest turn" {
		t.Fatal(err)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	offset := len(content) / 2
	offset += bytes.Index(content[offset:], []byte("qqqq"))
	content[offset] = 'r'
	if err = os.WriteFile(path, content, 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.Chtimes(path, e.Modified, e.Modified); err != nil {
		t.Fatal(err)
	}
	if _, err = idx.Complete(ctx, c, e, o.Version); err == nil {
		t.Fatal("same-size, restored-mtime rewrite accepted")
	}
}

func BenchmarkHistoryOpening100MB(b *testing.B) {
	idx, c, e, _ := largeOpening(b, 100_000_000)
	for b.Loop() {
		o, err := idx.Latest(b.Context(), c, e)
		if err != nil || !o.Partial {
			b.Fatal(err)
		}
		messages := o.Record.Messages
		if len(messages) == 0 || messages[len(messages)-1].Text() != "Newest turn" {
			b.Fatal("missing last turn")
		}
	}
	checkIndexBudget(b, 100*time.Millisecond)
}

func TestOpeningUsesStoreNotClientPaths(t *testing.T) {
	ctx := t.Context()
	a := piCatalog(t, 1)
	b := piCatalog(t, 1)
	other := filepath.Join(b.Env.Home, ".pi", "agent")
	dir := filepath.Join(other, "sessions", "--work--")
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, files[0].Name())
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, bytes.ReplaceAll(data, []byte("Task 0"), []byte("Task B")), 0600); err != nil {
		t.Fatal(err)
	}
	a.Accounts = []AccountHome{{Source: "pi", Variable: "PI_CODING_AGENT_DIR", Directory: other, Program: Program{AccountID: "other"}}}
	idx := NewIndex(t.TempDir())
	if _, err = idx.Refresh(ctx, a); err != nil {
		t.Fatal(err)
	}
	p, err := idx.Browse(ctx, Query{})
	if err != nil || len(p.Entries) != 2 {
		t.Fatal(p, err)
	}
	first, second := p.Entries[0], p.Entries[1]
	if first.AccountID == "other" {
		first, second = second, first
	}
	if first.ID != second.ID || first.Store == second.Store {
		t.Fatal(p)
	}
	second.Home = first.Home
	o, err := idx.Latest(ctx, a, second)
	if err != nil || o.Record.Messages[0].Text() != "Task B" || o.Entry.Home == first.Home {
		t.Fatal(err)
	}
	if _, err = idx.Complete(ctx, a, first, o.Version); err == nil {
		t.Fatal("wrong selection accepted")
	}
	a.Accounts = nil
	if _, err = idx.Complete(ctx, a, second, o.Version); err == nil {
		t.Fatal("removed store accepted")
	}
}
