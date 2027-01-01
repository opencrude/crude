package gitrepo

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"crude/workspace/fileio"
)

// UndoKind classifies a completed reflog operation, not a particular command line.
type UndoKind string

const (
	// UndoCommit covers normal and initial commits.
	UndoCommit UndoKind = "commit"
	// UndoAmend replaces a commit.
	UndoAmend UndoKind = "amend"
	// UndoRebase includes a complete interactive or non-interactive rebase.
	UndoRebase UndoKind = "rebase"
	// UndoPull includes a pull that used rebase.
	UndoPull UndoKind = "pull"
	// UndoMerge includes fast-forward merges.
	UndoMerge UndoKind = "merge"
	// UndoPick represents a contiguous cherry-pick sequence.
	UndoPick UndoKind = "cherry-pick"
	// UndoReset records a branch move.
	UndoReset UndoKind = "reset"
	// UndoCheckout records a switch between branches, including identical tips.
	UndoCheckout UndoKind = "checkout"
	// UndoRevert records a revert sequence.
	UndoRevert UndoKind = "revert"
	// UndoRestore is a previously completed undo.
	UndoRestore UndoKind = "undo"
	// UndoOther is an unclassified change of tip.
	UndoOther UndoKind = "other"
)

// UndoAction names the exact before and after commits of an operation. A
// missing preimage is still visible, but cannot authorize a restoration.
type UndoAction struct {
	Undoes, UndoneBy                          string
	ID                                        string
	Kind                                      UndoKind
	Branch, PreviousBranch, Old, New, Subject string
	When                                      time.Time
	Added, Removed                            int
	Available                                 bool
}

// UndoPage is a newest-first page. Next is zero at the end.
type UndoPage struct {
	Entries []UndoAction
	Next    int
}

// UndoCommitInfo is one changed commit with publication evidence from
// the remote-tracking branches already fetched into the repository.
type UndoCommitInfo struct {
	Hash, Subject string
	Published     bool
}

// UndoPreview binds the selected action to the *current* branch, files and
// index. Leaving and Returning refer to the current tip, not the historic one.
type UndoPreview struct {
	RepositoryRoot, Branch, Head, Target, TargetBranch, RecoveryBranch, Token string
	Leaving, Returning                                                        []UndoCommitInfo
	Blockers                                                                  []string
	AutoStash                                                                 bool
}

// UndoResult keeps the recovery coordinates even if restoring local edits fails.
type UndoResult struct {
	Branch, Head, RecoveryBranch, Stash string
	Redo                                UndoAction
}

var (
	// ErrUndoStale marks a changed review, branch, checkout or reflog.
	ErrUndoStale = errors.New("the branch or files changed. Review the action again")
	// ErrUndoUnavailable indicates missing objects, unsupported history or an invalid page.
	ErrUndoUnavailable = errors.New("cannot restore that point. Check the branch and its history")
	// ErrUndoBlocked means local files overlap a proposed change.
	ErrUndoBlocked = errors.New("local changes block this restore. Save or move them first")
	// ErrUndoStashed indicates edits saved in the returned stash, not fully reapplied.
	ErrUndoStashed = errors.New("your edits are in a stash. Open Manage stashes to restore them")
)

type undoRecord struct {
	old, next, message, actor string
	at                        int64
}

// Git's formatted log -g omits the old object, and disappears entirely for
// an expired object. Read both IDs from the worktree-specific files instead.
func readUndoLog(ctx context.Context, path string) ([]undoRecord, error) {
	raw, err := fileio.ReadRegularNoFollow(ctx, path, gitComparisonLimit)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var records []undoRecord
	for line := range bytes.SplitSeq(raw, []byte{'\n'}) {
		if len(line) == 0 {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		meta, message, _ := strings.Cut(string(line), "\t")
		old, rest, _ := strings.Cut(meta, " ")
		next, rest, _ := strings.Cut(rest, " ")
		end := strings.LastIndex(rest, "> ")
		if end < 0 || !gitLogHash(old) || !gitLogHash(next) {
			return nil, ErrUndoUnavailable
		}
		timestamp, _, ok := strings.Cut(rest[end+2:], " ")
		at, err := strconv.ParseInt(timestamp, 10, 64)
		if err != nil || !ok {
			return nil, ErrUndoUnavailable
		}
		records = append(records, undoRecord{old, next, message, rest[:end+1], at})
	}
	slices.Reverse(records)
	return records, nil
}

func undoKind(message string) UndoKind {
	verb, _, _ := strings.Cut(message, ":")
	word, _, _ := strings.Cut(verb, " ")
	switch word {
	case "checkout", "switch":
		return UndoCheckout
	case "pull":
		return UndoPull
	case "rebase", "rebase-i":
		return UndoRebase
	case "merge":
		return UndoMerge
	case "reset":
		return UndoReset
	case "cherry-pick":
		return UndoPick
	case "revert":
		return UndoRevert
	case "commit":
		if verb == "commit (amend)" {
			return UndoAmend
		}
		if verb == "commit (merge)" {
			return UndoMerge
		}
		return UndoCommit
	case "Crude":
		if verb == "Crude undo" {
			return UndoRestore
		}
	}
	return UndoOther
}

// Walk backwards across checkout boundaries to recover the branch of each
// HEAD operation. Branch reflogs already collapse rebase picks into one row.
func groupUndo(records []undoRecord, branch string, head bool) []UndoAction {
	var rows []UndoAction
	for i := 0; i < len(records); i++ {
		r := records[i]
		kind := undoKind(r.message)
		var undoes string
		if text, ok := strings.CutPrefix(r.message, "Crude undo: "); ok {
			id, rest, _ := strings.Cut(text, " ")
			if len(id) == 64 && gitLogHash(id) {
				undoes = id
				if strings.HasPrefix(rest, "checkout: moving from ") {
					kind = UndoCheckout
					r.message = rest
				}
			}
		}
		a := UndoAction{Undoes: undoes, Kind: kind, Branch: branch, Old: r.old, New: r.next, When: time.Unix(r.at, 0).UTC(), Subject: r.message}
		switch kind {
		case UndoCheckout:
			names, ok := strings.CutPrefix(r.message, "checkout: moving from ")
			from, to, pair := strings.Cut(names, " to ")
			if !ok || !pair {
				continue
			}
			a.Branch = to
			a.PreviousBranch = from
			branch = from
		case UndoRebase, UndoPull:
			if head && strings.Contains(r.message, " (finish):") {
				start := i + 1
				for start < len(records) && !strings.Contains(records[start].message, " (start):") && undoKind(records[start].message) != UndoCheckout {
					start++
				}
				if start == len(records) || !strings.Contains(records[start].message, " (start):") {
					continue
				}
				a.Old = records[start].old
				i = start
			} else if head && strings.Contains(r.message, " (") && strings.Contains(r.message, "):") {
				continue
			}
		case UndoPick, UndoRevert:
			// Reflogs have no transaction ID. Group only an uninterrupted chain
			// from the same actor within a short interval, never by title alone.
			for i+1 < len(records) {
				older := records[i+1]
				if undoKind(older.message) != kind || older.next != a.Old || older.actor != r.actor || records[i].at-older.at > 5 || older.at > records[i].at {
					break
				}
				a.Old = older.old
				i++
			}
		}
		if a.Old == a.New && (kind != UndoCheckout || a.PreviousBranch == a.Branch) {
			continue
		}
		if isZeroGitHash(a.Old) && kind != UndoCommit {
			continue
		}
		if isZeroGitHash(a.New) {
			continue
		}
		rows = append(rows, a)
	}
	return rows
}

func (s *Service) undoHistory(ctx context.Context, root, branch string) ([]UndoAction, error) {
	admin, err := gitRebaseAdmin(ctx, root)
	if err != nil {
		return nil, err
	}
	h, err := readUndoLog(ctx, filepath.Join(admin, "logs", "HEAD"))
	if err != nil {
		return nil, err
	}
	rows := groupUndo(h, branch, true)
	if branch != "" {
		if !validGitRefActionName("refs/heads/", branch) {
			return nil, ErrUndoUnavailable
		}
		path, err := gitNative(ctx, root, nil, nil, "rev-parse", "--path-format=absolute", "--git-path", "logs/refs/heads/"+branch)
		if err != nil {
			return nil, err
		}
		log, err := readUndoLog(ctx, filepath.FromSlash(strings.TrimSuffix(string(path), "\n")))
		if err != nil {
			return nil, err
		}
		type key struct {
			before, after string
			at            int64
		}
		seen := map[key]int{}
		for _, row := range rows {
			if row.Branch == branch && row.Kind != UndoCheckout {
				seen[key{row.Old, row.New, row.When.Unix()}]++
			}
		}
		for _, row := range groupUndo(log, branch, false) {
			k := key{row.Old, row.New, row.When.Unix()}
			if seen[k] > 0 {
				seen[k]--
				continue
			}
			rows = append(rows, row)
		}
	}
	slices.SortStableFunc(rows, func(a, b UndoAction) int { return b.When.Compare(a.When) })
	// Count duplicate transitions from the oldest, so appending a new entry
	// never renumbers an earlier one. Unlike review tokens, these links must
	// survive restarting the core.
	duplicates := map[string]int{}
	byID := map[string]int{}
	for i := len(rows) - 1; i >= 0; i-- {
		a := &rows[i]
		key := gitReviewDigest(admin, a.Branch, a.PreviousBranch, a.Old, a.New, a.Subject, a.Undoes, strconv.FormatInt(a.When.Unix(), 10))
		a.ID = gitReviewDigest(key, strconv.Itoa(duplicates[key]))
		duplicates[key]++
		byID[a.ID] = i
	}
	for i := range rows {
		a := &rows[i]
		if j, ok := byID[a.Undoes]; ok && j != i && rows[j].Old == a.New && rows[j].UndoneBy == "" {
			rows[j].UndoneBy = a.ID
		}
	}
	return rows, nil
}

// UndoActions reports recent Git actions, including entries whose old commit
// has expired. Count only the requested page, never the entire history.
func (s *Service) UndoActions(ctx context.Context, offset, limit int) (UndoPage, error) {
	var p UndoPage
	if offset < 0 || limit < 1 || limit > 100 {
		return p, ErrUndoUnavailable
	}
	if err := s.lock(ctx); err != nil {
		return p, err
	}
	defer s.unlock()
	root, err := s.gitNativeRoot(ctx)
	if err != nil {
		return p, err
	}
	branch, _, ok := readGitWorktreeBranch(root)
	if !ok {
		return p, ErrUndoUnavailable
	}
	if strings.HasPrefix(branch, "detached@") {
		branch = ""
	}
	rows, err := s.undoHistory(ctx, root, branch)
	if err != nil {
		return p, err
	}
	if offset >= len(rows) {
		return p, nil
	}
	end := min(len(rows), offset+limit)
	if end < len(rows) {
		p.Next = end
	}
	p.Entries = slices.Clone(rows[offset:end])
	var ids strings.Builder
	for _, a := range p.Entries {
		ids.WriteString(a.Old + "\n" + a.New + "\n")
	}
	out, err := gitNative(ctx, root, []byte(ids.String()), nil, "--no-replace-objects", "cat-file", "--batch-check=%(objectname) %(objecttype)")
	if err != nil {
		return UndoPage{}, err
	}
	exists := map[string]bool{}
	for line := range strings.SplitSeq(string(out), "\n") {
		if id, ok := strings.CutSuffix(line, " commit"); ok {
			exists[id] = true
		}
	}
	// The common case is a page of one-parent commits. One parent query
	// answers every such count; only nontrivial moves need an ancestry walk.
	parent := map[string]string{}
	if len(exists) > 0 {
		var input strings.Builder
		for id := range exists {
			input.WriteString(id + "\n")
		}
		graph, err := gitNative(ctx, root, []byte(input.String()), nil, "--no-replace-objects", "rev-list", "--parents", "--no-walk=unsorted", "--stdin")
		if err != nil {
			return UndoPage{}, err
		}
		for line := range strings.SplitSeq(string(graph), "\n") {
			if f := strings.Fields(line); len(f) == 2 {
				parent[f[0]] = f[1]
			}
		}
	}
	for i := range p.Entries {
		a := &p.Entries[i]
		a.Available = exists[a.Old]
		if !a.Available {
			if isZeroGitHash(a.Old) && exists[a.New] {
				a.Added = 1
			}
			continue
		}
		if !exists[a.New] || a.New == a.Old {
			continue
		}
		if parent[a.New] == a.Old {
			a.Added = 1
			continue
		}
		if parent[a.Old] == a.New {
			a.Removed = 1
			continue
		}
		counts, e := gitRebaseNative(ctx, root, nil, "rev-list", "--count", "--left-right", a.Old+"..."+a.New, "--")
		if e != nil {
			return UndoPage{}, e
		}
		if _, e = fmt.Sscan(string(counts), &a.Removed, &a.Added); e != nil {
			return UndoPage{}, e
		}
	}
	return p, ctx.Err()
}

// PreviewUndo reviews the complete move back to an entry, including every
// later change on this branch. A checkout returns to the previous branch;
// it never rewrites that branch to an old revision.
func (s *Service) PreviewUndo(ctx context.Context, a UndoAction, autoStash bool) (UndoPreview, error) {
	if err := s.lock(ctx); err != nil {
		return UndoPreview{}, err
	}
	defer s.unlock()
	return s.planUndo(ctx, a, autoStash)
}

func (s *Service) planUndo(ctx context.Context, a UndoAction, autoStash bool) (UndoPreview, error) {
	var p UndoPreview
	r, err := s.undoState(ctx)
	if err != nil {
		return p, errors.Join(ErrUndoUnavailable, err)
	}
	if a.ID == "" || a.Branch != r.branch {
		return p, ErrUndoStale
	}
	rows, err := s.undoHistory(ctx, r.root, r.branch)
	if err != nil {
		return p, err
	}
	i := slices.IndexFunc(rows, func(row UndoAction) bool { return row.ID == a.ID })
	if i < 0 {
		return p, ErrUndoStale
	}
	entry := rows[i]
	if a.Old != entry.Old || a.New != entry.New || a.Kind != entry.Kind || a.PreviousBranch != entry.PreviousBranch {
		return p, ErrUndoStale
	}
	if isZeroGitHash(entry.Old) {
		return p, ErrUndoUnavailable
	}
	if id, err := gitLogResolve(ctx, r.root, entry.Old); err != nil || id != entry.Old {
		return p, errors.Join(ErrUndoUnavailable, err)
	}
	p = UndoPreview{RepositoryRoot: r.root, Branch: r.branch, Head: r.head, Target: entry.Old, TargetBranch: r.branch, AutoStash: autoStash}
	if entry.Kind == UndoCheckout {
		name := entry.PreviousBranch
		if !validGitRefActionName("refs/heads/", name) || name == r.branch || strings.HasPrefix(name, "-") {
			return p, ErrUndoUnavailable
		}
		if id, err := gitLogResolve(ctx, r.root, "refs/heads/"+name); err != nil || id != entry.Old {
			return p, errors.Join(ErrUndoStale, err)
		}
		trees, err := listGitWorktrees(ctx, r.root)
		if err != nil {
			return p, err
		}
		for _, w := range trees {
			if w.Branch == name {
				return p, ErrUndoBlocked
			}
		}
		p.TargetBranch = name
	} else if r.head == entry.Old {
		return p, ErrUndoUnavailable
	}
	p.Leaving, err = undoRange(ctx, r.root, r.head, p.Target)
	if err != nil {
		return p, err
	}
	p.Returning, err = undoRange(ctx, r.root, p.Target, r.head)
	if err != nil {
		return p, err
	}
	p.RecoveryBranch, _, err = rewriteRecovery(ctx, r.root, "undo", r.head, r.branch)
	if err != nil {
		return p, err
	}
	blockers, ignored, err := undoBlockers(ctx, r.root, r.head, p.Target)
	if err != nil {
		return p, err
	}
	p.Blockers = blockers
	if len(blockers) > 0 && (!autoStash || ignored) {
		return p, nil
	}
	var changes string
	if autoStash {
		changes, err = s.switchChangesToken(ctx, nil)
		if err != nil {
			return p, err
		}
	}
	raw, _ := json.Marshal(p)
	p.Token = gitReviewDigest(s.sourceID, entry.ID, r.stamp, changes, string(raw))
	return p, nil
}

// A directory-to-file change can collide with an untracked descendant, or
// with a local file that would have to become a directory. Ignored files
// cannot be saved by --include-untracked, so they always block the move.
func undoBlockers(ctx context.Context, root, from, to string) ([]string, bool, error) {
	diff, err := gitRebaseNative(ctx, root, nil, "diff-tree", "-r", "--no-renames", "--name-only", "-z", from, to, "--")
	if err != nil {
		return nil, false, err
	}
	if len(diff) == 0 {
		return nil, false, nil
	}
	changed := strings.Split(strings.TrimSuffix(string(diff), "\x00"), "\x00")
	slices.Sort(changed)
	out, err := gitRebaseNative(ctx, root, nil, "status", "--porcelain=v1", "-z", "--no-renames", "--untracked-files=all", "--ignored=matching", "--ignore-submodules=dirty")
	if err != nil {
		return nil, false, err
	}
	var blocked []string
	ignored := false
	for row := range strings.SplitSeq(string(out), "\x00") {
		if row == "" {
			continue
		}
		if len(row) < 4 {
			return nil, false, ErrUndoUnavailable
		}
		path := strings.TrimSuffix(row[3:], "/")
		index, _ := slices.BinarySearch(changed, path+"/")
		hit := index < len(changed) && strings.HasPrefix(changed[index], path+"/")
		for part := path; !hit; {
			_, hit = slices.BinarySearch(changed, part)
			i := strings.LastIndexByte(part, '/')
			if i < 0 {
				break
			}
			part = part[:i]
		}
		if hit {
			blocked = append(blocked, path)
			ignored = ignored || strings.HasPrefix(row, "!! ")
		}
	}
	slices.Sort(blocked)
	return slices.Compact(blocked), ignored, nil
}

// ApplyUndo returns the exact recovery branch and stash. Stash application
// never drops the retained backup, even when staging cannot be reproduced.
func (s *Service) ApplyUndo(ctx context.Context, a UndoAction, autoStash bool, token string) (UndoResult, error) {
	var result UndoResult
	release, err := s.lockBranchSwitch(ctx)
	if err != nil {
		return result, err
	}
	defer release()
	p, err := s.planUndo(ctx, a, autoStash)
	if err != nil {
		return result, err
	}
	if p.Token == "" {
		return result, fmt.Errorf("%w: %q", ErrUndoBlocked, p.Blockers)
	}
	if token != p.Token {
		return result, ErrUndoStale
	}
	root := p.RepositoryRoot
	name, backup, err := rewriteRecovery(ctx, root, "undo", p.Head, p.Branch)
	if err != nil {
		return result, err
	}
	if name != p.RecoveryBranch {
		return result, ErrUndoStale
	}
	txn := "verify refs/heads/" + p.Branch + "\x00" + p.Head + "\x00" + backup
	if _, err = gitNative(ctx, root, []byte(txn), nil, "update-ref", "--no-deref", "--stdin", "-z"); err != nil {
		return result, errors.Join(ErrUndoStale, err)
	}
	result = UndoResult{Branch: p.Branch, Head: p.Head, RecoveryBranch: name}
	if autoStash {
		status, e := ReadStatus(ctx, root)
		if e != nil {
			return result, e
		}
		if len(status) > 0 {
			label := "Crude undo " + rand.Text()
			if _, e = execRemoteAtRoot(ctx, root, nil, "stash", "push", "--include-untracked", "--message="+label, "--"); e != nil {
				return result, e
			}
			list, e := readGitStashes(ctx, root)
			if e != nil || len(list) == 0 || !strings.HasSuffix(list[0].Subject, ": "+label) {
				return result, errors.Join(ErrUndoStashed, e)
			}
			result.Stash = list[0].Hash
			status, e = ReadStatus(ctx, root)
			if e != nil || len(status) != 0 {
				return result, errors.Join(ErrUndoStashed, e)
			}
		}
	}
	err = moveUndo(ctx, p, a.ID)
	if err == nil {
		result.Head = p.Target
		result.Branch = p.TargetBranch
	}
	if result.Stash != "" {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), gitSwitchCleanupTimeout)
		defer cancel()
		plan := BranchSwitch{SourceID: s.sourceID, To: result.Branch, Tip: result.Head}
		if e := s.restoreSwitchChanges(cleanup, plan, result.Stash); e != nil {
			err = errors.Join(err, ErrUndoStashed, e)
		}
	}
	if result.Head == p.Target && result.Branch == p.TargetBranch {
		rows, e := s.undoHistory(ctx, root, result.Branch)
		if e != nil {
			return result, errors.Join(err, e)
		}
		for _, row := range rows {
			if row.Undoes == a.ID && row.Old == p.Head && row.New == p.Target && row.Branch == p.TargetBranch && (row.Kind == UndoRestore || row.Kind == UndoCheckout) {
				result.Redo = row
				result.Redo.Available = true
				result.Redo.Added = len(p.Returning)
				result.Redo.Removed = len(p.Leaving)
				break
			}
		}
		if result.Redo.ID == "" {
			err = errors.Join(err, ErrUndoUnavailable)
		}
	}
	return result, err
}

func moveUndo(ctx context.Context, p UndoPreview, id string) error {
	root := p.RepositoryRoot
	branch, _, ok := readGitWorktreeBranch(root)
	if !ok || branch != p.Branch {
		return ErrUndoStale
	}
	if tip, e := gitLogResolve(ctx, root, "HEAD"); e != nil || tip != p.Head {
		return errors.Join(ErrUndoStale, e)
	}
	if p.TargetBranch != p.Branch {
		if tip, e := gitLogResolve(ctx, root, "refs/heads/"+p.TargetBranch); e != nil || tip != p.Target {
			return errors.Join(ErrUndoStale, e)
		}
		_, err := execRemoteAtRoot(ctx, root, []string{"GIT_REFLOG_ACTION=Crude undo: " + id + " checkout: moving from " + p.Branch + " to " + p.TargetBranch}, "switch", "--no-guess", "--no-overwrite-ignore", "--no-recurse-submodules", "--", p.TargetBranch)
		return err
	}
	// read-tree's two-tree merge preserves unrelated *staged* edits, unlike a
	// reset which can silently unstage them. Publish the exact ref with a lease.
	if _, err := execRemoteAtRoot(ctx, root, nil, "read-tree", "-m", "-u", p.Head, p.Target); err != nil {
		return err
	}
	_, err := execRemoteAtRoot(ctx, root, nil, "update-ref", "--no-deref", "--create-reflog", "-m", "Crude undo: "+id, "refs/heads/"+p.Branch, p.Target, p.Head)
	if err == nil {
		return nil
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), gitSwitchCleanupTimeout)
	defer cancel()
	now, e := gitLogResolve(cleanup, root, "HEAD")
	if e != nil {
		return errors.Join(err, e)
	}
	if now == p.Target {
		return nil
	}
	if now == p.Head {
		_, e = execRemoteAtRoot(cleanup, root, nil, "read-tree", "-m", "-u", p.Target, p.Head)
	}
	return errors.Join(err, e)
}

// LostCommits lists commits reachable from reflogs but no longer from a ref.
// A dropped stash may have lost its only reflog; only an explicit deep scan
// asks Git to walk unreachable objects. Use CreateBranch on a returned hash.
func (s *Service) LostCommits(ctx context.Context, offset, limit int, deep bool) (LogPage, error) {
	var p LogPage
	if offset < 0 || limit < 1 || limit > 100 {
		return p, ErrUndoUnavailable
	}
	if err := s.lock(ctx); err != nil {
		return p, err
	}
	defer s.unlock()
	root, err := s.gitNativeRoot(ctx)
	if err != nil {
		return p, err
	}
	p.RepositoryRoot = root
	if !deep {
		p.Entries, p.HasMore, err = gitLogRead(ctx, root, limit, "--skip="+strconv.Itoa(offset), "--reflog", "--not", "--all", "--")
	} else {
		var ids []string
		err = walkLog(ctx, root, []string{"fsck", "--no-progress", "--no-reflogs", "--unreachable"}, nil, func(scan *bufio.Scanner) (bool, error) {
			skip := offset
			for scan.Scan() {
				if ctx.Err() != nil {
					return false, ctx.Err()
				}
				id, ok := strings.CutPrefix(scan.Text(), "unreachable commit ")
				if !ok {
					continue
				}
				if !gitLogHash(id) {
					return false, ErrUndoUnavailable
				}
				if skip > 0 {
					skip--
					continue
				}
				if len(ids) == limit {
					p.HasMore = true
					return true, nil
				}
				ids = append(ids, id)
			}
			return false, scan.Err()
		})
		if err == nil && len(ids) > 0 {
			p.Entries, _, err = gitLogRead(ctx, root, limit, append(append([]string{"--no-walk=unsorted"}, ids...), "--")...)
		}
	}
	if err != nil {
		return LogPage{}, err
	}
	if p.HasMore {
		p.NextOffset = offset + len(p.Entries)
	}
	return p, ctx.Err()
}

type undoState struct{ root, branch, head, stamp string }

func (s *Service) undoState(ctx context.Context) (undoState, error) {
	var r undoState
	root, err := s.gitNativeRoot(ctx)
	if err != nil {
		return r, err
	}
	repo, _, err := s.open()
	if err != nil {
		return r, err
	}
	defer closeGitRepository(repo)
	if err = checkCommitOperation(repo); err != nil {
		return r, err
	}
	ref, err := repo.Head()
	if err != nil || !ref.Name().IsBranch() {
		return r, ErrUndoUnavailable
	}
	r.root, r.branch, r.head = root, ref.Name().Short(), ref.Hash().String()
	if !validGitRefActionName("refs/heads/", r.branch) {
		return r, ErrUndoUnavailable
	}
	if err = checkHistoryDepth(ctx, root); err != nil {
		return r, err
	}
	index, err := gitNative(ctx, root, nil, nil, "ls-files", "--stage", "-v", "-z")
	if err != nil {
		return r, err
	}
	for item := range strings.SplitSeq(string(index), "\x00") {
		if item == "" {
			continue
		}
		header, _, ok := strings.Cut(item, "\t")
		if !ok || !strings.HasPrefix(header, "H ") || !strings.HasSuffix(header, " 0") {
			return r, ErrUndoUnavailable
		}
	}
	diff, err := gitNative(ctx, root, nil, nil, "diff", "--no-ext-diff", "--no-textconv", "--binary", "--full-index", "--ignore-submodules=dirty", "--")
	if err != nil {
		return r, err
	}
	config, err := gitNative(ctx, root, nil, nil, "config", "--includes", "--null", "--list")
	if err != nil {
		return r, err
	}
	r.stamp = gitReviewDigest(string(index), string(diff), string(config))
	return r, nil
}

// ErrShallowHistory distinguishes incomplete ancestry from an empty range.
var ErrShallowHistory = errors.New("some history is missing. Fetch full history first")

func checkHistoryDepth(ctx context.Context, root string) error {
	out, err := gitNative(ctx, root, nil, nil, "rev-parse", "--is-shallow-repository")
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(out)) != "false" {
		return ErrShallowHistory
	}
	return nil
}

func undoRange(ctx context.Context, root, from, exclude string) ([]UndoCommitInfo, error) {
	entries, more, err := gitLogRead(ctx, root, rewordLimit, from, "^"+exclude, "--")
	if err != nil {
		return nil, err
	}
	if more {
		return nil, ErrUndoUnavailable
	}
	if len(entries) == 0 {
		return nil, nil
	}
	out, err := gitNative(ctx, root, nil, nil, "rev-list", from, "^"+exclude, "--not", "--remotes", "--")
	if err != nil {
		return nil, err
	}
	local := map[string]bool{}
	for id := range strings.FieldsSeq(string(out)) {
		local[id] = true
	}
	rows := make([]UndoCommitInfo, len(entries))
	for i, entry := range entries {
		rows[i] = UndoCommitInfo{Hash: entry.Hash, Subject: entry.Subject, Published: !local[entry.Hash]}
	}
	return rows, nil
}
