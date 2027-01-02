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

// A new core knows the folders that the last one missed, without opening their
// databases, and a folder that came back while Crude was closed still appears.
func TestCatalogRemembersMissingFoldersAcrossCores(t *testing.T) {
	project, _ := savedWorkspaceFixture(t)
	if err := os.RemoveAll(project); err != nil {
		t.Fatal(err)
	}
	if rows, err := List(t.Context()); err != nil || len(rows) != 0 {
		t.Fatalf("missing folder: %+v, %v", rows, err)
	}
	restart := func() { missingFolders = missingCatalog{} }
	restart()
	release, err := lockWorkspaceStorage(t.Context(), true) // nobody can open a database
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	rows, err := List(ctx)
	cancel()
	release()
	if err != nil || len(rows) != 0 {
		t.Fatalf("the next core opened the database of a missing folder: %+v, %v", rows, err)
	}

	if err := os.Mkdir(project, 0700); err != nil {
		t.Fatal(err)
	}
	restart()
	if rows, err := List(t.Context()); err != nil || len(rows) != 1 || rows[0].ProjectDir != project {
		t.Fatalf("the folder that came back: %+v, %v", rows, err)
	}

	// A damaged file costs time, not workspaces.
	if err := os.WriteFile(missingCatalogPath(missingFolders.root), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	restart()
	if rows, err := List(t.Context()); err != nil || len(rows) != 1 {
		t.Fatalf("with a damaged file: %+v, %v", rows, err)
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

// A record hides only the workspace and the database that it was made from.
func TestCatalogRecordHidesNoOtherWorkspace(t *testing.T) {
	restart := func() { missingFolders = missingCatalog{} }

	t.Run("replaced database", func(t *testing.T) {
		project, saved := savedWorkspaceFixture(t)
		if err := os.RemoveAll(project); err != nil {
			t.Fatal(err)
		}
		if rows, err := List(t.Context()); err != nil || len(rows) != 0 {
			t.Fatalf("missing folder: %+v, %v", rows, err)
		}
		path := filepath.Join(saved, "workspace.db")
		before, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		replacement := t.TempDir()
		db, err := sql.Open("sqlite", fileuri.FromPath(path))
		if err != nil {
			t.Fatal(err)
		}
		_, err = db.Exec(`UPDATE workspace_metadata SET value=? WHERE key='project_dir'`, replacement)
		if closeErr := db.Close(); err != nil || closeErr != nil {
			t.Fatal(err, closeErr)
		}
		// A copy from a backup can keep the size and the time.
		if err := os.Chtimes(path, before.ModTime(), before.ModTime()); err != nil {
			t.Fatal(err)
		}
		if after, err := os.Stat(path); err != nil || after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) {
			t.Fatalf("the fixture changed the size or the time: %v", err)
		}
		restart()
		if rows, err := List(t.Context()); err != nil || len(rows) != 1 || rows[0].ProjectDir != replacement {
			t.Fatalf("the replaced database is hidden: %+v, %v", rows, err)
		}
	})

	t.Run("record of another project", func(t *testing.T) {
		project, saved := savedWorkspaceFixture(t)
		_, revision := databaseRevision(filepath.Join(saved, "workspace.db"))
		root, err := Root()
		if err != nil || revision == "" {
			t.Fatal(err, revision)
		}
		restart()
		missingFolders.load(root)
		missingFolders.keep(map[string]missingFolder{filepath.Base(saved): {filepath.Join(t.TempDir(), "gone"), revision}})
		restart()
		if rows, err := List(t.Context()); err != nil || len(rows) != 1 || rows[0].ProjectDir != project {
			t.Fatalf("a wrong record hides the workspace: %+v, %v", rows, err)
		}
	})
}

// BenchmarkCatalogMissingFolders lists workspaces whose folders are gone: in a
// core that runs, and in one that has just started.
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
	time.Sleep(2100 * time.Millisecond) // a file that has just changed is compared by its contents
	if _, err := List(b.Context()); err != nil {
		b.Fatal(err)
	}
	for _, forget := range []bool{false, true} {
		b.Run(map[bool]string{false: "running", true: "started"}[forget], func(b *testing.B) {
			for b.Loop() {
				if forget {
					missingFolders = missingCatalog{}
				}
				if rows, err := List(b.Context()); err != nil || len(rows) != 0 {
					b.Fatalf("refresh: %v, %v", rows, err)
				}
			}
		})
	}
}
