// Package sqlitedriver registers the "sqlite" database/sql driver for the
// platform. Computers use modernc.org/sqlite. The browser shell uses SQLite
// translated to Go, because modernc.org/libc has no browser target.
package sqlitedriver

// Backup copies one database into another in steps of pages.
type Backup interface {
	// Step copies the next pages and reports whether more pages remain.
	Step(pages int32) (more bool, err error)
	// Finish releases the copy.
	Finish() error
}
