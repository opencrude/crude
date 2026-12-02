package workspace

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"crude/internal/gitplatform"
	"crude/workspace/fileio"
)

// GitRebaseSelection captures the selected local branch and its exact history
// range. Base stays in place. Only the commits after it may change.
type GitRebaseSelection struct {
	Branch string `json:"branch"`
	Head   string `json:"head"`
	Base   string `json:"base"`
}

// GitRebaseStep keeps a commit in the listed order or explicitly drops it.
type GitRebaseStep struct {
	Commit string          `json:"commit"`
	Action GitRebaseAction `json:"action"`
}

// GitRebaseAction is a closed set of commands. No user text is executable.
type GitRebaseAction string

const (
	// GitRebaseKeep replays the commit separately.
	GitRebaseKeep GitRebaseAction = ""
	// GitRebaseDrop omits the commit.
	GitRebaseDrop GitRebaseAction = "drop"
	// GitRebaseFixup combines changes and keeps the previous message.
	GitRebaseFixup GitRebaseAction = "fixup"
	// GitRebaseSquash combines changes and both messages.
	GitRebaseSquash GitRebaseAction = "squash"
)

func (a GitRebaseAction) verb() string {
	if a == GitRebaseKeep {
		return "pick"
	}
	return string(a)
}

// GitRebaseRow is one immutable server-reviewed step and its display subject.
type GitRebaseRow struct {
	Step    GitRebaseStep `json:"step"`
	Subject string        `json:"subject"`
}

// GitRebasePlan is the exact intent authorized by a later Apply call.
type GitRebasePlan struct {
	RepositoryRoot string             `json:"repository_root"`
	Selection      GitRebaseSelection `json:"selection"`
	Rows           []GitRebaseRow     `json:"rows"`
	Token          string             `json:"token"`
	Changed        bool               `json:"changed"`
}

// ErrGitRebasePlanStale means the selected history or reviewed plan changed.
var ErrGitRebasePlanStale = errors.New("the branch or rebase plan changed. Open History and review the plan again")

const (
	gitRebasePlanLimit  = 64
	gitRebasePlanMarker = "crude-rebase-plan"
)

var gitRebasePlanKey = []byte(rand.Text())

// PreviewRebasePlan checks a full linear range. With no steps, it returns the
// original order. With steps, every commit must appear once, even dropped ones.
func (s *GitService) PreviewRebasePlan(ctx context.Context, selection GitRebaseSelection, steps []GitRebaseStep) (GitRebasePlan, error) {
	if err := s.lock(ctx); err != nil {
		return GitRebasePlan{}, err
	}
	defer s.unlock()
	plan, _, err := s.previewRebasePlan(ctx, selection, steps)
	return plan, err
}

func (s *GitService) previewRebasePlan(ctx context.Context, selection GitRebaseSelection, steps []GitRebaseStep) (GitRebasePlan, []GitRebaseRow, error) {
	fail := func(err error) (GitRebasePlan, []GitRebaseRow, error) { return GitRebasePlan{}, nil, err }
	if !gitLogHash(selection.Base) || !gitLogHash(selection.Head) || !validGitRefActionName("refs/heads/", selection.Branch) {
		return fail(errors.New("Select a base commit on the current local branch"))
	}
	if selection.Head == selection.Base {
		return fail(errors.New("Select an earlier commit. The plan includes only the commits after it"))
	}
	if len(steps) > gitRebasePlanLimit {
		return fail(errors.New("this plan has too many commits. Select a newer base commit"))
	}
	repo, root, err := s.open()
	if err != nil {
		return fail(err)
	}
	defer closeGitRepository(repo)
	if err := checkCommitOperation(repo); err != nil {
		return fail(err)
	}
	actual, err := s.gitNativeRoot(ctx)
	if err != nil || actual != root {
		return fail(ErrGitRebasePlanStale)
	}
	admin, err := gitRebaseAdmin(ctx, root)
	if err != nil {
		return fail(err)
	}
	if err := checkGitRebaseConfig(ctx, root); err != nil {
		return fail(err)
	}
	branch, err := gitRebaseNative(ctx, root, nil, "symbolic-ref", "--quiet", "HEAD")
	if err != nil || strings.TrimSuffix(string(branch), "\n") != "refs/heads/"+selection.Branch {
		return fail(ErrGitRebasePlanStale)
	}
	head, err := gitRebaseNative(ctx, root, nil, "rev-parse", "--verify", "HEAD")
	if err != nil || strings.TrimSuffix(string(head), "\n") != selection.Head {
		return fail(ErrGitRebasePlanStale)
	}
	original, err := gitRebaseRows(ctx, root, selection)
	if err != nil {
		return fail(err)
	}
	if err := checkGitRebaseClean(ctx, root); err != nil {
		return fail(err)
	}
	rows, changed, err := arrangeGitRebaseRows(original, steps)
	if err != nil {
		return fail(err)
	}
	plan := GitRebasePlan{RepositoryRoot: root, Selection: selection, Rows: rows, Changed: changed}
	plan.Token = gitRebasePlanToken(admin, plan)
	return plan, original, nil
}

func gitRebasePlanToken(admin string, plan GitRebasePlan) string {
	plan.Token = ""
	data, _ := json.Marshal(plan) // Contains only strings, booleans and slices.
	h := hmac.New(sha256.New, gitRebasePlanKey)
	_, _ = io.WriteString(h, admin+"\x00")
	_, _ = h.Write(data)
	return hex.EncodeToString(h.Sum(nil))
}

func gitRebaseAdmin(ctx context.Context, root string) (string, error) {
	out, err := gitRebaseNative(ctx, root, nil, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(filepath.FromSlash(strings.TrimSuffix(string(out), "\n")))
}

func checkGitRebaseConfig(ctx context.Context, root string) error {
	// Filters and custom merge drivers can run external programs. Do not start
	// or resume this action in a repository that configures either.
	out, err := gitRebaseNative(ctx, root, nil, "config", "--null", "--name-only", "--get-regexp", `^(filter\..*\.(clean|smudge|process|required)|merge\..*\.driver)$`)
	var exit *exec.ExitError
	if err != nil && (!errors.As(err, &exit) || exit.ExitCode() != 1) {
		return err
	}
	if len(out) != 0 {
		return errors.New("this repository uses a Git filter or custom merge driver. Use Git in the terminal to rebase")
	}
	out, err = gitRebaseNative(ctx, root, nil, "rev-parse", "--path-format=absolute", "--git-path", "info/grafts")
	if err != nil {
		return err
	}
	if _, err := os.Lstat(strings.TrimSuffix(string(out), "\n")); !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return err
		}
		return errors.New("this repository changes commit parents with Git grafts. Use Git in the terminal to rebase")
	}
	return nil
}

func checkGitRebaseClean(ctx context.Context, root string) error {
	out, err := gitRebaseNative(ctx, root, nil, "status", "--porcelain=v2", "-z", "--untracked-files=normal", "--ignored=matching", "--ignore-submodules=none")
	if err != nil {
		return err
	}
	if len(out) != 0 {
		return errors.New("rebase needs clean working files, including untracked and ignored files. Move or save them first")
	}
	out, err = gitRebaseNative(ctx, root, nil, "ls-files", "-v", "-z")
	if err != nil {
		return err
	}
	for entry := range strings.SplitSeq(string(out), "\x00") {
		if len(entry) > 0 && (entry[0] == 'S' || entry[0] >= 'a' && entry[0] <= 'z') {
			return errors.New("this repository has tracked files Git skips. Use Git in the terminal to rebase")
		}
	}
	return nil
}

func gitRebaseRows(ctx context.Context, root string, selection GitRebaseSelection) ([]GitRebaseRow, error) {
	out, err := gitRebaseNative(ctx, root, nil, "log", "--no-patch", "--no-notes", "--no-show-signature", "--encoding=UTF-8",
		"-z", "--format=%H%x00%P%x00%s", fmt.Sprintf("--max-count=%d", gitRebasePlanLimit+1), selection.Base+".."+selection.Head, "--")
	if err != nil {
		return nil, err
	}
	fields := strings.Split(string(out), "\x00")
	if len(fields) < 4 || (len(fields)-1)%3 != 0 || fields[len(fields)-1] != "" {
		return nil, errors.New("could not read the commits after the selected base. Select a base on the current branch")
	}
	if len(fields) > 3*gitRebasePlanLimit+1 {
		return nil, errors.New("this plan has more than 64 commits. Select a newer base commit")
	}
	want := selection.Head
	var rows []GitRebaseRow
	for i := 0; i+2 < len(fields); i += 3 {
		if fields[i] != want || !gitLogHash(fields[i+1]) {
			return nil, errors.New("rebase needs a straight line of commits with no merges. Select a newer base commit")
		}
		subject := []rune(fields[i+2])
		rows = append(rows, GitRebaseRow{Step: GitRebaseStep{Commit: want}, Subject: string(subject[:min(len(subject), 240)])})
		want = fields[i+1]
	}
	if want != selection.Base {
		return nil, errors.New("the selected base is not on the current branch. Select a base on this branch")
	}
	slices.Reverse(rows)
	return rows, nil
}

func arrangeGitRebaseRows(original []GitRebaseRow, steps []GitRebaseStep) ([]GitRebaseRow, bool, error) {
	if len(steps) == 0 {
		return original, false, nil
	}
	if len(steps) != len(original) {
		return nil, false, ErrGitRebasePlanStale
	}
	byCommit := make(map[string]string, len(original))
	for _, row := range original {
		byCommit[row.Step.Commit] = row.Subject
	}
	rows := make([]GitRebaseRow, len(steps))
	changed, kept := false, false
	for i, step := range steps {
		switch step.Action {
		case GitRebaseKeep:
			kept = true
		case GitRebaseDrop:
		case GitRebaseFixup, GitRebaseSquash:
			if !kept {
				return nil, false, errors.New("keep a previous commit before combining this one")
			}
		default:
			return nil, false, ErrGitRebasePlanStale
		}
		subject, ok := byCommit[step.Commit]
		if !ok {
			return nil, false, ErrGitRebasePlanStale
		}
		delete(byCommit, step.Commit)
		rows[i] = GitRebaseRow{Step: step, Subject: subject}
		changed = changed || step != original[i].Step
	}
	return rows, changed, nil
}

func gitRebaseNative(ctx context.Context, root string, config []string, args ...string) ([]byte, error) {
	return gitNative(ctx, root, nil, append(gitRebaseConfig(), config...), append([]string{"--no-replace-objects"}, args...)...)
}

func gitRebaseConfig() []string {
	return []string{"core.editor=true", "commit.gpgSign=false", "notes.rewrite.rebase=false", "rerere.enabled=false", "rebase.autoSquash=false",
		"rebase.autoStash=false", "rebase.updateRefs=false", "rebase.rebaseMerges=false", "rebase.rescheduleFailedExec=false",
		"rebase.abbreviateCommands=false", "rebase.instructionFormat=%s", "merge.renormalize=false"}
}

func runGitRebase(ctx context.Context, root string, config []string, args ...string) error {
	defer observeGit(args, time.Now())
	executable, err := exec.LookPath("git")
	if err != nil {
		return ErrGitNotInstalled
	}
	executable, err = filepath.Abs(executable)
	if err != nil {
		return err
	}
	argv := append(gitplatform.Args(), "--no-pager", "--no-replace-objects", "-c", "core.hooksPath="+os.DevNull,
		"-c", "core.fsmonitor=false", "-c", "submodule.recurse=false", "-c", "core.splitIndex=false", "-c", "core.protectHFS=true",
		"-c", "core.protectNTFS=true", "-c", "maintenance.auto=false", "-c", "gc.auto=0")
	for _, key := range append(gitRebaseConfig(), config...) {
		argv = append(argv, "-c", key)
	}
	env := []string{"GIT_TERMINAL_PROMPT=0", "GIT_NO_LAZY_FETCH=1", "GIT_ALLOW_PROTOCOL="}
	for _, variable := range os.Environ() {
		key, _, _ := strings.Cut(variable, "=")
		key = strings.ToUpper(key)
		if !strings.HasPrefix(key, "GIT_") || key == "GIT_CONFIG_NOSYSTEM" || key == "GIT_CONFIG_GLOBAL" || key == "GIT_CONFIG_SYSTEM" {
			env = append(env, variable)
		}
	}
	result, err := fileio.RunOwnedCommand(ctx, fileio.OwnedCommand{Executable: executable, Directory: root,
		Arguments: append(argv, args...), Environment: env, OutputLimit: 64 << 10})
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return fmt.Errorf("git rebase: %w: %s", err, strings.TrimSpace(string(result.Output)))
}

// ApplyRebasePlan starts exactly the reviewed picks and drops. Other Crude
// mutations take the same lanes; an independent terminal does not.
func (s *GitService) ApplyRebasePlan(ctx context.Context, selection GitRebaseSelection, steps []GitRebaseStep, token string) (GitSyncResult, error) {
	if len(token) != 64 || len(steps) == 0 {
		return GitSyncResult{}, ErrGitRebasePlanStale
	}
	if err := s.lockRemote(ctx, "rebase"); err != nil {
		return GitSyncResult{}, err
	}
	defer s.unlockRemote()
	unlock, err := fileio.LockMutationContext(ctx)
	if err != nil {
		return GitSyncResult{}, err
	}
	defer unlock()
	if err := s.lock(ctx); err != nil {
		return GitSyncResult{}, err
	}
	defer s.unlock()
	plan, original, err := s.previewRebasePlan(ctx, selection, steps)
	if err != nil {
		return GitSyncResult{}, err
	}
	if !hmac.Equal([]byte(plan.Token), []byte(token)) {
		return GitSyncResult{}, ErrGitRebasePlanStale
	}
	if !plan.Changed {
		return GitSyncResult{}, errors.New("change at least one step before starting the rebase")
	}
	return applyGitRebaseNative(ctx, plan, original)
}

func applyGitRebaseNative(ctx context.Context, plan GitRebasePlan, original []GitRebaseRow) (GitSyncResult, error) {
	var expected, todo strings.Builder
	for _, row := range original {
		fmt.Fprintln(&expected, row.Step.Commit)
	}
	for _, row := range plan.Rows {
		action := row.Step.Action.verb()
		fmt.Fprintf(&todo, "%s %s\n", action, row.Step.Commit)
	}
	// Git supplies the todo filename as a quoted argument. Reject the native
	// list and symbolic branch if they differ from the original review. Only
	// validated object IDs and validated rebase verbs enter the new todo.
	// Keep a copy with Git's recovery files for guarded Continue after restart.
	editor := `f() {
[ "$(git symbolic-ref --quiet HEAD)" = '` + strings.ReplaceAll("refs/heads/"+plan.Selection.Branch, "'", "'\"'\"'") + `' ] || exit 1
actual=$(cut -d ' ' -f 1,2 "$1" | sed -n 's/^pick //p') || exit 1
[ "$actual" = '` + strings.TrimSuffix(expected.String(), "\n") + `' ] || exit 1
printf '%s' '` + todo.String() + `' > "${1%/*}/` + gitRebasePlanMarker + `" || exit 1
printf '%s' '` + todo.String() + `' > "$1"
}; f`
	config := []string{"sequence.editor=" + editor, fmt.Sprintf("core.abbrev=%d", len(plan.Selection.Head))}
	err := runGitRebase(ctx, plan.RepositoryRoot, config, "rebase", "--interactive", "--no-fork-point", "--no-verify",
		"--no-autostash", "--no-autosquash", "--no-update-refs", "--no-rebase-merges", "--keep-empty", "--empty=keep",
		"--reapply-cherry-picks", "--no-gpg-sign", "--", plan.Selection.Base)
	if err == nil || ctx.Err() != nil {
		return GitSyncResult{}, err
	}
	admin, readErr := gitRebaseAdmin(ctx, plan.RepositoryRoot)
	if readErr == nil {
		if marker, markerErr := readGitRebaseFile(filepath.Join(admin, "rebase-merge", gitRebasePlanMarker)); markerErr == nil && string(marker) == todo.String() {
			out, conflictsErr := gitRebaseNative(ctx, plan.RepositoryRoot, nil, "diff", "--no-ext-diff", "--name-only", "--diff-filter=U", "-z", "--")
			if conflictsErr == nil && len(out) > 0 {
				return GitSyncResult{Conflicts: strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")}, nil
			}
		}
	}
	return GitSyncResult{}, err
}

func readGitRebaseFile(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > 64<<10 {
		return nil, errors.New("could not read the rebase plan. Use Abort or check Git in the terminal")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, (64<<10)+1))
}

// recoverRebasePlan runs only for rebases Crude started. Git owns the marker
// directory and removes it when the operation completes or aborts.
// The caller holds the remote lane. Recovery takes the file and worktree lanes
// in the same order as Apply.
func (s *GitService) recoverRebasePlan(ctx context.Context, abort bool) (bool, error) {
	unlock, err := fileio.LockMutationContext(ctx)
	if err != nil {
		return true, err
	}
	defer unlock()
	if err := s.lock(ctx); err != nil {
		return true, err
	}
	defer s.unlock()
	root, err := s.gitNativeRoot(ctx)
	if err != nil {
		return true, err
	}
	admin, err := gitRebaseAdmin(ctx, root)
	if err != nil {
		return true, err
	}
	dir := filepath.Join(admin, "rebase-merge")
	marker, err := readGitRebaseFile(filepath.Join(dir, gitRebasePlanMarker))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil && !abort {
		return true, err
	}
	if err := checkGitRebaseConfig(ctx, root); err != nil {
		return true, err
	}
	if abort {
		err := runGitRebase(ctx, root, nil, "rebase", "--abort")
		return true, err
	}
	done, err := readGitRebaseFile(filepath.Join(dir, "done"))
	if err != nil {
		return true, err
	}
	todo, err := readGitRebaseFile(filepath.Join(dir, "git-rebase-todo"))
	if err != nil {
		return true, err
	}
	if !sameGitRebaseSteps(marker, done, todo) {
		return true, errors.New("the rebase instructions changed. Abort the rebase or check it in the terminal")
	}
	out, err := gitRebaseNative(ctx, root, nil, "diff", "--no-ext-diff", "--name-only", "--diff-filter=U", "-z", "--")
	if err != nil {
		return true, err
	}
	if len(out) > 0 {
		return true, errors.New("resolve and stage all conflicts before you continue the rebase")
	}
	err = runGitRebase(ctx, root, nil, "rebase", "--continue")
	return true, err
}

func sameGitRebaseSteps(expected, done, todo []byte) bool {
	// Git may add trailing whitespace when it writes a stopped pick back to
	// disk. There is no user text in the reviewed commands.
	parse := func(text string) []string {
		var lines []string
		for line := range strings.SplitSeq(text, "\n") {
			fields := strings.Fields(line)
			if len(fields) == 0 {
				continue
			}
			if len(fields) != 2 || (fields[0] != "pick" && fields[0] != "drop" && fields[0] != "fixup" && fields[0] != "squash") || !gitLogHash(fields[1]) {
				return nil
			}
			lines = append(lines, fields[0]+" "+fields[1])
		}
		return lines
	}
	ordered := parse(string(expected))
	return len(ordered) > 0 && slices.Equal(ordered, parse(string(done)+"\n"+string(todo)))
}
