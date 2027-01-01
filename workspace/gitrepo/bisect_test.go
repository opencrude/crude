package gitrepo

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const bisectTestFile = "café check.txt"

func bisectFixture(t *testing.T, n int) (string, *Service, []string) {
	t.Helper()
	root := gitLogFixture(t)
	var ids []string
	for i := range n {
		ids = append(ids, writeGitLineHistoryFile(t, root, bisectTestFile, fmt.Sprintf("%d\n", i), fmt.Sprintf("version %d", i)))
	}
	return root, New(root), ids
}

func TestBisectLogResultTerms(t *testing.T) {
	root, _, ids := bisectFixture(t, 3)
	for _, term := range []string{"bad", "new"} {
		for _, printed := range []string{term, "'" + term + "'"} {
			t.Run(printed, func(t *testing.T) {
				read := func(comment string) (BisectState, error) {
					v := bisectView{path: root}
					v.owner.Start = BisectStart{Bad: ids[2], Good: ids[:1], OldNew: term == "new"}
					v.state.BadTerm = term
					v.state.GoodTerm = "good"
					if term == "new" {
						v.state.GoodTerm = "old"
					}
					v.state.Current.Hash = ids[1]
					err := v.readLog(t.Context(), "git bisect start "+ids[2]+" "+ids[0]+"\r\n"+comment+"\r\n")
					return v.state, err
				}
				line := "first " + printed + " commit: ["
				got, err := read("# " + line + ids[1] + "] subject [extra]")
				if err != nil || !got.Done || got.FirstBad == nil || got.FirstBad.Hash != ids[1] || len(got.Candidates) != 0 {
					t.Errorf("result: %+v, %v", got, err)
				}
				got, err = read("# possible " + line + ids[1] + "] one\r\n# possible " + line + ids[2] + "] two")
				if err != nil || !got.Done || got.FirstBad != nil || !slices.Equal(got.Candidates, ids[1:]) {
					t.Errorf("skipped: %+v, %v", got, err)
				}
				if _, err := read("# " + line + "broken] bad hash"); !errors.Is(err, ErrBisectStale) {
					t.Errorf("invalid result: %v", err)
				}
				got, err = read("# first 'other' commit: [" + ids[2] + "] # " + line + ids[1] + "]")
				if err != nil || got.Done {
					t.Errorf("unrelated comment: %+v, %v", got, err)
				}
			})
		}
	}
}

func TestIsolatedBisectSearch(t *testing.T) {
	root, s, ids := bisectFixture(t, 9)
	ctx := t.Context()
	name := filepath.Join(root, bisectTestFile)
	gitActionOK(t, os.WriteFile(name, []byte("staged"), 0644))
	gitLogRun(t, root, "add", bisectTestFile)
	gitActionOK(t, os.WriteFile(name, []byte("private"), 0644))
	state, e := s.StartBisect(ctx, BisectStart{Bad: ids[8], Good: ids[:2], Paths: []string{bisectTestFile}, OldNew: true})
	gitActionOK(t, e)
	if state.Path == root || state.Done || state.Current.Hash == "" || len(state.Marks) != 3 || state.GoodTerm != "old" || state.BadTerm != "new" || state.CommitsLeft < 1 || state.StepsLeft < 1 {
		t.Fatal(state)
	}
	original := state
	s = New(root)
	state, e = s.ReadBisect(ctx)
	gitActionOK(t, e)
	if state.Current.Hash != original.Current.Hash || state.Path != original.Path {
		t.Fatal("wrong restarted state")
	}
	state, e = s.MarkBisect(ctx, state.Token, BisectSkip)
	gitActionOK(t, e)
	if !slices.Equal(state.Skipped, []string{original.Current.Hash}) {
		t.Fatal(state.Skipped)
	}
	if _, err := s.MarkBisect(ctx, original.Token, BisectBad); !errors.Is(err, ErrBisectStale) {
		t.Fatal("stale mark: ", err)
	}
	state, e = s.UndoBisect(ctx, state.Token)
	gitActionOK(t, e)
	if state.Current.Hash != original.Current.Hash || len(state.Marks) != 3 || len(state.Skipped) != 0 {
		t.Fatal("undo did not return to same commit")
	}
	for i := 0; !state.Done && i < 6; i++ {
		data, e := os.ReadFile(filepath.Join(state.Path, bisectTestFile))
		gitActionOK(t, e)
		n, e := strconv.Atoi(strings.TrimSpace(string(data)))
		gitActionOK(t, e)
		mark := BisectGood
		if n >= 5 {
			mark = BisectBad
		}
		state, e = s.MarkBisect(ctx, state.Token, mark)
		gitActionOK(t, e)
	}
	if state.FirstBad == nil || state.FirstBad.Hash != ids[5] || !slices.Equal(state.FirstBad.Parents, []string{ids[4]}) || state.FirstBad.Subject != "version 5" || state.FirstBad.Author == "" {
		t.Fatal(state)
	}
	for _, row := range state.Marks {
		if row.Commit.Subject == "" || row.Commit.Author == "" {
			t.Fatal(row)
		}
	}
	gitActionOK(t, s.StopBisect(ctx, state.Token, false))
	if _, e = os.Stat(state.Path); !errors.Is(e, os.ErrNotExist) {
		t.Fatal("linked folder remained")
	}
	data, e := os.ReadFile(name)
	gitActionOK(t, e)
	if string(data) != "private" || gitLogRun(t, root, "show", ":"+bisectTestFile) != "staged" || gitLogRun(t, root, "rev-parse", "HEAD") != ids[8] {
		t.Fatal("source checkout changed")
	}
}
func TestIsolatedBisectSkipAndDirty(t *testing.T) {
	_, s, ids := bisectFixture(t, 3)
	ctx := t.Context()
	state, e := s.StartBisect(ctx, BisectStart{Bad: ids[2], Good: ids[:1]})
	gitActionOK(t, e)
	state, e = s.MarkBisect(ctx, state.Token, BisectSkip)
	gitActionOK(t, e)
	if !state.Done || state.FirstBad != nil || len(state.Candidates) != 2 || !slices.Contains(state.Candidates, ids[1]) || !slices.Contains(state.Candidates, ids[2]) {
		t.Fatal(state)
	}
	state, e = s.UndoBisect(ctx, state.Token)
	gitActionOK(t, e)
	if state.Done || state.Current.Hash != ids[1] {
		t.Fatal(state)
	}
	local := filepath.Join(state.Path, "manual edit")
	gitActionOK(t, os.WriteFile(local, []byte("mine"), 0644))
	state, e = s.ReadBisect(ctx)
	gitActionOK(t, e)
	if !state.Dirty || !errors.Is(s.StopBisect(ctx, state.Token, false), ErrBisectDirty) {
		t.Fatal("uncommitted edit not protected")
	}
	if _, e = os.Stat(local); e != nil {
		t.Fatal(e)
	}
	gitActionOK(t, os.WriteFile(local, []byte("next"), 0644))
	if err := s.StopBisect(ctx, state.Token, true); !errors.Is(err, ErrBisectStale) {
		t.Fatalf("force reused after edit: %v", err)
	}
	state, e = s.ReadBisect(ctx)
	gitActionOK(t, e)
	gitActionOK(t, s.StopBisect(ctx, state.Token, true))
}
func TestIsolatedBisectMissingAndMoved(t *testing.T) {
	root, s, ids := bisectFixture(t, 4)
	ctx := t.Context()
	in := BisectStart{Good: ids[:1], Bad: ids[3]}
	state, e := s.StartBisect(ctx, in)
	gitActionOK(t, e)
	gitLogCommit(t, root, "Ana", "2024-01-02", "moved", "moved")
	if _, e = s.MarkBisect(ctx, state.Token, BisectGood); !errors.Is(e, ErrBisectMoved) {
		t.Fatal(e)
	}
	state, e = s.ReadBisect(ctx)
	if !errors.Is(e, ErrBisectMoved) {
		t.Fatal(e)
	}
	gitActionOK(t, s.StopBisect(ctx, state.Token, false))
	state, e = s.StartBisect(ctx, in)
	gitActionOK(t, e)
	if state.Path == root || state.Path == "" {
		t.Fatal(state)
	}
	gitActionOK(t, os.RemoveAll(state.Path))
	state, e = New(root).ReadBisect(ctx)
	if !state.Missing || !errors.Is(e, ErrBisectMissing) {
		t.Fatal(e, state)
	}
	gitActionOK(t, s.StopBisect(ctx, state.Token, false))
	state, e = s.StartBisect(ctx, in)
	gitActionOK(t, e)
	gitActionOK(t, s.StopBisect(ctx, state.Token, false))
}
func TestIsolatedBisectRanges(t *testing.T) {
	root, s, ids := bisectFixture(t, 3)
	ctx := t.Context()
	for _, in := range []BisectStart{{Bad: ids[0], Good: ids[1:2]}, {Bad: ids[2], Good: ids[:1], Paths: []string{"missing"}}, {Bad: ids[1], Good: ids[:1], Paths: []string{"../x"}}} {
		if _, e := s.StartBisect(ctx, in); !errors.Is(e, ErrBisectRange) {
			t.Fatal(in, e)
		}
	}
	gitLogRun(t, root, "switch", "-c", "side", ids[0])
	side := gitLogCommit(t, root, "Ana", "2024-01-02", "side", "different")
	gitLogRun(t, root, "switch", "main")
	gitLogRun(t, root, "merge", "--no-edit", "side")
	merge := gitLogRun(t, root, "rev-parse", "HEAD")
	state, e := s.StartBisect(ctx, BisectStart{Bad: merge, Good: []string{ids[2], side}})
	gitActionOK(t, e)
	if !state.Done || state.FirstBad == nil || state.FirstBad.Hash != merge || len(state.FirstBad.Parents) != 2 {
		t.Fatal(state)
	}
	gitActionOK(t, s.StopBisect(ctx, state.Token, false))
	gitActionOK(t, os.WriteFile(filepath.Join(root, ".git", "shallow"), []byte(ids[0]+"\n"), 0644))
	if _, e = s.StartBisect(ctx, BisectStart{Bad: merge, Good: ids[:1]}); !errors.Is(e, ErrShallowHistory) {
		t.Fatal(e)
	}
}

func TestBisectCommandFixture(t *testing.T) {
	code := os.Getenv("CRUDE_BISECT_TEST")
	if code == "" {
		return
	}
	if os.Args[len(os.Args)-1] != "hello; literal argv" {
		os.Exit(200)
	}
	if _, e := os.Stat(bisectTestFile); e != nil {
		os.Exit(201)
	}
	if code == "wait" {
		time.Sleep(10 * time.Second)
	}
	n, _ := strconv.Atoi(code)
	fmt.Print(strings.Repeat("text", 500))
	os.Exit(n)
}
func TestIsolatedBisectProgram(t *testing.T) {
	_, s, ids := bisectFixture(t, 9)
	ctx := t.Context()
	state, e := s.StartBisect(ctx, BisectStart{Bad: ids[8], Good: ids[:1]})
	gitActionOK(t, e)
	exe, e := os.Executable()
	gitActionOK(t, e)
	command := BisectCommand{Argv: []string{exe, "-test.run=^TestBisectCommandFixture$", "--", "hello; literal argv"}, Timeout: 5 * time.Second, OutputLimit: 80}
	for _, tc := range []struct {
		code string
		mark BisectMark
	}{{"128", ""}, {"125", BisectSkip}, {"127", BisectBad}, {"0", BisectGood}} {
		command.Env = append(os.Environ(), "CRUDE_BISECT_TEST="+tc.code)
		r, e := s.RunBisectStep(ctx, state.Token, command)
		if tc.mark == "" {
			if !errors.Is(e, ErrBisectCommand) {
				t.Fatal(e)
			}
		} else {
			gitActionOK(t, e)
		}
		if len(r.Output) != 80 || !r.Truncated || r.Mark != tc.mark || strconv.Itoa(r.ExitCode) != tc.code {
			t.Fatal(r.ExitCode, r.Mark, string(r.Output))
		}
		if tc.mark != "" {
			state, e = s.UndoBisect(ctx, r.State.Token)
			gitActionOK(t, e)
		}
	}
	command.Timeout = 80 * time.Millisecond
	command.Env = append(os.Environ(), "CRUDE_BISECT_TEST=wait")
	_, e = s.RunBisectStep(ctx, state.Token, command)
	if !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal(e)
	}
	after, e := s.ReadBisect(ctx)
	gitActionOK(t, e)
	if after.Current.Hash != state.Current.Hash || len(after.Marks) != 2 {
		t.Fatal("timeout marked a commit")
	}
	gitActionOK(t, s.StopBisect(ctx, after.Token, false))
}
