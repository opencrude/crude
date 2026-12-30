package gitrepo

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
)

// LogAuthor is a person in the recent history of a repository.
type LogAuthor struct {
	Name    string
	Email   string
	Commits int
	// Me is the person that Git commits as in this repository.
	Me bool
}

// Filter is the LogQuery author that matches this person only.
func (a LogAuthor) Filter() string {
	if a.Email == "" {
		return a.Name
	}
	return "<" + a.Email + ">"
}

// logAuthorCommits bounds the walk, so a large history answers at once. People
// who are not in these commits can still be written in the filter.
const logAuthorCommits = 5000

// LogAuthors lists the people in the recent commits of all refs: the person
// who works here first, then by the number of commits.
func (s *Service) LogAuthors(ctx context.Context) ([]LogAuthor, error) {
	if err := s.lock(ctx); err != nil {
		return nil, err
	}
	defer s.unlock()
	root, err := s.repositoryRoot()
	if err != nil {
		return nil, err
	}
	// The log filter reads the same raw names and addresses (gitLogArgs).
	out, err := gitStdout(ctx, root, nil, "log", "--all", "--max-count="+strconv.Itoa(logAuthorCommits), "--no-use-mailmap", "--encoding=UTF-8", "-z", "--format=%an%x00%ae")
	if err != nil {
		return nil, err
	}
	fields := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
	if len(out) == 0 {
		return nil, nil
	}
	if len(fields)%2 != 0 {
		return nil, errors.New("could not read the authors from Git")
	}
	// An unset address is not an error: this person has no commits here yet.
	mine, _ := gitStdout(ctx, root, nil, "config", "--get", "user.email")
	me := strings.ToLower(strings.TrimSpace(string(mine)))
	index := map[string]int{}
	var authors []LogAuthor
	for pair := range slices.Chunk(fields, 2) {
		key := cmp.Or(strings.ToLower(pair[1]), pair[0])
		at, known := index[key]
		if !known {
			at = len(authors)
			index[key] = at
			// The newest commit has the name that the person uses now.
			authors = append(authors, LogAuthor{Name: cmp.Or(pair[0], pair[1]), Email: pair[1], Me: me != "" && strings.ToLower(pair[1]) == me})
		}
		authors[at].Commits++
	}
	slices.SortStableFunc(authors, func(a, b LogAuthor) int {
		if a.Me != b.Me {
			if a.Me {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(b.Commits, a.Commits), cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)))
	})
	return authors, ctx.Err()
}

// commitRefLimit is the most refs that CommitRefs names.
const commitRefLimit = 50

// CommitRefs names the branches and tags that have a commit, the local
// branches first.
func (s *Service) CommitRefs(ctx context.Context, commit string) ([]string, error) {
	if !gitLogHash(commit) {
		return nil, errors.New("select a commit first")
	}
	if err := s.lock(ctx); err != nil {
		return nil, err
	}
	defer s.unlock()
	root, err := s.repositoryRoot()
	if err != nil {
		return nil, err
	}
	out, err := gitStdout(ctx, root, nil, "for-each-ref", "--contains="+commit, "--count="+strconv.Itoa(commitRefLimit), "--format=%(refname:lstrip=2)", "refs/heads/", "refs/remotes/", "refs/tags/")
	if err != nil {
		return nil, err
	}
	refs := strings.Fields(string(out))
	return slices.DeleteFunc(refs, func(name string) bool { return strings.HasSuffix(name, "/HEAD") }), nil
}

// CommitPatch returns one commit as a mail patch, which git am and git apply
// read. It has the message, the author and binary files.
func (s *Service) CommitPatch(ctx context.Context, commit string) ([]byte, error) {
	if !gitLogHash(commit) {
		return nil, errors.New("select a commit first")
	}
	if err := s.lock(ctx); err != nil {
		return nil, err
	}
	defer s.unlock()
	root, err := s.repositoryRoot()
	if err != nil {
		return nil, err
	}
	out, err := gitStdout(ctx, root, nil, "format-patch", "-1", "--stdout", "--root", "--binary", "--full-index", "--no-signature", "--no-color", "--no-ext-diff", "--no-textconv", "--src-prefix=a/", "--dst-prefix=b/", commit)
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, errors.New("a merge commit has no patch of its own. Compare it with one of its parents")
	}
	return out, nil
}
