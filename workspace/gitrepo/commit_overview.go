package gitrepo

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"
)

// CommitFile is one file that a commit changed, without its text.
type CommitFile struct {
	Path, OriginalPath string
	// Code is the status letter: A, M, D, R, C or T.
	Code           string
	Added, Removed int
	Binary         bool
}

// Change selects the file in a comparison of two commits (RevisionFile).
func (f CommitFile) Change() BranchChange {
	return BranchChange{Path: f.Path, OriginalPath: f.OriginalPath, Code: f.Code}
}

// CommitOverview is what a history shows about one commit before the person
// opens a file: its message, its people and the files that it changed against
// its first parent. A commit of any size answers at once, because no file is
// read.
type CommitOverview struct {
	Commit    CommitSummary
	Message   string
	Email     string
	Committer string
	Committed time.Time
	Parents   []string
	Files     []CommitFile
	// Hidden is the number of files over commitOverviewFiles.
	Hidden int
}

// commitOverviewFiles is the most files that an overview names.
const commitOverviewFiles = 20000

// CommitOverview reads the message and the changed files of one commit.
func (s *Service) CommitOverview(ctx context.Context, commit string) (CommitOverview, error) {
	if !gitLogHash(commit) {
		return CommitOverview{}, errors.New("select a commit first")
	}
	if err := s.lock(ctx); err != nil {
		return CommitOverview{}, err
	}
	defer s.unlock()
	root, err := s.repositoryRoot()
	if err != nil {
		return CommitOverview{}, err
	}
	out, err := gitStdout(ctx, root, nil, "log", "-1", "--no-use-mailmap", "--encoding=UTF-8", "--no-show-signature", "--format=%H%x00%P%x00%an%x00%ae%x00%at%x00%cn%x00%ct%x00%B", commit, "--")
	if err != nil {
		return CommitOverview{}, err
	}
	fields := strings.SplitN(string(out), "\x00", 8)
	if len(fields) != 8 {
		return CommitOverview{}, errors.New("could not read the commit from Git")
	}
	at := func(seconds string) time.Time {
		n, _ := strconv.ParseInt(seconds, 10, 64)
		return time.Unix(n, 0)
	}
	hash, message := fields[0], strings.TrimRight(fields[7], "\n")
	subject, _, _ := strings.Cut(message, "\n")
	view := CommitOverview{
		Commit:  CommitSummary{Hash: hash, ShortHash: shortGitHash(hash), Subject: subject, Author: fields[2], When: at(fields[4])},
		Message: message, Email: fields[3], Committer: fields[5], Committed: at(fields[6]), Parents: strings.Fields(fields[1]),
	}
	if err := view.readFiles(ctx, root); err != nil {
		return CommitOverview{}, err
	}
	return view, ctx.Err()
}

// readFiles compares the commit with its first parent, as the review of the
// whole commit reads it.
func (view *CommitOverview) readFiles(ctx context.Context, root string) error {
	args := []string{"diff-tree", "-r", "-z", "--raw", "--numstat", "--no-commit-id", "--root", "--find-renames", "--no-ext-diff", "--no-textconv", "--no-color", "--no-relative", "--ignore-submodules=none"}
	if len(view.Parents) > 0 {
		args = append(args, view.Parents[0])
	}
	out, err := gitStdout(ctx, root, nil, append(args, view.Commit.Hash, "--")...)
	if err != nil {
		return err
	}
	if view.Files, err = parseCommitFiles(string(out)); err != nil {
		return err
	}
	if n := len(view.Files); n > commitOverviewFiles {
		view.Files, view.Hidden = view.Files[:commitOverviewFiles], n-commitOverviewFiles
	}
	return nil
}

// parseCommitFiles reads the raw records and the line counts that follow them.
// Both name their files after a NUL; a rename names two.
func parseCommitFiles(out string) ([]CommitFile, error) {
	bad := errors.New("could not read the changed files from Git")
	next := func() (string, bool) {
		field, rest, ok := strings.Cut(out, "\x00")
		out = rest
		return field, ok
	}
	var files []CommitFile
	index := map[string]int{}
	for strings.HasPrefix(out, ":") {
		head, ok := next()
		parts := strings.Fields(head)
		if !ok || len(parts) != 5 {
			return nil, bad
		}
		file := CommitFile{Code: parts[4][:1]}
		if file.Path, ok = next(); !ok {
			return nil, bad
		}
		if file.Code == "R" || file.Code == "C" {
			file.OriginalPath = file.Path
			if file.Path, ok = next(); !ok {
				return nil, bad
			}
		}
		index[file.Path] = len(files)
		files = append(files, file)
	}
	for out != "" {
		record, ok := next()
		parts := strings.SplitN(record, "\t", 3)
		if !ok || len(parts) != 3 {
			return nil, bad
		}
		path := parts[2]
		if path == "" {
			if _, ok = next(); !ok {
				return nil, bad
			}
			if path, ok = next(); !ok {
				return nil, bad
			}
		}
		at, known := index[path]
		if !known {
			return nil, bad
		}
		if parts[0] == "-" {
			files[at].Binary = true
			continue
		}
		files[at].Added, _ = strconv.Atoi(parts[0])
		files[at].Removed, _ = strconv.Atoi(parts[1])
	}
	return files, nil
}
