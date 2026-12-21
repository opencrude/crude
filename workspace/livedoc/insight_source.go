package livedoc

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"

	"crude/text/textencoding"
	"crude/types/insight"

	"crude/workspace/document"
	"crude/workspace/fileio"
)

// An analysis lease borrows one immutable source, not an editor view. Canonical
// retained work wins even with zero views or no remaining disk path. A disk-only
// request cannot silently move to a later editor buffer or newer disk bytes.
type analysisSourceLease struct {
	documents *Service
	canonical *liveDocument
	snapshot  document.Snapshot
	disk      os.FileInfo
	released  atomic.Bool
	ref       insight.Source
}

func (s *Service) analysisIdentityLocked(d *liveDocument) insight.Source {
	if s.Insight == nil {
		return insight.Source{}
	}
	if d.snapshot.AnalysisGeneration != s.Insight.generation || d.snapshot.AnalysisLifetime == "" {
		d.snapshot.AnalysisGeneration, d.snapshot.AnalysisLifetime = s.Insight.generation, rand.Text()
	}
	return insight.Source{WorkspaceGeneration: d.snapshot.AnalysisGeneration,
		Lifetime: d.snapshot.AnalysisLifetime, DocumentID: d.snapshot.ID, Path: d.snapshot.Path,
		Revision: d.snapshot.Revision, Kind: "canonical"}
}

func (s *Service) observeAnalysisLocked(d *liveDocument) {
	if d.snapshot.Path == "" {
		return
	}
	ref := s.analysisIdentityLocked(d)
	changed := false
	if s.Insight != nil {
		changed = s.Insight.diagnostics.InvalidateSource(ref)
	}
	if s.lsp != nil && d.lspOpen {
		s.lsp.QueueFileUpdate(ref, string(d.snapshot.Text))
	} else if changed && s.lsp != nil {
		s.lsp.FactsChanged()
	}
}

func (s *Service) analysisSourceLocked(path string) (*analysisSourceLease, error) {
	if s.closed || s.idleFenced {
		return nil, context.Canceled
	}
	if s.stateErr != nil {
		return nil, s.stateErr
	}
	if d := s.documentAtPath(path); d != nil {
		ref := s.analysisIdentityLocked(d)
		snapshot := d.snapshot
		snapshot.Text, snapshot.Saved = bytes.Clone(snapshot.Text), nil
		return &analysisSourceLease{documents: s, canonical: d, snapshot: snapshot, ref: ref}, nil
	}
	if s.docs[path] != nil {
		return nil, errors.New("document identity is retained at another path")
	}
	return nil, nil
}

func (s *Service) acquireAnalysisSource(ctx context.Context, path string) (*analysisSourceLease, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if path == "" || len(path) > 4096 {
		return nil, document.ErrLimit
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(s.root, path)
	}
	path = filepath.Clean(path)
	s.mu.Lock()
	source, err := s.analysisSourceLocked(path)
	s.mu.Unlock()
	if source != nil || err != nil {
		return source, err
	}
	// This explicit off-thread disk read never holds the document authority and
	// cannot erase a canonical source that appears while the read is in flight.
	text, info, err := readAnalysisDisk(path)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	source, err = s.analysisSourceLocked(path)
	if source != nil || err != nil {
		return source, err
	}
	return &analysisSourceLease{documents: s, disk: info,
		ref: insight.Source{WorkspaceGeneration: s.Insight.generation,
			DocumentID: path, Path: path, Lifetime: rand.Text(), Revision: 1, Kind: "disk"},
		snapshot: document.Snapshot{ID: path, Path: path, Revision: 1, Text: text, DiskExists: true}}, nil
}

// Release returns the lease. A released lease no longer validates.
func (s *analysisSourceLease) Release() { s.released.Store(true) }

// The caller holds the document authority through registration/publication.
func (s *analysisSourceLease) validateLocked() error {
	if s.released.Load() || s.documents.closed || s.documents.idleFenced {
		return document.ErrOwner
	}
	current := s.documents.documentAtPath(s.snapshot.Path)
	if s.canonical == nil {
		if current != nil {
			return document.ErrRevision
		}
		return nil
	}
	if current != s.canonical || s.documents.analysisIdentityLocked(current) != s.ref {
		return document.ErrRevision
	}
	return nil
}

// Validate confirms that the source is still the current one.
func (s *analysisSourceLease) Validate(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.released.Load() {
		return document.ErrOwner
	}
	s.documents.mu.Lock()
	err := s.validateLocked()
	s.documents.mu.Unlock()
	if err != nil {
		return err
	}
	if s.canonical != nil {
		return ctx.Err()
	}
	text, info, err := readAnalysisDisk(s.snapshot.Path)
	if err != nil {
		return err
	}
	if !fileio.SameFileStamp(s.disk, info) || !bytes.Equal(text, s.snapshot.Text) {
		return document.ErrRevision
	}
	// Opening a view during validation must not bind disk answers to that view.
	s.documents.mu.Lock()
	err = s.validateLocked()
	s.documents.mu.Unlock()
	if err != nil {
		return err
	}
	return ctx.Err()
}

// Validate both the opened handle and its path before returning bounded bytes.
// A symlink/replacement or write during observation is not an immutable source.
func readAnalysisDisk(path string) ([]byte, os.FileInfo, error) {
	raw, info, err := readSourceBytes(path)
	if err != nil {
		return nil, info, err
	}
	text, _, err := textencoding.DecodeText(raw)
	if len(text) > document.MaxBytes {
		return nil, info, document.ErrLimit
	}
	return text, info, err
}

func readSourceBytes(path string) ([]byte, os.FileInfo, error) {
	return readDiskBytes(path, false)
}

// UTF-16 can take two disk bytes per UTF-8 byte plus its BOM. Only the
// document owner admits the larger representation, then checks decoded size.
const maxEncodedBytes = 2*document.MaxBytes + 2

func readDiskBytes(path string, allowEncoded bool) ([]byte, os.FileInfo, error) {
	if err := fileio.CheckDirectoryNoSymlinks(filepath.Dir(path)); err != nil {
		return nil, nil, err
	}
	before, err := os.Lstat(path)
	if err != nil {
		return nil, nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, before, errors.New("document is not a regular file")
	}
	if before.Size() > maxEncodedBytes || !allowEncoded && before.Size() > document.MaxBytes {
		return nil, before, document.ErrLimit
	}
	file, err := fileio.OpenReadSharedDelete(path)
	if err != nil {
		return nil, before, err
	}
	defer func() { _ = file.Close() }()
	opened, err := file.Stat()
	if err != nil {
		return nil, before, err
	}
	if !fileio.SameFileStamp(before, opened) {
		return nil, before, document.ErrRevision
	}
	limit := int64(document.MaxBytes)
	if before.Size() > limit {
		var head [4]byte
		if _, err := file.ReadAt(head[:], 0); err != nil {
			return nil, before, err
		}
		enc, _ := textencoding.DetectBOM(head[:])
		switch enc {
		case textencoding.UTF16LE, textencoding.UTF16BE:
			limit = maxEncodedBytes
		case textencoding.UTF8BOM:
			limit += 3
		}
		if before.Size() > limit {
			return nil, before, document.ErrLimit
		}
	}
	text, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, before, err
	}
	after, err := file.Stat()
	if err != nil {
		return nil, before, err
	}
	current, err := os.Lstat(path)
	if err != nil {
		return nil, before, err
	}
	if !fileio.SameFileStamp(opened, after) || !fileio.SameFileStamp(after, current) {
		return nil, before, document.ErrRevision
	}
	if err := fileio.CheckDirectoryNoSymlinks(filepath.Dir(path)); err != nil {
		return nil, before, err
	}
	if int64(len(text)) > limit {
		return nil, before, document.ErrLimit
	}
	return text, after, nil
}

// AnalysisSource returns the language-feature identity of an open document.
// It returns a zero Source when id is not open.
func (s *Service) AnalysisSource(id string) insight.Source {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.docs[id]
	if d == nil {
		return insight.Source{}
	}
	return s.analysisIdentityLocked(d)
}
