//go:build !js

package sessionimport

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"crude/workspace/fileio"
	"go.kenn.io/agentsview/parser"
)

// Latest opens an indexed session without making a Crude session. Readers
// without independently decodable trailing records return the whole record.
func (i *Index) Latest(ctx context.Context, c *Catalog, e Entry) (Opening, error) {
	return i.open(ctx, c, e, "")
}

// Complete materializes and verifies an entire opening for persistence. The
// client supplies no transcript bytes and cannot substitute another store.
func (i *Index) Complete(ctx context.Context, c *Catalog, e Entry, version string) (*Session, error) {
	if version == "" {
		return nil, ErrSourceChanged
	}
	opened, err := i.open(ctx, c, e, version)
	if err != nil {
		return nil, err
	}
	return opened.Record, nil
}

// Newest reads an entire session as it is now, for a save that no opening came
// before.
func (i *Index) Newest(ctx context.Context, c *Catalog, e Entry) (*Session, error) {
	opened, err := i.open(ctx, c, e, wholeRecord)
	if err != nil {
		return nil, err
	}
	return opened.Record, nil
}

// wholeRecord is the version of a read that compares with no earlier one.
const wholeRecord = "whole"

func (i *Index) resolve(c *Catalog, selected Entry) (Entry, *indexRoot, string, error) {
	for _, e := range i.snapshot().page.Entries {
		if e.Store == "" || e.Store != selected.Store || e.Source != selected.Source || e.ID != selected.ID || e.Locator != selected.Locator || !e.Modified.Equal(selected.Modified) || !e.Updated.Equal(selected.Updated) || e.Size != selected.Size {
			continue
		}
		for _, r := range c.indexRoots() {
			if r.id != e.Store || r.source.ID != e.Source || !strings.HasPrefix(e.Locator, r.prefix) {
				continue
			}
			e.Programs = append([]Program(nil), e.Programs...)
			return e, r, strings.TrimPrefix(e.Locator, r.prefix), nil
		}
		break
	}
	return Entry{}, nil, "", ErrSourceChanged
}

func (i *Index) open(ctx context.Context, c *Catalog, selected Entry, expected string) (Opening, error) {
	if err := ctx.Err(); err != nil {
		return Opening{}, err
	}
	e, r, key, err := i.resolve(c, selected)
	if err != nil {
		return Opening{}, err
	}
	var record *Session
	var version string
	switch r.spec.Reader {
	case "pi", "codex", "claude":
		record, version, err = r.readFile(ctx, e, key, expected)
	default:
		record, err = readStored(ctx, r.source, r.spec, r.path, key)
	}
	if errors.Is(err, errStoreChanging) {
		return Opening{}, ErrSourceChanged
	}
	if err != nil {
		return Opening{}, err
	}
	if record == nil || record.Source != e.Source || record.ID != e.ID {
		return Opening{}, ErrSourceChanged
	}
	if err = ctx.Err(); err != nil {
		return Opening{}, err
	}
	if expected == wholeRecord {
		return Opening{Entry: e, Record: record}, nil
	}
	partial := version != "" && expected == ""
	if version == "" {
		data, err := json.Marshal(record)
		if err != nil {
			return Opening{}, err
		}
		version = openingVersion(e, data)
	}
	if expected != "" && expected != version {
		return Opening{}, ErrSourceChanged
	}
	return Opening{Entry: e, Record: record, Version: version, Partial: partial}, nil
}

func openingVersion(e Entry, data []byte) string {
	h := sha256.New()
	_, _ = io.WriteString(h, e.Store+"\x00"+e.Locator+"\x00")
	_, _ = h.Write(data)
	return hex.EncodeToString(h.Sum(nil))
}

const openingTail = 256 << 10

func (r *indexRoot) readFile(ctx context.Context, e Entry, path, expected string) (*Session, string, error) {
	rel, err := filepath.Rel(r.path, path)
	if err != nil || !filepath.IsLocal(rel) {
		return nil, "", ErrSourceChanged
	}
	root, err := os.OpenRoot(r.path)
	if err != nil {
		return nil, "", err
	}
	defer root.Close()
	file, err := root.Open(rel)
	if err != nil {
		return nil, "", err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, "", err
	}
	if !info.Mode().IsRegular() || info.Size() != e.Size || !info.ModTime().Equal(e.Modified) {
		return nil, "", ErrSourceChanged
	}
	// A recent file's optional extra digest can expire. Validate the exact
	// original change token on save, including its digest when present.
	var clock string
	if tail, ok := strings.CutPrefix(expected, "tail:"); ok {
		_, clock, _ = strings.Cut(tail, ":")
		if clock == "" || !fileio.FileVersionMatches(path, info, clock) {
			return nil, "", ErrSourceChanged
		}
	} else {
		clock, err = fileio.FileChangeVersion(path, info)
		if err != nil {
			return nil, "", err
		}
	}
	var record *Session
	var version string
	// Where the OS has no reliable change clock, verify a whole record instead.
	if e.Size > 2*openingTail && strings.HasSuffix(path, ".jsonl") && (runtime.GOOS == "windows" || runtime.GOOS == "linux" || runtime.GOOS == "darwin") {
		data, err := r.excerpt(file, e.Size)
		if err != nil {
			return nil, "", err
		}
		if len(data) > 0 {
			version = "tail:" + openingVersion(e, data) + ":" + clock
			if expected == "" {
				record, err = r.readExcerpt(ctx, rel, data)
				if err != nil || record == nil || record.ID != e.ID || len(record.Messages) == 0 {
					if ctx.Err() != nil {
						return nil, "", ctx.Err()
					}
					record = nil
					version = ""
				}
			}
			if expected != "" && !strings.HasPrefix(expected, "tail:") {
				version = ""
			}
		}
	}
	if record == nil {
		if version != "" && version != expected {
			return nil, "", ErrSourceChanged
		}
		record, err = r.readPath(ctx, path)
		if err != nil {
			return nil, "", err
		}
	}
	if !fileio.FileVersionMatches(path, info, clock) {
		return nil, "", ErrSourceChanged
	}
	return record, version, nil
}

// excerpt never cuts a record. If one record occupies the entire window,
// leave the full read to the normal reader. Keep the session header for
// formats which require it, not any messages from the beginning.
func (r *indexRoot) excerpt(file *os.File, size int64) ([]byte, error) {
	tail := make([]byte, openingTail)
	if _, err := file.ReadAt(tail, size-openingTail); err != nil {
		return nil, err
	}
	_, tail, ok := bytes.Cut(tail, []byte{'\n'})
	if !ok || len(bytes.TrimSpace(tail)) == 0 {
		return nil, nil
	}
	if r.spec.Reader == "claude" {
		return tail, nil
	}
	head := make([]byte, indexHeadBytes)
	if _, err := file.ReadAt(head, 0); err != nil {
		return nil, err
	}
	for len(head) > 0 {
		line, rest, ok := bytes.Cut(head, []byte{'\n'})
		if !ok {
			return nil, nil
		}
		head = rest
		var header struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(line, &header) != nil {
			continue
		}
		if r.spec.Reader == "pi" && header.Type == "session" || r.spec.Reader == "codex" && header.Type == "session_meta" {
			return append(append(line, '\n'), tail...), nil
		}
	}
	return nil, nil
}

func (r *indexRoot) readExcerpt(ctx context.Context, rel string, data []byte) (*Session, error) {
	dir, err := os.MkdirTemp("", "crude-opening-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, rel)
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	if err = os.WriteFile(path, data, 0600); err != nil {
		return nil, err
	}
	copyRoot := *r
	copyRoot.path = dir
	record, err := copyRoot.readPath(ctx, path)
	if err == nil {
		record.Files = []string{filepath.Join(r.path, rel)}
	}
	return record, err
}

func (r *indexRoot) readPath(ctx context.Context, path string) (*Session, error) {
	p, ok := parser.NewProvider(parser.AgentType(r.spec.Reader), parser.ProviderConfig{Roots: []string{r.path}})
	if !ok {
		return nil, errors.New("session reader unavailable")
	}
	refs, err := p.SourcesForChangedPath(ctx, parser.ChangedPathRequest{Path: path, WatchRoot: r.path})
	if err != nil {
		return nil, err
	}
	store := openStore{root: r.path, view: &storeView{dir: r.path}, source: r.source, spec: r.spec, provider: p}
	for _, ref := range refs {
		if ref.DisplayPath == path {
			return store.read(ctx, ref)
		}
	}
	return nil, ErrSourceChanged
}

// Original reads one previously verified original in the actual program home.
// A changed account, an ambiguous program, or a relocated file is not a match.
func (c *Catalog) Original(ctx context.Context, e Entry, account string) (*Session, error) {
	for _, r := range c.indexRoots() {
		if r.id != e.Store || r.source.ID != e.Source || !strings.HasPrefix(e.Locator, r.prefix) {
			continue
		}
		matches := false
		for _, p := range r.programs {
			if p.AccountID == account && account != "" {
				matches = true
			}
		}
		if !matches {
			continue
		}
		key := strings.TrimPrefix(e.Locator, r.prefix)
		var record *Session
		var err error
		switch r.spec.Reader {
		case "pi", "codex", "claude":
			rel, relErr := filepath.Rel(r.path, key)
			if relErr != nil || !filepath.IsLocal(rel) {
				return nil, ErrSourceChanged
			}
			info, statErr := os.Stat(key)
			if statErr != nil {
				return nil, statErr
			}
			e.Size, e.Modified = info.Size(), info.ModTime()
			record, _, err = r.readFile(ctx, e, key, wholeRecord)
		default:
			record, err = readStored(ctx, r.source, r.spec, r.path, key)
		}
		if err != nil {
			return nil, err
		}
		if record == nil || record.ID != e.ID || record.Source != e.Source {
			return nil, ErrSourceChanged
		}
		return record, nil
	}
	return nil, ErrSourceChanged
}
