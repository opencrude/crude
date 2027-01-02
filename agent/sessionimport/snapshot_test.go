//go:build !js

package sessionimport

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"crude/internal/fileuri"
)

// openCodeStore gives the OpenCode fixture a write-ahead log, as OpenCode does,
// and returns its database and a connection that writes to it.
func openCodeStore(t *testing.T, pragmas string) (*Catalog, string, *sql.DB) {
	t.Helper()
	catalog, root := fixtureCatalog(t, "opencode")
	path := filepath.Join(root, "home", ".local", "share", "opencode", "opencode.db")
	writer, err := sql.Open("sqlite", fileuri.SQLiteDSN(path, "_pragma=journal_mode(WAL)"+pragmas))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = writer.Close() })
	writer.SetMaxOpenConns(1)
	if _, err := writer.Exec(`INSERT INTO session (id, project_id, slug, directory, title, version, time_created, time_updated)
		SELECT 'ses_count', project_id, 'count', directory, '0', version, 1798143100000, 1798143100000 FROM session LIMIT 1`); err != nil {
		t.Fatal(err)
	}
	return catalog, path, writer
}

// afterProject is later than every time in the fixture, in milliseconds.
const afterProject = 1798143600000

// addMessage writes a message and its number in the title as one change.
func addMessage(writer *sql.DB, n int) error {
	tx, err := writer.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	at, id := afterProject+n, strconv.Itoa(n)
	for _, change := range []struct {
		statement string
		args      []any
	}{
		{`INSERT INTO message (id, session_id, time_created, time_updated, data) VALUES (?, 'ses_count', ?, ?, '{"role":"user"}')`, []any{"msg_" + id, at, at}},
		{`INSERT INTO part (id, message_id, session_id, time_created, time_updated, data) VALUES (?, ?, 'ses_count', ?, ?, ?)`, []any{"prt_" + id, "msg_" + id, at, at, `{"type":"text","text":"` + strings.Repeat("x", 3000) + `"}`}},
		{`UPDATE session SET title = ?, time_updated = ? WHERE id = 'ses_count'`, []any{id, at}},
	} {
		if _, err := tx.Exec(change.statement, change.args...); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// The saved list names a chat by where the agent keeps it. It named the private
// view once: after a restart no chat of OpenCode or Cursor opened.
func TestAChatOfADatabaseOpensAfterARestart(t *testing.T) {
	for _, want := range fixtures {
		if !slices.ContainsFunc(Sources(), func(s Source) bool { return s.ID == want.source && s.Readers[0].Store != "" }) {
			continue
		}
		t.Run(want.source, func(t *testing.T) {
			catalog, root := fixtureCatalog(t, want.source)
			dir := t.TempDir()
			if _, err := NewIndex(dir).Refresh(t.Context(), catalog); err != nil {
				t.Fatal(err)
			}
			index := NewIndex(dir)
			page, err := index.Browse(t.Context(), Query{})
			if err != nil || len(page.Entries) == 0 {
				t.Fatal(page, err)
			}
			for _, entry := range page.Entries {
				if _, _, key, err := splitLocator(entry.Locator); err != nil || filepath.IsAbs(key) && !strings.HasPrefix(key, root) {
					t.Errorf("the address of the chat is not in the store: %q", entry.Locator)
				}
				opened, err := index.Latest(t.Context(), catalog, entry)
				if err != nil {
					t.Fatalf("open %q: %v", entry.Title, err)
				}
				if _, err := index.Complete(t.Context(), catalog, entry, opened.Version); err != nil {
					t.Fatalf("save %q: %v", entry.Title, err)
				}
				if whole, err := index.Newest(t.Context(), catalog, entry); err != nil || !reflect.DeepEqual(whole, opened.Record) {
					t.Fatalf("the newest %q is another record: %v", entry.Title, err)
				}
			}
		})
	}
}

// An agent that closed its database took its log away.
func TestAStoreOfAClosedAgentIsRead(t *testing.T) {
	catalog, path, writer := openCodeStore(t, "")
	if err := addMessage(writer, 1); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path + "-wal"); !os.IsNotExist(err) {
		t.Fatalf("the log is still there: %v", err)
	}
	index := NewIndex(t.TempDir())
	if result, err := index.Refresh(t.Context(), catalog); err != nil || len(result.Problems) > 0 {
		t.Fatalf("refresh %+v: %v", result, err)
	}
	page, err := index.Browse(t.Context(), Query{})
	if err != nil || len(page.Entries) < 2 || page.Entries[0].ID != "ses_count" {
		t.Fatalf("list %+v: %v", page, err)
	}
	if session, err := index.Newest(t.Context(), catalog, page.Entries[0]); err != nil || len(session.Messages) != 1 {
		t.Fatalf("open %+v: %v", session, err)
	}
	if left, err := os.ReadDir(filepath.Dir(path)); err != nil || slices.ContainsFunc(left, func(e os.DirEntry) bool {
		return strings.HasSuffix(e.Name(), "-shm") || strings.HasSuffix(e.Name(), "-wal")
	}) {
		t.Fatalf("Crude left a file with the agent's database: %v %v", left, err)
	}
}

// A refresh reads only the chats that changed. It read all of them when the
// agent wrote anything, and a program with many chats kept a core busy.
func TestARefreshReadsOnlyTheChatsThatChanged(t *testing.T) {
	catalog, _, writer := openCodeStore(t, "")
	if err := addMessage(writer, 1); err != nil {
		t.Fatal(err)
	}
	index := NewIndex(t.TempDir())
	first, err := index.Refresh(t.Context(), catalog)
	if err != nil || first.Changed < 2 {
		t.Fatalf("first refresh %+v: %v", first, err)
	}
	before, err := index.Browse(t.Context(), Query{})
	if err != nil {
		t.Fatal(err)
	}
	if err := addMessage(writer, 2); err != nil {
		t.Fatal(err)
	}
	again, err := index.Refresh(t.Context(), catalog)
	if err != nil || again.Changed != 1 {
		t.Fatalf("a change of one chat: %+v, %v", again, err)
	}
	after, err := index.Browse(t.Context(), Query{})
	if err != nil || len(after.Entries) != len(before.Entries) {
		t.Fatal(after, err)
	}
	for _, entry := range after.Entries {
		if entry.ID == "ses_count" {
			if entry.Title != "2" || entry.Updated.UnixMilli() != afterProject+2 {
				t.Errorf("the changed chat is %+v", entry)
			}
			continue
		}
		if !slices.ContainsFunc(before.Entries, func(old Entry) bool { return reflect.DeepEqual(old, entry) }) {
			t.Errorf("the chat %q changed with the other one", entry.Title)
		}
	}
}

// Work in a project gives the project a new time. Its chats keep theirs: all of
// them had the time of the project, in no order.
func TestAChatOfADatabaseHasItsOwnTime(t *testing.T) {
	catalog, _, writer := openCodeStore(t, "")
	if err := addMessage(writer, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Exec("UPDATE project SET time_updated = ?", afterProject+1_000_000); err != nil {
		t.Fatal(err)
	}
	index := NewIndex(t.TempDir())
	if _, err := index.Refresh(t.Context(), catalog); err != nil {
		t.Fatal(err)
	}
	page, err := index.Browse(t.Context(), Query{})
	if err != nil || len(page.Entries) < 2 {
		t.Fatal(page, err)
	}
	if first := page.Entries[0]; first.ID != "ses_count" || first.Updated.UnixMilli() != afterProject+1 {
		t.Fatalf("the chat used last is not first: %+v", first)
	}
	if second := page.Entries[1]; !second.Updated.Before(page.Entries[0].Updated) {
		t.Fatalf("another chat has the same time: %+v", second)
	}
}

func TestADatabaseWithALogIsSharedNotCopied(t *testing.T) {
	catalog, path, writer := openCodeStore(t, "")
	spec := catalog.Sources[slices.IndexFunc(catalog.Sources, func(s Source) bool { return s.ID == "opencode" })].Readers[0]
	view, err := viewStore(t.Context(), spec, filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	original, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	seen, err := os.Stat(filepath.Join(view.dir, "opencode.db"))
	if err != nil {
		t.Fatal(err)
	}
	if shared := os.SameFile(original, seen); shared != (runtime.GOOS != "windows") || shared != view.shared {
		t.Fatalf("the view shares the database: %v", shared)
	}
	if _, err := os.Stat(filepath.Join(view.dir, "opencode.db-wal")); err != nil {
		t.Fatalf("the view has no log: %v", err)
	}
	second, err := viewStore(t.Context(), spec, filepath.Dir(path))
	if err != nil || second != view {
		t.Fatalf("two readers of one state have two views: %v", err)
	}
	second.release()
	if view.shared {
		// The agent moves its log into the database: the pages that the view
		// reads can be newer than its log.
		if _, err := writer.Exec("PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
			t.Fatal(err)
		}
		if err := view.steady(); !errors.Is(err, errStoreChanging) {
			t.Fatalf("a mixed state was not seen: %v", err)
		}
	}
	view.release()
	if _, err := os.Stat(view.dir); view.shared && !os.IsNotExist(err) {
		t.Fatalf("the view stays after its last reader: %v", err)
	}
	if _, err := viewStore(t.Context(), spec, filepath.Dir(path)); err != nil {
		t.Fatalf("the next reader: %v", err)
	}
}

func TestALogThatStartedAgainIsNotUsed(t *testing.T) {
	_, path, writer := openCodeStore(t, "&_pragma=wal_autocheckpoint(0)")
	copied := filepath.Join(t.TempDir(), "log")
	if err := copyLog(t.Context(), path+"-wal", copied); err != nil {
		t.Fatal(err)
	}
	if err := addMessage(writer, 1); err != nil {
		t.Fatal(err)
	}
	if !sameLog(path+"-wal", copied) {
		t.Fatal("a log that grew is another log")
	}
	if _, err := writer.Exec("PRAGMA wal_checkpoint(RESTART)"); err != nil {
		t.Fatal(err)
	}
	if err := addMessage(writer, 2); err != nil {
		t.Fatal(err)
	}
	if sameLog(path+"-wal", copied) {
		t.Fatal("a log that started again passes as the same one")
	}
}

// The agent writes all the time and moves its log into the database every few
// changes. What Crude reads is always one of its states, or an error.
func TestAStoreThatIsWrittenReadsAsOneState(t *testing.T) {
	catalog, path, writer := openCodeStore(t, "&_pragma=wal_autocheckpoint(40)")
	source := catalog.Sources[slices.IndexFunc(catalog.Sources, func(s Source) bool { return s.ID == "opencode" })]
	stop, done := make(chan struct{}), make(chan error, 1)
	go func() {
		for n := 1; ; n++ {
			select {
			case <-stop:
				done <- nil
				return
			case <-time.After(2 * time.Millisecond):
			}
			if err := addMessage(writer, n); err != nil {
				done <- err
				return
			}
		}
	}()
	root, read, last := filepath.Dir(path), 0, 0
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); {
		session, err := readStored(t.Context(), source, source.Readers[0], root, path+"#ses_count")
		if errors.Is(err, errStoreChanging) || errors.Is(err, errNoMessages) {
			continue
		}
		if err != nil || session == nil {
			t.Fatalf("read %v: %v", session, err)
		}
		title, err := strconv.Atoi(session.Title)
		if err != nil || title != len(session.Messages) || title < last {
			t.Fatalf("the title says %q and there are %d messages, after %d", session.Title, len(session.Messages), last)
		}
		read, last = read+1, title
	}
	close(stop)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if read == 0 {
		t.Fatal("no read was complete")
	}
	t.Logf("%d reads of %d states", read, last)
}

// Where the database must be copied, a listing leaves it alone for a time.
func TestAListingDoesNotCopyADatabaseAgainAtOnce(t *testing.T) {
	catalog, root := fixtureCatalog(t, "opencode")
	path := filepath.Join(root, "home", ".local", "share", "opencode", "opencode.db")
	index := NewIndex(t.TempDir())
	if _, err := index.Refresh(t.Context(), catalog); err != nil {
		t.Fatal(err)
	}
	slot := views.byFile[path]
	if slot == nil || slot.view.shared {
		t.Fatal("the fixture needs a database without a log")
	}
	first := slot.view
	change := func(title string) {
		db, err := sql.Open("sqlite", fileuri.SQLiteDSN(path, ""))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if _, err := db.Exec(`UPDATE session SET title = ?, time_updated = time_updated + 1000`, title); err != nil {
			t.Fatal(err)
		}
	}
	titles := func() string {
		if _, err := index.Refresh(t.Context(), catalog); err != nil {
			t.Fatal(err)
		}
		page, err := index.Browse(t.Context(), Query{})
		if err != nil || len(page.Entries) == 0 {
			t.Fatal(page, err)
		}
		return page.Entries[0].Title
	}
	change("A later title")
	slot.rest = time.Now().Add(time.Hour)
	if title := titles(); title == "A later title" || slot.view != first {
		t.Fatalf("the database was copied again: %q", title)
	}
	slot.rest = time.Time{}
	if title := titles(); title != "A later title" {
		t.Fatalf("the change is not in the list later: %q", title)
	}
}
