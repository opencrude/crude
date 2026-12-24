package worktree

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"crude/workspace/fileio"
)

// record is what <id>.json stores: the small mutable state of a context. The
// project files of the context are immutable and stay beside it, named by the
// SHA-256 of their bytes. Only a review, a merge, a cleanup or an exact
// inspection reads them. With the files in the record, each open workspace
// kept a copy of the project for every saved worktree in memory, and one pin
// wrote the whole copy again.
type record struct {
	Context
	ResultDigest string `json:"investigation_result_digest,omitempty"`
	// Files and Result name the files of an ordinary execution: its accepted
	// baseline, and the result that a cleanup archives.
	Files  string `json:"files_sha256,omitempty"`
	Result string `json:"result_sha256,omitempty"`
}

// evidence is where the files of an ordinary execution are.
type evidence struct {
	files, result string
	bytes         int64
}

// maxRecordBytes bounds the state of one context, which holds no file data.
const maxRecordBytes = 16 << 20

func (s *Service) filesPath(id string) string  { return filepath.Join(s.store, id+".files") }
func (s *Service) resultFile(id string) string { return filepath.Join(s.store, id+".result") }

func (s *Service) openEvidence(r record) error {
	c := r.Context
	if c.Baseline != nil || c.DocumentRevisions != nil || c.ArchivedResult != nil || r.ResultDigest != "" ||
		r.Files != "" && !validInvestigationDigest(r.Files) || r.Result != "" && !validInvestigationDigest(r.Result) {
		return errors.New("invalid current-format worktree manifest")
	}
	saved := evidence{files: r.Files, result: r.Result}
	for path, digest := range map[string]string{s.filesPath(c.ID): r.Files, s.resultFile(c.ID): r.Result} {
		if digest == "" {
			continue
		}
		// A missing file is an error of the review that needs it, not of
		// every other worktree.
		if info, err := os.Lstat(path); err == nil {
			saved.bytes += info.Size()
		}
	}
	s.evidence[c.ID] = saved
	return nil
}

func (s *Service) readEvidence(path, digest string, out any) error {
	data, err := fileio.ReadRegularNoFollow(context.Background(), path, s.options.MaxBytes*2+(16<<20))
	if err != nil {
		return fmt.Errorf("read the saved files of the worktree: %w", err)
	}
	if hash(data) != digest {
		return errors.New("the saved files of the worktree changed on disk")
	}
	return json.Unmarshal(data, out)
}

func (s *Service) writeEvidence(path string, value any) (string, int64, error) {
	if err := os.MkdirAll(s.store, 0700); err != nil {
		return "", 0, err
	}
	data, err := json.Marshal(value)
	if err != nil {
		return "", 0, err
	}
	if err := fileio.WriteAtomicChecked(path, data, 0600, nil); err != nil {
		return "", 0, err
	}
	return hash(data), int64(len(data)), nil
}

// loaded returns the context with its baseline and accepted revisions. A
// Plan investigation keeps them in memory while it is active.
func (s *Service) loaded(c Context) (Context, error) {
	saved := s.evidence[c.ID]
	if c.Investigation != nil || saved.files == "" {
		return c, nil
	}
	var files investigationBaseline
	if err := s.readEvidence(s.filesPath(c.ID), saved.files, &files); err != nil {
		return Context{}, err
	}
	if err := s.validateFiles(files.Files); err != nil {
		return Context{}, err
	}
	for path, revision := range files.Revisions {
		if err := safeRelative(path); err != nil {
			return Context{}, err
		}
		if revision == 0 {
			return Context{}, errors.New("invalid accepted document revision")
		}
	}
	c.Baseline, c.DocumentRevisions = files.Files, files.Revisions
	return c, nil
}

func (s *Service) loadedResult(id string) (map[string]File, error) {
	saved := s.evidence[id]
	if saved.result == "" {
		return nil, nil
	}
	var files map[string]File
	if err := s.readEvidence(s.resultFile(id), saved.result, &files); err != nil {
		return nil, err
	}
	return files, s.validateFiles(files)
}

// saveExecution writes the state of an ordinary execution. The first save
// stores its baseline; no later one can change it.
func (s *Service) saveExecution(c Context) error {
	saved, exists := s.evidence[c.ID]
	if !exists && len(c.Baseline) != 0 {
		var err error
		if saved.files, saved.bytes, err = s.writeEvidence(s.filesPath(c.ID), investigationBaseline{Files: c.Baseline, Revisions: c.DocumentRevisions}); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(s.store, 0700); err != nil {
		return err
	}
	if c.Removed && (saved.files != "" || saved.result != "") {
		// Keep undo evidence on disk, not in every live inventory. The
		// record stays inspectable; the archive is read on demand.
		full, err := s.loaded(c)
		if err != nil {
			return err
		}
		if full.ArchivedResult, err = s.loadedResult(c.ID); err != nil {
			return err
		}
		data, err := json.Marshal(full)
		if err != nil {
			return err
		}
		archive := filepath.Join(s.store, "archive")
		if err := os.MkdirAll(archive, 0700); err != nil {
			return err
		}
		if err := fileio.WriteAtomicChecked(filepath.Join(archive, c.ID+".json"), data, 0600, nil); err != nil {
			return err
		}
		if err := s.writeRecord(c, evidence{}); err != nil {
			return err
		}
		return s.dropArchivedFiles(c.ID)
	}
	return s.writeRecord(c, saved)
}

func (s *Service) writeRecord(c Context, saved evidence) error {
	c = compactContext(c)
	data, err := json.Marshal(record{Context: c, Files: saved.files, Result: saved.result})
	if err != nil {
		return err
	}
	if err := fileio.WriteAtomicChecked(s.manifestPath(c.ID), data, 0600, nil); err != nil {
		return err
	}
	s.contexts[c.ID], s.evidence[c.ID] = c, saved
	s.sizes[c.ID] = int64(len(data)) + saved.bytes
	return nil
}

// saveResult stores what a cleanup archives and verifies it on disk.
func (s *Service) saveResult(c Context, files map[string]File) error {
	digest, size, err := s.writeEvidence(s.resultFile(c.ID), files)
	if err != nil {
		return err
	}
	saved := s.evidence[c.ID]
	saved.result, saved.bytes = digest, saved.bytes+size
	if err := s.writeRecord(c, saved); err != nil {
		return err
	}
	stored, err := s.loadedResult(c.ID)
	if err != nil {
		return err
	}
	if !equalArchive(stored, files) {
		return errors.New("archive verification failed")
	}
	return nil
}

// dropArchivedFiles removes files that the archive of a removed execution
// already holds.
func (s *Service) dropArchivedFiles(id string) error {
	for _, path := range []string{s.filesPath(id), s.resultFile(id)} {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}
