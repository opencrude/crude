package gitrepo

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"crude/internal/gitplatform"
	"crude/text/textsearch"

	"github.com/go-git/go-git/v5/plumbing"
)

// LogQuery selects a page of commits. Ref defaults to HEAD. AllRefs walks
// all refs instead of one ref. Author and Message match literal text without
// regard to case. Search fuzzy-matches the subject, author, hash and refs.
// Path is a literal repository-relative file or directory;
// Git's full-history path walk can retain merge commits.
// Since and Until filter Git's committer date; a zero value leaves a bound open.
type LogQuery struct {
	Ref string
	// TrackingTip adds the fetched upstream to a walk pinned at Ref.
	// Both values must be full commit hashes.
	TrackingTip string
	// ExcludeCommit removes the history reachable from this exact commit.
	ExcludeCommit string
	AllRefs       bool
	Author        string
	Message       string
	Search        string
	Path          string
	// FollowFile follows the single file through renames from one pinned tip.
	FollowFile    bool
	Since         time.Time
	Until         time.Time
	FirstParent   bool
	Limit, Offset int
}

// LogEntry identifies a commit, its parents in Git's parent order, and
// refs that point to it. A filtered page may not contain all its parents.
type LogEntry struct {
	CommitSummary
	Parents []string
	Refs    []string
	// Tracking is local, incoming or shared for a tracking walk, otherwise empty.
	Tracking string
}

// LogPage is one topologically ordered page. When HasMore is set, pass
// NextOffset to the same query. It counts candidates, not just fuzzy matches.
type LogPage struct {
	RepositoryRoot string
	Entries        []LogEntry
	HasMore        bool
	NextOffset     int
}

// Log reads a page of Git history. A zero limit selects 50 entries. The
// largest page contains 500 entries. An unborn HEAD returns an empty page.
func (s *Service) Log(ctx context.Context, query LogQuery) (LogPage, error) {
	limit, err := gitLogLimit(query.Limit)
	if err != nil {
		return LogPage{}, err
	}
	if query.FollowFile && (query.Path == "" || query.AllRefs || query.TrackingTip != "" || query.ExcludeCommit != "") {
		return LogPage{}, errors.New("select one file and one revision to follow renames")
	}
	if query.Offset < 0 || len(query.Search) > 1024 || strings.ContainsRune(query.Search, 0) || (query.Ref != "" && query.AllRefs) ||
		query.TrackingTip != "" && (!gitLogHash(query.TrackingTip) || !gitLogHash(query.Ref) || query.ExcludeCommit != "") ||
		query.ExcludeCommit != "" && (query.AllRefs || !gitLogHash(query.ExcludeCommit)) ||
		(!query.Since.IsZero() && !query.Until.IsZero() && query.Since.After(query.Until)) {
		return LogPage{}, errors.New("invalid Git log query")
	}
	if err := s.lock(ctx); err != nil {
		return LogPage{}, err
	}
	defer s.unlock()
	repo, root, err := s.open()
	if err != nil {
		return LogPage{}, err
	}
	defer closeGitRepository(repo)
	page := LogPage{RepositoryRoot: root}
	args := []string{"--fixed-strings", "--regexp-ignore-case"}
	if !query.FollowFile {
		args = append(args, "--skip="+strconv.Itoa(query.Offset))
	}
	if query.Author != "" {
		args = append(args, "--author="+query.Author)
	}
	if query.Message != "" {
		args = append(args, "--grep="+query.Message)
	}
	if !query.Since.IsZero() {
		args = append(args, "--since-as-filter="+query.Since.Format(time.RFC3339))
	}
	if !query.Until.IsZero() {
		args = append(args, "--until="+query.Until.Format(time.RFC3339))
	}
	if query.FirstParent {
		args = append(args, "--first-parent")
	}
	if query.Path != "" {
		if _, err := gitReviewPath(root, query.Path, ""); err != nil {
			return LogPage{}, err
		}
		if query.FollowFile {
			args = append(args, "--follow")
		} else {
			args = append(args, "--full-history")
		}
	}
	if query.AllRefs {
		args = append(args, "--all")
	} else {
		ref := query.Ref
		if ref == "" || ref == "HEAD" {
			ref = "HEAD"
			if _, err := repo.Head(); errors.Is(err, plumbing.ErrReferenceNotFound) {
				return page, ctx.Err()
			} else if err != nil {
				return LogPage{}, err
			}
		}
		hash, err := gitLogResolve(ctx, root, ref)
		if err != nil {
			return LogPage{}, err
		}
		if query.FollowFile {
			query.Path, err = fileAtRevision(ctx, root, hash, query.Path)
			if err != nil {
				return LogPage{}, err
			}
		}
		args = append(args, hash)
		if query.TrackingTip != "" && query.TrackingTip != hash {
			args = append(args, query.TrackingTip)
		}
	}
	if query.ExcludeCommit != "" {
		args = append(args, "^"+query.ExcludeCommit)
	}
	args = append(args, "--")
	if query.Path != "" {
		args = append(args, filepath.ToSlash(query.Path))
	}
	if search := strings.TrimSpace(query.Search); search != "" || query.FollowFile {
		page, err = gitLogSearch(ctx, root, limit, query.Offset, search, args, query.FollowFile)
	} else {
		page.Entries, page.HasMore, err = gitLogRead(ctx, root, limit, args...)
		page.NextOffset = query.Offset + len(page.Entries)
	}
	if err == nil && query.TrackingTip != "" && len(page.Entries) != 0 {
		err = markTracking(ctx, root, query.Ref, query.TrackingTip, page.Entries)
	}
	return page, err
}

// Compare the actual reachable sets, not row positions. A merge, search
// filter or page boundary can interleave shared and unpushed commits.
func markTracking(ctx context.Context, root, head, upstream string, entries []LogEntry) error {
	pending := make(map[string]int, len(entries))
	for i := range entries {
		entries[i].Tracking = "shared"
		pending[entries[i].Hash] = i
	}
	if head == upstream {
		return nil
	}
	args := []string{"rev-list", "--left-right", head + "..." + upstream, "--"}
	return walkLog(ctx, root, args, nil, func(scan *bufio.Scanner) (bool, error) {
		for scan.Scan() {
			line := scan.Bytes()
			if len(line) != len(head)+1 || line[0] != '<' && line[0] != '>' {
				return false, errors.New("could not compare the two Git branches")
			}
			if i, ok := pending[string(line[1:])]; ok {
				side := "local"
				if line[0] == '>' {
					side = "incoming"
				}
				entries[i].Tracking = side
				delete(pending, entries[i].Hash)
				if len(pending) == 0 {
					return true, nil
				}
			}
		}
		return false, scan.Err()
	})
}

func gitLogLimit(limit int) (int, error) {
	if limit == 0 {
		return 50, nil
	}
	if limit < 0 || limit > 500 {
		return 0, errors.New("select a Git log page size between 1 and 500")
	}
	return limit, nil
}

func gitLogResolve(ctx context.Context, root, ref string) (string, error) {
	out, err := gitStdout(ctx, root, nil, "rev-parse", "--verify", "--end-of-options", ref+"^{commit}")
	if err != nil {
		return "", err
	}
	hash := strings.TrimSpace(string(out))
	if !gitLogHash(hash) {
		return "", errors.New("could not read a commit hash from Git")
	}
	return hash, nil
}

func gitLogHash(hash string) bool {
	if len(hash) != 40 && len(hash) != 64 {
		return false
	}
	_, err := hex.DecodeString(hash)
	return err == nil
}

func gitLogArgs() []string {
	return []string{"--literal-pathspecs", "log", "--topo-order", "--no-patch", "--no-notes", "--no-follow",
		"--no-show-signature", "--no-color", "--no-use-mailmap", "--encoding=UTF-8", "--decorate=full", "--clear-decorations",
		"-z", "--format=%H%x00%P%x00%an%x00%aI%x00%s%x00%D"}
}

const gitLogEntryFields = 6

func gitLogRead(ctx context.Context, root string, limit int, options ...string) ([]LogEntry, bool, error) {
	args := append(gitLogArgs(), "--max-count="+strconv.Itoa(limit+1))
	out, err := gitStdout(ctx, root, nil, append(args, options...)...)
	if err != nil || len(out) == 0 {
		return nil, false, err
	}
	const width = gitLogEntryFields
	fields := strings.SplitN(string(out), "\x00", (limit+1)*width+2)
	if len(fields)%width != 1 || len(fields) > (limit+1)*width+1 || fields[len(fields)-1] != "" {
		return nil, false, errors.New("could not read complete log entries from Git")
	}
	count := (len(fields) - 1) / width
	entries := make([]LogEntry, 0, min(count, limit))
	for i := 0; i < min(count, limit); i++ {
		entry, err := parseGitLogEntry(fields[i*width : (i+1)*width])
		if err != nil {
			return nil, false, err
		}
		entries = append(entries, entry)
	}
	return entries, count > limit, ctx.Err()
}

func parseGitLogEntry(fields []string) (LogEntry, error) {
	when, err := time.Parse(time.RFC3339, fields[3])
	if err != nil || !gitLogHash(fields[0]) {
		return LogEntry{}, errors.New("could not read a log entry from Git")
	}
	return LogEntry{
		Hash: fields[0], ShortHash: shortGitHash(fields[0]), Author: fields[2], When: when, Subject: fields[4],
		Parents: strings.Fields(fields[1]), Refs: gitLogRefs(fields[5]),
	}, nil
}

// Stream a single walk until one page and its lookahead match. Do not retain
// nonmatches, run Git per candidate, or buffer the entire native log.
func gitLogSearch(ctx context.Context, root string, limit, offset int, search string, options []string, follow bool) (LogPage, error) {
	args := append(gitLogArgs(), options...)
	var page LogPage
	err := walkLog(ctx, root, args, nil, func(scan *bufio.Scanner) (bool, error) {
		var err error
		// Native --skip discards the rename itself, so --follow loses the old
		// path. Stream past earlier records without retaining those pages.
		skip := 0
		if follow {
			skip = offset
		}
		page, err = scanGitLog(ctx, scan, root, limit, offset, search, skip)
		return page.HasMore, err
	})
	return page, err
}

// walkLog streams records and joins Git even when the reader stops early.
func walkLog(ctx context.Context, root string, args []string, input []byte, read func(*bufio.Scanner) (bool, error)) error {
	defer observeGit(args, time.Now())
	walk, stop := context.WithCancel(ctx)
	defer stop()
	cmd := exec.CommandContext(walk, "git", append(append(gitplatform.Args(), "-C", root), args...)...)
	if input != nil {
		cmd.Stdin = bytes.NewReader(input)
	}
	cmd.WaitDelay = time.Second
	stderr := gitBoundedOutput{limit: 1 << 20}
	cmd.Stderr = &stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return ErrNotInstalled
		}
		return err
	}
	early, readErr := read(bufio.NewScanner(out))
	if readErr != nil || early {
		stop()
	}
	waitErr := cmd.Wait()
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case readErr != nil:
		return readErr
	case waitErr != nil && !early:
		return fmt.Errorf("could not read Git history: %s", firstGitLogError(stderr.String(), waitErr))
	}
	return nil
}

func firstGitLogError(detail string, err error) string {
	if detail = strings.TrimSpace(detail); detail != "" {
		return detail
	}
	return err.Error()
}

func scanGitLog(ctx context.Context, scan *bufio.Scanner, root string, limit, offset int, search string, skip int) (LogPage, error) {
	scan.Buffer(make([]byte, 8192), int(gitComparisonLimit))
	scan.Split(splitGitLogRecord)
	page := LogPage{RepositoryRoot: root, NextOffset: offset}
	filter := textsearch.CompileFilter(search)
	matcher := textsearch.CompileFuzzy(search, false)
	var scratch []byte
	for scan.Scan() {
		if err := ctx.Err(); err != nil {
			return LogPage{}, err
		}
		if skip > 0 {
			skip--
			continue
		}
		record := scan.Bytes()
		var fields [gitLogEntryFields][]byte
		for i := range fields {
			fields[i], record, _ = bytes.Cut(record, []byte{0})
		}
		text := scratch[:0]
		if len(scan.Bytes()) > 16<<10 {
			text = nil // Do not keep an exceptional record's buffer for the walk.
		}
		for _, field := range [...]int{4, 2, 0, 5} {
			text = append(append(text, fields[field]...), ' ')
		}
		if cap(text) <= 16<<10 {
			scratch = text
		}
		var match bool
		if search == "" {
			match = true
		} else if filter.Regex() {
			match = filter.Match(string(fields[4]), string(fields[2]), string(fields[0]), string(fields[5]))
		} else {
			_, _, match = matcher.Match(string(text))
		}
		if match && len(page.Entries) == limit {
			page.HasMore = true
			return page, nil // Revisit this candidate on the next page.
		}
		page.NextOffset++
		if match {
			var values [gitLogEntryFields]string
			for i, field := range fields {
				values[i] = string(field)
			}
			entry, err := parseGitLogEntry(values[:])
			if err != nil {
				return LogPage{}, err
			}
			page.Entries = append(page.Entries, entry)
		}
	}
	return page, scan.Err()
}

func splitGitLogRecord(data []byte, atEOF bool) (int, []byte, error) {
	end := 0
	for range gitLogEntryFields {
		width := bytes.IndexByte(data[end:], 0)
		if width < 0 {
			if atEOF && len(data) != 0 {
				return 0, nil, errors.New("could not read complete log entries from Git")
			}
			return 0, nil, nil
		}
		end += width + 1
	}
	return end, data[:end], nil
}

func gitLogRefs(decorations string) []string {
	var refs []string
	for name := range strings.SplitSeq(decorations, ", ") {
		if name == "" {
			continue
		}
		if head, target, ok := strings.Cut(name, " -> "); ok {
			refs = append(refs, head)
			name = target
		}
		refs = append(refs, strings.TrimPrefix(name, "tag: "))
	}
	return refs
}

// BranchCompareQuery selects the base and target tips. Base is required;
// Target defaults to HEAD. Limit bounds each side's commit list as in Log.
type BranchCompareQuery struct {
	Base, Target string
	Limit        int
}

// BranchChange describes a path in the direct diff from base to target.
// A rename also includes its path at the base tip.
type BranchChange struct {
	Path, OriginalPath string
	Code               string
}

// BranchComparison compares committed tips only. Ahead counts commits only
// on Target; Behind counts commits only on Base. MergeBases is empty for
// unrelated histories and can contain several commits for a criss-cross merge.
type BranchComparison struct {
	RepositoryRoot             string
	Base, Target               string
	BaseHash, TargetHash       string
	Ahead, Behind              int
	MergeBases                 []string
	BaseCommits, TargetCommits []LogEntry
	Changes                    []BranchChange
}

// CompareBranches reads both tips, their divergence, and the direct diff of
// their trees. It does not switch branches or read staged or working changes.
func (s *Service) CompareBranches(ctx context.Context, query BranchCompareQuery) (BranchComparison, error) {
	limit, err := gitLogLimit(query.Limit)
	if err != nil {
		return BranchComparison{}, err
	}
	if query.Base == "" {
		return BranchComparison{}, errors.New("select a base branch to compare")
	}
	if query.Target == "" {
		query.Target = "HEAD"
	}
	if err := s.lock(ctx); err != nil {
		return BranchComparison{}, err
	}
	defer s.unlock()
	repo, root, err := s.open()
	if err != nil {
		return BranchComparison{}, err
	}
	closeGitRepository(repo)
	base, err := gitLogResolve(ctx, root, query.Base)
	if err != nil {
		return BranchComparison{}, err
	}
	target, err := gitLogResolve(ctx, root, query.Target)
	if err != nil {
		return BranchComparison{}, err
	}
	result := BranchComparison{RepositoryRoot: root, Base: query.Base, Target: query.Target, BaseHash: base, TargetHash: target}
	out, err := gitStdout(ctx, root, nil, "rev-list", "--left-right", "--count", base+"..."+target, "--")
	if err != nil {
		return BranchComparison{}, err
	}
	if n, err := fmt.Sscan(string(out), &result.Behind, &result.Ahead); err != nil || n != 2 {
		return BranchComparison{}, errors.New("could not read branch counts from Git")
	}
	result.MergeBases, err = gitLogMergeBases(ctx, root, base, target)
	if err != nil {
		return BranchComparison{}, err
	}
	if result.Behind > 0 {
		result.BaseCommits, _, err = gitLogRead(ctx, root, limit, target+".."+base, "--")
		if err != nil {
			return BranchComparison{}, err
		}
	}
	if result.Ahead > 0 {
		result.TargetCommits, _, err = gitLogRead(ctx, root, limit, base+".."+target, "--")
		if err != nil {
			return BranchComparison{}, err
		}
	}
	out, err = gitStdout(ctx, root, nil, "diff", "--name-status", "-z", "--find-renames", "--no-ext-diff", "--no-textconv", "--no-relative", "--no-color", "--ignore-submodules=none", base, target, "--")
	if err != nil {
		return BranchComparison{}, err
	}
	result.Changes, err = gitLogChanges(out)
	if err != nil {
		return BranchComparison{}, err
	}
	return result, ctx.Err()
}

func gitLogMergeBases(ctx context.Context, root, base, target string) ([]string, error) {
	args := []string{"merge-base", "--all", base, target}
	defer observeGit(args, time.Now())
	cmd := exec.CommandContext(ctx, "git", append(append(gitplatform.Args(), "-C", root), args...)...)
	cmd.WaitDelay = time.Second
	stdout, stderr := gitBoundedOutput{limit: int(gitComparisonLimit)}, gitBoundedOutput{limit: 1 << 20}
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 && stderr.Len() == 0 {
		return nil, nil // Git uses status 1 when there is no common ancestor.
	}
	if err != nil {
		return nil, fmt.Errorf("find Git merge base: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	if stdout.overflow {
		return nil, errors.New("merge base output exceeds the Git review limit")
	}
	return strings.Fields(stdout.String()), nil
}

func gitLogChanges(out []byte) ([]BranchChange, error) {
	var changes []BranchChange
	for len(out) > 0 {
		status, rest, ok := bytes.Cut(out, []byte{0})
		if !ok || len(status) == 0 {
			return nil, errors.New("could not read a branch change from Git")
		}
		first, rest, ok := bytes.Cut(rest, []byte{0})
		if !ok || len(first) == 0 {
			return nil, errors.New("could not read the branch change path from Git")
		}
		change := BranchChange{Code: string(status[:1]), Path: string(first)}
		if change.Code == "R" || change.Code == "C" {
			var next []byte
			next, rest, ok = bytes.Cut(rest, []byte{0})
			if !ok || len(next) == 0 {
				return nil, errors.New("could not read the destination path from Git")
			}
			change.OriginalPath, change.Path = change.Path, string(next)
		}
		changes = append(changes, change)
		out = rest
	}
	return changes, nil
}
