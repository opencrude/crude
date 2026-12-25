package gitrepo

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"crude/workspace/fileio"
)

// CommitPlan is what CommitFiles records: the exact files and the branch.
type CommitPlan struct {
	Root   string
	Branch string
	Files  []string // relative to Root
}

// CommitRecord identifies a commit that CommitFiles made.
type CommitRecord struct {
	Hash    string   `json:"hash"`
	Subject string   `json:"subject"`
	Branch  string   `json:"branch"`
	Files   []string `json:"files"`
}

// PlanCommit names the changed files under paths, which are relative to the
// repository. Without paths it names what is staged.
func (s *Service) PlanCommit(ctx context.Context, paths []string) (CommitPlan, error) {
	if s == nil {
		return CommitPlan{}, errors.New("git service is unavailable")
	}
	if err := s.lock(ctx); err != nil {
		return CommitPlan{}, err
	}
	defer s.unlock()
	plan, _, err := s.planCommit(ctx, paths)
	return plan, err
}

// planCommit also returns the planned files that Git does not track yet. The
// caller holds the lock.
func (s *Service) planCommit(ctx context.Context, paths []string) (plan CommitPlan, untracked []string, err error) {
	repo, root, err := s.open()
	if err != nil {
		return CommitPlan{}, nil, err
	}
	var head Snapshot
	head.readHead(repo)
	closeGitRepository(repo)
	plan = CommitPlan{Root: root, Branch: head.Branch}
	status, err := ReadStatus(ctx, root)
	if err != nil {
		return CommitPlan{}, nil, err
	}
	changes := projectGitChanges(root, status)
	if len(paths) == 0 {
		if plan.Files = (Snapshot{Changes: changes}).StagedPaths(); len(plan.Files) == 0 {
			return CommitPlan{}, nil, errors.New("nothing is staged. Name the files to commit in paths")
		}
		return plan, nil, nil
	}
	for _, path := range paths {
		path = filepath.ToSlash(filepath.Clean(path))
		found := false
		for _, change := range changes {
			if path != "." && change.Path != path && !strings.HasPrefix(change.Path, path+"/") {
				continue
			}
			found = true
			if change.Area == AreaConflict {
				return CommitPlan{}, nil, fmt.Errorf("%s has a merge conflict. Resolve it before you commit", change.Path)
			}
			plan.Files = append(plan.Files, change.Path)
			if change.Area == AreaUntracked {
				untracked = append(untracked, change.Path)
			}
		}
		if !found {
			return CommitPlan{}, nil, fmt.Errorf("%s has no changes to commit", path)
		}
	}
	slices.Sort(plan.Files)
	slices.Sort(untracked)
	plan.Files, untracked = slices.Compact(plan.Files), slices.Compact(untracked)
	return plan, untracked, nil
}

// CommitFiles commits the current content of the changed files under paths and
// nothing else. Other staged changes stay staged, and a commit that a hook
// refuses leaves the index as it was. Without paths it commits what is staged.
func (s *Service) CommitFiles(ctx context.Context, message string, paths []string) (CommitRecord, error) {
	if s == nil {
		return CommitRecord{}, errors.New("git service is unavailable")
	}
	if message = strings.TrimSpace(message); message == "" {
		return CommitRecord{}, errors.New("commit message is empty")
	}
	args, err := CommitOptions{SignOff: s.Preferences().SignOff}.arguments(message)
	if err != nil {
		return CommitRecord{}, err
	}
	unlock, err := fileio.LockMutationContext(ctx)
	if err != nil {
		return CommitRecord{}, err
	}
	defer unlock()
	if err := s.lock(ctx); err != nil {
		return CommitRecord{}, err
	}
	defer s.unlock()
	plan, untracked, err := s.planCommit(ctx, paths)
	if err != nil {
		return CommitRecord{}, err
	}
	// Git reads exact names from standard input: no pattern, no length limit.
	pathspecs := func(files []string, args ...string) error {
		args = append(append([]string{"--literal-pathspecs"}, args...), "--pathspec-from-file=-", "--pathspec-file-nul")
		return s.runInput(ctx, strings.NewReader(strings.Join(files, "\x00")+"\x00"), args...)
	}
	switch {
	case len(paths) == 0:
		err = s.run(ctx, args...)
	default:
		if len(untracked) > 0 {
			if err := pathspecs(untracked, "add", "--intent-to-add"); err != nil {
				return CommitRecord{}, err
			}
		}
		if err = pathspecs(plan.Files, append(args, "--only")...); err != nil && len(untracked) > 0 {
			// Do not leave a trace of files that Git did not know before.
			err = errors.Join(err, pathspecs(untracked, "reset", "--quiet"))
		}
	}
	if err != nil {
		return CommitRecord{}, err
	}
	out, err := gitStdout(ctx, plan.Root, nil, "log", "-1", "--no-show-signature", "--format=%H%x00%s")
	if err != nil {
		return CommitRecord{}, fmt.Errorf("the commit succeeded, but Git could not read it: %w", err)
	}
	hash, subject, _ := strings.Cut(strings.TrimSpace(string(out)), "\x00")
	return CommitRecord{Hash: hash, Subject: subject, Branch: plan.Branch, Files: plan.Files}, nil
}

// PushPlan is what Push sends: the branch, where it goes, and the commits that
// the remote does not have yet, newest first.
type PushPlan struct {
	Branch   string   `json:"branch"`
	Target   string   `json:"target"` // for example origin/main
	New      bool     `json:"new"`    // the remote does not have the branch
	Commits  int      `json:"commits"`
	Subjects []string `json:"subjects"` // of the newest commits, at most pushPlanSubjects
}

const pushPlanSubjects = 20

// PlanPush reads what Push would send, from what the last fetch knows.
func (s *Service) PlanPush(ctx context.Context) (PushPlan, error) {
	push, err := s.planPush(ctx)
	if err != nil {
		return PushPlan{}, err
	}
	plan := PushPlan{Branch: push.branch, Target: push.target, New: push.upstream == ""}
	unsent := []string{"HEAD", "--not", "--remotes=" + push.remote}
	if !plan.New {
		tracking := "refs/remotes/" + push.target
		if _, err := gitStdout(ctx, push.root, nil, "rev-parse", "--verify", "--quiet", tracking+"^{commit}"); err == nil {
			unsent = []string{tracking + "..HEAD"}
		}
	}
	count, err := gitStdout(ctx, push.root, nil, append([]string{"rev-list", "--count"}, unsent...)...)
	if err != nil {
		return PushPlan{}, err
	}
	if plan.Commits, err = strconv.Atoi(strings.TrimSpace(string(count))); err != nil {
		return PushPlan{}, err
	}
	subjects, err := gitStdout(ctx, push.root, nil, append([]string{"log", "--no-show-signature", "--format=%s", "-n", strconv.Itoa(pushPlanSubjects)}, unsent...)...)
	if err != nil {
		return PushPlan{}, err
	}
	for line := range bytes.Lines(subjects) {
		plan.Subjects = append(plan.Subjects, strings.TrimRight(string(line), "\r\n"))
	}
	return plan, nil
}
