package workspace

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"crude/types/openwork"
)

// Many windows report at the same time. No report is lost, a report that the
// core refuses changes nothing, and the record is on the disk.
func TestReportsFromManyWindowsAreAllKept(t *testing.T) {
	t.Setenv("CRUDE_HOME", t.TempDir())
	root := t.TempDir()
	db, err := OpenWorkspaceDB(root)
	if err != nil {
		t.Fatal(err)
	}
	var reports sync.WaitGroup
	for i := range 24 {
		path := filepath.Join(root, fmt.Sprint(i))
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		reports.Go(func() {
			if err := db.ReportOpenWork(t.Context(), openwork.Change{Open: map[string]string{path: "", path + ".closed": ""}}); err != nil {
				t.Error(err)
			}
			if err := db.ReportOpenWork(t.Context(), openwork.Change{Close: []string{path + ".closed"}}); err != nil {
				t.Error(err)
			}
		})
	}
	reports.Wait()
	if err := db.ReportOpenWork(t.Context(), openwork.Change{Open: map[string]string{"": "no path"}}); err == nil {
		t.Error("a broken report was accepted")
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if db, err = OpenWorkspaceDB(root); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	record, err := db.OpenWork(t.Context())
	if err != nil || len(record.Files) != 24 {
		t.Fatalf("%d open files, want 24: %v", len(record.Files), err)
	}
	// A damaged row does not stop the workspace; the next report starts again.
	if err := db.SetSetting(openWorkKey, "{"); err != nil {
		t.Fatal(err)
	}
	db.openWork = openWork{}
	if record, err = db.OpenWork(t.Context()); err != nil || record.Last != 0 {
		t.Fatalf("%+v, %v", record, err)
	}
}
