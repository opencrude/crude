package workspace

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"crude/text/textencoding"

	"crude/workspace/fileio"
	"crude/workspace/fileops"
	"crude/workspace/livedoc"
	"crude/workspace/localhistory"
)

const (
	formatProjectMaxFiles  = 200
	formatProjectMaxBytes  = 16 << 20
	formatProjectFileBytes = livedoc.ReviewedEditFileBytes
)

// FormatProjectResult is presentation-neutral evidence for one explicit project
// format. Open documents are skipped because their live text has a different
// owner; the user can format those with Format Document.
type FormatProjectResult struct {
	Changed           int
	SkippedOpen       int
	SkippedUnreadable int
	Files             []string
	SafetySnapshotID  string
}

// FormatProject formats saved files with the catalog formatter for each file's
// language. It captures one Local History safety snapshot before any write and
// applies every changed file through the one transactional workspace-edit owner.
func (w *Workspace) FormatProject(ctx context.Context) (FormatProjectResult, error) {
	return w.formatProjectFiles(ctx, nil)
}

// FormatSelectedFiles uses the same transactional editor as FormatProject but
// never walks the repository or touches a file outside the selected set.
func (w *Workspace) FormatSelectedFiles(ctx context.Context, paths []string) (FormatProjectResult, error) {
	if len(paths) == 0 || len(paths) > formatProjectMaxFiles {
		return FormatProjectResult{}, errors.New("select between 1 and 200 files to format")
	}
	if w == nil || !w.EffectiveAnalysisSettings().Trusted() {
		return FormatProjectResult{}, errors.New("trust this workspace before running a formatter")
	}
	return w.formatProjectFiles(ctx, paths)
}

func (w *Workspace) formatProjectFiles(ctx context.Context, paths []string) (FormatProjectResult, error) {
	if w == nil || w.FileOps == nil || w.LocalHistory == nil || w.LiveDocuments == nil {
		return FormatProjectResult{}, errors.New("project formatting requires file, history and document owners")
	}
	var result FormatProjectResult
	var edits []fileops.Edit
	preimages := make([]localhistory.RetainedFile, 0, formatProjectMaxFiles)
	total := 0
	visit := func(path string, data []byte) error {
		if w.LiveDocuments.IsOpen(path) {
			result.SkippedOpen++
			return nil
		}
		text, encoding, err := textencoding.DecodeText(data)
		if err != nil {
			result.SkippedUnreadable++
			return nil
		}
		formatted, err := livedoc.FormatDocument(ctx, path, text)
		if err != nil {
			return err
		}
		formatted, err = textencoding.EncodeText(formatted, encoding)
		if err != nil {
			return err
		}
		if string(formatted) == string(data) {
			return nil
		}
		if len(edits) == formatProjectMaxFiles || total+len(data)+len(formatted) > formatProjectMaxBytes {
			return errors.New("project formatting would change more than 200 files or 16 MiB; format files individually")
		}
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(w.RootPath, path)
		if err != nil {
			return err
		}
		key := filepath.ToSlash(rel)
		edits = append(edits, fileops.Edit{Path: path, OldContent: string(data), NewContent: string(formatted)})
		preimages = append(preimages, localhistory.RetainedFile{Path: key, Data: append([]byte(nil), data...), Mode: uint32(info.Mode())})
		result.Files = append(result.Files, key)
		total += len(data) + len(formatted)
		return nil
	}
	if paths == nil {
		if err := fileio.WalkProjectFiles(ctx, w.RootPath, formatProjectFileBytes, visit); err != nil {
			return result, err
		}
	} else {
		seen := map[string]bool{}
		for _, rel := range paths {
			if err := ctx.Err(); err != nil {
				return result, err
			}
			if !filepath.IsLocal(filepath.FromSlash(rel)) || strings.ContainsRune(rel, ':') || rel == "." {
				return result, errors.New("choose a file in this workspace")
			}
			path, err := fileio.ReviewedPath(w.RootPath, rel)
			if err != nil {
				return result, err
			}
			if seen[path] {
				continue
			}
			seen[path] = true
			if !w.EffectiveAnalysisSettings().Trusted() {
				return result, errors.New("the workspace is no longer trusted")
			}
			info, err := os.Lstat(path)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return result, err
			}
			if !info.Mode().IsRegular() || info.Size() > formatProjectFileBytes {
				result.SkippedUnreadable++
				continue
			}
			data, err := fileio.ReadRegularNoFollow(ctx, path, formatProjectFileBytes)
			if err != nil {
				return result, err
			}
			if fileio.IsBinary(data) {
				result.SkippedUnreadable++
				continue
			}
			if err := visit(path, data); err != nil {
				return result, err
			}
		}
	}
	if len(edits) == 0 {
		return result, nil
	}
	sort.Strings(result.Files)
	reference := "format-" + rand.Text()
	title := "Before Format Project"
	if paths != nil {
		title = "Before formatting files to commit"
	}
	safety, err := w.LocalHistory.SnapshotRetainedFiles(ctx, reference, title, preimages)
	if err != nil {
		return result, err
	}
	result.SafetySnapshotID = safety.ID
	apply := w.FileOps.ApplyReviewed(edits, nil, func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if paths != nil && !w.EffectiveAnalysisSettings().Trusted() {
			return errors.New("the workspace is no longer trusted")
		}
		for _, edit := range edits {
			if w.LiveDocuments.IsOpen(edit.Path) {
				return errors.New("a document opened during project formatting; no files changed")
			}
		}
		return nil
	}, nil, nil)
	if apply.Err != nil {
		if apply.NoEffect {
			// Only positive no-effect evidence relinquishes the retained preimage.
			if err := w.LocalHistory.ReleaseRetainedSnapshot(context.WithoutCancel(ctx), reference); err != nil {
				return result, errors.Join(apply.Err, err)
			}
			result.SafetySnapshotID = ""
		}
		return result, apply.Err
	}
	result.Changed = len(edits)
	return result, nil
}
