package livedoc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"crude/text/textencoding"

	"crude/workspace/document"
	"crude/workspace/fileops"
)

// MutateFiles fences canonical edits, opens and saves through the disk operation.
// Invoke only off the actor/UI thread. FileOps owns the nested mutation lease;
// the lock order matches DocumentService.Save (document, then filesystem).
// Closing a view does not discard retained work or author history.
func (s *Service) MutateFiles(ctx context.Context, op fileops.Operation, paths []string, edits []fileops.Edit, run func() fileops.ResultMsg) fileops.ResultMsg {
	s.mu.Lock()
	changed := make([]string, 0, len(edits))
	defer func() {
		s.mu.Unlock()
		for _, id := range changed {
			s.changed(id)
		}
	}()
	fail := func(err error) fileops.ResultMsg {
		return fileops.ResultMsg{Op: op, Err: err, Detail: "shared document conflict; no files changed"}
	}
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	if s.closed {
		return fail(context.Canceled)
	}
	if s.stateErr != nil {
		return fail(s.stateErr)
	}
	if op == fileops.OpRename {
		return s.renameDocumentsLocked(paths, run, &changed)
	}
	for _, d := range s.docs {
		for _, path := range paths {
			if !PathUnder(path, d.snapshot.Path) {
				continue
			}
			if op == fileops.OpDelete && d.diskIntent == nil && d.relocation == nil {
				// A missing file's checkpoint is recovery data, not a child
				// on disk. Deleting its parent does not discard that text.
				if _, err := os.Lstat(d.snapshot.Path); os.IsNotExist(err) {
					continue
				}
				// Watcher timing cannot decide whether a saved file is
				// deletable. Verify its current disk state before testing flags.
				if err := s.reconcileLocked(d.snapshot.ID); err != nil {
					return fail(err)
				}
			}
			if op != fileops.OpDelete || d.snapshot.Dirty || d.snapshot.Conflict || d.diskIntent != nil || d.relocation != nil {
				return fail(fmt.Errorf("cannot %s %s: open %s and save or reload its changes first", op, path, d.snapshot.Path))
			}
			changed = append(changed, d.snapshot.ID)
		}
	}

	for _, edit := range edits {
		d := s.documentAtPath(filepath.Clean(edit.Path))
		if d == nil {
			continue
		}
		before, _, beforeErr := textencoding.DecodeText([]byte(edit.OldContent))
		if beforeErr != nil || d.snapshot.Dirty || d.snapshot.Conflict || d.diskIntent != nil || !bytes.Equal(d.snapshot.Text, before) ||
			d.snapshot.DiskHash != sha256.Sum256([]byte(edit.OldContent)) {
			return fail(fmt.Errorf("cannot edit %s: shared text has unsaved changes or a stale preimage; save/reconcile the shared document and review the edit again", edit.Path))
		}
		after, _, decodeErr := textencoding.DecodeText([]byte(edit.NewContent))
		if len(edit.NewContent) > document.MaxBytes || len(after) > document.MaxBytes || decodeErr != nil {
			return fail(fmt.Errorf("cannot edit shared document %s: replacement must be valid text within the document size limit", edit.Path))
		}
		// Prove reconciliation can retain a complete disk-change operation before
		// any effect, rather than discovering journal capacity after publication.
		trial := stageDocument(d)
		_, err := s.commit(trial, document.Change{DocumentID: d.snapshot.ID, RequestID: "disk", BaseRevision: d.snapshot.Revision, Edits: []document.Edit{{Start: 0, End: len(d.snapshot.Text), Text: string(after)}}})
		if err != nil {
			return fail(err)
		}
		changed = append(changed, d.snapshot.ID)
	}
	result := run()
	// Reconcile even failed commits: rollback can fail and leave changed disk
	// bytes. The canonical state must reflect that rather than trust success.
	for _, id := range changed {
		if err := s.reconcileLocked(id); err != nil {
			result.Err = errors.Join(result.Err, err)
			result.Detail = "disk changed; shared publication requires reconciliation; do not replay"
		}
	}
	if result.Err == nil {
		for _, edit := range edits {
			if d := s.documentAtPath(filepath.Clean(edit.Path)); d != nil && (d.snapshot.Conflict || d.snapshot.DiskHash != sha256.Sum256([]byte(edit.NewContent))) {
				result.Err = fmt.Errorf("disk edit committed but shared document %s requires reconciliation; do not replay the edit", edit.Path)
				result.Detail = "disk changed; shared publication uncertain"
				break
			}
		}
	}
	return result
}

// Identity is retained separately from the current disk path. No ID aliases are
// accepted by path consumers: a moved document is found only at Snapshot.Path.
func (s *Service) documentAtPath(path string) *liveDocument {
	if path == "" {
		return nil
	}
	for _, d := range s.docs {
		if d.snapshot.Path == path {
			return d
		}
	}
	return nil
}

// PathUnder reports whether path is equal to or lexically inside root. It does not resolve symlinks.
func PathUnder(root, path string) bool {
	rel, err := filepath.Rel(filepath.Clean(root), path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// Every affected checkpoint holds the same immutable transaction evidence.
// Recovery never reexecutes a rename and never guesses across two extant paths.
type documentRelocation struct {
	Source, Target string
	Preimages      map[string]documentPathPreimage
}
type documentPathPreimage struct {
	Hash           [32]byte
	Mode           uint32
	Size, Modified int64
	Device, Inode  uint64
}

func documentPreimage(path string) (documentPathPreimage, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return documentPathPreimage{}, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return documentPathPreimage{}, fmt.Errorf("symlink relocation forbidden: %s", path)
	}
	p := documentPathPreimage{Mode: uint32(info.Mode()), Size: info.Size(), Modified: info.ModTime().UnixNano()}
	v := reflect.ValueOf(info.Sys())
	if v.Kind() == reflect.Pointer {
		v = v.Elem()
	}
	if v.Kind() == reflect.Struct {
		for name, dst := range map[string]*uint64{"Dev": &p.Device, "Ino": &p.Inode} {
			field := v.FieldByName(name)
			if field.IsValid() && field.CanUint() {
				*dst = field.Uint()
			}
		}
	}
	if info.Mode().IsRegular() {
		text, _, err := readSourceBytes(path)
		if err != nil {
			return p, err
		}
		p.Hash = sha256.Sum256(text)
	}
	return p, nil
}
func (s *Service) renameDocumentsLocked(paths []string, run func() fileops.ResultMsg, changed *[]string) fileops.ResultMsg {
	fail := func(err error) fileops.ResultMsg {
		return fileops.ResultMsg{Op: fileops.OpRename, Err: err, Detail: "shared relocation refused; no files changed"}
	}
	if len(paths) != 2 || !filepath.IsAbs(paths[0]) || !filepath.IsAbs(paths[1]) || paths[0] == paths[1] {
		return fail(fmt.Errorf("invalid shared relocation paths"))
	}
	source, target := filepath.Clean(paths[0]), filepath.Clean(paths[1])
	info, err := os.Lstat(source)
	if err != nil {
		return fail(err)
	}
	recased := onlyCaseChanges(source, target, info)
	if !recased {
		if PathUnder(source, target) {
			return fail(fmt.Errorf("invalid shared relocation paths"))
		}
		if _, err := os.Lstat(target); !os.IsNotExist(err) {
			return fail(fmt.Errorf("relocation destination exists or is inaccessible"))
		}
	}
	if info.Mode()&os.ModeSymlink != 0 {
		// Open files have real paths, so none of them is below a link.
		return run()
	}
	intent := &documentRelocation{Source: source, Target: target, Preimages: make(map[string]documentPathPreimage)}
	pre, err := documentPreimage(source)
	if err != nil {
		return fail(err)
	}
	intent.Preimages[source] = pre
	staged := []*liveDocument{}
	for _, d := range s.docs {
		if !recased && PathUnder(target, d.snapshot.Path) {
			return fail(fmt.Errorf("relocation destination has retained document %s", d.snapshot.Path))
		}
		if !PathUnder(source, d.snapshot.Path) {
			continue
		}
		if d.relocation != nil || d.diskIntent != nil || d.snapshot.Conflict {
			return fail(fmt.Errorf("document %s requires reconciliation before relocation", d.snapshot.Path))
		}
		pre, err = documentPreimage(d.snapshot.Path)
		if err != nil {
			return fail(err)
		}
		if pre.Hash != d.snapshot.DiskHash || !d.snapshot.DiskExists {
			return fail(fmt.Errorf("document disk preimage changed: %s", d.snapshot.Path))
		}
		intent.Preimages[d.snapshot.Path] = pre
		trial := stageDocument(d)
		trial.relocation = intent
		staged = append(staged, trial)
	}
	if len(staged) == 0 {
		return run()
	}
	if err = s.persistDocuments(staged); err != nil {
		return fail(err)
	}
	for _, trial := range staged {
		*s.docs[trial.snapshot.ID] = *trial
		*changed = append(*changed, trial.snapshot.ID)
	}
	// Recheck staged evidence immediately before handing disk ownership to FileOps.
	for path, expected := range intent.Preimages {
		got, e := documentPreimage(path)
		if e != nil || got != expected {
			return fail(fmt.Errorf("relocation preimage changed; reconciliation required"))
		}
	}
	if s.watch != nil {
		// Windows does not rename a folder while a watch holds a folder in it.
		s.watch.forget(source)
	}
	result := run()
	if err := s.recoverRelocationsLocked(); err != nil {
		result.Err = fmt.Errorf("shared relocation result uncertain; do not replay; reconciliation required: %w", err)
		result.Detail = "durable relocation retained"
	}
	if s.watch != nil {
		for _, trial := range staged {
			// The regular check of open files covers a watch that does not start.
			_ = s.watch.add(filepath.Dir(s.docs[trial.snapshot.ID].snapshot.Path))
		}
	}
	return result
}

// onlyCaseChanges reports a rename that changes only the case of a name on a
// disk that ignores case. Both paths then name the same entry.
func onlyCaseChanges(source, target string, info os.FileInfo) bool {
	if source == target || !strings.EqualFold(source, target) {
		return false
	}
	other, err := os.Lstat(target)
	return err == nil && os.SameFile(info, other)
}

// entryExists reports whether the entry exists under this spelling. Lstat alone
// finds an entry under any case on some disks.
func entryExists(path string) (bool, error) {
	if _, err := os.Lstat(path); err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	return slices.ContainsFunc(entries, func(entry os.DirEntry) bool { return entry.Name() == filepath.Base(path) }), err
}

func (s *Service) recoverRelocationsLocked() error {
	groups := map[string]*documentRelocation{}
	for _, d := range s.docs {
		if d.relocation != nil {
			groups[d.relocation.Source] = d.relocation
		}
	}
	for _, intent := range groups {
		atSource, srcErr := entryExists(intent.Source)
		atTarget, dstErr := entryExists(intent.Target)
		known := srcErr == nil && dstErr == nil
		moved := known && !atSource && atTarget
		original := known && atSource && !atTarget
		valid := moved || original
		for path, pre := range intent.Preimages {
			check := path
			if moved {
				rel, _ := filepath.Rel(intent.Source, path)
				check = filepath.Join(intent.Target, rel)
			}
			got, err := documentPreimage(check)
			if err != nil || got != pre {
				valid = false
			}
		}
		staged := []*liveDocument{}
		for _, d := range s.docs {
			if d.relocation == nil || d.relocation.Source != intent.Source {
				continue
			}
			trial := stageDocument(d)
			if valid {
				if moved {
					rel, _ := filepath.Rel(intent.Source, trial.snapshot.Path)
					trial.snapshot.Path = filepath.Join(intent.Target, rel)
				}
				trial.relocation = nil
			}
			trial.snapshot.Conflict = !valid
			staged = append(staged, trial)
		}
		if err := s.persistDocuments(staged); err != nil {
			for _, trial := range staged {
				s.docs[trial.snapshot.ID].snapshot.Conflict = true
			}
			return err
		}
		for _, trial := range staged {
			d := s.docs[trial.snapshot.ID]
			old := d.snapshot.Path
			*d = *trial
			if old != d.snapshot.Path {
				if s.saves != nil {
					s.saves.Cancel(d.snapshot.ID)
				}
				if s.watch != nil {
					if err := s.watch.add(filepath.Dir(d.snapshot.Path)); err != nil {
						return err
					}
				}
				if s.lsp != nil && d.lspOpen {
					s.lsp.CloseFile(context.Background(), old, false)
					s.lsp.OpenFile(context.Background(), s.analysisIdentityLocked(d), string(d.snapshot.Text))
				}
				s.observeAnalysisLocked(d)
			}
		}
		if !valid {
			return fmt.Errorf("ambiguous relocation %s to %s; both disk paths and canonical work preserved", intent.Source, intent.Target)
		}
	}
	return nil
}
