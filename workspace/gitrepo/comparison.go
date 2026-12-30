package gitrepo

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"crude/text/textencoding"
	"crude/workspace/fileio"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/format/index"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/storage/filesystem"
)

// ErrReviewStale means the reviewed repository or file evidence changed.
var ErrReviewStale = errors.New("git review is stale; refresh and review the changed versions before continuing")

const gitComparisonLimit int64 = 64 << 20

// Comparison carries the exact reviewed versions of one repository path.
type Comparison struct {
	Path           string
	AbsolutePath   string
	RepositoryRoot string
	OriginalPath   string
	BaseLabel      string
	TargetLabel    string
	// Before and After are exact original bytes used by Git mutations. Readers
	// use TextVersions; decoded display text never becomes a mutation preimage.
	Before        []byte
	After         []byte
	Fingerprint   string
	Area          ChangeArea
	Binary        bool
	Untracked     bool
	Deleted       bool
	BeforePresent bool
	AfterPresent  bool
	BeforeMode    uint32
	AfterMode     uint32
	Historical    bool
	// Metadata-only comparisons never load/smudge a large object and never
	// authorize an exact-byte mutation. Whole-file Stage uses Git's filters.
	MetadataOnly bool
	LFS          bool
	BeforeSize   int64
	AfterSize    int64
	BeforeObject string
	AfterObject  string
}

// IsGitlink reports that at least one side is a submodule commit, not a file.
func (c Comparison) IsGitlink() bool {
	return c.BeforeMode == uint32(filemode.Submodule) || c.AfterMode == uint32(filemode.Submodule)
}

// CommitReview binds a commit to the current branch tip and staged changes.
type CommitReview struct {
	RepositoryRoot string
	Head           string
	Fingerprint    string
	Comparisons    []Comparison
}

// CommitEvidence describes an existing commit and its read-only comparisons.
type CommitEvidence struct {
	Commit      CommitSummary
	Message     string
	Comparisons []Comparison
}

type gitReviewState struct {
	repo        *git.Repository
	root        string
	idx         *index.Index
	head        *plumbing.Reference
	headRaw     *plumbing.Reference
	headTree    *object.Tree
	fingerprint string
	status      git.Status // lazily read once per state for rename sources
	lfsPaths    map[string]bool
	// checkout converts index blobs to working-tree form for every file this
	// state compares, through one Git process instead of one per file.
	checkout *gitCheckoutBatch
}

type gitReviewFile struct {
	text         string
	mode         filemode.FileMode
	present      bool
	size         int64
	metadataOnly bool
	object       string
	lfs          bool
}

// Compare reads the base and target for a change in its selected area.
func (s *Service) Compare(ctx context.Context, change Change) (Comparison, error) {
	if s == nil {
		return Comparison{}, errors.New("git service is unavailable")
	}
	if err := ctx.Err(); err != nil {
		return Comparison{}, err
	}
	if err := s.lock(ctx); err != nil {
		return Comparison{}, err
	}
	defer s.unlock()
	state, err := s.readReviewState(ctx)
	if err != nil {
		return Comparison{}, err
	}
	defer state.close()
	return state.compare(ctx, change)
}

func (state *gitReviewState) close() {
	state.checkout.close()
	closeGitRepository(state.repo)
}

func (s *Service) readReviewState(ctx context.Context) (_ *gitReviewState, err error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	repo, root, err := s.open()
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			closeGitRepository(repo)
		}
	}()
	idx, indexDigest, err := s.readReviewIndex(repo)
	if err != nil {
		return nil, fmt.Errorf("read Git index: %w", err)
	}
	raw, err := repo.Reference(plumbing.HEAD, false)
	if err != nil {
		return nil, fmt.Errorf("read Git HEAD: %w", err)
	}
	state := &gitReviewState{repo: repo, root: root, idx: idx, headRaw: raw}
	head, err := repo.Head()
	if err != nil && !errors.Is(err, plumbing.ErrReferenceNotFound) {
		return nil, fmt.Errorf("resolve Git HEAD: %w", err)
	}
	if err == nil {
		state.head = head
	}
	headIdentity := raw.String()
	if head != nil {
		headIdentity += "\n" + head.String()
	}
	state.fingerprint = gitReviewDigest(root, headIdentity, indexDigest)
	return state, ctx.Err()
}

// gitReviewIndex is the last decoded index, keyed by the SHA-256 of its file.
// Decoding and encoding a large index cost more than the comparisons of a
// small batch; an unchanged file reuses both. Nothing modifies the cached
// index: mutations copy it first.
type gitReviewIndex struct {
	mu          sync.Mutex
	file        string // SHA-256 of the index file bytes
	fingerprint string // SHA-256 of the encoded index, the review identity
	idx         *index.Index
}

// readReviewIndex returns the decoded index and the digest of its encoding,
// the identity reviews bind.
func (s *Service) readReviewIndex(repo *git.Repository) (*index.Index, string, error) {
	storage, ok := repo.Storer.(*filesystem.Storage)
	if !ok {
		idx, err := repo.Storer.Index()
		if err != nil {
			return nil, "", err
		}
		fingerprint, err := gitIndexFingerprint(idx)
		return idx, fingerprint, err
	}
	var raw []byte
	file, err := fileio.OpenReadSharedDelete(filepath.Join(storage.Filesystem().Root(), "index"))
	switch {
	case errors.Is(err, os.ErrNotExist):
		// A repository without an index file has an empty index, as in go-git.
	case err != nil:
		return nil, "", err
	default:
		raw, err = io.ReadAll(io.LimitReader(file, gitComparisonLimit+1))
		_ = file.Close()
		if err != nil {
			return nil, "", err
		}
		if int64(len(raw)) > gitComparisonLimit {
			return nil, "", errors.New("the Git index exceeds the 64 MiB review limit")
		}
	}
	sum := sha256.Sum256(raw)
	key := hex.EncodeToString(sum[:])
	cache := &s.reviewIndex
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if cache.idx != nil && cache.file == key {
		return cache.idx, cache.fingerprint, nil
	}
	idx := &index.Index{Version: 2}
	if len(raw) > 0 {
		if err := index.NewDecoder(bytes.NewReader(raw)).Decode(idx); err != nil {
			return nil, "", err
		}
	}
	fingerprint, err := gitIndexFingerprint(idx)
	if err != nil {
		return nil, "", err
	}
	cache.file, cache.fingerprint, cache.idx = key, fingerprint, idx
	return idx, fingerprint, nil
}

func gitIndexFingerprint(idx *index.Index) (string, error) {
	var encoded bytes.Buffer
	if err := index.NewEncoder(&encoded).Encode(idx); err != nil {
		return "", fmt.Errorf("encode Git index: %w", err)
	}
	return gitReviewDigest(encoded.String()), nil
}

// tree is HEAD's tree, read on first use: working-tree comparisons never
// need it. It is nil before the first commit.
func (state *gitReviewState) tree() (*object.Tree, error) {
	if state.head == nil || state.headTree != nil {
		return state.headTree, nil
	}
	commit, err := state.repo.CommitObject(state.head.Hash())
	if err != nil {
		return nil, fmt.Errorf("read HEAD commit: %w", err)
	}
	if state.headTree, err = commit.Tree(); err != nil {
		return nil, fmt.Errorf("read HEAD tree: %w", err)
	}
	return state.headTree, nil
}

func gitReviewDigest(parts ...string) string {
	digest := sha256.New()
	for _, part := range parts {
		fmt.Fprintf(digest, "%d:", len(part))
		_, _ = io.WriteString(digest, part)
	}
	return hex.EncodeToString(digest.Sum(nil))
}

func (state *gitReviewState) compare(ctx context.Context, change Change) (Comparison, error) {
	rel, err := gitReviewPath(state.root, change.Path, change.AbsolutePath)
	if err != nil {
		return Comparison{}, err
	}
	if change.Area == AreaConflict {
		return Comparison{}, errors.New("unresolved conflict: inspect the working file; staging requires resolving the index conflict first")
	}
	if _, known := state.lfsPaths[rel]; !known {
		attrs, err := gitLFSPaths(ctx, state.root, []string{rel})
		if err != nil {
			return Comparison{}, err
		}
		if state.lfsPaths == nil {
			state.lfsPaths = make(map[string]bool)
		}
		state.lfsPaths[rel] = attrs[rel]
	}
	beforePath := rel
	if change.Code == "R" || change.Code == "C" {
		status, err := state.worktreeStatus(ctx)
		if err != nil {
			return Comparison{}, err
		}
		if current := status[rel]; current != nil && current.Extra != "" {
			beforePath, err = gitReviewPath(state.root, current.Extra, "")
			if err != nil {
				return Comparison{}, err
			}
		} else {
			return Comparison{}, errors.New("rename source is unavailable; refresh the change list before reviewing")
		}
	}
	var before, after gitReviewFile
	baseLabel, targetLabel := "Index", "Working tree (disk)"
	switch change.Area {
	case AreaStaged:
		var tree *object.Tree
		if tree, err = state.tree(); err == nil {
			before, err = state.treeFile(ctx, tree, beforePath)
		}
		if err == nil {
			after, err = state.indexFile(ctx, rel)
		}
		baseLabel, targetLabel = "HEAD", "Index (staged)"
		if state.head == nil {
			baseLabel = "Empty tree (no commits)"
		}
	case AreaWorking, AreaUntracked:
		// Both sides in working-tree form: disk bytes against the index as Git
		// would check it out here, never raw repository-form bytes.
		if state.lfsPaths[rel] {
			before, err = state.indexFile(ctx, beforePath)
		} else {
			before, err = state.indexCheckoutFile(ctx, beforePath)
		}
		if err == nil {
			after, err = gitReviewDiskFileMode(ctx, state.root, rel, state.lfsPaths[rel], before.mode == filemode.Submodule)
		}
	default:
		return Comparison{}, errors.New("unknown Git comparison area")
	}
	if err != nil {
		return Comparison{}, err
	}
	if !before.present && !after.present {
		return Comparison{}, fmt.Errorf("comparison unavailable: %s exists in neither compared version", rel)
	}
	comparison := gitReviewComparison(state.root, rel, change.Area, before, after, baseLabel, targetLabel)
	comparison.LFS = comparison.LFS || state.lfsPaths[rel]
	if comparison.LFS {
		comparison.MetadataOnly, comparison.Binary = true, true
		comparison.Before, comparison.After = nil, nil
	}
	if beforePath != rel {
		comparison.OriginalPath = beforePath
	}
	if !comparison.MetadataOnly {
		// Bind the exact bytes, modes and objects of this path, not the whole
		// index: staging another file must not make this review stale, and a
		// reader may keep it across reads while its Revision is unchanged.
		// Every mutation still compares this identity with a fresh read.
		comparison.Fingerprint = gitComparisonIdentity(comparison)
	}
	return comparison, ctx.Err()
}

func (state *gitReviewState) worktreeStatus(ctx context.Context) (git.Status, error) {
	if state.status != nil {
		return state.status, nil
	}
	status, err := ReadStatus(ctx, state.root)
	if err != nil {
		return nil, err
	}
	state.status = status
	return status, nil
}

func gitComparisonIdentity(comparison Comparison) string {
	return gitReviewDigest(comparison.RepositoryRoot, comparison.Path, comparison.OriginalPath,
		string(comparison.Before), string(comparison.After),
		fmt.Sprintf("%d:%t:%t:%d:%d:%t:%d:%d", comparison.Area, comparison.BeforePresent, comparison.AfterPresent, comparison.BeforeMode, comparison.AfterMode, comparison.MetadataOnly, comparison.BeforeSize, comparison.AfterSize),
		comparison.BeforeObject, comparison.AfterObject)
}

func gitReviewComparison(root, rel string, area ChangeArea, before, after gitReviewFile, base, target string) Comparison {
	_, _, beforeErr := textencoding.DecodeText([]byte(before.text))
	_, _, afterErr := textencoding.DecodeText([]byte(after.text))
	comparison := Comparison{
		RepositoryRoot: root, Path: rel, AbsolutePath: filepath.Join(root, filepath.FromSlash(rel)),
		Area: area, BaseLabel: base, TargetLabel: target, Before: []byte(before.text), After: []byte(after.text),
		BeforePresent: before.present, AfterPresent: after.present, BeforeMode: uint32(before.mode), AfterMode: uint32(after.mode),
		Binary:    fileio.IsBinary([]byte(before.text)) || fileio.IsBinary([]byte(after.text)) || beforeErr != nil || afterErr != nil,
		Untracked: area == AreaUntracked, Deleted: before.present && !after.present,
		MetadataOnly: before.metadataOnly || after.metadataOnly,
		BeforeSize:   max(before.size, int64(len(before.text))), AfterSize: max(after.size, int64(len(after.text))),
		BeforeObject: before.object, AfterObject: after.object,
		LFS: before.lfs || after.lfs,
	}
	if comparison.MetadataOnly {
		comparison.Before, comparison.After, comparison.Binary = nil, nil, true
	}
	return comparison
}

// TextVersions decodes the two sides for display without changing their bytes.
func (c Comparison) TextVersions() (before, after string, beforeEncoding, afterEncoding textencoding.Encoding, err error) {
	b, be, err := textencoding.DecodeText(c.Before)
	if err != nil {
		return "", "", be, textencoding.UTF8, err
	}
	a, ae, err := textencoding.DecodeText(c.After)
	return string(b), string(a), be, ae, err
}

func gitReviewPath(root, rel, absolute string) (string, error) {
	if rel == "" && absolute != "" {
		var err error
		rel, err = filepath.Rel(root, absolute)
		if err != nil {
			return "", err
		}
	}
	rel = filepath.ToSlash(rel)
	if rel == "" || rel == "." || !filepath.IsLocal(filepath.FromSlash(rel)) || path.Clean(rel) != rel {
		return "", errors.New("comparison requires an exact repository-relative file path")
	}
	for segment := range strings.SplitSeq(rel, "/") {
		if segment == ".." || strings.EqualFold(segment, ".git") || strings.ContainsRune(segment, '\x00') {
			return "", errors.New("git review path is outside repository file content")
		}
	}
	if absolute != "" && filepath.Clean(absolute) != filepath.Join(root, filepath.FromSlash(rel)) {
		return "", errors.New("git review path does not belong to this repository")
	}
	return rel, nil
}

func (state *gitReviewState) blob(ctx context.Context, hash plumbing.Hash, mode filemode.FileMode) (gitReviewFile, error) {
	if err := ctx.Err(); err != nil {
		return gitReviewFile{}, err
	}
	if mode == filemode.Submodule {
		return gitReviewLink(hash.String()), nil
	}
	blob, err := state.repo.BlobObject(hash)
	if err != nil {
		return gitReviewFile{}, fmt.Errorf("read Git blob: %w", err)
	}
	if blob.Size > gitComparisonLimit {
		return gitReviewFile{mode: mode, present: true, size: blob.Size, metadataOnly: true, object: hash.String()}, nil
	}
	reader, err := blob.Reader()
	if err != nil {
		return gitReviewFile{}, err
	}
	content, readErr := io.ReadAll(io.LimitReader(reader, gitComparisonLimit+1))
	closeErr := reader.Close()
	if readErr != nil {
		return gitReviewFile{}, readErr
	}
	if closeErr != nil {
		return gitReviewFile{}, closeErr
	}
	if int64(len(content)) > gitComparisonLimit {
		return gitReviewFile{}, errors.New("git comparison exceeds the 64 MiB review limit")
	}
	if len(content) <= 1024 && mode != filemode.Symlink {
		if size, pointer := gitLFSPointerSize(string(content)); pointer {
			return gitReviewFile{mode: mode, present: true, size: size, metadataOnly: true, object: hash.String(), lfs: true}, ctx.Err()
		}
	}
	return gitReviewFile{text: string(content), mode: mode, present: true, size: blob.Size, object: hash.String()}, ctx.Err()
}

func (state *gitReviewState) treeFile(ctx context.Context, tree *object.Tree, rel string) (gitReviewFile, error) {
	if tree == nil {
		return gitReviewFile{}, nil
	}
	entry, err := tree.FindEntry(rel)
	if errors.Is(err, object.ErrEntryNotFound) || errors.Is(err, object.ErrDirectoryNotFound) {
		return gitReviewFile{}, nil
	}
	if err != nil {
		return gitReviewFile{}, fmt.Errorf("read Git tree path %s: %w", rel, err)
	}
	return state.blob(ctx, entry.Hash, entry.Mode)
}

func (state *gitReviewState) indexFile(ctx context.Context, rel string) (gitReviewFile, error) {
	found, err := state.indexEntry(rel)
	if err != nil || found == nil {
		return gitReviewFile{}, err
	}
	return state.blob(ctx, found.Hash, found.Mode)
}

// indexCheckoutFile is the index entry in the working-tree form Git would
// check out at rel. Links and submodules have no content conversion.
func (state *gitReviewState) indexCheckoutFile(ctx context.Context, rel string) (gitReviewFile, error) {
	found, err := state.indexEntry(rel)
	if err != nil || found == nil {
		return gitReviewFile{}, err
	}
	return state.checkoutBlob(ctx, rel, found.Hash, found.Mode)
}

// checkoutBlob applies the same path conversion for index and revision
// comparisons. Never expand an LFS pointer to read a difference.
func (state *gitReviewState) checkoutBlob(ctx context.Context, rel string, hash plumbing.Hash, mode filemode.FileMode) (gitReviewFile, error) {
	if mode == filemode.Symlink || mode == filemode.Submodule {
		return state.blob(ctx, hash, mode)
	}
	blob, err := state.repo.BlobObject(hash)
	if err != nil {
		return gitReviewFile{}, err
	}
	if blob.Size > gitComparisonLimit {
		return gitReviewFile{mode: mode, present: true, size: blob.Size, metadataOnly: true, object: hash.String()}, nil
	}
	if blob.Size <= 1024 {
		raw, err := state.blob(ctx, hash, mode)
		if err != nil || raw.lfs {
			return raw, err
		}
	}
	text, err := state.checkoutText(ctx, rel, hash.String())
	if err != nil {
		return gitReviewFile{}, err
	}
	return gitReviewFile{text: text, mode: mode, present: true, object: hash.String()}, ctx.Err()
}

func (state *gitReviewState) indexEntry(rel string) (*index.Entry, error) {
	var found *index.Entry
	for _, entry := range state.idx.Entries {
		if entry.Name != rel {
			continue
		}
		if entry.Stage != 0 || found != nil {
			return nil, fmt.Errorf("%s has unresolved index stages; resolve the conflict before staging", rel)
		}
		if entry.IntentToAdd {
			return nil, nil
		}
		found = entry
	}
	return found, nil
}

func gitReviewLink(oid string) gitReviewFile {
	return gitReviewFile{text: "Submodule commit " + oid + "\n", mode: filemode.Submodule, present: true, object: oid}
}

func gitReviewDiskFileMode(ctx context.Context, root, rel string, metadataOnly, gitlink bool) (gitReviewFile, error) {
	segments := strings.Split(rel, "/")
	parent := root
	for _, segment := range segments[:len(segments)-1] {
		parent = filepath.Join(parent, segment)
		info, err := os.Lstat(parent)
		if errors.Is(err, os.ErrNotExist) {
			return gitReviewFile{}, nil
		}
		if err != nil {
			return gitReviewFile{}, err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return gitReviewFile{}, errors.New("git review refuses a symlink or non-directory parent")
		}
	}
	abs := filepath.Join(root, filepath.FromSlash(rel))
	info, err := os.Lstat(abs)
	if errors.Is(err, os.ErrNotExist) {
		return gitReviewFile{}, nil
	}
	if err != nil {
		return gitReviewFile{}, err
	}
	if gitlink && info.IsDir() && info.Mode()&os.ModeSymlink == 0 {
		dir, ok := gitWorktreeDir(abs)
		if !ok {
			return gitReviewFile{}, errors.New("the submodule worktree is not available")
		}
		out, err := gitStdout(ctx, abs, nil, "--git-dir", dir, "--work-tree", abs, "rev-parse", "--verify", "HEAD")
		if err != nil {
			return gitReviewFile{}, err
		}
		oid := strings.TrimSpace(string(out))
		if !gitLogHash(oid) || len(oid) != 2*len(plumbing.ZeroHash) {
			return gitReviewFile{}, errors.New("could not read the submodule commit")
		}
		return gitReviewLink(oid), nil
	}
	mode, err := filemode.NewFromOSFileMode(info.Mode())
	if err != nil {
		return gitReviewFile{}, err
	}
	if mode == filemode.Symlink {
		target, err := os.Readlink(abs)
		return gitReviewFile{text: target, mode: mode, present: true}, err
	}
	if !info.Mode().IsRegular() {
		return gitReviewFile{}, errors.New("git review supports regular files and symbolic links, not directories or devices")
	}
	if metadataOnly || info.Size() > gitComparisonLimit {
		return gitReviewFile{mode: mode, present: true, size: info.Size(), metadataOnly: true}, ctx.Err()
	}
	f, err := fileio.OpenReadSharedDelete(abs)
	if err != nil {
		return gitReviewFile{}, err
	}
	defer f.Close()
	content, err := io.ReadAll(io.LimitReader(f, gitComparisonLimit+1))
	if err != nil {
		return gitReviewFile{}, err
	}
	if int64(len(content)) > gitComparisonLimit {
		return gitReviewFile{}, errors.New("git comparison exceeds the 64 MiB review limit")
	}
	return gitReviewFile{text: string(content), mode: mode, present: true}, ctx.Err()
}

// StageReviewed stages only the reviewed working-tree version.
func (s *Service) StageReviewed(ctx context.Context, comparison Comparison) error {
	return s.mutateReviewed(ctx, comparison, true, func() (string, filemode.FileMode, bool, error) {
		return string(comparison.After), filemode.FileMode(comparison.AfterMode), comparison.AfterPresent, nil
	})
}

// UnstageReviewed restores the reviewed index entry to its HEAD version.
func (s *Service) UnstageReviewed(ctx context.Context, comparison Comparison) error {
	return s.mutateReviewed(ctx, comparison, false, func() (string, filemode.FileMode, bool, error) {
		return string(comparison.Before), filemode.FileMode(comparison.BeforeMode), comparison.BeforePresent, nil
	})
}

// mutateReviewed replaces one index entry with target bytes, but only while
// the painted comparison is still exactly the repository's state.
func (s *Service) mutateReviewed(ctx context.Context, comparison Comparison, stage bool, target func() (string, filemode.FileMode, bool, error)) error {
	if s == nil {
		return errors.New("git service is unavailable")
	}
	if comparison.Fingerprint == "" || comparison.Historical || comparison.OriginalPath != "" {
		return errors.New("this comparison cannot mutate the index; refresh and review an individual file change")
	}
	if stage && comparison.Area != AreaWorking && comparison.Area != AreaUntracked || !stage && comparison.Area != AreaStaged {
		return errors.New("git action does not match the reviewed comparison area")
	}
	unlock, err := fileio.LockMutationContext(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	if err := s.lock(ctx); err != nil {
		return err
	}
	defer s.unlock()
	state, err := s.readReviewState(ctx)
	if err != nil {
		return err
	}
	defer state.close()
	lock, indexPath, err := gitReviewIndexLock(state.repo)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close(); _ = os.Remove(lock.Name()) }()
	verify := func() error {
		fresh, err := s.readReviewState(ctx)
		if err != nil {
			return err
		}
		defer fresh.close()
		current, err := fresh.compare(ctx, Change{Path: comparison.Path, AbsolutePath: comparison.AbsolutePath, Area: comparison.Area})
		if err != nil {
			return err
		}
		if current.Fingerprint != comparison.Fingerprint || gitComparisonIdentity(current) != gitComparisonIdentity(comparison) {
			return ErrReviewStale
		}
		return nil
	}
	if err := verify(); err != nil {
		return err
	}
	var replacement *index.Entry
	text, mode, present, err := target()
	if err != nil {
		return err
	}
	if present {
		var hash plumbing.Hash
		if mode == filemode.Submodule {
			oid := comparison.BeforeObject
			if stage {
				oid = comparison.AfterObject
			}
			if len(oid) != 2*len(plumbing.ZeroHash) || !gitLogHash(oid) || text != gitReviewLink(oid).text {
				return ErrReviewStale
			}
			hash = plumbing.NewHash(oid)
		} else {
			// Git applies the same clean conversion here as it does in git add.
			hash, err = gitWriteBlob(ctx, state.root, comparison.Path, text, stage && mode != filemode.Symlink)
			if err != nil {
				return err
			}
		}
		// No stat data, exactly like `git reset`/read-tree entries: Git then
		// compares content through its clean filter instead of trusting a
		// size that describes the blob, not the checked-out file.
		replacement = &index.Entry{Name: comparison.Path, Hash: hash, Mode: mode}
	}
	if err := prepareIndexEntry(lock, state.idx, comparison.Path, replacement); err != nil {
		return err
	}
	return fileio.CommitAtomicFileChecked(lock.Name(), indexPath, verify)
}

// prepareIndexEntry writes the reviewed replacement to the held lock file.
// All unmerged stages for this path leave the index together.
func prepareIndexEntry(lock *os.File, source *index.Index, name string, replacement *index.Entry) error {
	// The state's index may be the shared cached value: change a copy.
	copied := *source
	idx := &copied
	entries := make([]*index.Entry, 0, len(idx.Entries)+1)
	for _, entry := range idx.Entries {
		if entry.Name != name {
			entries = append(entries, entry)
		}
	}
	if replacement != nil {
		entries = append(entries, replacement)
	}
	idx.Entries, idx.Cache, idx.ResolveUndo, idx.EndOfIndexEntry = entries, nil, nil, nil
	if err := index.NewEncoder(lock).Encode(idx); err != nil {
		return err
	}
	if err := lock.Sync(); err != nil {
		return err
	}
	return lock.Close()
}

func gitReviewIndexLock(repo *git.Repository) (*os.File, string, error) {
	storage, ok := repo.Storer.(*filesystem.Storage)
	if !ok {
		return nil, "", errors.New("reviewed Git mutations require a filesystem repository")
	}
	indexPath := filepath.Join(storage.Filesystem().Root(), "index")
	lock, err := os.OpenFile(indexPath+".lock", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, "", fmt.Errorf("lock Git index (another Git operation may be active): %w", err)
	}
	return lock, indexPath, nil
}

// ReviewCommit captures the exact branch tip and index before committing.
func (s *Service) ReviewCommit(ctx context.Context) (CommitReview, error) {
	if s == nil {
		return CommitReview{}, errors.New("git service is unavailable")
	}
	if err := s.lock(ctx); err != nil {
		return CommitReview{}, err
	}
	defer s.unlock()
	state, err := s.readReviewState(ctx)
	if err != nil {
		return CommitReview{}, err
	}
	defer state.close()
	return state.commitReview(ctx)
}

func (state *gitReviewState) commitReview(ctx context.Context) (CommitReview, error) {
	review := CommitReview{RepositoryRoot: state.root, Fingerprint: state.fingerprint}
	if state.head != nil {
		review.Head = state.head.Hash().String()
	}
	// Walk the captured tree once. Looking up each indexed path in the tree
	// again repeatedly decodes the same wide directory on dense worktrees.
	type change struct {
		name   string
		before object.TreeEntry
		after  *index.Entry
	}
	indexed := make(map[string]*index.Entry, len(state.idx.Entries))
	for _, entry := range state.idx.Entries {
		if entry.Stage != 0 {
			return CommitReview{}, errors.New("resolve index conflicts before reviewing a commit")
		}
		if !entry.IntentToAdd {
			indexed[entry.Name] = entry
		}
	}
	var changed []change
	tree, err := state.tree()
	if err != nil {
		return CommitReview{}, err
	}
	if tree != nil {
		walker := object.NewTreeWalker(tree, true, nil)
		defer walker.Close()
		for {
			if err := ctx.Err(); err != nil {
				return CommitReview{}, err
			}
			name, entry, err := walker.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return CommitReview{}, err
			}
			if entry.Mode == filemode.Dir {
				continue
			}
			after := indexed[name]
			delete(indexed, name)
			if after == nil || entry.Hash != after.Hash || entry.Mode != after.Mode {
				changed = append(changed, change{name, entry, after})
			}
		}
	}
	for name, after := range indexed {
		changed = append(changed, change{name: name, after: after})
	}
	sort.Slice(changed, func(i, j int) bool { return changed[i].name < changed[j].name })
	var reviewedBytes int64
	for _, c := range changed {
		name := c.name
		var before, after gitReviewFile
		var err error
		if c.before.Mode != 0 {
			before, err = state.blob(ctx, c.before.Hash, c.before.Mode)
			if err != nil {
				return CommitReview{}, err
			}
		}
		if c.after != nil {
			after, err = state.blob(ctx, c.after.Hash, c.after.Mode)
			if err != nil {
				return CommitReview{}, err
			}
		}
		if before == after {
			continue
		}
		reviewedBytes += int64(len(before.text) + len(after.text))
		if reviewedBytes > gitComparisonLimit {
			return CommitReview{}, errors.New("staged review exceeds the 64 MiB review limit")
		}
		comparison := gitReviewComparison(state.root, name, AreaStaged, before, after, "HEAD", "Index (staged)")
		comparison.Fingerprint = gitReviewDigest(state.fingerprint, gitComparisonIdentity(comparison))
		review.Comparisons = append(review.Comparisons, comparison)
	}
	return review, ctx.Err()
}

// InspectCommit reads the selected commit and its changes, without a checkout.
func (s *Service) InspectCommit(ctx context.Context, hash string) (CommitEvidence, error) {
	if s == nil {
		return CommitEvidence{}, errors.New("git service is unavailable")
	}
	if len(hash) != 40 {
		return CommitEvidence{}, errors.New("commit inspection requires a complete commit hash")
	}
	if _, err := hex.DecodeString(hash); err != nil {
		return CommitEvidence{}, errors.New("invalid commit hash")
	}
	if err := s.lock(ctx); err != nil {
		return CommitEvidence{}, err
	}
	defer s.unlock()
	state, err := s.readReviewState(ctx)
	if err != nil {
		return CommitEvidence{}, err
	}
	defer state.close()
	commit, err := state.repo.CommitObject(plumbing.NewHash(hash))
	if err != nil {
		return CommitEvidence{}, err
	}
	target, err := commit.Tree()
	if err != nil {
		return CommitEvidence{}, err
	}
	var base *object.Tree
	baseLabel := "Empty tree"
	if len(commit.ParentHashes) > 0 {
		parent, err := commit.Parent(0)
		if err != nil {
			return CommitEvidence{}, err
		}
		base, err = parent.Tree()
		if err != nil {
			return CommitEvidence{}, err
		}
		baseLabel = "Parent " + shortGitHash(parent.Hash.String())
	}
	changes, err := base.DiffContext(ctx, target)
	if err != nil {
		return CommitEvidence{}, err
	}
	evidence := CommitEvidence{
		Commit:  CommitSummary{Hash: hash, ShortHash: shortGitHash(hash), Subject: strings.SplitN(commit.Message, "\n", 2)[0], Author: commit.Author.Name, When: commit.Author.When},
		Message: commit.Message,
	}
	var total int64
	for _, change := range changes {
		if err := ctx.Err(); err != nil {
			return CommitEvidence{}, err
		}
		name := change.To.Name
		if name == "" {
			name = change.From.Name
		}
		before, after := gitReviewFile{}, gitReviewFile{}
		if change.From.Name != "" {
			before, err = state.treeFile(ctx, base, change.From.Name)
		}
		if err == nil && change.To.Name != "" {
			after, err = state.treeFile(ctx, target, change.To.Name)
		}
		if err != nil {
			return CommitEvidence{}, err
		}
		total += int64(len(before.text) + len(after.text))
		if total > gitComparisonLimit {
			return CommitEvidence{}, errors.New("commit review exceeds the 64 MiB review limit")
		}
		comparison := gitReviewComparison(state.root, name, AreaStaged, before, after, baseLabel, "Commit "+shortGitHash(hash))
		comparison.Historical = true
		if change.From.Name != "" && change.From.Name != name {
			comparison.OriginalPath = change.From.Name
		}
		comparison.Fingerprint = gitReviewDigest(hash, gitComparisonIdentity(comparison))
		evidence.Comparisons = append(evidence.Comparisons, comparison)
	}
	return evidence, ctx.Err()
}
