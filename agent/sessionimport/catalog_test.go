package sessionimport

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"crude/internal/fileuri"

	_ "modernc.org/sqlite" // The tests write the agents' databases as the agents do.
)

func TestDamagedRecordsAreReportedAndTheRestIsRead(t *testing.T) {
	catalog, root := fixtureCatalog(t, "claude-code")
	path := filepath.Join(root, "home", ".claude", "projects", "-tmp-fx-claude-proj", "008b1ba5-d343-4ace-81ab-4127bdb0c03f.jsonl")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.SplitAfter(string(data), "\n")
	// A cut record in the middle, as a crash during a write leaves it.
	damaged := strings.Join(lines[:10], "") + `{"type":"user","message":{"role":"us` + "\n" + strings.Join(lines[10:], "")
	if err := os.WriteFile(path, []byte(damaged), 0o600); err != nil {
		t.Fatal(err)
	}
	before := checksums(t, root)
	page, err := catalog.Page(context.Background(), Query{})
	if err != nil {
		t.Fatal(err)
	}
	session, err := catalog.Read(context.Background(), page.Entries[0])
	if err != nil {
		t.Fatal(err)
	}
	if len(session.Incomplete) != 1 || !strings.Contains(session.Incomplete[0], "One record") {
		t.Fatalf("incomplete %q", session.Incomplete)
	}
	checkFixture(t, fixture{source: "claude-code", sessionID: "008b1ba5-d343-4ace-81ab-4127bdb0c03f",
		roles: fixtures[0].roles, output: fullOutputSize, image: true, model: "claude-stub", incomplete: "One record"}, session)
	sameSums(t, before, checksums(t, root))
}

func TestAMissingCompleteOutputIsReported(t *testing.T) {
	catalog, root := fixtureCatalog(t, "opencode")
	outputs, _ := filepath.Glob(filepath.Join(root, "home", ".local", "share", "opencode", "tool-output", "*"))
	for _, path := range outputs {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	page, err := catalog.Page(context.Background(), Query{})
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range page.Entries {
		if entry.ID != "ses_d564c0bcaffeH8MWfcRHXDrQfF" {
			continue
		}
		session, err := catalog.Read(context.Background(), entry)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(strings.Join(session.Incomplete, "\n"), "complete output file is gone") {
			t.Fatalf("incomplete %q", session.Incomplete)
		}
		return
	}
	t.Fatal("the session is not listed")
}

func TestADamagedDatabaseIsAProblemNotAnEmptyList(t *testing.T) {
	catalog, root := fixtureCatalog(t, "opencode")
	db := filepath.Join(root, "home", ".local", "share", "opencode", "opencode.db")
	if err := os.WriteFile(db, []byte("this is not a database"), 0o600); err != nil {
		t.Fatal(err)
	}
	before := checksums(t, root)
	page, err := catalog.Page(context.Background(), Query{})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Entries) != 0 || len(page.Problems) != 1 || page.Problems[0].Source != "opencode" {
		t.Fatalf("page %+v", page)
	}
	_, err = catalog.Read(context.Background(), Entry{Source: "opencode", ID: "x", Locator: "opencode\n" + filepath.Dir(db) + "\nx"})
	if err == nil {
		t.Fatal("a damaged database was read")
	}
	sameSums(t, before, checksums(t, root))
}

// OpenCode can run while Crude reads its database: the newest rows are then
// only in the write-ahead log. Crude reads them from a copy and changes none
// of OpenCode's three files.
func TestARunningAgentsDatabaseIsReadFromACopy(t *testing.T) {
	catalog, root := fixtureCatalog(t, "opencode")
	path := filepath.Join(root, "home", ".local", "share", "opencode", "opencode.db")
	writer, err := sql.Open("sqlite", fileuri.SQLiteDSN(path, "_pragma=journal_mode(WAL)&_pragma=wal_autocheckpoint(0)"))
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	writer.SetMaxOpenConns(1)
	now := time.Now().UnixMilli()
	for _, statement := range []string{
		`INSERT INTO session (id, project_id, slug, directory, title, version, time_created, time_updated)
		SELECT 'ses_new', project_id, 'new', directory, 'Only in the log', version, ?1, ?1 FROM session LIMIT 1`,
		`INSERT INTO message (id, session_id, time_created, time_updated, data)
		VALUES ('msg_new', 'ses_new', ?1, ?1, '{"role":"user","time":{"created":' || ?1 || '}}')`,
		`INSERT INTO part (id, message_id, session_id, time_created, time_updated, data)
		VALUES ('prt_new', 'msg_new', 'ses_new', ?1, ?1, '{"type":"text","text":"Written while Crude reads."}')`,
	} {
		if _, err := writer.Exec(statement, now); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(path + "-wal"); err != nil {
		t.Fatalf("the test needs a write-ahead log: %v", err)
	}
	before := checksums(t, root)
	page, err := catalog.Page(context.Background(), Query{Text: "only in the log"})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Entries) != 1 || page.Entries[0].ID != "ses_new" {
		t.Fatalf("page %+v", page)
	}
	sameSums(t, before, checksums(t, root))
}

func TestALocatorOutsideTheSourceIsRefused(t *testing.T) {
	catalog, root := fixtureCatalog(t, "pi")
	secret := filepath.Join(root, "secret")
	if err := os.MkdirAll(secret, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(secret, "2026-01-01T00-00-00-000Z_x.jsonl"), []byte(`{"type":"session","version":3,"id":"x","timestamp":"2026-01-01T00:00:00Z","cwd":"/x"}`+"\n"+
		`{"type":"message","id":"m","timestamp":"2026-01-01T00:00:01Z","message":{"role":"user","content":"secret"}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sessions := filepath.Join(root, "home", ".pi", "agent", "sessions")
	for _, locator := range []string{
		"pi\n" + secret + "\n" + filepath.Join(secret, "2026-01-01T00-00-00-000Z_x.jsonl"),
		"pi\n" + filepath.Join(sessions, "..", "..", "..", "..", "secret") + "\nx",
		"pi\n" + sessions + "\n" + filepath.Join(sessions, "..", "..", "..", "..", "secret", "2026-01-01T00-00-00-000Z_x.jsonl"),
		"claude\n" + sessions + "\nx",
	} {
		if _, err := catalog.Read(context.Background(), Entry{Source: "pi", Locator: locator}); err == nil {
			t.Fatalf("%q was read", locator)
		}
	}
}

func TestAnUnknownFormatIsReported(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, "agent"), 0o755); err != nil {
		t.Fatal(err)
	}
	catalog := &Catalog{Env: Environment{Home: home, GOOS: "linux", Getenv: func(string) string { return "" }},
		Sources: []Source{{ID: "future", Name: "Future", Readers: []ReaderSpec{{Reader: "future-v9", Roots: map[string][]string{"all": {"~/agent"}}}}}}}
	page, err := catalog.Page(context.Background(), Query{})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Problems) != 1 || !strings.Contains(page.Problems[0].Text, "future-v9") {
		t.Fatalf("problems %+v", page.Problems)
	}
}

// writePiSessions writes n small Pi sessions with distinct times, and some
// with equal times, so that paging must order them by more than the time.
func writePiSessions(t testing.TB, home string, n int) {
	t.Helper()
	dir := filepath.Join(home, ".pi", "agent", "sessions", "--work--")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for i := range n {
		path := filepath.Join(dir, fmt.Sprintf("2026-12-01T00-00-00-000Z_s%05d.jsonl", i))
		line := fmt.Sprintf(`{"type":"session","version":3,"id":"s%05d","timestamp":"2026-12-01T00:00:00Z","cwd":"/work"}`+"\n"+
			`{"type":"message","id":"m","parentId":null,"timestamp":"2026-12-01T00:00:01Z","message":{"role":"user","content":[{"type":"text","text":"Task %d"}]}}`+"\n", i, i)
		if err := os.WriteFile(path, []byte(line), 0o600); err != nil {
			t.Fatal(err)
		}
		at := base.Add(time.Duration(i/3) * time.Minute)
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPagesCoverEverySessionOnceWithoutALimit(t *testing.T) {
	home := t.TempDir()
	const n = 2500
	writePiSessions(t, home, n)
	catalog := NewCatalog(Environment{Home: home, GOOS: "linux", Getenv: func(string) string { return "" }})
	seen := make(map[string]bool)
	var last *Entry
	cursor := ""
	for pages := 0; ; pages++ {
		if pages > n {
			t.Fatal("the listing does not end")
		}
		page, err := catalog.Page(context.Background(), Query{After: cursor, Limit: 97})
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range page.Entries {
			if seen[entry.ID] {
				t.Fatalf("%s is listed twice", entry.ID)
			}
			seen[entry.ID] = true
			if last != nil && !entryBefore(*last, entry) {
				t.Fatalf("%s is out of order after %s", entry.ID, last.ID)
			}
			if entry.Title == "" || entry.Workspace != "/work" {
				t.Fatalf("entry %+v", entry)
			}
			e := entry
			last = &e
		}
		if page.Next == "" {
			break
		}
		cursor = page.Next
	}
	if len(seen) != n {
		t.Fatalf("listed %d of %d sessions", len(seen), n)
	}
	page, err := catalog.Page(context.Background(), Query{Text: "task 2499"})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Entries) != 1 || page.Entries[0].ID != "s02499" {
		t.Fatalf("search %+v", page.Entries)
	}
}

// A long session reads in time proportional to its size, without a limit on
// the length of one record or the number of records.
func TestALargeSessionIsReadWhole(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".pi", "agent", "sessions", "--work--")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "2026-12-01T00-00-00-000Z_big.jsonl")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintln(file, `{"type":"session","version":3,"id":"big","timestamp":"2026-12-01T00:00:00Z","cwd":"/work"}`)
	const turns = 20000
	for i := range turns {
		fmt.Fprintf(file, `{"type":"message","id":"u%d","timestamp":"2026-12-01T00:00:01Z","message":{"role":"user","content":[{"type":"text","text":"Step %d"}]}}`+"\n", i, i)
	}
	huge := strings.Repeat("y", 24<<20) + "THEEND"
	record, _ := json.Marshal(map[string]any{"type": "message", "id": "r", "timestamp": "2026-12-01T00:00:02Z",
		"message": map[string]any{"role": "toolResult", "toolCallId": "c", "toolName": "bash", "content": []any{map[string]any{"type": "text", "text": huge}}}})
	fmt.Fprintln(file, string(record))
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	catalog := NewCatalog(Environment{Home: home, GOOS: "linux", Getenv: func(string) string { return "" }})
	started := time.Now()
	page, err := catalog.Page(context.Background(), Query{})
	if err != nil || len(page.Entries) != 1 {
		t.Fatalf("page %+v: %v", page, err)
	}
	session, err := catalog.Read(context.Background(), page.Entries[0])
	if err != nil {
		t.Fatal(err)
	}
	if len(session.Messages) != turns+1 {
		t.Fatalf("%d messages, want %d", len(session.Messages), turns+1)
	}
	last := session.Messages[turns].Parts[0]
	if len(last.Text) != len(huge) || !strings.HasSuffix(last.Text, "THEEND") {
		t.Fatalf("the 24 MiB record was not read whole: %d bytes", len(last.Text))
	}
	if elapsed := time.Since(started); elapsed > 20*time.Second && !raceDetector {
		t.Fatalf("reading took %v", elapsed)
	}
}

func TestACancelledListingStops(t *testing.T) {
	home := t.TempDir()
	writePiSessions(t, home, 50)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	catalog := NewCatalog(Environment{Home: home, GOOS: "linux", Getenv: func(string) string { return "" }})
	if _, err := catalog.Page(ctx, Query{}); err == nil {
		t.Fatal("a cancelled listing returned a page")
	}
}
