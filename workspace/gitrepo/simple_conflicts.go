package gitrepo

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"crude/text/textencoding"
	"crude/workspace/document"
	"crude/workspace/fileio"
	"crude/workspace/localhistory"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/format/index"
)

// SimpleConflicts pins every automatic resolution to the reviewed index and files.
type SimpleConflicts struct {
	Token string
	Files []SimpleConflict
}

// SimpleConflict describes one file before or after a resolution attempt.
// Status is resolved, partial or untouched. Only an apply can set SafetyID.
type SimpleConflict struct {
	Path, Status, Reason, SafetyID string
	Resolved, Remaining            int
}

type conflictStages struct {
	objects [3]plumbing.Hash
	modes   [3]filemode.FileMode
}
type simpleEdit struct {
	root, path    string
	stages        conflictStages
	before, after []byte
	mode          os.FileMode
}

func unmergedFiles(idx *index.Index) map[string]conflictStages {
	files := make(map[string]conflictStages)
	for _, entry := range idx.Entries {
		if entry.Stage < index.AncestorMode || entry.Stage > index.TheirMode {
			continue
		}
		f := files[entry.Name]
		f.objects[entry.Stage-1] = entry.Hash
		f.modes[entry.Stage-1] = entry.Mode
		files[entry.Name] = f
	}
	return files
}

// PreviewSimpleConflicts computes a resolution without writing a file, an
// index entry, an object or a Local History snapshot.
func (s *Service) PreviewSimpleConflicts(ctx context.Context) (SimpleConflicts, error) {
	view, _, err := s.planSimpleConflicts(ctx)
	return view, err
}

func (s *Service) planSimpleConflicts(ctx context.Context) (SimpleConflicts, []simpleEdit, error) {
	var view SimpleConflicts
	if err := s.lock(ctx); err != nil {
		return view, nil, err
	}
	defer s.unlock()
	state, err := s.readReviewState(ctx)
	if err != nil {
		return view, nil, err
	}
	defer state.close()
	files := unmergedFiles(state.idx)
	if len(files) == 0 {
		return view, nil, errors.New("refresh Changes because the index has no conflicts")
	}
	drivers, err := gitNativeFilters(ctx, state.root)
	if err != nil {
		return view, nil, err
	}
	evidence := []string{s.sourceID, "simple-conflicts", state.fingerprint}
	var edits []simpleEdit
	total := 0
	for _, name := range slices.Sorted(maps.Keys(files)) {
		if err := ctx.Err(); err != nil {
			return SimpleConflicts{}, nil, err
		}
		edit := simpleEdit{root: state.root, stages: files[name]}
		row := SimpleConflict{Path: name, Status: "untouched"}
		edit.plan(ctx, state, &row, drivers)
		total += len(edit.before) + len(edit.after)
		if int64(total) > gitComparisonLimit {
			return SimpleConflicts{}, nil, errors.New("resolve some files separately because the conflicts exceed 64 MiB")
		}
		evidence = append(evidence, name, gitContentFingerprint(string(edit.before)), gitContentFingerprint(string(edit.after)), fmt.Sprint(edit.mode))
		edits = append(edits, edit)
		view.Files = append(view.Files, row)
	}
	view.Token = gitReviewDigest(evidence...)
	return view, edits, ctx.Err()
}

func (e *simpleEdit) plan(ctx context.Context, state *gitReviewState, row *SimpleConflict, drivers []string) {
	row.Reason = "Review the file type and both versions before you resolve this conflict."
	for i, h := range e.stages.objects {
		if h.IsZero() || e.stages.modes[i] != e.stages.modes[0] || e.stages.modes[i] != filemode.Regular && e.stages.modes[i] != filemode.Executable {
			return
		}
		blob, err := state.repo.BlobObject(h)
		if err != nil || blob.Size > gitPatchMaxFile {
			row.Reason = "Resolve this file manually because a version is missing or larger than 2 MiB."
			return
		}
	}
	absolute, err := regularGitPatchPath(e.root, row.Path)
	if err != nil {
		return
	}
	e.path = absolute
	if rejectGitNativeFilters(ctx, e.root, "", []byte(row.Path+"\x00"), drivers) != nil {
		row.Reason = "Resolve this file manually because Git uses a content filter."
		return
	}
	row.Reason = "Choose the file version manually because Crude cannot read both sides as text."
	e.before, e.mode, err = readGitPatchFile(absolute)
	if err != nil || fileio.IsBinary(e.before) {
		return
	}
	text, encoding, err := textencoding.DecodeText(e.before)
	if err != nil {
		return
	}
	row.Reason = "Check the conflict markers before you resolve this file."
	parts, err := ParseConflicts(string(text))
	if err != nil {
		return
	}
	conflicts := ConflictFile{Segments: parts}.Conflicts()
	row.Remaining = len(conflicts)
	if len(conflicts) == 0 {
		return
	}
	// The working file may use two-way markers. Ask Git to show the bases
	// from the exact unmerged stages, then match both sides before using one.
	h := e.stages.objects
	diff3, err := gitNative(ctx, e.root, nil, nil, "merge-file", "--object-id", "--stdout", "--diff3", h[1].String(), h[0].String(), h[2].String())
	if err != nil {
		return
	}
	row.Reason = "Review the conflict markers because the file does not match the indexed versions."
	generated, err := ParseConflicts(string(diff3))
	if err != nil {
		return
	}
	indexed := ConflictFile{Segments: generated}.Conflicts()
	if len(indexed) != len(conflicts) {
		return
	}
	row.Reason = "Review both edits because Crude cannot combine them automatically."
	merged, n := mergeSimpleRegions(ctx, string(text), conflicts, indexed)
	if n == 0 {
		return
	}
	// A combination must not create new conflict markers, even when both
	// original edits looked independent.
	remaining, parseErr := ParseConflicts(merged)
	if parseErr != nil || len((ConflictFile{Segments: remaining}).Conflicts()) != len(conflicts)-n {
		return
	}
	encoded, err := textencoding.EncodeText([]byte(merged), encoding)
	if err != nil || len(encoded) > gitPatchMaxFile {
		return
	}
	e.after = encoded
	row.Resolved = n
	row.Remaining -= n
	row.Status = "partial"
	row.Reason = "Open the file to resolve the remaining conflicts."
	if row.Remaining == 0 {
		row.Status = "resolved"
		row.Reason = ""
	}
}

func mergeSimpleRegions(ctx context.Context, text string, regions, indexed []*ConflictRegion) (string, int) {
	lines := splitKeepingEndings(text)
	var out strings.Builder
	from, n := 0, 0
	// A stray or differently sized marker must never be staged as ordinary text.
	starts, ends, middles := 0, 0, 0
	for _, line := range lines {
		switch {
		case strings.HasPrefix(line, "<<<<<<<"):
			starts++
		case strings.HasPrefix(line, ">>>>>>>"):
			ends++
		case strings.HasPrefix(line, "======="):
			middles++
		}
	}
	if starts != len(regions) || ends != starts || middles != starts {
		return "", 0
	}
	for i, r := range regions {
		if ctx.Err() != nil {
			return "", 0
		}
		expected := indexed[i]
		current, incoming := strings.Join(r.Current, ""), strings.Join(r.Incoming, "")
		working := func(side []string) string {
			v := strings.Join(side, "")
			if strings.HasSuffix(lines[r.StartLine], "\r\n") {
				v = strings.ReplaceAll(strings.ReplaceAll(v, "\r\n", "\n"), "\n", "\r\n")
			}
			return v
		}
		if current != working(expected.Current) || incoming != working(expected.Incoming) {
			continue
		}
		base := working(expected.Base)
		middle := r.StartLine + 1 + len(r.Current)
		if _, ok := markerLine(lines[middle], "|||||||"); ok {
			if strings.Join(r.Base, "") != base {
				continue
			}
			middle += 1 + len(r.Base)
		}
		end := middle + len(r.Incoming) + 2
		if end > len(lines) {
			return "", 0
		}
		result, err := document.MergeText([]byte(base), []byte(incoming), []byte(current))
		if err != nil {
			continue
		}
		out.WriteString(strings.Join(lines[from:r.StartLine], ""))
		out.Write(result)
		from = end
		n++
	}
	out.WriteString(strings.Join(lines[from:], ""))
	return out.String(), n
}

// ApplySimpleConflicts verifies the complete preview before the first write.
// Each file has an independent document guard, recovery snapshot and receipt.
func (s *Service) ApplySimpleConflicts(ctx context.Context, store *localhistory.Store, guard FileMutation, reviewed SimpleConflicts) (SimpleConflicts, error) {
	if store == nil {
		return SimpleConflicts{}, errors.New("open Local History before you resolve these conflicts")
	}
	view, edits, err := s.planSimpleConflicts(ctx)
	if err != nil {
		return SimpleConflicts{}, err
	}
	if view.Token != reviewed.Token || !slices.Equal(view.Files, reviewed.Files) {
		return SimpleConflicts{}, errors.New("review the conflicts again because the files or index changed")
	}
	for i, e := range edits {
		row := &view.Files[i]
		if row.Resolved == 0 {
			continue
		}
		wrote := false
		entered := false
		apply := func() error {
			entered = true
			var writeErr error
			wrote, writeErr = s.writeSimpleConflict(ctx, store, e, row)
			return writeErr
		}
		if guard != nil {
			err = guard(ctx, []string{e.path}, apply)
		} else {
			err = apply()
		}
		if err != nil {
			if !wrote {
				row.Status = "untouched"
				row.Remaining += row.Resolved
				row.Resolved = 0
				switch {
				case ctx.Err() != nil:
					row.Reason = "Review this file again because the operation stopped."
				case !entered:
					row.Reason = "Save any open edits and review this file again."
				case errors.Is(err, ErrReviewStale):
					row.Reason = "Review this file again because the file or index changed."
				default:
					row.Reason = "Check file access and Local History before you resolve this conflict."
				}
			} else {
				row.Reason = "Check the saved file and Local History before you continue."
			}
		}
	}
	return view, nil
}

func (s *Service) writeSimpleConflict(ctx context.Context, store *localhistory.Store, e simpleEdit, row *SimpleConflict) (bool, error) {
	unlock, err := fileio.LockMutationContext(ctx)
	if err != nil {
		return false, err
	}
	defer unlock()
	if err := s.lock(ctx); err != nil {
		return false, err
	}
	defer s.unlock()
	state, err := s.readReviewState(ctx)
	if err != nil {
		return false, err
	}
	defer state.close()
	lock, path, err := gitReviewIndexLock(state.repo)
	if err != nil {
		return false, err
	}
	defer func() { _ = lock.Close(); _ = os.Remove(lock.Name()) }()
	checkDisk := func(want []byte) error {
		absolute, err := regularGitPatchPath(state.root, row.Path)
		if err != nil || absolute != e.path {
			return ErrReviewStale
		}
		data, mode, err := readGitPatchFile(absolute)
		if err != nil || mode != e.mode || !bytes.Equal(data, want) {
			return ErrReviewStale
		}
		return nil
	}
	verify := func(want []byte) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := checkDisk(want); err != nil {
			return err
		}
		fresh, _, err := s.readReviewIndex(state.repo)
		if err != nil || fresh != state.idx || unmergedFiles(fresh)[row.Path] != e.stages {
			return ErrReviewStale
		}
		return nil
	}
	if err := verify(e.before); err != nil {
		return false, err
	}
	if row.Remaining == 0 {
		drivers, err := gitNativeFilters(ctx, e.root)
		if err != nil {
			return false, err
		}
		if err := rejectGitNativeFilters(ctx, e.root, "", []byte(row.Path+"\x00"), drivers); err != nil {
			return false, err
		}
		oid, err := gitNative(ctx, e.root, e.after, disableGitNativeFilters(drivers), "hash-object", "-w", "--path="+row.Path, "--stdin")
		if err != nil {
			return false, err
		}
		name := strings.TrimSpace(string(oid))
		if !gitLogHash(name) {
			return false, ErrReviewStale
		}
		entry := &index.Entry{Name: row.Path, Hash: plumbing.NewHash(name), Mode: e.stages.modes[1]}
		if err := prepareIndexEntry(lock, state.idx, row.Path, entry); err != nil {
			return false, err
		}
	}
	safety, err := captureGitRecovery(ctx, store, e.path, "Before resolving Git conflict: "+row.Path)
	if err != nil {
		return false, err
	}
	row.SafetyID = safety.ID
	err = fileio.WriteAtomicChecked(e.path, e.after, e.mode.Perm(), func() error { return verify(e.before) })
	if err != nil && !fileio.WriteCommitted(err) {
		return false, err
	}
	if row.Remaining == 0 {
		stageErr := fileio.CommitAtomicFileChecked(lock.Name(), path, func() error { return verify(e.after) })
		if stageErr != nil && !fileio.WriteCommitted(stageErr) {
			// Even after cancellation, restore only the bytes we just wrote.
			rollback := fileio.WriteAtomicChecked(e.path, e.before, e.mode.Perm(), func() error { return checkDisk(e.after) })
			if rollback == nil {
				return false, stageErr
			}
			row.Status = "partial"
			return true, stageErr
		}
		err = errors.Join(err, stageErr)
	}
	return true, err
}
