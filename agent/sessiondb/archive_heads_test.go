package sessiondb

import (
	"errors"
	"testing"

	"crude/agent/provider"
)

func TestArchiveHeadAndContextCommitTogether(t *testing.T) {
	db := OpenAndMigrateAt(t.TempDir())
	defer db.Close()
	const sessionID = "root"
	if err := CreateSessionRow(db, sessionID); err != nil {
		t.Fatal(err)
	}
	first := provider.NewTextMessage("user", "original prompt")
	first.InternalID = "a"
	second := provider.NewTextMessage("assistant", "accepted output")
	second.InternalID = "b"
	deltas := []ContextMessageDelta{
		{Message: first, Turn: 1, CreatedAt: 1},
		{Message: second, Turn: 1, CreatedAt: 2},
	}
	publication := ContextPublication{SessionID: sessionID, AgentID: sessionID, Mutation: ContextMutation{Append: deltas}}
	publication.ArchiveAdvance = &ArchiveAdvance{Append: []provider.ChatMessage{first}}
	if _, err := PublishContext(db, publication); err == nil {
		t.Fatal("an incomplete transcript was sealed")
	}
	if _, found, err := LoadContextState(db, sessionID, sessionID); err != nil || found {
		t.Fatalf("rejected seal published context: found=%v err=%v", found, err)
	}
	publication.ArchiveAdvance.Append = append(publication.ArchiveAdvance.Append, second)
	state, err := PublishContext(db, publication)
	if err != nil {
		t.Fatal(err)
	}
	head, found, err := LoadArchiveHead(db, sessionID)
	if err != nil || !found || head.Count != 2 || head.LastID != "b" || head.Revision != state.Revision || head.VisibleThrough == 0 {
		t.Fatalf("unexpected durable head: %+v, found=%v err=%v", head, found, err)
	}
	window, err := LoadArchiveWindow(db, sessionID, head, 1, 1)
	if err != nil || len(window) != 1 || window[0].Content != second.Content {
		t.Fatalf("wrong archive window: %+v, %v", window, err)
	}
	invalid := ContextPublication{SessionID: sessionID, AgentID: sessionID, ExpectedRevision: state.Revision,
		ArchiveAdvance: &ArchiveAdvance{Append: []provider.ChatMessage{second}}}
	if _, err := PublishContext(db, invalid); err == nil {
		t.Fatal("a stale head replaced the retained archive")
	}
	// A stale or corrupted old presentation row must not remain an accepted
	// source, even though its position is outside the window being read.
	if _, err := db.Exec(`UPDATE messages SET content='different' WHERE internal_id='a'`); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadArchiveWindow(db, sessionID, head, 1, 1); err == nil {
		t.Fatal("old-prefix corruption was hidden by a valid newer window")
	}
	if _, _, err := LoadArchiveHead(db, sessionID); !errors.Is(err, ErrArchiveDirty) {
		t.Fatal("changed prefix was not refused at its indexed head")
	}
}
