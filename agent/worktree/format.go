package worktree

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"crude/workspace/fileio"
)

// The data update runs these before the core opens a workspace. Open reads
// only the current version.
//
//   - Version 1 kept the project files of a worktree in its record.
//   - Version 2 keeps them beside it, so that opening a workspace reads a few
//     kilobytes for each saved worktree instead of a copy of the project.

// RecordVersion reads the format version of a saved record. Every version
// starts with it.
func RecordVersion(path string) (int, error) {
	file, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer file.Close()
	head := make([]byte, 64)
	n, err := io.ReadFull(file, head)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
		return 0, err
	}
	var version int
	if _, err := fmt.Sscanf(string(head[:n]), `{"version":%d,`, &version); err != nil || version < 1 {
		return 0, errors.New("not a worktree record")
	}
	return version, nil
}

// UpdateRecord takes one saved record to the current version. backup receives
// the record as it was. A stop at any point leaves the old record or the new
// one; a repeated update writes the same files again.
func UpdateRecord(ctx context.Context, path, backup string, progress func(float64)) error {
	version, err := RecordVersion(path)
	if err != nil || version == FormatVersion {
		return err
	}
	if version > FormatVersion {
		return fmt.Errorf("the worktree record has format %d; this Crude reads format %d", version, FormatVersion)
	}
	if err := keepRecord(path, backup); err != nil {
		return fmt.Errorf("back up: %w", err)
	}
	progress(0.1)
	if version == 1 {
		if err := splitRecordV2(ctx, path, progress); err != nil {
			return err
		}
	}
	progress(1)
	return nil
}

// keepRecord saves the record under a second name. The update replaces the
// file instead of changing it, so a link keeps the old bytes at no cost.
func keepRecord(path, backup string) error {
	if err := os.MkdirAll(filepath.Dir(backup), 0700); err != nil {
		return err
	}
	if err := os.Link(path, backup); err == nil {
		return nil
	}
	in, err := os.Open(path)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(backup, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Sync(), out.Close())
}

// splitRecordV2 moves the project files of a version 1 record beside it. The
// saved bytes are copied as they are. This step is frozen: it names the fields
// and files of its own time.
func splitRecordV2(ctx context.Context, path string, progress func(float64)) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	progress(0.4)
	if err := ctx.Err(); err != nil {
		return err
	}
	base := strings.TrimSuffix(path, ".json")
	present := func(name string) bool {
		value := bytes.TrimSpace(fields[name])
		return len(value) != 0 && !bytes.Equal(value, []byte("null")) && !bytes.Equal(value, []byte("{}"))
	}
	store := func(field, file string, content []byte) error {
		if err := fileio.WriteAtomicChecked(file, content, 0600, nil); err != nil {
			return err
		}
		saved, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		if !bytes.Equal(saved, content) {
			return errors.New("the saved copy of the worktree files is not complete")
		}
		fields[field], err = json.Marshal(hash(saved))
		return err
	}
	if present("baseline") {
		content := append([]byte(`{"files":`), fields["baseline"]...)
		if present("document_revisions") {
			content = append(append(content, `,"document_revisions":`...), fields["document_revisions"]...)
		}
		if err := store("files_sha256", base+".files", append(content, '}')); err != nil {
			return err
		}
	}
	progress(0.8)
	if present("archived_result") {
		if err := store("result_sha256", base+".result", fields["archived_result"]); err != nil {
			return err
		}
	}
	delete(fields, "version")
	fields["baseline"] = json.RawMessage("null")
	delete(fields, "document_revisions")
	delete(fields, "archived_result")
	rest, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	// The version comes first in every record.
	return fileio.WriteAtomicChecked(path, append([]byte(`{"version":2,`), rest[1:]...), 0600, nil)
}
