package sessiondb

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"crude/agent/provider"
	"crude/types/recovery"
)

// longTranscript stores count messages in a session database and returns its
// path. Every second message has a registered identity that carries a
// provider fact the row cannot hold; every seventh identity belongs to another
// session.
func longTranscript(t *testing.T, count int) (string, []provider.ChatMessage) {
	t.Helper()
	dir := t.TempDir()
	db := OpenAndMigrateAt(dir)
	defer db.Close()
	for _, id := range []string{"session", "other"} {
		if err := CreateSessionRow(db, id); err != nil {
			t.Fatal(err)
		}
	}
	messages := make([]provider.ChatMessage, count)
	turns := make([]int, count)
	metas := make([]DisplayMeta, count)
	for i := range count {
		messages[i] = provider.ChatMessage{
			InternalID: fmt.Sprintf("message-%05d", i), Role: []string{"user", "assistant", "tool"}[i%3],
			Content: provider.TextContent(strings.Repeat(fmt.Sprintf("row %d ", i), 1+i%5)), ToolCallID: fmt.Sprintf("call-%d", i),
		}
		turns[i] = i / 10
		metas[i] = DisplayMeta{DisplayRole: messages[i].Role, DisplayContent: fmt.Sprintf("shown %d", i)}
	}
	if _, err := ReplaceMessagesWithMeta(db, "session", messages, turns, metas); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < count; i += 2 {
		identity := messages[i]
		identity.ReplayScope = "provider-scope"
		payload, err := immutableMessagePayload(identity)
		if err != nil {
			t.Fatal(err)
		}
		owner := "session"
		if i%7 == 0 {
			owner = "other"
		}
		if _, err := db.Exec(`INSERT INTO immutable_message_identities(internal_id,session_id,agent_id,message_json,created_at) VALUES(?,?,?,?,?)`,
			identity.InternalID, owner, owner, payload, time.Now().UnixNano()); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Join(dir, "session.db"), messages
}

func openTranscript(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = db.Close()
		ForgetDatabase(db)
	})
	return db
}

func TestTranscriptKeepsOrderDisplayAndSessionIdentities(t *testing.T) {
	path, messages := longTranscript(t, 30)
	db := openTranscript(t, path)
	rows, err := LoadTranscript(db, "session", TranscriptMessages)
	if err != nil {
		t.Fatal(err)
	}
	hydrated, err := HydrateTranscript(rows)
	if err != nil {
		t.Fatal(err)
	}
	if len(hydrated) != len(messages) {
		t.Fatalf("got %d messages, want %d", len(hydrated), len(messages))
	}
	for i, entry := range hydrated {
		ownIdentity := i%2 == 0 && i%7 != 0
		if entry.Msg.InternalID != messages[i].InternalID || (entry.Msg.ReplayScope == "provider-scope") != ownIdentity {
			t.Fatalf("message %d: id %q replay scope %q; want the session's own identity only", i, entry.Msg.InternalID, entry.Msg.ReplayScope)
		}
		if entry.Msg.DisplayContent != fmt.Sprintf("shown %d", i) || entry.Msg.Content.String() != messages[i].Content.String() {
			t.Fatalf("message %d lost its row display or content", i)
		}
	}
}

// A registered but unreadable identity must never become an empty message.
func TestTranscriptRejectsEmptyIdentityPayload(t *testing.T) {
	path, _ := longTranscript(t, 4)
	db := openTranscript(t, path)
	if _, err := db.Exec(`UPDATE immutable_message_identities SET message_json=X'' WHERE session_id='session'`); err != nil {
		t.Fatal(err)
	}
	rows, err := LoadTranscript(db, "session", TranscriptMessages)
	if err != nil {
		t.Fatal(err)
	}
	if messages, err := HydrateTranscript(rows); err == nil || messages != nil {
		t.Fatal("an empty immutable identity was accepted")
	}
}

func TestTranscriptPagesKeepTiesAndExactBodies(t *testing.T) {
	path, _ := longTranscript(t, 19)
	db := openTranscript(t, path)
	if _, err := db.Exec(`UPDATE messages SET sequence_num=sequence_num/3`); err != nil {
		t.Fatal(err)
	}
	stored, err := LoadTranscript(db, "session", TranscriptMessages)
	if err != nil {
		t.Fatal(err)
	}
	all, err := HydrateTranscript(stored)
	if err != nil {
		t.Fatal(err)
	}
	var before *TranscriptCursor
	for remaining := len(all); remaining != 0; {
		page, err := LoadTranscriptPage(db, "session", before, 5)
		if err != nil {
			t.Fatal(err)
		}
		want := min(remaining, 5)
		if len(page.Messages) != want || !reflect.DeepEqual(all[remaining-want:remaining], page.Messages) {
			t.Fatalf("page before %v did not preserve the exact %d rows", before, want)
		}
		remaining -= want
		before = page.Before
		if (before == nil) != (remaining == 0) {
			t.Fatalf("wrong continuation after page: %d rows remain", remaining)
		}
	}
}

// After a restart the first checkpoint extends the stored archive list. The
// prime that learns it in the background must remember exactly the stored
// rows, so the checkpoint neither compares the whole history nor writes it.
func TestPrimedArchiveIsTheStoredList(t *testing.T) {
	path, messages := longTranscript(t, 300)
	first, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	settled := RecoveryCheckpoint{Status: recovery.Status{ID: "incident-1", AgentID: "root", Generation: 1, State: recovery.Recovered}, Archive: messages}
	if err := SaveRecoveryCheckpoint(first, "session", settled); err != nil {
		t.Fatal(err)
	}
	_ = first.Close()
	ForgetDatabase(first)

	db := openTranscript(t, path)
	var listID, version int64
	if err := db.QueryRow(`SELECT list_id,version FROM agent_message_lists WHERE field='archive'`).Scan(&listID, &version); err != nil {
		t.Fatal(err)
	}
	// A resumed transcript that differs from the stored list: the prime keeps
	// the matching prefix and decodes the rest from the rows.
	changed := slices.Clone(messages)
	changed[200].Content = provider.TextContent("edited")
	if err := PrimeRecoveryArchive(t.Context(), db, path, "root", changed); err != nil {
		t.Fatal(err)
	}
	entry, ok := recoveryLists.get(recoveryListKey{db, listID})
	if !ok || entry.version != version || !reflect.DeepEqual(entry.list.messages, messages) || entry.list.base != 0 {
		t.Fatalf("prime remembered %d messages at version %d, want the %d stored at %d", len(entry.list.messages), entry.version, len(messages), version)
	}
	if &entry.list.messages[0] == &changed[0] {
		t.Fatal("the remembered list shares the caller's array")
	}

	next := append(slices.Clone(messages), provider.ChatMessage{InternalID: "next", Role: "user", Content: provider.TextContent("next prompt")})
	if err := SaveRecoveryCheckpoint(db, "session", RecoveryCheckpoint{Status: recovery.Status{ID: "incident-2", AgentID: "root", Generation: 2}, Archive: next}); err != nil {
		t.Fatal(err)
	}
	var lists, rows int
	if err := db.QueryRow(`SELECT COUNT(*), (SELECT COUNT(*) FROM agent_message_list_rows WHERE list_id=?) FROM agent_message_lists WHERE field='archive'`, listID).Scan(&lists, &rows); err != nil {
		t.Fatal(err)
	}
	if lists != 1 || rows != len(next) {
		t.Fatalf("checkpoint wrote %d archive lists, %d rows; want the stored list extended to %d", lists, rows, len(next))
	}
	stored, found, err := LoadRecoveryIncident(db, "session", "root", "incident-2")
	if err != nil || !found || !reflect.DeepEqual(stored.Archive, next) {
		t.Fatalf("extended archive reads back wrong: found=%v err=%v", found, err)
	}

	ForgetDatabase(db)
	if _, ok := recoveryLists.get(recoveryListKey{db, listID}); ok {
		t.Fatal("a closed database's lists are still remembered")
	}
}
