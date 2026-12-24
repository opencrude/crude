package sessionimport

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"crude/internal/fileuri"

	_ "modernc.org/sqlite" // SQLite stores of OpenCode and Cursor.
)

// eachLine calls fn with each non-empty line of a JSON Lines file, in order.
// A line can be of any length: the reader grows to the longest line instead
// of failing on it. A line that is not JSON is counted in bad, not passed.
func eachLine(ctx context.Context, path string, fn func(line []byte) error) (bad int, err error) {
	file, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer file.Close()
	reader := bufio.NewReaderSize(file, 256<<10)
	for {
		if err := ctx.Err(); err != nil {
			return bad, err
		}
		line, readErr := reader.ReadBytes('\n')
		line = bytes.TrimSpace(line)
		if len(line) > 0 {
			if json.Valid(line) {
				if err := fn(line); err != nil {
					if errors.Is(err, errStop) {
						return bad, nil
					}
					return bad, err
				}
			} else {
				bad++
			}
		}
		if readErr == io.EOF {
			return bad, nil
		}
		if readErr != nil {
			return bad, readErr
		}
	}
}

// errStop ends eachLine early without an error.
var errStop = errors.New("stop")

// badLines describes JSON Lines records that could not be read.
func badLines(path string, n int) string {
	if n == 1 {
		return fmt.Sprintf("One record of %s is damaged and was not read.", filepath.Base(path))
	}
	return fmt.Sprintf("%d records of %s are damaged and were not read.", n, filepath.Base(path))
}

// within reads a file that a session names, only from inside root, so that
// a session record cannot make Crude read any other file. Agents record
// absolute paths; when the folder moved (another home folder, a copy from
// another computer), the path is found again under root by its last parts.
func within(root, path string) ([]byte, error) {
	root = filepath.Clean(root)
	if !filepath.IsAbs(path) {
		path = filepath.Join(root, path)
	}
	path = filepath.Clean(path)
	if inside(root, path) {
		if data, err := os.ReadFile(path); err == nil || !errors.Is(err, os.ErrNotExist) {
			return data, err
		}
	}
	parts := strings.Split(filepath.ToSlash(path), "/")
	for k := len(parts) - 1; k >= 1; k-- {
		candidate := filepath.Join(root, filepath.FromSlash(strings.Join(parts[len(parts)-k:], "/")))
		if !inside(root, candidate) {
			continue
		}
		if data, err := os.ReadFile(candidate); err == nil {
			return data, nil
		}
	}
	return nil, fmt.Errorf("%s is not in the agent's folder: %w", filepath.Base(path), os.ErrNotExist)
}

func inside(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// snapshot copies a SQLite database and its write-ahead log to a private
// folder and opens the copy. SQLite can write to a database that a reader
// only queries (it replays the log into the file and creates the -shm file),
// so Crude never opens another agent's database itself. close removes the
// copy.
func snapshot(ctx context.Context, path string) (db *sql.DB, closeFn func(), err error) {
	dir, err := os.MkdirTemp("", "crude-import-*")
	if err != nil {
		return nil, nil, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	copyName := filepath.Join(dir, filepath.Base(path))
	if err := copyFile(path, copyName); err != nil {
		cleanup()
		return nil, nil, err
	}
	if err := copyFile(path+"-wal", copyName+"-wal"); err != nil && !errors.Is(err, os.ErrNotExist) {
		cleanup()
		return nil, nil, err
	}
	db, err = sql.Open("sqlite", fileuri.SQLiteDSN(copyName, "_pragma=busy_timeout(5000)"))
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	db.SetMaxOpenConns(1)
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		cleanup()
		return nil, nil, fmt.Errorf("%s is not a readable database: %w", filepath.Base(path), err)
	}
	return db, func() { _ = db.Close(); cleanup() }, nil
}

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// parseTime reads the timestamps that agents write: RFC 3339 text, or Unix
// time in seconds or milliseconds. It returns zero for anything else.
func parseTime(value any) time.Time {
	switch v := value.(type) {
	case string:
		if v == "" {
			return time.Time{}
		}
		for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05.999999999"} {
			if at, err := time.Parse(layout, v); err == nil {
				return at
			}
		}
	case float64:
		return unixTime(int64(v))
	case int64:
		return unixTime(v)
	case json.Number:
		if n, err := v.Int64(); err == nil {
			return unixTime(n)
		}
	}
	return time.Time{}
}

// unixTime reads seconds, milliseconds or nanoseconds by their size.
func unixTime(n int64) time.Time {
	switch {
	case n <= 0:
		return time.Time{}
	case n < 1e11:
		return time.Unix(n, 0)
	case n < 1e14:
		return time.UnixMilli(n)
	case n < 1e17:
		return time.UnixMicro(n)
	}
	return time.Unix(0, n)
}

func fileTime(path string) (time.Time, int64) {
	info, err := os.Stat(path)
	if err != nil {
		return time.Time{}, 0
	}
	return info.ModTime(), info.Size()
}

func int64p(v int64) *int64 { return &v }

// number reads a JSON number field, or nil when it is absent.
func number(m map[string]any, key string) *int64 {
	switch v := m[key].(type) {
	case float64:
		return int64p(int64(v))
	case json.Number:
		if n, err := v.Int64(); err == nil {
			return &n
		}
	}
	return nil
}

func str(m map[string]any, key string) string {
	s, _ := m[key].(string)
	return s
}

func obj(m map[string]any, key string) map[string]any {
	o, _ := m[key].(map[string]any)
	return o
}

func list(m map[string]any, key string) []any {
	l, _ := m[key].([]any)
	return l
}

func raw(v any) json.RawMessage {
	if v == nil {
		return nil
	}
	data, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return data
}

func decode(line []byte) (map[string]any, error) {
	decoder := json.NewDecoder(bytes.NewReader(line))
	decoder.UseNumber()
	var m map[string]any
	if err := decoder.Decode(&m); err != nil {
		return nil, err
	}
	return m, nil
}

// title returns the first line of a text, for a listing.
func title(text string) string {
	text = strings.TrimSpace(text)
	if i := strings.IndexByte(text, '\n'); i >= 0 {
		text = strings.TrimSpace(text[:i])
	}
	return text
}
