package workspace

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"crude/workspace/fileio"
	"crude/workspace/localhistory"
)

const gitShelfLimit = 100

// GitShelfSummary identifies a retained set of working-file changes.
type GitShelfSummary struct {
	ID        string
	Name      string
	FileCount int
}

// GitShelfPreview binds an exact selected set and its byte and mode evidence.
// A nonempty ID means the preview is for restoring an existing shelf.
type GitShelfPreview struct {
	ID     string
	Digest string
	Paths  []string
}

type gitShelfFile struct {
	Key     string
	Mode    uint32
	Base    []byte
	Working []byte
	Index   string
}

type gitShelfRecord struct {
	Summary GitShelfSummary
	Digest  string
}

type gitShelfPlan struct {
	root    string
	files   []gitShelfFile
	paths   []string
	parents []os.FileInfo
}

var gitShelfID = regexp.MustCompile(`^[A-Z2-7]{26}$`)

// PreviewGitShelfAt checks exactly the selected tracked working files.
func PreviewGitShelfAt(ctx context.Context, service *GitService, store *localhistory.Store, paths []string) (GitShelfPreview, error) {
	return reviewGitShelf(ctx, service, store, "", paths)
}

// PreviewGitUnshelfAt checks the shelf's exact base against the current files.
func PreviewGitUnshelfAt(ctx context.Context, service *GitService, store *localhistory.Store, id string) (GitShelfPreview, error) {
	if !gitShelfID.MatchString(id) {
		return GitShelfPreview{}, errors.New("Select a saved shelf.")
	}
	return reviewGitShelf(ctx, service, store, id, nil)
}

func reviewGitShelf(ctx context.Context, service *GitService, store *localhistory.Store, id string, paths []string) (GitShelfPreview, error) {
	if store == nil || service == nil {
		return GitShelfPreview{}, errors.New("Shelves need Local History. Check Workspace settings.")
	}
	if err := service.lock(ctx); err != nil {
		return GitShelfPreview{}, err
	}
	defer service.unlock()
	plan, _, err := planGitShelf(ctx, service, store, id, paths)
	if err != nil {
		return GitShelfPreview{}, err
	}
	return plan.preview(id), nil
}

func (p gitShelfPlan) preview(id string) GitShelfPreview {
	view := GitShelfPreview{ID: id, Paths: make([]string, 0, len(p.files))}
	parts := []string{p.root, id}
	for _, file := range p.files {
		view.Paths = append(view.Paths, file.Key)
		parts = append(parts, file.Key, file.Index, fmt.Sprint(file.Mode), string(file.Base), string(file.Working))
	}
	view.Digest = gitReviewDigest(parts...)
	return view
}

// CreateGitShelfAt keeps exact copies before putting the selected working files
// back to their index content. It never writes the Git index.
func CreateGitShelfAt(ctx context.Context, service *GitService, store *localhistory.Store, docs *DocumentService, name string, view GitShelfPreview) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 128 || !utf8.ValidString(name) || strings.IndexFunc(name, unicode.IsControl) >= 0 || view.ID != "" {
		return "", errors.New("Enter a shelf name of at most 128 bytes.")
	}
	return mutateGitShelf(ctx, service, store, docs, name, view)
}

// RestoreGitShelfAt restores the reviewed shelf without consuming it.
func RestoreGitShelfAt(ctx context.Context, service *GitService, store *localhistory.Store, docs *DocumentService, view GitShelfPreview) (string, error) {
	if !gitShelfID.MatchString(view.ID) {
		return "", errors.New("Select a saved shelf.")
	}
	return mutateGitShelf(ctx, service, store, docs, "", view)
}

func mutateGitShelf(ctx context.Context, service *GitService, store *localhistory.Store, docs *DocumentService, name string, view GitShelfPreview) (string, error) {
	checked, err := reviewGitShelf(ctx, service, store, view.ID, view.Paths)
	if err != nil {
		return "", err
	}
	if checked.Digest != view.Digest || !slices.Equal(checked.Paths, view.Paths) {
		return "", ErrGitReviewStale
	}
	root, err := service.gitNativeRoot(ctx)
	if err != nil {
		return "", err
	}
	paths := make([]string, len(checked.Paths))
	for i, key := range checked.Paths {
		paths[i] = filepath.Join(root, filepath.FromSlash(key))
	}
	var result string
	mutation := func() error {
		unlock, err := fileio.LockMutationContext(ctx)
		if err != nil {
			return err
		}
		defer unlock()
		if err := service.lock(ctx); err != nil {
			return err
		}
		defer service.unlock()
		current, _, err := planGitShelf(ctx, service, store, view.ID, view.Paths)
		if err != nil {
			return err
		}
		if !gitSamePath(root, current.root) || current.preview(view.ID).Digest != view.Digest {
			return ErrGitReviewStale
		}
		result, err = current.apply(ctx, store, name, view)
		return err
	}
	if docs != nil {
		err = docs.WithHistoryMutation(ctx, paths, mutation)
	} else {
		err = mutation()
	}
	return result, err
}

func planGitShelf(ctx context.Context, service *GitService, store *localhistory.Store, id string, keys []string) (gitShelfPlan, GitShelfSummary, error) {
	var p gitShelfPlan
	var summary GitShelfSummary
	var saved []gitShelfFile
	root, err := service.gitNativeRoot(ctx)
	if err != nil {
		return p, summary, err
	}
	p.root = root
	if gitSamePath(root, store.Root()) {
		return p, summary, errors.New("Shelves need a separate Local History folder.")
	}
	if id != "" {
		summary, saved, err = readGitShelf(gitShelfFolder(store, root), id, true)
		if err != nil {
			return p, summary, err
		}
		keys = make([]string, len(saved))
		for i, file := range saved {
			keys[i] = file.Key
		}
	}
	fail := func(err error) (gitShelfPlan, GitShelfSummary, error) { return gitShelfPlan{}, GitShelfSummary{}, err }
	if len(keys) == 0 || len(keys) > gitPatchMaxFiles {
		return fail(errors.New("Select between 1 and 200 working files."))
	}
	keys = slices.Clone(keys)
	slices.Sort(keys)
	seen := make(map[string]bool, len(keys))
	for _, key := range keys {
		lower := strings.ToLower(key)
		if len(key) > 4096 || seen[lower] || filepath.ToSlash(filepath.Clean(filepath.FromSlash(key))) != key {
			return fail(errors.New("Select distinct files in this repository."))
		}
		seen[lower] = true
		path, err := regularGitPatchPath(root, key)
		if err != nil {
			return fail(err)
		}
		parent, err := os.Stat(filepath.Dir(path))
		if err != nil {
			return fail(err)
		}
		p.paths = append(p.paths, path)
		p.parents = append(p.parents, parent)
	}
	if err := checkGitAdministration(ctx, root, p.paths); err != nil {
		return fail(err)
	}
	preimages, err := gitPatchPreimages(ctx, store.WorkspaceRoot(), p.paths)
	if err != nil {
		return fail(err)
	}
	framing := []byte(strings.Join(keys, "\x00") + "\x00")
	drivers, err := gitNativeFilters(ctx, root)
	if err != nil {
		return fail(err)
	}
	if err := rejectGitNativeFilters(ctx, root, "", framing, drivers); err != nil {
		return fail(err)
	}
	config := disableGitNativeFilters(drivers)
	totalBase, totalWorking := 0, 0
	for i, key := range keys {
		entry, err := shelfIndex(ctx, root, key)
		if err != nil {
			return fail(err)
		}
		base, err := gitShelfBase(ctx, root, key, entry, config)
		if err != nil {
			return fail(err)
		}
		disk, mode, err := readGitPatchFile(p.paths[i])
		if err != nil {
			return fail(err)
		}
		// Atomic replacement retains ordinary permissions, not special mode bits.
		if mode&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) != 0 || (mode.Perm()&0100 != 0) != (strings.HasPrefix(entry, "100755 ")) {
			return fail(fmt.Errorf("Shelves cannot change file modes: %q.", key))
		}
		f := gitShelfFile{Key: key, Index: entry, Mode: uint32(fileio.MutationFileMode(mode)), Base: base, Working: disk}
		if preimages[i].Mode != f.Mode || !bytes.Equal(preimages[i].Data, disk) {
			return fail(ErrGitReviewStale)
		}
		if id == "" {
			out, err := gitNative(ctx, root, nil, config, "--literal-pathspecs", "diff", "--name-only", "--no-ext-diff", "--no-textconv", "--no-renames", "-z", "--", key)
			if err != nil {
				return fail(err)
			}
			if string(out) != key+"\x00" {
				return fail(fmt.Errorf("Select only files with Git working changes: %q.", key))
			}
			if bytes.Equal(base, disk) {
				return fail(fmt.Errorf("This file has no working changes: %q.", key))
			}
		} else {
			old := saved[i]
			if old.Key != key || old.Mode != f.Mode || !bytes.Equal(old.Base, base) || !bytes.Equal(old.Base, disk) {
				return fail(fmt.Errorf("The file no longer matches the shelf base: %q. Save or move its working changes first.", key))
			}
			f.Working = old.Working
		}
		totalBase += len(f.Base)
		totalWorking += len(f.Working)
		if len(f.Base) > gitPatchMaxFile || len(f.Working) > gitPatchMaxFile || totalBase > gitPatchMaxBytes || totalWorking > gitPatchMaxBytes {
			return fail(errors.New("Select at most 2 MiB per file and 16 MiB in total."))
		}
		p.files = append(p.files, f)
	}
	return p, summary, nil
}

func gitShelfBase(ctx context.Context, root, key, entry string, config []string) ([]byte, error) {
	attrs, _, _ := strings.Cut(entry, "\t")
	return gitNative(ctx, root, nil, config, "cat-file", "--filters", "--path="+key, strings.Split(attrs, " ")[1])
}

func shelfIndex(ctx context.Context, root, key string) (string, error) {
	out, err := gitNative(ctx, root, nil, nil, "--literal-pathspecs", "ls-files", "--stage", "-z", "--", key)
	if err != nil {
		return "", err
	}
	row, tail, ok := strings.Cut(string(out), "\x00")
	attrs, path, tab := strings.Cut(row, "\t")
	parts := strings.Split(attrs, " ")
	if !ok || tail != "" || !tab || path != key || len(parts) != 3 || (parts[0] != "100644" && parts[0] != "100755") || parts[2] != "0" {
		return "", fmt.Errorf("Shelves need an existing tracked regular file without conflicts: %q.", key)
	}
	return row, nil
}

func (p gitShelfPlan) apply(ctx context.Context, store *localhistory.Store, name string, view GitShelfPreview) (string, error) {
	restore := view.ID != ""
	id := view.ID
	if !restore {
		id = rand.Text()
	}
	before, err := gitPatchPreimages(ctx, store.WorkspaceRoot(), p.paths)
	if err != nil {
		return "", err
	}
	for i, f := range p.files {
		expected := f.Working
		if restore {
			expected = f.Base
		}
		if before[i].Mode != f.Mode || !bytes.Equal(before[i].Data, expected) {
			return "", ErrGitReviewStale
		}
	}
	reference := "git-shelf-" + id
	label := "Before shelving: " + name
	if restore {
		reference = "git-unshelf-" + rand.Text()
		label = "Before restoring shelf"
	}
	safety, err := store.SnapshotRetainedFiles(ctx, reference, label, before)
	if err != nil {
		return "", err
	}
	finish := func(err error) (string, error) {
		releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), gitPatchCleanupTimeout)
		defer cancel()
		return safety.ID, errors.Join(err, store.ReleaseRetainedSnapshot(releaseCtx, reference))
	}
	verify := func(i int) error {
		f := p.files[i]
		path := p.paths[i]
		if err := ctx.Err(); err != nil {
			return err
		}
		current, err := regularGitPatchPath(p.root, f.Key)
		if err != nil || current != path {
			return ErrGitReviewStale
		}
		parent, err := os.Stat(filepath.Dir(path))
		if err != nil || !os.SameFile(p.parents[i], parent) {
			return ErrGitReviewStale
		}
		index, err := shelfIndex(ctx, p.root, f.Key)
		if err != nil || index != f.Index {
			return ErrGitReviewStale
		}
		drivers, err := gitNativeFilters(ctx, p.root)
		if err != nil {
			return err
		}
		if err := rejectGitNativeFilters(ctx, p.root, "", []byte(f.Key+"\x00"), drivers); err != nil {
			return err
		}
		base, err := gitShelfBase(ctx, p.root, f.Key, index, disableGitNativeFilters(drivers))
		if err != nil || !bytes.Equal(base, f.Base) {
			return ErrGitReviewStale
		}
		currentBytes, mode, err := readGitPatchFile(path)
		if err != nil || mode&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) != 0 || uint32(fileio.MutationFileMode(mode)) != before[i].Mode || !bytes.Equal(currentBytes, before[i].Data) {
			return ErrGitReviewStale
		}
		return nil
	}
	if !restore {
		if err := saveGitShelf(gitShelfFolder(store, p.root), GitShelfSummary{ID: id, Name: name, FileCount: len(p.files)}, p.files); err != nil {
			if fileio.WriteCommitted(err) {
				return id, fmt.Errorf("The shelf was saved, but its storage could not be confirmed. No working files changed: %w", err)
			}
			_, err := finish(err)
			return "", err
		}
	}
	for i, f := range p.files {
		path := p.paths[i]
		target := f.Base
		if restore {
			target = f.Working
		}
		if err := fileio.WriteAtomicChecked(path, target, os.FileMode(f.Mode), func() error { return verify(i) }); err != nil {
			written := i
			if fileio.WriteCommitted(err) {
				written++
			}
			if rollbackErr := p.rollback(restore, before, written); rollbackErr != nil {
				return id, fmt.Errorf("Could not finish the shelf or put all files back. Check the files and Local History: %w", errors.Join(err, rollbackErr))
			}
			return id, fmt.Errorf("Could not finish the shelf. No working-file changes from this action remain. The shelf is still saved: %w", err)
		}
	}
	// A shelf retains its own original copy. A successful restore no longer
	// needs a permanent pin on its safety snapshot; it remains in Local History.
	if restore {
		if _, err := finish(nil); err != nil {
			return safety.ID, fmt.Errorf("Shelf restored. Its safety copy remains protected: %w", err)
		}
		return safety.ID, nil
	}
	return id, nil
}

// Reverse only replacements known to have committed. An external edit or a
// changed parent is never overwritten; both recovery copies remain retained.
func (p gitShelfPlan) rollback(restore bool, before []localhistory.RetainedFile, written int) error {
	var result error
	for i := written - 1; i >= 0; i-- {
		f := p.files[i]
		target := f.Base
		if restore {
			target = f.Working
		}
		path := p.paths[i]
		err := fileio.WriteAtomicChecked(path, before[i].Data, os.FileMode(f.Mode), func() error {
			current, err := regularGitPatchPath(p.root, f.Key)
			if err != nil || current != path {
				return ErrGitReviewStale
			}
			parent, err := os.Stat(filepath.Dir(path))
			if err != nil || !os.SameFile(p.parents[i], parent) {
				return ErrGitReviewStale
			}
			data, mode, err := readGitPatchFile(path)
			if err != nil || mode&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) != 0 || uint32(fileio.MutationFileMode(mode)) != f.Mode || !bytes.Equal(data, target) {
				return ErrGitReviewStale
			}
			return nil
		})
		result = errors.Join(result, err)
	}
	return result
}

func gitShelfFolder(store *localhistory.Store, root string) string {
	return filepath.Join(store.Root(), "git-shelves-v1", gitReviewDigest(root))
}

func saveGitShelf(dir string, summary GitShelfSummary, files []gitShelfFile) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	list, err := listGitShelves(dir)
	if err != nil {
		return err
	}
	if len(list) >= gitShelfLimit {
		return errors.New("This repository already has 100 shelves. Create a Git patch instead.")
	}
	body, err := json.Marshal(files)
	if err != nil {
		return err
	}
	if len(body) > gitShelfBodyLimit {
		return errors.New("The shelf exceeds the storage limit.")
	}
	hash := sha256.Sum256(body)
	header, err := json.Marshal(gitShelfRecord{Summary: summary, Digest: hex.EncodeToString(hash[:])})
	if err != nil {
		return err
	}
	raw := append(append(header, '\n'), body...)
	return fileio.WriteAtomicNewChecked(filepath.Join(dir, summary.ID), raw, 0600, nil)
}

const gitShelfHeaderLimit = 4 << 10
const gitShelfBodyLimit = 50 << 20

func readGitShelf(dir, id string, body bool) (GitShelfSummary, []gitShelfFile, error) {
	var summary GitShelfSummary
	if !gitShelfID.MatchString(id) {
		return summary, nil, errors.New("Select a saved shelf.")
	}
	path := filepath.Join(dir, id)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return summary, nil, errors.New("The saved shelf is missing or unreadable.")
	}
	f, err := os.Open(path)
	if err != nil {
		return summary, nil, err
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil || !os.SameFile(info, actual) {
		return summary, nil, ErrGitReviewStale
	}
	reader := bufio.NewReaderSize(f, gitShelfHeaderLimit+1)
	header, err := reader.ReadSlice('\n')
	var record gitShelfRecord
	if err != nil || json.Unmarshal(header, &record) != nil || record.Summary.ID != id || record.Summary.FileCount < 1 || record.Summary.FileCount > gitPatchMaxFiles {
		return summary, nil, errors.New("The saved shelf cannot be read.")
	}
	summary = record.Summary
	if !body {
		return summary, nil, nil
	}
	raw, err := io.ReadAll(io.LimitReader(reader, gitShelfBodyLimit+1))
	if err != nil {
		return summary, nil, err
	}
	var files []gitShelfFile
	hash := sha256.Sum256(raw)
	if len(raw) > gitShelfBodyLimit || hex.EncodeToString(hash[:]) != record.Digest || json.Unmarshal(raw, &files) != nil || len(files) != summary.FileCount {
		return summary, nil, errors.New("The saved shelf cannot be read.")
	}
	return summary, files, nil
}

// ListGitShelvesAt lists saved shelves for one selected repository.
func ListGitShelvesAt(ctx context.Context, service *GitService, store *localhistory.Store) ([]GitShelfSummary, error) {
	if service == nil || store == nil {
		return nil, errors.New("Shelves need Local History. Check Workspace settings.")
	}
	if err := service.lock(ctx); err != nil {
		return nil, err
	}
	defer service.unlock()
	root, err := service.gitNativeRoot(ctx)
	if err != nil {
		return nil, err
	}
	return listGitShelves(gitShelfFolder(store, root))
}

func listGitShelves(dir string) ([]GitShelfSummary, error) {
	f, err := os.Open(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	names, err := f.Readdirnames(gitShelfLimit * 2)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if len(names) >= gitShelfLimit*2 {
		return nil, errors.New("The shelf folder has too many entries.")
	}
	var shelves []GitShelfSummary
	for _, name := range names {
		if !gitShelfID.MatchString(name) {
			continue
		}
		summary, _, err := readGitShelf(dir, name, false)
		if err != nil {
			return nil, err
		}
		shelves = append(shelves, summary)
	}
	slices.SortFunc(shelves, func(a, b GitShelfSummary) int {
		if cmp := strings.Compare(a.Name, b.Name); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.ID, b.ID)
	})
	return shelves, nil
}
