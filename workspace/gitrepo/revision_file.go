package gitrepo

import (
	"context"
	"errors"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
)

// RevisionFile pins both commits of a tree comparison. For an editor
// comparison, WorkingTree replaces Target and Change supplies only Path.
// A working tree review supplies the complete BranchChange instead, so
// additions, deletions and moves keep the paths Git compared.
type RevisionFile struct {
	Base, Target string
	Change       BranchChange
	WorkingTree  bool
}

// CompareRevisionFile returns a read-only comparison. Only an explicit
// WorkingTree request may read the index or the saved file.
func (s *Service) CompareRevisionFile(ctx context.Context, in RevisionFile) (Comparison, error) {
	complete := func(hash string) bool { return len(hash) == 2*len(plumbing.ZeroHash) && gitLogHash(hash) }
	if !complete(in.Base) || (!in.WorkingTree && !complete(in.Target)) {
		return Comparison{}, errors.New("select a complete commit ID")
	}
	if in.WorkingTree && (in.Target != "" || (in.Change.OriginalPath != "") != (in.Change.Code == "R" || in.Change.Code == "C")) {
		return Comparison{}, errors.New("select one working file and one commit")
	}
	if err := s.lock(ctx); err != nil {
		return Comparison{}, err
	}
	defer s.unlock()
	repo, root, err := s.open()
	if err != nil {
		return Comparison{}, err
	}
	state := gitReviewState{repo: repo, root: root}
	defer state.close()
	name, err := gitReviewPath(root, in.Change.Path, "")
	if err != nil {
		return Comparison{}, err
	}
	old := name
	if in.Change.OriginalPath != "" {
		old, err = gitReviewPath(root, in.Change.OriginalPath, "")
		if err != nil {
			return Comparison{}, err
		}
	}
	var before, after gitReviewFile
	area, target := AreaStaged, shortGitHash(in.Target)
	if in.WorkingTree {
		area, target = AreaWorking, "Working tree (disk)"
		var tree *object.Tree
		tree, err = state.revisionTree(in.Base)
		if err != nil {
			return Comparison{}, err
		}
		switch in.Change.Code {
		case "":
			old, err = revisionName(ctx, root, tree, in.Base, name)
		case "M", "T", "R", "C", "A", "D":
		default:
			return Comparison{}, errors.New("select a changed file in the working tree")
		}
		if err == nil {
			before, after, err = state.revisionAndDisk(ctx, tree, old, name, in.Change.Code)
		}
	} else {
		switch in.Change.Code {
		case "M", "R", "C", "T", "A", "D":
		default:
			return Comparison{}, errors.New("select a changed file")
		}
		read := func(hash, path string) (gitReviewFile, error) {
			tree, err := state.revisionTree(hash)
			if err != nil {
				return gitReviewFile{}, err
			}
			file, err := state.treeFile(ctx, tree, path)
			if err == nil && !file.present {
				err = errors.New("the path does not exist in the selected commit")
			}
			return file, err
		}
		if in.Change.Code != "A" {
			before, err = read(in.Base, old)
		}
		if err == nil && in.Change.Code != "D" {
			after, err = read(in.Target, name)
		}
	}
	if err != nil {
		return Comparison{}, err
	}
	if int64(len(before.text)+len(after.text)) > gitComparisonLimit {
		return Comparison{}, errors.New("file comparison exceeds the 64 MiB review limit")
	}
	comp := gitReviewComparison(root, name, area, before, after, shortGitHash(in.Base), target)
	if old != name {
		comp.OriginalPath = old
	}
	comp.Historical = true
	comp.Fingerprint = gitReviewDigest(in.Base, in.Target, gitComparisonIdentity(comp))
	return comp, ctx.Err()
}

func (state *gitReviewState) revisionTree(hash string) (*object.Tree, error) {
	commit, err := state.repo.CommitObject(plumbing.NewHash(hash))
	if err != nil {
		return nil, err
	}
	return commit.Tree()
}

func revisionName(ctx context.Context, root string, tree *object.Tree, base, name string) (string, error) {
	if _, err := tree.FindEntry(name); err == nil {
		return name, nil
	} else if !errors.Is(err, object.ErrEntryNotFound) && !errors.Is(err, object.ErrDirectoryNotFound) {
		return "", err
	}
	old, err := fileAtRevision(ctx, root, base, name)
	if err != nil || old != name {
		return old, err
	}
	headName, err := fileAtRevision(ctx, root, "HEAD", name)
	if err != nil {
		return "", err
	}
	return followRevisionPath(ctx, root, base, headName)
}

func (state *gitReviewState) revisionAndDisk(ctx context.Context, tree *object.Tree, old, name, code string) (before, after gitReviewFile, err error) {
	entry, err := tree.FindEntry(old)
	if code == "A" {
		if !errors.Is(err, object.ErrEntryNotFound) && !errors.Is(err, object.ErrDirectoryNotFound) {
			return before, after, ErrReviewStale
		}
		attrs, err := gitLFSPaths(ctx, state.root, []string{name})
		if err != nil {
			return before, after, err
		}
		after, err = gitReviewDiskFileMode(ctx, state.root, name, attrs[name], false)
		if err == nil && !after.present {
			err = ErrReviewStale
		}
		return before, after, err
	}
	if errors.Is(err, object.ErrEntryNotFound) || errors.Is(err, object.ErrDirectoryNotFound) {
		err = errors.New("this file does not exist in that revision")
	}
	if err != nil {
		return before, after, err
	}
	attrs, err := gitLFSPaths(ctx, state.root, []string{old, name})
	if err != nil {
		return before, after, err
	}
	if attrs[old] || attrs[name] {
		before, err = state.blob(ctx, entry.Hash, entry.Mode)
		before.text, before.metadataOnly, before.lfs = "", true, true
	} else {
		before, err = state.checkoutBlob(ctx, old, entry.Hash, entry.Mode)
	}
	if err != nil {
		return before, after, err
	}
	after, err = gitReviewDiskFileMode(ctx, state.root, name, before.lfs, entry.Mode == filemode.Submodule)
	if err == nil && code == "D" && after.present {
		err = ErrReviewStale
	}
	if err == nil && !after.present && code != "D" {
		err = errors.New("the file is no longer on disk")
	}
	return before, after, err
}

// fileAtRevision resolves only Git-reported renames. Do not compare the
// selected tree with disk to find a rename: a subsequent edit can erase all
// similarity without changing the file's committed identity.
func fileAtRevision(ctx context.Context, root, base, name string) (string, error) {
	// The index also knows about moves which have not been committed yet.
	out, err := gitStdout(ctx, root, nil, "diff", "--cached", "--name-status", "-z", "--find-renames", "--diff-filter=R", "--no-ext-diff", "--no-textconv", "--no-relative", "--no-color", base, "--")
	if err != nil {
		return "", err
	}
	changes, err := gitLogChanges(out)
	if err != nil {
		return "", err
	}
	for _, change := range changes {
		if change.Path == name {
			return gitReviewPath(root, change.OriginalPath, "")
		}
	}
	return name, nil
}

// Follow the path through intermediate commits too, for files that changed
// too much since a rename for a single diff to recognize them.
func followRevisionPath(ctx context.Context, root, base, name string) (string, error) {
	out, err := gitStdout(ctx, root, nil, "--literal-pathspecs", "log", "--follow", "--format=", "--name-status", "-z", "--diff-filter=R", "--find-renames", "--no-ext-diff", "--no-textconv", "--no-color", base+"..HEAD", "--", name)
	if err != nil {
		return "", err
	}
	changes, err := gitLogChanges(out)
	if err != nil {
		return "", err
	}
	for _, change := range changes {
		if change.Path == name {
			name = change.OriginalPath
		}
	}
	return gitReviewPath(root, name, "")
}
