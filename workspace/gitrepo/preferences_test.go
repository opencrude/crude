package gitrepo

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"crude/internal/testgit"
)

// Pull follows the person's choice, not the repository's own pull settings.
func TestPullFollowsThePreference(t *testing.T) {
	for _, strategy := range []PullStrategy{PullMerge, PullRebase, PullFastForward} {
		t.Run(string(strategy), func(t *testing.T) {
			_, ours, _ := remoteFixture(t)
			// Our commit is in another file, so that nothing conflicts.
			gitLogRun(t, ours, "checkout", "HEAD~1", "--", "app.txt")
			testgit.Write(t, filepath.Join(ours, "ours.txt"), "ours\n")
			gitLogRun(t, ours, "add", ".")
			gitLogRun(t, ours, "commit", "--amend", "-m", "ours")
			gitLogRun(t, ours, "config", "pull.rebase", map[bool]string{true: "false", false: "true"}[strategy == PullRebase])
			service := New(ours)
			value := DefaultPreferences()
			value.Pull = strategy
			service.SetPreferences(value)
			nested, err := service.Repository(ours)
			if err != nil {
				t.Fatal(err)
			}
			result, err := nested.Pull(t.Context())
			if strategy == PullFastForward {
				if err == nil {
					t.Fatal("a pull with commits on both sides did not stop")
				}
				return
			}
			if err != nil || len(result.Conflicts) != 0 {
				t.Fatalf("the pull gave %+v, %v", result, err)
			}
			parents := len(strings.Fields(gitLogRun(t, ours, "log", "-1", "--format=%P")))
			if (parents == 2) != (strategy == PullMerge) {
				t.Fatalf("the last commit has %d parents", parents)
			}
			if subjects := gitLogRun(t, ours, "log", "main", "--format=%s"); !strings.Contains(subjects, "ours") || !strings.Contains(subjects, "theirs") {
				t.Fatalf("main lost a commit: %q", subjects)
			}
		})
	}
}

func TestSignOffPreferenceAddsTheLine(t *testing.T) {
	root := gitLogFixture(t)
	gitLogCommit(t, root, "A", "2024-01-01", "base", "base")
	if err := os.WriteFile(filepath.Join(root, "new.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitLogRun(t, root, "add", "new.txt")
	service := New(root)
	value := DefaultPreferences()
	value.SignOff = true
	service.SetPreferences(value)
	if err := service.CommitStaged(t.Context(), []string{"new.txt"}, "Add a file"); err != nil {
		t.Fatal(err)
	}
	if body := gitLogRun(t, root, "log", "-1", "--format=%B"); !strings.Contains(body, "Signed-off-by: ") {
		t.Fatalf("the message is %q", body)
	}
}

// The background fetch stops with Never and starts again with a new time.
func TestAutoFetchFollowsTheChosenTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var fetched []time.Duration
		service, start := New(t.TempDir()), time.Now()
		stop := service.startAutoFetch(t.Context(), func(context.Context) error {
			fetched = append(fetched, time.Since(start))
			return nil
		})
		defer stop()
		every := func(value time.Duration, wait time.Duration) int {
			fetched = nil
			choice := DefaultPreferences()
			choice.FetchEvery = value
			service.SetPreferences(choice)
			time.Sleep(wait)
			synctest.Wait()
			return len(fetched)
		}
		if n := every(gitAutoFetchInterval, 10*time.Minute); n != 4 {
			t.Fatalf("%d fetches in 10 minutes: %v", n, fetched)
		}
		if n := every(0, 24*time.Hour); n != 0 {
			t.Fatalf("Never fetched %d times", n)
		}
		if n := every(time.Hour, 3*time.Hour); n != 3 {
			t.Fatalf("%d fetches in 3 hours: %v", n, fetched)
		}
	})
}
