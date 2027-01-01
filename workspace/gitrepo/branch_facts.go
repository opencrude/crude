package gitrepo

import (
	"context"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// BranchFact is what a list says about one branch: its last commit, and how far
// it is from the branch that it follows.
type BranchFact struct {
	Name    string
	Remote  bool
	Tip     string // the facts are about this commit
	Subject string
	When    time.Time
	// Ahead and Behind count the commits that only one of the two has.
	Ahead, Behind int
	// Gone is true when the server no longer has the branch that it follows.
	Gone bool
}

var trackCount = regexp.MustCompile(`\d+`)

// BranchFacts reads the facts of every branch. Git walks the commits between
// two branches for them, so the snapshot does not have them.
func (s *Service) BranchFacts(ctx context.Context) ([]BranchFact, error) {
	if err := s.lock(ctx); err != nil {
		return nil, err
	}
	defer s.unlock()
	repo, root, err := s.open()
	if err != nil {
		return nil, err
	}
	closeGitRepository(repo)
	out, err := gitStdout(ctx, root, nil, "for-each-ref",
		"--format=%(refname)%00%(objectname)%00%(committerdate:unix)%00%(upstream)%00%(upstream:trackshort)%00%(upstream:track,nobracket)%00%(subject)",
		"refs/heads/", "refs/remotes/")
	if err != nil {
		return nil, err
	}
	var facts []BranchFact
	for line := range strings.SplitSeq(strings.TrimRight(string(out), "\n"), "\n") {
		if line == "" {
			continue
		}
		fields := strings.SplitN(line, "\x00", 7)
		if len(fields) != 7 {
			return nil, errors.New("could not read the branches from Git")
		}
		fact := BranchFact{Tip: fields[1], Subject: fields[6]}
		var local, remote bool
		if fact.Name, local = strings.CutPrefix(fields[0], "refs/heads/"); !local {
			fact.Name, remote = strings.CutPrefix(fields[0], "refs/remotes/")
		}
		if fact.Remote = remote; !local && !remote || remote && strings.HasSuffix(fact.Name, "/HEAD") {
			continue
		}
		if seconds, err := strconv.ParseInt(fields[2], 10, 64); err == nil {
			fact.When = time.Unix(seconds, 0)
		}
		// Git translates the words of the distance, so only its signs and
		// numbers count.
		counts := trackCount.FindAllString(fields[5], 2)
		count := func(i int) int {
			if i >= len(counts) {
				return 0
			}
			n, _ := strconv.Atoi(counts[i])
			return n
		}
		switch fields[4] {
		case ">":
			fact.Ahead = count(0)
		case "<":
			fact.Behind = count(0)
		case "<>":
			fact.Ahead, fact.Behind = count(0), count(1)
		case "":
			fact.Gone = fields[3] != "" && len(counts) == 0
		}
		facts = append(facts, fact)
	}
	return facts, ctx.Err()
}
