package gitrepo

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"crude/internal/buildinfo"
	"crude/workspace/commandrun"
	"crude/workspace/fileio"
)

// BisectStart pins both ends of a search to full commit IDs. Paths are
// literal repository-relative files or folders, never user-supplied pathspecs.
type BisectStart struct {
	Bad         string
	Good, Paths []string
	OldNew      bool
}

// BisectMark describes the test result independently of Git's display terms.
type BisectMark string

const (
	// BisectGood excludes the commit and its ancestors.
	BisectGood BisectMark = "good"
	// BisectBad narrows the search to this commit and its ancestors.
	BisectBad BisectMark = "bad"
	// BisectSkip records a commit that cannot be tested.
	BisectSkip BisectMark = "skip"
)

// BisectEntry identifies one observed result, including the initial endpoints.
type BisectEntry struct {
	Mark    BisectMark
	Commit  CommitSummary
	Initial bool
}

// BisectState is reconstructed from the registered checkout and Git's log.
// A completed search has either FirstBad or Candidates (after skipped tests).
type BisectState struct {
	Problem                                      string // a search that can be retired but cannot continue
	Path, Branch, Head, GoodTerm, BadTerm, Token string
	Current                                      LogEntry
	CommitsLeft, StepsLeft                       int
	Marks                                        []BisectEntry
	Skipped, Candidates                          []string
	FirstBad                                     *LogEntry
	Done, Dirty, Missing                         bool
}

// BisectCommand is a single authorized process, not a shell command. Env is
// the complete environment the caller wants the process to receive.
type BisectCommand struct {
	Argv, Env   []string
	Timeout     time.Duration
	OutputLimit int
}

// BisectStep retains bounded output and the resulting state, also on failure.
type BisectStep struct {
	State     BisectState
	Output    []byte
	Truncated bool
	ExitCode  int
	Mark      BisectMark
}

var (
	// ErrBisectBusy means the search already exists or a step is in progress.
	ErrBisectBusy = errors.New("a search is already active. Resume it from Repository actions")
	// ErrBisectMissing reports an absent linked checkout.
	ErrBisectMissing = errors.New("no test worktree was found. Start a search from a working commit in History")
	// ErrBisectMoved indicates that the source branch or a tested checkout moved.
	ErrBisectMoved = errors.New("the branch or test checkout moved. Review the search before continuing")
	// ErrBisectRange reports invalid endpoints, ancestry or a path with no changes.
	ErrBisectRange = errors.New("select a working commit and a later failing commit on the same line of history")
	// ErrBisectStale indicates a stale mark or unverified registration.
	ErrBisectStale = errors.New("the search changed. Refresh the search")
	// ErrBisectDirty prevents losing local changes in the testing checkout.
	ErrBisectDirty = errors.New("the test worktree has local edits. Move or save them first")
	// ErrBisectDone means Git has already returned an answer or candidate range.
	ErrBisectDone = errors.New("the search has finished. Review the result")
	// ErrBisectCommand means no verdict was recorded for the program.
	ErrBisectCommand = errors.New("the test stopped without an answer. Check the program and its exit code")
)

// The lock reason keeps the initial selection with Git's registration. The
// log and per-worktree refs, not a second mutable journal, own all marks.
const bisectLock = "crude-bisect-v1:"

type bisectOwner struct {
	Source, Branch, Head, Identity string
	Start                          BisectStart
}
type bisectView struct {
	root, common, path, admin, reason string
	owner                             bisectOwner
	info                              os.FileInfo
	state                             BisectState
}

func (s *Service) bisectView(ctx context.Context) (bisectView, error) {
	var v bisectView
	root, err := s.gitNativeRoot(ctx)
	if err != nil {
		return v, err
	}
	v.root = root
	raw, err := gitNative(ctx, root, nil, nil, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return v, err
	}
	v.common, err = filepath.EvalSymlinks(filepath.FromSlash(strings.TrimSuffix(string(raw), "\n")))
	if err != nil {
		return v, err
	}
	home, err := buildinfo.Home()
	if err != nil {
		return v, err
	}
	v.path = filepath.Join(home, buildinfo.DataDir(), "bisect", gitReviewDigest(v.common, root)[:24])
	v.state.Path = v.path
	if gitPathContains(root, v.path) || gitPathContains(v.path, root) {
		return v, ErrBisectStale
	}
	return v, nil
}

// Use a checkout-specific lane. A slow test process must not hold the user's
// repository gate, block status reads or allow a simultaneous forced removal.
func (s *Service) beginBisect(ctx context.Context) (bisectView, func(), error) {
	v, err := s.bisectView(ctx)
	if err != nil {
		return v, nil, err
	}
	child := s.exactRepository(v.path, false)
	select {
	case child.remote <- struct{}{}:
		return v, child.unlockRemote, nil
	default:
		return v, nil, ErrBisectBusy
	}
}

func (in BisectStart) terms() (string, string) {
	if in.OldNew {
		return "old", "new"
	}
	return "good", "bad"
}
func (in BisectStart) paths() []string {
	paths := make([]string, 0, len(in.Paths)+1)
	paths = append(paths, "--")
	for _, name := range in.Paths {
		paths = append(paths, ":(literal)"+name)
	}
	return paths
}
func (in BisectStart) args() []string {
	good, bad := in.terms()
	args := []string{"--term-new=" + bad, "--term-old=" + good, in.Bad}
	args = append(args, in.Good...)
	return append(args, in.paths()...)
}

func validateBisect(ctx context.Context, root string, in BisectStart) error {
	if len(in.Good) == 0 || len(in.Good) > 64 || len(in.Paths) > 128 || !gitLogHash(in.Bad) {
		return ErrBisectRange
	}
	if err := checkHistoryDepth(ctx, root); err != nil {
		return err
	}
	for _, path := range in.Paths {
		if name, e := gitReviewPath(root, path, ""); e != nil || name != path || strings.ContainsAny(path, "\r\n") {
			return ErrBisectRange
		}
	}
	seen := map[string]bool{in.Bad: true}
	for _, good := range in.Good {
		if !gitLogHash(good) || seen[good] {
			return ErrBisectRange
		}
		seen[good] = true
		if _, err := gitNative(ctx, root, nil, nil, "--no-replace-objects", "merge-base", "--is-ancestor", good, in.Bad); err != nil {
			return errors.Join(ErrBisectRange, err)
		}
	}
	for id := range seen {
		if tip, e := gitLogResolve(ctx, root, id); e != nil || tip != id {
			return errors.Join(ErrBisectRange, e)
		}
	}
	_, _, err := bisectProgress(ctx, root, in.Bad, in.Good, in.paths())
	return err
}

func bisectProgress(ctx context.Context, root, bad string, good, paths []string) (int, int, error) {
	args := []string{"rev-list", "--bisect-vars", bad}
	for _, id := range good {
		args = append(args, "^"+id)
	}
	out, err := gitRebaseNative(ctx, root, nil, append(args, paths...)...)
	if err != nil {
		return 0, 0, errors.Join(ErrBisectRange, err)
	}
	values := map[string]int{}
	for field := range strings.Lines(string(out)) {
		key, value, ok := strings.Cut(strings.TrimSpace(field), "=")
		if n, e := strconv.Atoi(value); ok && e == nil {
			values[key] = n
		}
	}
	if values["bisect_all"] < 1 {
		return 0, 0, ErrBisectRange
	}
	return values["bisect_nr"], values["bisect_steps"], nil
}

// StartBisect creates one isolated detached checkout. Git runs its own hooks
// and conversion filters; no command checks out a commit in the source tree.
func (s *Service) StartBisect(ctx context.Context, in BisectStart) (BisectState, error) {
	v, release, err := s.beginBisect(ctx)
	if err != nil {
		return v.state, err
	}
	defer release()
	if err = validateBisect(ctx, v.root, in); err != nil {
		return v.state, err
	}
	branch, _, ok := readGitWorktreeBranch(v.root)
	if !ok || !validGitRefActionName("refs/heads/", branch) || strings.HasPrefix(branch, "detached@") {
		return v.state, ErrBisectMoved
	}
	head, err := gitLogResolve(ctx, v.root, "refs/heads/"+branch)
	if err != nil {
		return v.state, errors.Join(ErrBisectMoved, err)
	}
	if _, err = os.Lstat(v.path); !errors.Is(err, os.ErrNotExist) {
		return v.state, ErrBisectBusy
	}
	parent := filepath.Dir(v.path)
	if err = os.MkdirAll(parent, 0700); err != nil {
		return v.state, err
	}
	if real, e := filepath.EvalSymlinks(parent); e != nil || !gitSamePath(real, parent) {
		return v.state, ErrBisectStale
	}
	if err = checkGitAdministration(ctx, v.root, []string{v.path}); err != nil {
		return v.state, err
	}
	rows, err := listGitWorktrees(ctx, v.root)
	if err != nil {
		return v.state, err
	}
	for _, row := range rows {
		if gitSamePath(row.Path, v.path) {
			return v.state, ErrBisectBusy
		}
	}
	v.owner = bisectOwner{Source: v.root, Branch: branch, Head: head, Start: in}
	if data, _ := json.Marshal(v.owner); len(data) > 12<<10 {
		return v.state, ErrBisectRange
	}
	sourceAdmin, err := gitRebaseAdmin(ctx, v.root)
	if err != nil {
		return v.state, err
	}
	env := []string{"GIT_DIR=" + sourceAdmin, "GIT_WORK_TREE=" + v.root, "GIT_NO_REPLACE_OBJECTS=1"}
	if _, err = execRemoteAtRoot(ctx, v.root, env, "worktree", "add", "--detach", "--", v.path, in.Bad); err != nil {
		return v.state, errors.Join(ErrBisectRange, err)
	}
	created := true
	defer func() {
		if created {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), gitSwitchCleanupTimeout)
			defer cancel()
			_, _ = gitNative(cleanup, v.root, nil, nil, "worktree", "remove", "--", v.path)
		}
	}()
	v.owner.Identity, err = fileio.DirectoryIdentity(v.path)
	if err != nil {
		return v.state, err
	}
	data, _ := json.Marshal(v.owner)
	v.reason = bisectLock + base64.RawURLEncoding.EncodeToString(data)
	if _, err = gitNative(ctx, v.root, nil, nil, "worktree", "lock", "--reason", v.reason, "--", v.path); err != nil {
		return v.state, err
	}
	created = false
	if err = v.registration(ctx); err != nil {
		return v.state, err
	}
	args := append([]string{"bisect", "start"}, in.args()...)
	return v.run(ctx, args...)
}

// registration checks both directions of the gitfile mapping and the
// original directory identity before a test, switch or removal.
func (v *bisectView) registration(ctx context.Context) error {
	info, err := os.Lstat(v.path)
	missing := errors.Is(err, os.ErrNotExist)
	if !missing && (err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0) {
		return ErrBisectStale
	}
	admin, adminInfo, meta, err := gitWorktreeMetadata(ctx, v.common, v.path, missing)
	if err != nil {
		if missing {
			return errors.Join(ErrBisectMissing, err)
		}
		return errors.Join(ErrBisectStale, err)
	}
	v.admin = filepath.Join(v.common, admin)
	v.info = adminInfo
	v.reason = strings.TrimSpace(string(meta[2]))
	encoded, ok := strings.CutPrefix(v.reason, bisectLock)
	if !ok {
		return ErrBisectStale
	}
	data, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil || json.Unmarshal(data, &v.owner) != nil || v.owner.Source != v.root || !gitLogHash(v.owner.Head) || !validGitRefActionName("refs/heads/", v.owner.Branch) {
		return ErrBisectStale
	}
	v.state.Branch = v.owner.Branch
	v.state.Head = v.owner.Head
	v.state.GoodTerm, v.state.BadTerm = v.owner.Start.terms()
	v.state.Missing = missing
	v.state.Token = gitReviewDigest(v.reason, string(meta[1]), strconv.FormatBool(missing))
	if missing {
		return ErrBisectMissing
	}
	identity, err := fileio.DirectoryIdentity(v.path)
	if err != nil || identity != v.owner.Identity {
		return ErrBisectStale
	}
	raw := strings.TrimSpace(string(meta[1]))
	if !gitLogHash(raw) {
		return ErrBisectMoved
	}
	v.state.Current.Hash = raw
	return nil
}

// Bind force removal to the actual edits. Status codes alone cannot tell an
// earlier edit from a newer one at the same path. Ask for individual ignored
// files, not a single directory record, and never follow a link to read bytes.
func (v *bisectView) fileEvidence(ctx context.Context) (string, error) {
	config := []string{"core.ignoreStat=false", "core.untrackedCache=false"}
	status, err := gitNative(ctx, v.path, nil, config, "status", "--porcelain=v1", "-z", "--no-renames", "--untracked-files=all", "--ignored=traditional", "--ignore-submodules=none")
	if err != nil {
		return "", err
	}
	index, err := gitNative(ctx, v.path, nil, config, "ls-files", "--stage", "-v", "-z")
	if err != nil {
		return "", err
	}
	for field := range strings.SplitSeq(string(index), "\x00") {
		if field != "" && !strings.HasPrefix(field, "H ") {
			v.state.Dirty = true
			return "", ErrBisectDirty
		}
	}
	v.state.Dirty = len(status) > 0
	h := sha256.New()
	h.Write(index)
	h.Write(status)
	for row := range strings.SplitSeq(string(status), "\x00") {
		if row == "" {
			continue
		}
		if len(row) < 4 {
			return "", ErrBisectStale
		}
		name := row[3:]
		if _, e := gitReviewPath(v.path, name, ""); e != nil {
			return "", ErrBisectDirty
		}
		dir := filepath.Dir(filepath.FromSlash(name))
		if dir != "." {
			if _, e := fileio.ReviewedPath(v.path, filepath.ToSlash(dir)); e != nil {
				return "", ErrBisectDirty
			}
		}
		path := filepath.Join(v.path, filepath.FromSlash(name))
		info, e := os.Lstat(path)
		if errors.Is(e, os.ErrNotExist) {
			fmt.Fprintf(h, "%q absent\n", name)
			continue
		}
		if e != nil {
			return "", e
		}
		fmt.Fprintf(h, "%q %s %d\n", name, info.Mode(), info.Size())
		switch {
		case info.Mode().IsRegular():
			if _, e = fileio.CopyRegularNoFollow(ctx, h, path, info.Size()); e != nil {
				return "", e
			}
		case info.Mode()&os.ModeSymlink != 0:
			target, e := os.Readlink(path)
			if e != nil {
				return "", e
			}
			fmt.Fprintf(h, "%q\n", target)
		default:
			return "", ErrBisectDirty
		}
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

// ReadBisect works after a restart. Missing and moved states return a token
// with their typed error so the caller can still retire the exact registration.
func (s *Service) ReadBisect(ctx context.Context) (BisectState, error) {
	v, err := s.bisectView(ctx)
	if err != nil {
		return v.state, err
	}
	err = v.read(ctx)
	return v.state, err
}
func (v *bisectView) read(ctx context.Context) error {
	v.state = BisectState{Path: v.path}
	if err := v.registration(ctx); err != nil {
		return err
	}
	evidence, err := v.fileEvidence(ctx)
	if err != nil {
		v.state.Token = ""
		return err
	}
	log, err := fileio.ReadRegularNoFollow(ctx, filepath.Join(v.admin, "BISECT_LOG"), 4<<20)
	v.state.Token = gitReviewDigest(v.state.Token, evidence, string(log))
	if err != nil {
		return errors.Join(ErrBisectStale, err)
	}
	if err = v.readLog(ctx, string(log)); err != nil {
		return err
	}
	branch, _, ok := readGitWorktreeBranch(v.root)
	if !ok || branch != v.owner.Branch {
		return ErrBisectMoved
	}
	head, err := gitLogResolve(ctx, v.root, "HEAD")
	if err != nil || head != v.owner.Head {
		return errors.Join(ErrBisectMoved, err)
	}
	if !v.state.Done {
		expected, e := readGitRebaseFile(filepath.Join(v.admin, "BISECT_EXPECTED_REV"))
		if e != nil || strings.TrimSpace(string(expected)) != v.state.Current.Hash {
			return errors.Join(ErrBisectMoved, e)
		}
	}
	return ctx.Err()
}

func (v *bisectView) readLog(ctx context.Context, log string) error {
	state := &v.state
	in := v.owner.Start
	if !gitLogHash(in.Bad) || len(in.Good) == 0 || len(in.Good) > 64 || len(in.Paths) > 128 {
		return ErrBisectStale
	}
	bad := in.Bad
	good := slices.Clone(in.Good)
	add := func(id string, mark BisectMark, initial bool) {
		state.Marks = append(state.Marks, BisectEntry{Mark: mark, Initial: initial, Commit: CommitSummary{Hash: id}})
	}
	add(bad, BisectBad, true)
	for _, id := range good {
		if !gitLogHash(id) {
			return ErrBisectStale
		}
		add(id, BisectGood, true)
	}
	first := ""
	started := false
	for line := range strings.SplitSeq(log, "\n") {
		if strings.HasPrefix(line, "git bisect start ") {
			if started {
				return ErrBisectStale
			}
			started = true
			continue
		}
		// Git 2.56 quotes the term in both result comments. Match the
		// complete prefix, never text inside the subject of another entry.
		result, possible := strings.CutPrefix(line, "# possible first ")
		if !possible {
			result, _ = strings.CutPrefix(line, "# first ")
		}
		if result != line {
			rest, ok := strings.CutPrefix(result, state.BadTerm+" commit: [")
			if !ok {
				rest, ok = strings.CutPrefix(result, "'"+state.BadTerm+"' commit: [")
			}
			if !ok {
				continue
			}
			id, _, ok := strings.Cut(rest, "]")
			if !ok || !gitLogHash(id) {
				return ErrBisectStale
			}
			if possible {
				state.Candidates = append(state.Candidates, id)
			} else {
				first = id
			}
			continue
		}
		if !strings.HasPrefix(line, "git bisect ") {
			continue
		}
		fields := strings.Fields(line)
		if !started || len(fields) != 4 || !gitLogHash(fields[3]) || len(state.Marks) >= 2048 {
			return ErrBisectStale
		}
		id := fields[3]
		switch fields[2] {
		case state.GoodTerm:
			good = append(good, id)
			add(id, BisectGood, false)
		case state.BadTerm:
			bad = id
			add(id, BisectBad, false)
		case "skip":
			state.Skipped = append(state.Skipped, id)
			add(id, BisectSkip, false)
		default:
			return ErrBisectStale
		}
	}
	if !started {
		return ErrBisectStale
	}
	ids := []string{state.Current.Hash}
	if first != "" {
		ids = append(ids, first)
	}
	for _, row := range state.Marks {
		ids = append(ids, row.Commit.Hash)
	}
	entries := map[string]LogEntry{}
	for chunk := range slices.Chunk(ids, 100) {
		items, _, err := gitLogRead(ctx, v.path, len(chunk), append(append([]string{"--no-walk=unsorted"}, chunk...), "--")...)
		if err != nil {
			return errors.Join(ErrBisectStale, err)
		}
		for _, item := range items {
			entries[item.Hash] = item
		}
	}
	for i, m := range state.Marks {
		item, ok := entries[m.Commit.Hash]
		if !ok {
			return ErrBisectStale
		}
		state.Marks[i].Commit = item.CommitSummary
	}
	state.Current = entries[state.Current.Hash]
	if state.Current.Hash == "" {
		return ErrBisectStale
	}
	if first != "" {
		item, ok := entries[first]
		if !ok {
			return ErrBisectStale
		}
		state.FirstBad = &item
	}
	state.Done = state.FirstBad != nil || len(state.Candidates) > 0
	if state.Done {
		return nil
	}
	var err error
	state.CommitsLeft, state.StepsLeft, err = bisectProgress(ctx, v.path, bad, good, in.paths())
	return err
}

func (v *bisectView) run(ctx context.Context, args ...string) (BisectState, error) {
	// Explicit paths disallow fallback to another repository after a rename.
	env := []string{"GIT_DIR=" + v.admin, "GIT_WORK_TREE=" + v.path, "GIT_INDEX_FILE=" + filepath.Join(v.admin, "index"), "GIT_NO_REPLACE_OBJECTS=1", "LC_ALL=C", "GIT_EDITOR=true"}
	_, err := execRemoteAtRoot(ctx, v.path, env, args...)
	if ctx.Err() != nil {
		return v.state, ctx.Err()
	}
	readErr := v.read(ctx)
	// Git returns a nonzero status for a legitimate skipped range.
	if readErr == nil && len(v.state.Candidates) > 0 {
		return v.state, nil
	}
	return v.state, errors.Join(err, readErr)
}

func (v *bisectView) check(ctx context.Context, token string, undo bool) error {
	if err := v.read(ctx); err != nil {
		return err
	}
	if token == "" || token != v.state.Token {
		return ErrBisectStale
	}
	if v.state.Dirty {
		return ErrBisectDirty
	}
	if v.state.Done && !undo {
		return ErrBisectDone
	}
	return nil
}
func (v *bisectView) mark(ctx context.Context, mark BisectMark) (BisectState, error) {
	term := "skip"
	switch mark {
	case BisectGood:
		term = v.state.GoodTerm
	case BisectBad:
		term = v.state.BadTerm
	case BisectSkip:
	default:
		return v.state, ErrBisectRange
	}
	return v.run(ctx, "bisect", term, v.state.Current.Hash)
}

// MarkBisect records one verdict for the exact inspected commit.
func (s *Service) MarkBisect(ctx context.Context, token string, mark BisectMark) (BisectState, error) {
	v, release, err := s.beginBisect(ctx)
	if err != nil {
		return v.state, err
	}
	defer release()
	if err = v.check(ctx, token, false); err != nil {
		return v.state, err
	}
	return v.mark(ctx, mark)
}

// UndoBisect rebuilds the native replay from validated IDs and terms. Never
// execute or pass through an arbitrary command copied from a log file.
func (s *Service) UndoBisect(ctx context.Context, token string) (BisectState, error) {
	v, release, err := s.beginBisect(ctx)
	if err != nil {
		return v.state, err
	}
	defer release()
	if err = v.check(ctx, token, true); err != nil {
		return v.state, err
	}
	marks := v.state.Marks
	if len(marks) == 0 || marks[len(marks)-1].Initial {
		return v.state, ErrBisectRange
	}
	if err = validateBisect(ctx, v.root, v.owner.Start); err != nil {
		return v.state, err
	}
	quoted, err := gitNative(ctx, v.root, nil, nil, append([]string{"rev-parse", "--sq-quote"}, v.owner.Start.args()...)...)
	if err != nil {
		return v.state, err
	}
	var replay strings.Builder
	replay.WriteString("git bisect start")
	replay.Write(quoted)
	for _, m := range marks[:len(marks)-1] {
		if m.Initial {
			continue
		}
		term := "skip"
		switch m.Mark {
		case BisectGood:
			term = v.state.GoodTerm
		case BisectBad:
			term = v.state.BadTerm
		}
		fmt.Fprintf(&replay, "git bisect %s %s\n", term, m.Commit.Hash)
	}
	dir, err := os.MkdirTemp("", "crude-bisect-")
	if err != nil {
		return v.state, err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "replay")
	if err = os.WriteFile(path, []byte(replay.String()), 0600); err != nil {
		return v.state, err
	}
	return v.run(ctx, "bisect", "replay", path)
}

// StopBisect removes only the verified linked checkout. A moved source does
// not prevent cleanup; a replaced checkout is never a force target.
func (s *Service) StopBisect(ctx context.Context, token string, force bool) error {
	v, release, err := s.beginBisect(ctx)
	if err != nil {
		return err
	}
	defer release()
	err = v.read(ctx)
	if token == "" || v.state.Token != token || v.info == nil {
		return ErrBisectStale
	}
	if errors.Is(err, ErrBisectMissing) && v.state.Missing {
		rel, e := filepath.Rel(v.common, v.admin)
		if e != nil {
			return e
		}
		return (gitWorktreePlan{common: v.common, admin: rel, adminInfo: v.info}).prune(v.path)
	}
	if err != nil && !errors.Is(err, ErrBisectMoved) && !errors.Is(err, ErrBisectStale) {
		return err
	}
	if v.state.Current.Hash == "" {
		return ErrBisectMoved
	}
	if v.state.Dirty && !force {
		return ErrBisectDirty
	}
	if _, err = gitNative(ctx, v.root, nil, nil, "worktree", "unlock", "--", v.path); err != nil {
		return err
	}
	args := []string{"worktree", "remove"}
	if force && v.state.Dirty {
		args = append(args, "--force")
	}
	if _, err = gitNative(ctx, v.root, nil, nil, append(args, "--", v.path)...); err != nil {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), gitSwitchCleanupTimeout)
		defer cancel()
		_, relock := gitNative(cleanup, v.root, nil, nil, "worktree", "lock", "--reason", v.reason, "--", v.path)
		return errors.Join(err, relock)
	}
	return nil
}

// RunBisectStep runs one program with a bounded lifetime and captured output.
// The caller owns authorization and supplies the environment. This is not a
// sandbox. A timeout, signal or uncertain teardown never becomes a bad mark.
func (s *Service) RunBisectStep(ctx context.Context, token string, command BisectCommand) (BisectStep, error) {
	result := BisectStep{ExitCode: -1}
	if len(command.Argv) == 0 || command.Argv[0] == "" || command.Timeout <= 0 || command.Timeout > time.Hour || command.OutputLimit < 0 || command.OutputLimit > 1<<20 {
		return result, ErrBisectCommand
	}
	if command.OutputLimit == 0 {
		command.OutputLimit = 64 << 10
	}
	v, release, err := s.beginBisect(ctx)
	if err != nil {
		return result, err
	}
	defer release()
	if err = v.check(ctx, token, false); err != nil {
		return result, err
	}
	result.State = v.state
	program, err := commandrun.ResolveProgram(v.path, command.Argv[0])
	if err != nil {
		return result, errors.Join(ErrBisectCommand, err)
	}
	run, cancel := context.WithTimeout(ctx, command.Timeout)
	defer cancel()
	output, err := commandrun.RunOwnedCommand(run, commandrun.OwnedCommand{Executable: program, Arguments: command.Argv[1:], Environment: append([]string{}, command.Env...), Directory: v.path, OutputLimit: command.OutputLimit})
	result.Output, result.Truncated = output.Output, output.Truncated
	if run.Err() != nil {
		return result, errors.Join(run.Err(), err)
	}
	if err != nil {
		exit, ok := errors.AsType[*exec.ExitError](err)
		_, uncertain := errors.AsType[*commandrun.CommandTreeUnverifiedError](err)
		if !ok || uncertain {
			return result, errors.Join(ErrBisectCommand, err)
		}
		result.ExitCode = exit.ExitCode()
	} else {
		result.ExitCode = 0
	}
	switch {
	case result.ExitCode == 0:
		result.Mark = BisectGood
	case result.ExitCode == 125:
		result.Mark = BisectSkip
	case result.ExitCode >= 1 && result.ExitCode <= 127:
		result.Mark = BisectBad
	default:
		return result, errors.Join(ErrBisectCommand, err)
	}
	if err = v.check(ctx, token, false); err != nil {
		return result, err
	}
	result.State, err = v.mark(ctx, result.Mark)
	return result, err
}
