package sessiondb

import (
	"path/filepath"
	"testing"

	"crude/agent/provider"
)

func TestRequestPrefixPublicationAndForkOwnership(t *testing.T) {
	dir := t.TempDir()
	db := OpenAndMigrateAt(dir)
	defer db.Close()
	if err := CreateSessionRow(db, "source"); err != nil {
		t.Fatal(err)
	}
	publish := func(revision uint64, text string) (ContextState, error) {
		message := provider.NewTextMessage("user", text)
		message.InternalID = text
		return PublishContext(db, ContextPublication{
			SessionID: "source", AgentID: "source", ExpectedRevision: revision,
			Mutation:     ContextMutation{Append: []ContextMessageDelta{{Message: message, CreatedAt: int64(revision + 1)}}},
			RuntimeState: &RuntimeStateUpdate{Key: RequestPrefixKey, Value: []byte(text)},
		})
	}
	before, err := publish(0, "accepted")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TRIGGER reject_prefix BEFORE INSERT ON session_runtime_state
		WHEN NEW.key = 'request_prefix' BEGIN SELECT RAISE(ABORT,'disk refused the request prefix'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := publish(before.Revision, "unaccepted"); err == nil {
		t.Fatal("accepted a context without its matching request envelope")
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenAndMigrate(filepath.Join(dir, "session.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	active, found, err := LoadContextState(reopened, "source", "source")
	if err != nil || !found || active.Revision != before.Revision || len(active.Messages) != 1 {
		t.Fatal("restart observed the rejected context suffix", found, err)
	}
	prefix, err := LoadRuntimeState(t.Context(), reopened, RequestPrefixKey)
	if err != nil || string(prefix) != "accepted" {
		t.Fatal("restart lost the matching accepted request envelope", err)
	}
	forkPath := filepath.Join(t.TempDir(), "fork.db")
	if err := Fork(reopened, forkPath, ForkIdentity{SessionID: "fork", AgentName: "Fork", CreatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	forked, err := OpenAndMigrate(forkPath)
	if err != nil {
		t.Fatal(err)
	}
	defer forked.Close()
	forkContext, found, err := LoadContextState(forked, "fork", "fork")
	if err != nil || !found || len(forkContext.Messages) != 1 || forkContext.Messages[0].ContentString() != "accepted" {
		t.Fatal("fork did not retain the accepted conversation", found, err)
	}
	if prefix, err := LoadRuntimeState(t.Context(), forked, RequestPrefixKey); err != nil || len(prefix) != 0 {
		t.Fatal("fork inherited another agent's live request envelope", err)
	}
}
