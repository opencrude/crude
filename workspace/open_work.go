package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"sync"

	"crude/types/openwork"
	"crude/workspace/document"
)

const openWorkKey = "open_work"

// openWork owns the project's record of what is open. Windows report at the
// same time from different workers, so one lock covers a change and its write.
type openWork struct {
	mu     sync.Mutex
	loaded bool
	record openwork.Record
}

func (wdb *DB) loadOpenWorkLocked(ctx context.Context) error {
	o := &wdb.openWork
	if o.loaded {
		return nil
	}
	raw := wdb.SettingContext(ctx, openWorkKey)
	if err := ctx.Err(); err != nil {
		return err
	}
	if raw != "" && json.Unmarshal([]byte(raw), &o.record) != nil {
		// Not readable. The next report starts a new record.
		o.record = openwork.Record{}
	}
	o.loaded = true
	return nil
}

func (wdb *DB) changeOpenWork(ctx context.Context, needed func(openwork.Record) bool, change openwork.Change) error {
	if wdb == nil || wdb.DB == nil || change.Empty() {
		return nil
	}
	o := &wdb.openWork
	o.mu.Lock()
	defer o.mu.Unlock()
	if err := wdb.loadOpenWorkLocked(ctx); err != nil {
		return err
	}
	if needed != nil && !needed(o.record) {
		return nil
	}
	next := o.record
	next.Files, next.Agents = maps.Clone(o.record.Files), maps.Clone(o.record.Agents)
	if err := next.Apply(change); err != nil {
		return err
	}
	raw, err := json.Marshal(next)
	if err != nil {
		return err
	}
	if err := wdb.SetSetting(openWorkKey, string(raw)); err != nil {
		return fmt.Errorf("save what is open: %w", err)
	}
	o.record = next
	return nil
}

// ReportOpenWork records what the user of one window opened and closed.
func (wdb *DB) ReportOpenWork(ctx context.Context, change openwork.Change) error {
	return wdb.changeOpenWork(ctx, nil, change)
}

// UseOpenFile records that a user edits a file. The file is then open for
// everybody, also when another window closed it before.
func (wdb *DB) UseOpenFile(ctx context.Context, path string) error {
	return wdb.changeOpenWork(ctx, func(record openwork.Record) bool {
		_, open := record.Files[path]
		return !open && record.Last > 0
	}, openwork.Change{Open: map[string]string{path: ""}})
}

// OpenWork is what a new window opens. A file that does not exist now, for
// example on another Git branch, is left out and stays in the record.
func (wdb *DB) OpenWork(ctx context.Context) (openwork.Record, error) {
	if wdb == nil || wdb.DB == nil {
		return openwork.Record{}, nil
	}
	wdb.openWork.mu.Lock()
	err := wdb.loadOpenWorkLocked(ctx)
	record := wdb.openWork.record
	record.Files, record.Agents = maps.Clone(record.Files), maps.Clone(record.Agents)
	wdb.openWork.mu.Unlock()
	if err != nil {
		return openwork.Record{}, err
	}
	for path := range record.Files {
		if document.IsUntitledID(path) {
			continue
		}
		if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
			delete(record.Files, path)
		}
	}
	return record, nil
}
