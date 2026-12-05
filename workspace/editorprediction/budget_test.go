package editorprediction

import (
	"database/sql"
	"path/filepath"
	"testing"

	"crude/agent/sessiondb"
)

// openBudgetDB opens the SQLite file that holds the suggestion token budget.
func openBudgetDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sessiondb.Open(filepath.Join(t.TempDir(), "workspace.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}
