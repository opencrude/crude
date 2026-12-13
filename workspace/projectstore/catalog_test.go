package projectstore

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"crude/internal/fileuri"
)

func TestCatalogRechecksMissingFolderWithoutReopeningStorage(t *testing.T) {
	project, saved := savedWorkspaceFixture(t)
	if err := os.RemoveAll(project); err != nil {
		t.Fatal(err)
	}
	if rows, err := List(t.Context()); err != nil || len(rows) != 0 {
		t.Fatalf("removed folder appeared in recent workspaces: %+v, %v", rows, err)
	}

	// No SQL reader can acquire a lease here. A refresh of a known missing
	// folder must finish without waiting for one or timing out.
	release, err := lockWorkspaceStorage(t.Context(), true)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	rows, err := List(ctx)
	cancel()
	release()
	if err != nil || len(rows) != 0 {
		t.Fatalf("refresh revisited saved storage for a missing folder: %+v, %v", rows, err)
	}

	if err := os.Mkdir(project, 0700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", fileuri.FromPath(filepath.Join(saved, "workspace.db")))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`UPDATE workspace_metadata SET value='300' WHERE key='last_accessed_at';
		INSERT INTO workspace_sessions VALUES(0)`); err != nil {
		t.Fatal(err)
	}
	rows, err = List(t.Context())
	if err != nil || len(rows) != 1 || rows[0].ProjectDir != project || rows[0].LastAccessed != 300 || rows[0].SessionCount != 2 {
		t.Fatalf("restored folder did not return with current details: %+v, %v", rows, err)
	}
}

func TestCatalogRechecksDatabaseChangedInWAL(t *testing.T) {
	project, saved := savedWorkspaceFixture(t)
	if err := os.RemoveAll(project); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", fileuri.FromPath(filepath.Join(saved, "workspace.db")))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("PRAGMA journal_mode=WAL"); err != nil {
		t.Fatal(err)
	}
	if rows, err := List(t.Context()); err != nil || len(rows) != 0 {
		t.Fatalf("missing folder: %+v, %v", rows, err)
	}
	replacement := t.TempDir()
	if _, err := db.Exec(`UPDATE workspace_metadata SET value=? WHERE key='project_dir'`, replacement); err != nil {
		t.Fatal(err)
	}
	if rows, err := List(t.Context()); err != nil || len(rows) != 1 || rows[0].ProjectDir != replacement {
		t.Fatalf("WAL change was not visible: %+v, %v", rows, err)
	}
}

func BenchmarkCatalogMissingFolders(b *testing.B) {
	b.Setenv("CRUDE_HOME", b.TempDir())
	root := b.TempDir()
	for i := range 128 {
		project := filepath.Join(root, fmt.Sprint(i))
		path, err := DBPath(project)
		if err != nil {
			b.Fatal(err)
		}
		db, err := sql.Open("sqlite", fileuri.FromPath(path))
		if err != nil {
			b.Fatal(err)
		}
		_, err = db.Exec(`CREATE TABLE workspace_metadata(key TEXT PRIMARY KEY, value TEXT NOT NULL);
			CREATE TABLE workspace_sessions(db_missing INTEGER NOT NULL);
			INSERT INTO workspace_metadata VALUES('project_dir', ?)`, project)
		if closeErr := db.Close(); err != nil || closeErr != nil {
			b.Fatal(err, closeErr)
		}
	}
	if _, err := List(b.Context()); err != nil {
		b.Fatal(err)
	}
	for b.Loop() {
		if rows, err := List(b.Context()); err != nil || len(rows) != 0 {
			b.Fatalf("refresh: %v, %v", rows, err)
		}
	}
}
