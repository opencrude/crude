package gitrepo

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Pull is one update of the current branch from a server. What it brought is
// the commits that Tip has and Base has not, and the files that differ between
// the two.
type Pull struct {
	Base, Tip string
	From      string // the branch on the server, such as origin/master
	When      time.Time
	Commits   int
	// Waiting is work that was fetched, but is not in the branch yet.
	Waiting bool
}

const (
	// maxPulls is the most updates that Pulls names.
	maxPulls = 20
	// pullScan is how many moves of the branch Pulls looks through.
	pullScan = 1000
)

// Pulls lists what the server brought to the current branch, the newest first.
// Git keeps the moves of a branch in its reflog, so the list also has the pulls
// that another program made. Fetched work that the branch does not have yet
// comes first. A detached head has no pulls.
func (s *Service) Pulls(ctx context.Context) ([]Pull, error) {
	if err := s.lock(ctx); err != nil {
		return nil, err
	}
	defer s.unlock()
	repo, root, err := s.open()
	if err != nil {
		return nil, err
	}
	head, err := repo.Head()
	closeGitRepository(repo)
	if err != nil || !head.Name().IsBranch() {
		return nil, nil // no commit, or no branch
	}
	branch := head.Name().String()
	out, err := gitStdout(ctx, root, nil, "for-each-ref", "--format=%(objectname)%00%(upstream)%00%(upstream:short)", branch)
	if err != nil {
		return nil, err
	}
	fields := strings.Split(strings.TrimRight(string(out), "\n"), "\x00")
	if len(fields) != 3 {
		return nil, errors.New("could not read the current branch from Git")
	}
	upstream := fields[2]
	var pulls []Pull
	if fields[1] != "" {
		// A deleted upstream branch keeps its name here and has no commit.
		if tip, err := gitLogResolve(ctx, root, fields[1]); err == nil {
			waiting, ok, err := pullBetween(ctx, root, fields[0], tip)
			if err != nil {
				return nil, err
			}
			if ok {
				waiting.From, waiting.Waiting = upstream, true
				pulls = append(pulls, waiting)
			}
		}
	}
	out, err = gitStdout(ctx, root, nil, "log", "--walk-reflogs", "--max-count="+strconv.Itoa(pullScan), "--no-show-signature", "--date=unix", "--format=%H%x00%gd%x00%P%x00%gs", branch, "--")
	if err != nil {
		return nil, err
	}
	moves := strings.Split(strings.TrimRight(string(out), "\n"), "\n")
	for i := 0; i+1 < len(moves) && len(pulls) < maxPulls; i++ {
		move := strings.SplitN(moves[i], "\x00", 4)
		before, _, _ := strings.Cut(moves[i+1], "\x00")
		if len(move) != 4 || !gitLogHash(move[0]) || !gitLogHash(before) {
			return nil, errors.New("could not read the moves of the branch from Git")
		}
		from, onto, ok := pullSource(move[3], upstream)
		if !ok || move[0] == before {
			continue
		}
		tip := move[0]
		if onto != "" {
			tip = onto // the local commits that follow it came from here
		} else if parents := strings.Fields(move[2]); len(parents) == 2 && parents[0] == before && strings.Contains(move[3], ": Merge made by ") {
			// Git made this merge here. Its second parent is what arrived.
			// A fast-forward to a merge made on the server keeps that merge.
			tip = parents[1]
		}
		pull, ok, err := pullBetween(ctx, root, before, tip)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			continue // Git removed the commits of an old move
		}
		if !ok {
			continue
		}
		pull.From = from
		if _, at, found := strings.Cut(move[1], "@{"); found {
			if seconds, err := strconv.ParseInt(strings.TrimSuffix(at, "}"), 10, 64); err == nil {
				pull.When = time.Unix(seconds, 0)
			}
		}
		pulls = append(pulls, pull)
	}
	return pulls, ctx.Err()
}

// pullBetween is what tip brings to a branch at head, or false for nothing. The
// files of a pull do not include what only the branch has, so they count from
// the place where the two parted.
func pullBetween(ctx context.Context, root, head, tip string) (Pull, bool, error) {
	out, err := gitStdout(ctx, root, nil, "rev-list", "--count", head+".."+tip, "--")
	if err != nil {
		return Pull{}, false, err
	}
	commits, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		return Pull{}, false, errors.New("could not count the commits of a pull")
	}
	if commits == 0 {
		return Pull{}, false, nil
	}
	bases, err := gitLogMergeBases(ctx, root, head, tip)
	if err != nil {
		return Pull{}, false, err
	}
	if len(bases) == 0 {
		return Pull{}, false, nil // unrelated histories have no common start
	}
	return Pull{Base: bases[0], Tip: tip, Commits: commits}, true, nil
}

// pullSource reads the note that Git left about a move of the branch. It
// reports the branch on the server and, after a rebase, the commit that the
// local commits went onto.
func pullSource(note, upstream string) (from, onto string, ok bool) {
	command, rest, found := strings.Cut(note, ": ")
	if !found {
		return "", "", false
	}
	if upstream != "" && command == "merge "+upstream {
		return upstream, "", true // a fetch and a merge are a pull in two steps
	}
	command, rebased := strings.CutSuffix(command, " (finish)")
	words := strings.Fields(command)
	if len(words) == 0 || words[0] != "pull" {
		return "", "", false
	}
	if rebased {
		if _, onto, _ = strings.CutLast(rest, " onto "); !gitLogHash(onto) {
			return "", "", false
		}
	}
	from = upstream
	var named []string
	for _, word := range words[1:] {
		if !strings.HasPrefix(word, "-") {
			named = append(named, word)
		}
	}
	if len(named) == 2 {
		from = named[0] + "/" + strings.TrimPrefix(named[1], "refs/heads/")
	}
	return from, onto, true
}

// RangeOverview names the files that differ between two commits, as
// CommitOverview does for one commit. Commit is the newer one, and the older
// one is its only parent.
func (s *Service) RangeOverview(ctx context.Context, base, tip string) (CommitOverview, error) {
	if !gitLogHash(base) || !gitLogHash(tip) {
		return CommitOverview{}, errors.New("select two commits first")
	}
	if err := s.lock(ctx); err != nil {
		return CommitOverview{}, err
	}
	defer s.unlock()
	root, err := s.repositoryRoot()
	if err != nil {
		return CommitOverview{}, err
	}
	view := CommitOverview{Commit: CommitSummary{Hash: tip, ShortHash: shortGitHash(tip)}, Parents: []string{base}}
	if err := view.readFiles(ctx, root); err != nil {
		return CommitOverview{}, fmt.Errorf("compare the commits: %w", err)
	}
	return view, ctx.Err()
}
