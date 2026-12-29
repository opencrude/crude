package livedoc

import (
	"database/sql"

	"crude/agent/sessiondb"
)

// stateDB is the SQLite file that document tests reopen to prove restore.
type stateDB struct {
	DB   *sql.DB
	path string
}

func (s *stateDB) Close() error { return s.DB.Close() }

func openStateDB(path string) (*stateDB, error) {
	db, err := sessiondb.Open(path)
	if err != nil {
		return nil, err
	}
	return &stateDB{DB: db, path: path}, nil
}
