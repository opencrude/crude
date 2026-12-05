package sessiondb

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"crude/agent/provider"
	"crude/types/conversation"
)

func TestDisplayEvidenceSurvivesOlderBuildUpgrades(t *testing.T) {
	const oldDisplay = `{"snapshot_version":1,"snapshots":[{"internal_id":"legacy","role":"user","content":"Previously saved prompt.","time":"2026-01-02T03:04:05Z"}]}`
	for _, file := range []string{"release-v0.1.1.sql", "release-v0.2.0.sql", "release-v0.2.3.sql", "format-1.sql", "format-2.sql"} {
		t.Run(file, func(t *testing.T) {
			ddl, err := os.ReadFile(filepath.Join("testdata", file))
			if err != nil {
				t.Fatal(err)
			}
			db, path := openFormatFixture(t, string(ddl))
			if _, err := db.Exec(`INSERT INTO sessions(id, project_path, project_name, created_at) VALUES ('s', '/p', 'p', 1)`); err != nil {
				t.Fatal(err)
			}
			stamp := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
			if _, err := db.Exec(`INSERT INTO messages(internal_id,role,origin,visibility,content,sequence_num,turn_number,agent_id,created_at,display_meta)
				VALUES ('legacy','user','human','conversation','Previously saved prompt.',0,1,'root',?,?)`,
				stamp.UnixNano(), oldDisplay); err != nil {
				t.Fatal(err)
			}
			backupPath := filepath.Join(t.TempDir(), "backup.db")
			if _, err := Format.Update(t.Context(), db, path, backupPath, nil); err != nil {
				t.Fatal(err)
			}
			assertLegacy := func(dbPath string) {
				t.Helper()
				target, err := Open(dbPath)
				if err != nil {
					t.Fatal(err)
				}
				defer target.Close()
				var raw string
				var createdAt int64
				if err := target.QueryRow(`SELECT display_meta,created_at FROM messages WHERE internal_id='legacy'`).Scan(&raw, &createdAt); err != nil {
					t.Fatal(err)
				}
				if raw != oldDisplay || createdAt != stamp.UnixNano() {
					t.Fatalf("older row was rewritten: %s (%d)", raw, createdAt)
				}
			}
			assertLegacy(path)
			assertLegacy(backupPath)
			if err := Migrate(db); err != nil {
				t.Fatal(err)
			}
			message := provider.NewTextMessage("assistant", "Reply from new build.")
			message.InternalID = "after-update"
			replyAt := stamp.Add(time.Hour)
			if err := AppendMessageWithMeta(db, "s", message, 2, DisplayMeta{
				SnapshotVersion: ConversationSnapshotVersion,
				Snapshots: []conversation.Message{{InternalID: message.InternalID, Role: conversation.RoleAssistant,
					Content: message.ContentString(), Time: replyAt}},
			}); err != nil {
				t.Fatal(err)
			}
			reopened, err := Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer reopened.Close()
			rows, err := LoadMessagesWithMeta(reopened)
			if err != nil || len(rows) != 2 {
				t.Fatalf("transcript after upgrade and reopen: %d rows, %v", len(rows), err)
			}
			for i, want := range []struct {
				id, text string
				at       time.Time
			}{{"legacy", "Previously saved prompt.", stamp}, {"after-update", "Reply from new build.", replyAt}} {
				snapshots := rows[i].Meta.Snapshots
				if len(snapshots) != 1 || snapshots[0].InternalID != want.id || snapshots[0].Content != want.text ||
					!snapshots[0].Time.Equal(want.at) {
					t.Fatalf("wrong restored row %d: %+v", i, snapshots)
				}
			}
		})
	}
}
