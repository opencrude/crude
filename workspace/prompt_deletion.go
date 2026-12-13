package workspace

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"crude/agent/memory"
	"crude/agent/prompthistory"
	"crude/agent/sessiondb"
	"crude/internal/fileuri"
	"crude/workspace/projectstore"
)

// DeletePrompts removes learning from the recorded projects, not the current
// attachment. A missing store must not be recreated just to delete history.
func DeletePrompts(ctx context.Context, history *prompthistory.Store, path string, ids []string) error {
	release, err := projectstore.BorrowStorage(ctx)
	if err != nil {
		return err
	}
	defer release()
	return history.DeleteEntries(path, ids, func(entries []prompthistory.Entry) error {
		root, err := projectstore.Root()
		if err != nil {
			return err
		}
		projects := map[string]map[string][]prompthistory.Entry{}
		for _, e := range entries {
			if e.Project == "" || e.SessionID == "" {
				continue
			}
			if !validClearID(e.SessionID) {
				return errors.New("cannot verify the session that sent the prompt")
			}
			if projects[e.Project] == nil {
				projects[e.Project] = map[string][]prompthistory.Entry{}
			}
			projects[e.Project][e.SessionID] = append(projects[e.Project][e.SessionID], e)
		}
		for project, sessions := range projects {
			dir := filepath.Join(root, projectstore.ID(project))
			if err := removePromptLearning(ctx, dir, sessions); err != nil {
				return fmt.Errorf("could not remove saved memories for %s: %w", project, err)
			}
		}
		return nil
	})
}

func removePromptLearning(ctx context.Context, dir string, sessions map[string][]prompthistory.Entry) error {
	path := filepath.Join(dir, "workspace.db")
	if info, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	} else if !info.Mode().IsRegular() {
		return errors.New("invalid workspace database")
	}
	db, err := sql.Open("sqlite", fileuri.SQLiteDSN(path, "mode=rw&_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)"))
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for session, entries := range sessions {
		origins, err := promptOrigins(ctx, filepath.Join(dir, "sessions", session+".db"), entries)
		if err != nil {
			return err
		}
		if err := memory.ClearPrompts(ctx, tx, session, origins); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func promptOrigins(ctx context.Context, path string, entries []prompthistory.Entry) (memory.PromptOrigins, error) {
	texts := map[string]bool{}
	origins := memory.PromptOrigins{Messages: map[string]bool{}, Turns: map[int]bool{}, MatchText: func(text string) bool { return texts[prompthistory.Normalize(text)] }}
	for _, entry := range entries {
		if len(entry.Attachments) == 0 {
			texts[prompthistory.Normalize(entry.Text)] = true
		}
	}
	if info, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return origins, nil
	} else if err != nil {
		return origins, err
	} else if !info.Mode().IsRegular() {
		return origins, errors.New("invalid session database")
	}
	db, err := sessiondb.OpenReader(path, 1)
	if err != nil {
		return origins, err
	}
	defer db.Close()
	err = sessiondb.VisitPromptOrigins(ctx, db, func(id string, turn int, text string, refs []string) {
		match := len(refs) == 0 && origins.MatchText(text)
		if len(refs) > 0 {
			for _, e := range entries {
				if e.Text != text || len(refs) != len(e.Attachments) {
					continue
				}
				var ids []string
				for _, a := range e.Attachments {
					ids = append(ids, a.Reference.ID)
				}
				if slices.Equal(ids, refs) {
					match = true
					break
				}
			}
		}
		if match {
			origins.Messages[id] = true
			if turn > 0 {
				origins.Turns[turn] = true
			}
		}
	})
	return origins, err
}
