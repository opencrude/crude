package sqlitedriver

import (
	"database/sql"
	"database/sql/driver"
	"errors"
	"strings"

	"github.com/ncruces/go-sqlite3"
	sqlitego "github.com/ncruces/go-sqlite3/driver"
)

func init() { sql.Register("sqlite", browserDriver{}) }

// browserDriver opens the page's private files. One worker owns them and the
// browser has no file locks, so SQLite must not ask for one.
type browserDriver struct{}

func (browserDriver) Open(name string) (driver.Conn, error) {
	if !strings.HasPrefix(name, "file:") {
		name = "file:" + name
	}
	separator := "?"
	if strings.Contains(name, "?") {
		separator = "&"
	}
	return (&sqlitego.SQLite{}).Open(name + separator + "nolock=1")
}

// ErrorCode returns the SQLite result code in err, when err carries one.
func ErrorCode(err error) (int, bool) {
	var failure *sqlite3.Error
	if !errors.As(err, &failure) {
		return 0, false
	}
	return int(failure.ExtendedCode()), true
}

// NewBackup always fails: only the core updates saved data.
func NewBackup(any, string) (Backup, error) { return nil, errors.ErrUnsupported }
