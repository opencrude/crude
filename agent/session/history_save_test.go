package session

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"crude/agent/sessionimport"
)

func TestOpenedHistoryHasOneIDPerStore(t *testing.T) {
	record := readFixture(t, "pi")
	dir := t.TempDir()
	home := t.TempDir()
	root := t.TempDir()
	ctx := t.Context()
	var wg sync.WaitGroup
	ids := make([]string, 3)
	for n := range ids {
		wg.Go(func() {
			id, _, err := SaveOpenedHistory(ctx, testConfig(), home, dir, root, record, sessionimport.Entry{ID: record.ID, Source: record.Source, Store: "first"})
			if err != nil {
				t.Error(err)
			}
			ids[n] = id
		})
	}
	wg.Wait()
	if ids[0] == "" || ids[0] != ids[1] || ids[0] != ids[2] {
		t.Fatal(ids)
	}
	other, exists, err := SaveOpenedHistory(ctx, testConfig(), home, dir, root, record, sessionimport.Entry{ID: record.ID, Source: record.Source, Store: "second"})
	if err != nil || exists || other == ids[0] {
		t.Fatal(other, exists, err)
	}
	entries := []sessionimport.Entry{{ID: record.ID, Source: record.Source, Store: "first"}, {ID: record.ID, Source: record.Source, Store: "second"}, {ID: record.ID, Source: record.Source, Store: "third"}}
	MarkImportedHistory(dir, entries)
	if entries[0].Imported != ids[0] || entries[1].Imported != other || entries[2].Imported != "" {
		t.Fatal(entries)
	}
	s, err := ResumeSessionWithDir(filepath.Join(dir, ids[0]+".db"), testConfig(), home, dir)
	if err != nil {
		t.Fatal(err)
	}
	rows := s.MessagesWithMeta()
	s.Close()
	opened, err := HistoryRows(record, false)
	if err != nil || len(rows) != len(opened) {
		t.Fatal(len(rows), len(opened), err)
	}
	for n, row := range rows {
		if row.Msg.Role != opened[n].Msg.Role || row.Msg.Content.String() != opened[n].Msg.Content.String() || row.Turn != opened[n].Turn || row.Meta.ModelID != opened[n].Meta.ModelID {
			t.Fatalf("opening differs at %d", n)
		}
	}
	id, exists, err := SaveOpenedHistory(ctx, testConfig(), home, dir, root, record, sessionimport.Entry{ID: record.ID, Source: record.Source, Store: "first"})
	if err != nil || !exists || id != ids[0] {
		t.Fatal(id, exists, err)
	}
}

func TestOpenedHistoryReusesReviewedImport(t *testing.T) {
	record := readFixture(t, "pi")
	dir := t.TempDir()
	first, err := importFixture(t, record, dir, false)
	if err != nil {
		t.Fatal(err)
	}
	id, existing, err := SaveOpenedHistory(t.Context(), testConfig(), t.TempDir(), dir, t.TempDir(), record, sessionimport.Entry{ID: record.ID, Source: record.Source, Store: "one"})
	if err != nil || !existing || id != first {
		t.Fatal(id, existing, err)
	}
	if err = ForgetImportedHistory(dir, id); err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(filepath.Join(dir, id+".db")); err != nil {
		t.Fatal(err)
	}
	entries := []sessionimport.Entry{{ID: record.ID, Source: record.Source, Store: "one"}}
	MarkImportedHistory(dir, entries)
	if entries[0].Imported != "" {
		t.Fatal(entries)
	}
}

func TestOpenedHistoryChangesAreNewUnlessOwned(t *testing.T) {
	record := readFixture(t, "pi")
	dir, home, root := t.TempDir(), t.TempDir(), t.TempDir()
	e := sessionimport.Entry{Source: record.Source, ID: record.ID, Store: "store", Size: 32, Modified: time.Now(), Updated: time.Now()}
	save := func(existing bool) string {
		t.Helper()
		id, reused, err := SaveOpenedHistory(t.Context(), testConfig(), home, dir, root, record, e)
		if err != nil || reused != existing || id == "" {
			t.Fatal(id, reused, err)
		}
		return id
	}
	check := func(want string) {
		t.Helper()
		rows := []sessionimport.Entry{e}
		MarkImportedHistory(dir, rows)
		if rows[0].Imported != want {
			t.Fatal(rows, want)
		}
	}
	id := save(false)
	check(id)
	e.Modified = e.Modified.Add(time.Second)
	check("")
	if save(true) != id {
		t.Fatal("metadata-only change duplicated chat")
	}
	check(id)
	e.Updated = e.Updated.Add(time.Second)
	check("")
	record.Title += " revised"
	other := save(false)
	if other == id || !sessionSaved(dir, id) || save(true) != other {
		t.Fatal(id, other)
	}
	check(other)
	ledger, err := readImportLedger(dir)
	if err != nil {
		t.Fatal(err)
	}
	key := storeImportKey(e.Source, e.ID, e.Store)
	old := ledger.Entries[key]
	old.Stamp = nil
	ledger.Entries[key] = old
	if err := writeImportLedger(dir, ledger); err != nil {
		t.Fatal(err)
	}
	e.Size++
	check(other)
}
