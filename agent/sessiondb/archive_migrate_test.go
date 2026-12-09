package sessiondb

import (
	"fmt"
	"strings"
	"testing"

	"crude/agent/provider"
	"crude/types/recovery"
)

func TestV5MigrationKeepsInterruptedSuffix(t *testing.T) {
	for _, changed := range []bool{false, true} {
		t.Run(fmt.Sprint(changed), func(t *testing.T) {
			db, path := openFormatFixture(t, strings.TrimSuffix(schema, archiveHeadsV5)+dropReferenceSources+"\nPRAGMA user_version=4;")
			const id = "root"
			if err := CreateSessionRow(db, id); err != nil {
				t.Fatal(err)
			}
			old := provider.NewTextMessage("user", "preserve accepted request")
			old.InternalID = "prior"
			live := provider.NewTextMessage("user", "interrupted request")
			live.InternalID = "input"
			deltas := []ContextMessageDelta{
				{Message: old, CreatedAt: 1, Turn: 1},
				{Message: live, CreatedAt: 2, Turn: 2},
			}
			checkpoint := RecoveryCheckpoint{Status: recovery.Status{
				ID: "interrupted", AgentID: "agent", State: recovery.Interrupted, Generation: 2,
			}, Archive: []provider.ChatMessage{old, live}, InputAdmitted: true,
				PendingInput: provider.UserInput{Text: live.ContentString(), InternalID: live.InternalID}}
			if _, err := PublishContext(db, ContextPublication{
				SessionID: id, AgentID: id, RuntimeAgentID: checkpoint.Status.AgentID, TranscriptAppend: deltas,
				Mutation: ContextMutation{Replace: &ContextReplacement{
					Generation: 2, Reason: "compacted", Messages: []provider.ChatMessage{live},
				}},
				Recovery: &checkpoint,
			}); err != nil {
				t.Fatal(err)
			}
			if changed {
				if _, err := db.Exec(`UPDATE messages SET content='changed' WHERE internal_id='prior'`); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := Format.Update(t.Context(), db, path, path+".backup", nil); err != nil {
				t.Fatal(err)
			}
			head, exists, err := LoadArchiveHead(db, id)
			if err != nil || exists == changed {
				t.Fatalf("migration accepted the wrong archive: changed=%v head=%+v err=%v", changed, head, err)
			}
			if changed {
				return
			}
			suffix, indexed, err := ReadIndexedResumeHistory(db, id, head)
			if err != nil || !indexed || len(suffix.Transcript) != 1 || len(suffix.Recoveries) != 1 {
				t.Fatalf("migration failed to keep exact unfinished work: indexed=%v err=%v", indexed, err)
			}
			incident := suffix.Recoveries[0]
			if head.Count != 1 || head.LastID != "prior" || incident.ArchivePrefix == nil || *incident.ArchivePrefix != head ||
				len(incident.Archive) != 1 || incident.Archive[0].InternalID != live.InternalID ||
				incident.PendingInput.InternalID != live.InternalID || incident.Status.Generation != 2 {
				t.Fatal("migration changed the archive head or pending input")
			}
		})
	}
}

const dropReferenceSources = `
ALTER TABLE prompt_references DROP COLUMN source_path;
ALTER TABLE prompt_references DROP COLUMN source_line;
ALTER TABLE prompt_references DROP COLUMN source_column;
`

func TestV6MigrationDoesNotMistakeCapturedMediaForSource(t *testing.T) {
	db, path := openFormatFixture(t, schema+dropReferenceSources+"PRAGMA user_version=5;")
	const session = "root"
	if err := CreateSessionRow(db, session); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO prompt_references (id, session_id, kind, label, title, mime, content, file_path, created_at)
		VALUES ('r', 'root', 'code_selection', '[a.go:1]', 'a.go:1', 'text/plain', 'captured code', 'history-asset.go', 1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := Format.Update(t.Context(), db, path, path+".backup", nil); err != nil {
		t.Fatal(err)
	}
	refs, err := LoadPromptReferences(db)
	if err != nil || len(refs) != 1 {
		t.Fatalf("read updated reference: %v %v", refs, err)
	}
	ref := refs[0]
	if ref.SourcePath != "" || ref.SourceLine != 0 || ref.SourceColumn != 0 ||
		ref.FilePath != "history-asset.go" || ref.Content != "captured code" || ref.Label != "[a.go:1]" {
		t.Fatalf("migration guessed a source or changed its captured content: %+v", ref)
	}
}
