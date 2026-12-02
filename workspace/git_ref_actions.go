package workspace

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"

	"crude/workspace/fileio"

	"github.com/go-git/go-git/v5/plumbing"
)

// GitTag identifies a local tag. Hash is the ref's object ID. Target is the
// object named by an annotated tag, or Hash for a lightweight tag.
type GitTag struct {
	Name   string
	Hash   string
	Target string
}

// GitStash is one entry in the repository's stash list, newest entry first.
type GitStash struct {
	Selector string
	Hash     string
	Subject  string
	Token    string
}

// GitStashSelection identifies the entry shown by Stashes. Drop requires all
// three fields; Apply requires Selector and Hash and checks Token if supplied.
type GitStashSelection struct {
	Selector string
	Hash     string
	Token    string
}

// GitStashCreateOptions controls which local changes Git stashes and whether
// to leave staged changes in the worktree and index.
type GitStashCreateOptions struct {
	Message          string
	IncludeUntracked bool
	KeepIndex        bool
	OnlySelected     bool
	Paths            []string
	Head, Branch     string
}

// ErrGitStashSelectionStale means the stash list no longer matches the selection.
var ErrGitStashSelectionStale = errors.New("the stash list changed. Refresh it and select the stash again")

// CreateBranch creates a local branch without switching to it or setting an
// upstream. An empty startPoint uses HEAD.
func (s *GitService) CreateBranch(ctx context.Context, name, startPoint string) error {
	if !validGitRefActionName("refs/heads/", name) {
		return errors.New("enter a valid branch name")
	}
	if err := s.lock(ctx); err != nil {
		return err
	}
	defer s.unlock()
	root, err := s.repositoryRoot()
	if err != nil {
		return err
	}
	if startPoint == "" {
		startPoint = "HEAD"
	}
	hash, err := gitLogResolve(ctx, root, startPoint)
	if err != nil {
		return err
	}
	_, err = gitStdout(ctx, root, nil, "branch", "--no-track", "--no-recurse-submodules", "--", name, hash)
	return err
}

// RenameBranch moves a local branch and its tracking configuration. It does
// not replace an existing branch.
func (s *GitService) RenameBranch(ctx context.Context, oldName, newName string) error {
	if !validGitRefActionName("refs/heads/", oldName) || !validGitRefActionName("refs/heads/", newName) {
		return errors.New("enter a valid branch name")
	}
	return s.changeGitBranch(ctx, "--move", oldName, newName)
}

// DeleteBranch removes a local branch only if Git permits a non-forced delete.
func (s *GitService) DeleteBranch(ctx context.Context, name string) error {
	if !validGitRefActionName("refs/heads/", name) {
		return errors.New("Select a valid local branch")
	}
	return s.changeGitBranch(ctx, "--delete", name)
}

func (s *GitService) changeGitBranch(ctx context.Context, option string, names ...string) error {
	// Native push reads the current branch and its tracking configuration.
	if err := s.lockRemote(ctx, "branch"); err != nil {
		return err
	}
	defer s.unlockRemote()
	return s.runGitRefAction(ctx, append([]string{"branch", option, "--"}, names...)...)
}

func validGitRefActionName(prefix, name string) bool {
	return (prefix != "refs/heads/" || name != "HEAD") &&
		!strings.ContainsFunc(name, unicode.IsControl) &&
		plumbing.ReferenceName(prefix+name).Validate() == nil
}

// Tags lists local tags by name, independently of remote refs and tag.sort.
func (s *GitService) Tags(ctx context.Context) ([]GitTag, error) {
	if err := s.lock(ctx); err != nil {
		return nil, err
	}
	defer s.unlock()
	root, err := s.repositoryRoot()
	if err != nil {
		return nil, err
	}
	out, err := gitStdout(ctx, root, nil, "for-each-ref", "--sort=refname", "--format=%(refname:lstrip=2)%00%(objectname)%00%(*objectname)", "refs/tags/")
	if err != nil || len(out) == 0 {
		return nil, err
	}
	var tags []GitTag
	for line := range strings.SplitSeq(strings.TrimSuffix(string(out), "\n"), "\n") {
		fields := strings.Split(line, "\x00")
		if len(fields) != 3 || fields[0] == "" || !gitLogHash(fields[1]) || (fields[2] != "" && !gitLogHash(fields[2])) {
			return nil, errors.New("the Git returned an invalid tag list")
		}
		target := fields[2]
		if target == "" {
			target = fields[1]
		}
		tags = append(tags, GitTag{Name: fields[0], Hash: fields[1], Target: target})
	}
	return tags, nil
}

// CreateTag adds an unsigned local tag. An empty target uses HEAD. A nonempty
// message creates an annotated tag; an empty message creates a lightweight tag.
func (s *GitService) CreateTag(ctx context.Context, name, target, message string) error {
	if !validGitRefActionName("refs/tags/", name) {
		return errors.New("enter a valid tag name")
	}
	if err := s.lock(ctx); err != nil {
		return err
	}
	defer s.unlock()
	root, err := s.repositoryRoot()
	if err != nil {
		return err
	}
	if target == "" {
		target = "HEAD"
	}
	out, err := gitStdout(ctx, root, nil, "rev-parse", "--verify", "--end-of-options", target+"^{object}")
	if err != nil {
		return err
	}
	hash := strings.TrimSpace(string(out))
	if !gitLogHash(hash) {
		return errors.New("the Git did not return a tag target")
	}
	args := []string{"tag", "--no-sign"}
	if message != "" {
		args = append(args, "--annotate", "--cleanup=verbatim", "--message="+message)
	}
	_, err = gitStdout(ctx, root, nil, append(args, "--", name, hash)...)
	return err
}

// DeleteTag deletes only the named local tag.
func (s *GitService) DeleteTag(ctx context.Context, name string) error {
	if !validGitRefActionName("refs/tags/", name) {
		return errors.New("Select a valid local tag")
	}
	return s.runGitRefAction(ctx, "tag", "--delete", "--", name)
}

func (s *GitService) runGitRefAction(ctx context.Context, args ...string) error {
	if err := s.lock(ctx); err != nil {
		return err
	}
	defer s.unlock()
	root, err := s.repositoryRoot()
	if err != nil {
		return err
	}
	_, err = gitStdout(ctx, root, nil, args...)
	return err
}

// Stashes reads the local stash list without changing the worktree or index.
func (s *GitService) Stashes(ctx context.Context) ([]GitStash, error) {
	if err := s.lock(ctx); err != nil {
		return nil, err
	}
	defer s.unlock()
	root, err := s.repositoryRoot()
	if err != nil {
		return nil, err
	}
	return readGitStashes(ctx, root)
}

func readGitStashes(ctx context.Context, root string) ([]GitStash, error) {
	// Include reflog time, actor and subject in the token: selectors are
	// positional and distinct stash entries can have the same commit ID.
	out, err := gitStdout(ctx, root, nil, "stash", "list", "--no-show-signature", "--no-notes", "--no-decorate", "--no-color", "--encoding=UTF-8", "--date=raw", "-z", "--format=%gD%x00%H%x00%gn%x00%ge%x00%gs", "--")
	if err != nil || len(out) == 0 {
		return nil, err
	}
	data, ok := strings.CutSuffix(string(out), "\x00")
	fields := strings.Split(data, "\x00")
	const fieldCount = 5
	if !ok || len(fields)%fieldCount != 0 {
		return nil, errors.New("the Git returned an invalid stash list")
	}
	digest := sha256.New()
	digest.Write([]byte(root))
	digest.Write([]byte{0})
	digest.Write(out)
	token := fmt.Sprintf("%x", digest.Sum(nil))
	stashes := make([]GitStash, 0, len(fields)/fieldCount)
	for i := 0; i < len(fields); i += fieldCount {
		if !strings.HasPrefix(fields[i], "refs/stash@{") || !gitLogHash(fields[i+1]) {
			return nil, errors.New("the Git returned an invalid stash list")
		}
		stashes = append(stashes, GitStash{Selector: gitStashSelector(i / fieldCount), Hash: fields[i+1], Subject: fields[i+4], Token: token})
	}
	return stashes, nil
}

func gitStashSelector(index int) string { return "stash@{" + strconv.Itoa(index) + "}" }

// CreateStash saves local changes. Ignored files are not included.
func (s *GitService) CreateStash(ctx context.Context, options GitStashCreateOptions) error {
	unlock, err := fileio.LockMutationContext(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	args := []string{"stash", "push", "--quiet"}
	if options.IncludeUntracked {
		args = append(args, "--include-untracked")
	}
	if options.KeepIndex {
		args = append(args, "--keep-index")
	}
	if options.Message != "" {
		args = append(args, "--message="+options.Message)
	}
	if !options.OnlySelected {
		if len(options.Paths) != 0 {
			return errors.New("review the selected stash paths")
		}
		return s.runGitRefAction(ctx, append(args, "--")...)
	}
	if len(options.Paths) == 0 {
		return errors.New("select at least one changed file")
	}
	if err := s.lock(ctx); err != nil {
		return err
	}
	defer s.unlock()
	root, err := s.repositoryRoot()
	if err != nil {
		return err
	}
	var snap GitSnapshot
	files, err := readGitStatus(ctx, root, &snap)
	if err != nil {
		return err
	}
	if snap.Head == "" || snap.Head != options.Head || snap.Branch != options.Branch {
		return ErrGitReviewStale
	}
	snap.Changes = projectGitChanges(root, files)
	selected := make(map[string]bool, len(options.Paths))
	for _, name := range options.Paths {
		if _, err := gitReviewPath(root, name, ""); err != nil {
			return err
		}
		item := files[name]
		if item == nil || item.Extra != "" {
			return ErrGitReviewStale
		}
		if fi, e := os.Lstat(filepath.Join(root, filepath.FromSlash(name))); e == nil && fi.IsDir() {
			return errors.New("open the nested repository to stash its files")
		} else if e != nil && !errors.Is(e, os.ErrNotExist) {
			return e
		}
		selected[name] = true
	}
	if len(snap.ConflictedPaths()) != 0 {
		return errors.New("resolve the conflicts before stashing")
	}
	for _, name := range snap.StagedPaths() {
		if !selected[name] {
			return errors.New("select or unstage the other staged files first. Git includes the index in a stash")
		}
	}
	args = append([]string{"--literal-pathspecs"}, args...)
	args = append(args, "--pathspec-from-file=-", "--pathspec-file-nul")
	_, err = gitStdout(ctx, root, []byte(strings.Join(options.Paths, "\x00")+"\x00"), args...)
	return err
}

// ApplyStash applies the selected stash without dropping it, even on success.
// restoreIndex also restores the staged state recorded in the stash.
func (s *GitService) ApplyStash(ctx context.Context, selection GitStashSelection, restoreIndex bool) error {
	unlock, err := fileio.LockMutationContext(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	args := []string{"-c", "stash.index=false", "stash", "apply", "--quiet"}
	if restoreIndex {
		args = append(args, "--index")
	}
	// Apply the verified object, not a mutable reflog position.
	return s.changeGitStash(ctx, selection, false, append(args, "--", selection.Hash)...)
}

// ApplyStashOnBranch restores the reviewed stash on a new branch at its original base. The stash is kept.
func (s *GitService) ApplyStashOnBranch(ctx context.Context, selection GitStashSelection, name string) error {
	if !validGitRefActionName("refs/heads/", name) || strings.HasPrefix(name, "-") || selection.Token == "" || !gitLogHash(selection.Hash) {
		return errors.New("select a stash and enter a new branch name")
	}
	unlock, err := s.lockBranchSwitch(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	repo, root, err := s.open()
	if err != nil {
		return err
	}
	defer closeGitRepository(repo)
	if err := checkCommitOperation(repo); err != nil {
		return err
	}
	files, err := ReadGitStatus(ctx, root)
	if err != nil {
		return err
	}
	if len(files) != 0 {
		return errors.New("commit or stash local changes before restoring onto a new branch")
	}
	list, err := readGitStashes(ctx, root)
	if err != nil {
		return err
	}
	found := false
	for _, v := range list {
		if v.Selector == selection.Selector && v.Hash == selection.Hash && v.Token == selection.Token {
			found = true
			break
		}
	}
	if !found {
		return ErrGitStashSelectionStale
	}
	base, err := gitLogResolve(ctx, root, selection.Hash+"^1")
	if err != nil {
		return err
	}
	if _, err := gitStdout(ctx, root, nil, "switch", "--no-overwrite-ignore", "--no-recurse-submodules", "-c", name, "--", base); err != nil {
		return err
	}
	if err := s.restoreSwitchChanges(ctx, GitBranchSwitch{To: name, Tip: base, SourceID: s.sourceID}, selection.Hash); err != nil {
		return fmt.Errorf("created branch %s. Check its files before trying again. The stash is kept: %w", name, err)
	}
	return nil
}

// DropStash verifies the current list before removing the selected stash.
// The mutation lease prevents concurrent Crude stash writers, including in
// linked worktrees. Independent Git processes do not take this lease.
func (s *GitService) DropStash(ctx context.Context, selection GitStashSelection) error {
	unlock, err := fileio.LockMutationContext(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	return s.changeGitStash(ctx, selection, true, "stash", "drop", "--quiet", "--", "refs/"+selection.Selector)
}

func (s *GitService) changeGitStash(ctx context.Context, selection GitStashSelection, requireToken bool, args ...string) error {
	if selection.Selector == "" || !gitLogHash(selection.Hash) || (requireToken && selection.Token == "") {
		return errors.New("Refresh the stash list and select a stash")
	}
	if err := s.lock(ctx); err != nil {
		return err
	}
	defer s.unlock()
	root, err := s.repositoryRoot()
	if err != nil {
		return err
	}
	stashes, err := readGitStashes(ctx, root)
	if err != nil {
		return err
	}
	for _, stash := range stashes {
		if stash.Selector == selection.Selector && stash.Hash == selection.Hash && (selection.Token == "" || stash.Token == selection.Token) {
			_, err := gitStdout(ctx, root, nil, args...)
			return err
		}
	}
	return ErrGitStashSelectionStale
}
