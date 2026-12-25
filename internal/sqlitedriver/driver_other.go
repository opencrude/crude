//go:build !js

package sqlitedriver

import (
	"errors"

	"modernc.org/sqlite"
)

// ErrorCode returns the SQLite result code in err, when err carries one.
func ErrorCode(err error) (int, bool) {
	var failure *sqlite.Error
	if !errors.As(err, &failure) {
		return 0, false
	}
	return failure.Code(), true
}

// NewBackup starts a copy from an open driver connection to the database at
// dest.
func NewBackup(connection any, dest string) (Backup, error) {
	source, ok := connection.(interface {
		NewBackup(string) (*sqlite.Backup, error)
	})
	if !ok {
		return nil, errors.New("database driver does not support SQLite backup")
	}
	return source.NewBackup(dest)
}
