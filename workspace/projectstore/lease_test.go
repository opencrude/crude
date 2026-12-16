package projectstore

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"crude/internal/testhome"

	"crude/internal/fileuri"
)

func TestMain(m *testing.M) { os.Exit(testhome.Run(m)) }

// holdMetadataRead models the exact lifetime borrowed by catalog workers: the
// read lease outlives the real SQL handle, even when a caller has timed out.
func holdMetadataRead(t *testing.T, dbPath string) func() {
	t.Helper()
	release, err := lockWorkspaceStorage(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", fileuri.SQLiteDSN(dbPath, "mode=ro&_busy_timeout=1"))
	if err != nil {
		release()
		t.Fatal(err)
	}
	var project string
	if err := db.QueryRowContext(t.Context(), "SELECT value FROM workspace_metadata WHERE key = 'project_dir'").Scan(&project); err != nil || project == "" {
		_ = db.Close()
		release()
		t.Fatalf("metadata fixture could not borrow the saved SQL handle: %q %v", project, err)
	}
	released := false
	closeRead := func() {
		if released {
			return
		}
		released = true
		if err := db.Close(); err != nil {
			t.Error(err)
		}
		release()
	}
	t.Cleanup(closeRead)
	return closeRead
}

func TestWorkspaceStorageMetadataLeaseBlocksMovesAndCancellationPreservesData(t *testing.T) {
	project, saved := savedWorkspaceFixture(t)
	dbPath := filepath.Join(saved, "workspace.db")
	before, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := PreviewDeletion(t.Context(), ID(project), project, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	closeRead := holdMetadataRead(t, dbPath)
	// Shared reads remain concurrent; serializing the catalog behind itself
	// would hide the Windows move race at the cost of a new catalog deadlock.
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	secondRead, err := lockWorkspaceStorage(ctx, false)
	cancel()
	if err != nil {
		t.Fatalf("metadata read leases are not shared: %v", err)
	}
	secondRead()
	ctx, cancel = context.WithTimeout(t.Context(), 100*time.Millisecond)
	_, err = PreviewDeletion(ctx, ID(project), project, t.TempDir())
	cancel()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("preview bypassed an outstanding metadata SQL lifetime: %v", err)
	}
	ctx, cancel = context.WithTimeout(t.Context(), 100*time.Millisecond)
	deleted, err := Delete(ctx, plan)
	cancel()
	if !errors.Is(err, context.DeadlineExceeded) || deleted.RecoveryPath != "" {
		t.Fatalf("delete did not cancel before moving leased storage: deleted=%+v err=%v", deleted, err)
	}
	after, err := os.ReadFile(dbPath)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("canceled delete altered its source database: %v", err)
	}
	recoveryRoot := filepath.Join(filepath.Dir(filepath.Dir(saved)), "deleted-workspaces")
	if _, err := os.Stat(recoveryRoot); !os.IsNotExist(err) {
		t.Fatalf("canceled storage admission created recovery artifacts: %v", err)
	}
	closeRead()
	// Cancellation must not consume the immutable preimage or leak the gate.
	deleted, err = Delete(t.Context(), plan)
	if err != nil {
		t.Fatalf("released SQL handle did not permit the original move: %v", err)
	}
	recoveryDB := filepath.Join(deleted.RecoveryPath, "data", "workspace.db")
	closeRecoveryRead := holdMetadataRead(t, recoveryDB)
	ctx, cancel = context.WithTimeout(t.Context(), 100*time.Millisecond)
	err = Restore(ctx, deleted)
	cancel()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Undo bypassed an outstanding metadata SQL lifetime: %v", err)
	}
	if _, err := os.Stat(saved); !os.IsNotExist(err) {
		t.Fatalf("canceled Undo recreated source storage: %v", err)
	}
	after, err = os.ReadFile(recoveryDB)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("canceled Undo altered recovery data: %v", err)
	}
	if _, err := os.Stat(filepath.Join(deleted.RecoveryPath, "workspace.json")); err != nil {
		t.Fatalf("canceled Undo lost its recovery manifest: %v", err)
	}
	closeRecoveryRead()
	if err := Restore(t.Context(), deleted); err != nil {
		t.Fatalf("released recovery SQL handle did not permit Undo: %v", err)
	}
	after, err = os.ReadFile(dbPath)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("delete/Undo changed the saved database: %v", err)
	}
	evidence, err := os.ReadFile(filepath.Join(saved, "sessions", "evidence.txt"))
	if err != nil || string(evidence) != "exact saved conversation\n" {
		t.Fatalf("cancellation lost saved conversation content: %q %v", evidence, err)
	}
	projectText, err := os.ReadFile(filepath.Join(project, "source.txt"))
	if err != nil || string(projectText) != "project stays untouched\n" {
		t.Fatalf("storage coordination changed project bytes: %q %v", projectText, err)
	}
}

func TestWorkspaceStorageFullAndLightMetadataReadsRespectMoveLease(t *testing.T) {
	project, saved := savedWorkspaceFixture(t)
	dbPath := filepath.Join(saved, "workspace.db")
	release, err := lockWorkspaceStorage(t.Context(), true)
	if err != nil {
		t.Fatal(err)
	}
	released := false
	unblock := func() {
		if !released {
			released = true
			release()
		}
	}
	t.Cleanup(unblock)
	readers := []struct {
		name string
		read func(context.Context, string) *Info
	}{{"full", readWorkspaceMeta}, {"retry", func(ctx context.Context, path string) *Info { return ReadInfo(ctx, path, time.Minute) }}}
	for _, reader := range readers {
		t.Run(reader.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
			defer cancel()
			if info := reader.read(ctx, dbPath); info != nil {
				t.Fatalf("%s metadata reader opened storage reserved for a move: %+v", reader.name, info)
			}
			if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
				t.Fatalf("%s reader did not wait on the cancellable storage gate: %v", reader.name, ctx.Err())
			}
		})
	}
	unblock()
	for _, reader := range readers {
		if info := reader.read(t.Context(), dbPath); info == nil || info.ProjectDir != project {
			t.Fatalf("%s metadata reader did not recover after canceled admission: %+v", reader.name, info)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	release, err = lockWorkspaceStorage(ctx, true)
	if err != nil {
		t.Fatalf("canceled metadata readers leaked storage leases: %v", err)
	}
	release()
}

func TestIdleStorageLeaseExcludesReadersAndRollsBack(t *testing.T) {
	u, err := lockWorkspaceStorage(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	if stop, ok := TryIdleStorageLease(); ok {
		stop()
		t.Fatal("catalog reader crossed stop")
	}
	u()
	stop, ok := TryIdleStorageLease()
	if !ok {
		t.Fatal("reader leaked")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if release, err := lockWorkspaceStorage(ctx, false); err == nil {
		release()
		t.Fatal("new reader crossed stop")
	}
	stop()
	u, err = lockWorkspaceStorage(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	u()
}

// savedWorkspaceFixture exercises the catalog's actual SQL reader over native
// storage. Workspace integration tests separately cover the migrated DB.
func savedWorkspaceFixture(t *testing.T) (string, string) {
	t.Helper()
	t.Setenv("CRUDE_HOME", t.TempDir())
	project := t.TempDir()
	saved, err := Dir(project)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", fileuri.FromPath(filepath.Join(saved, "workspace.db")))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE workspace_metadata(key TEXT PRIMARY KEY, value TEXT NOT NULL);
 CREATE TABLE workspace_sessions(db_missing INTEGER NOT NULL);
 INSERT INTO workspace_metadata VALUES ('project_dir', ?), ('last_accessed_at', '200');
 INSERT INTO workspace_sessions VALUES (0);`, project); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(saved, "sessions"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(saved, "sessions", "evidence.txt"), []byte("exact saved conversation\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, "source.txt"), []byte("project stays untouched\n"), 0600); err != nil {
		t.Fatal(err)
	}
	return project, saved
}

func TestMetadataRetainsRecencyWithoutOpeningWritableDatabase(t *testing.T) {
	project, saved := savedWorkspaceFixture(t)
	path := filepath.Join(saved, "workspace.db")
	info := readWorkspaceMeta(t.Context(), path)
	if info == nil || info.ProjectDir != project || info.LastAccessed != 200 {
		t.Fatalf("metadata lost identity or recency: %+v", info)
	}
}
