package sessionimport

import (
	"errors"
	"path/filepath"
)

// Opening contains either a whole record or just its newest complete rows.
// A partial record is for reading only. Complete rereads the original store.
type Opening struct {
	Entry   Entry
	Record  *Session
	Version string
	Partial bool
}

// ErrSourceChanged requests a new opening instead of saving mixed revisions.
var ErrSourceChanged = errors.New("the source session changed; open it again")

// ImportedEntry finds an unambiguous original in the store recorded at save.
// A different store cannot take over a missing original with the same ID.
func (i *Index) ImportedEntry(source, store, id string) (Entry, error) {
	var found Entry
	for _, e := range i.snapshot().page.Entries {
		if e.Source == source && e.Store == store && e.ID == id {
			if found.ID != "" {
				return Entry{}, ErrSourceChanged
			}
			found = e
		}
	}
	if found.ID == "" {
		return Entry{}, ErrSourceChanged
	}
	found.Programs = append([]Program(nil), found.Programs...)
	return found, nil
}

// SameFolder reports that a session belongs to folder. A session without a
// folder belongs to none.
func SameFolder(session, folder string) bool {
	return session != "" && filepath.Clean(session) == filepath.Clean(folder)
}
