package workspace

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestGitHostingProjectScope(t *testing.T) {
	for _, tc := range []struct {
		provider GitHostingProvider
		remote   string
		host     string
		project  string
	}{
		{GitHostingGitHub, "https://example:secret@GitHub.com/Owner/Repo.git", "github.com", "Owner/Repo"},
		{GitHostingGitHub, "git@github.com:Owner/Repo.git", "github.com", "Owner/Repo"},
		{GitHostingGitHub, "ssh://git@ssh.github.com:443/Owner/Repo.git", "github.com", "Owner/Repo"},
		{GitHostingGitLab, "ssh://git@GitLab.example.org:2244/Team/Group/Repo.git", "gitlab.example.org", "Team/Group/Repo"},
		{GitHostingGitLab, "https://gitlab.com/group/subgroup/repo.git/", "gitlab.com", "group/subgroup/repo"},
		{GitHostingGitHub, "https://github.com.evil.example/org/repo.git", "", ""},
		{GitHostingGitHub, "https://gitlab.com/org/repo.git", "", ""},
		{GitHostingGitLab, "https://github.com/org/repo.git", "", ""},
		{GitHostingGitLab, "https://gitlab.com:8443/org/repo.git", "", ""},
		{GitHostingGitLab, "http://gitlab.com/org/repo.git", "", ""},
		{GitHostingGitLab, "https://127.0.0.1/team/repo.git", "", ""},
		{GitHostingGitLab, "https://[::1]/team/repo.git", "", ""},
		{GitHostingGitLab, "https://gitlab.com/../repo.git", "", ""},
		{GitHostingGitLab, "https://gitlab.com/g%2Fx/repo.git", "", ""},
		{GitHostingGitLab, "https://gitlab.com/org/repo.git?token=secret", "", ""},
		{GitHostingGitLab, "https://gitlab.com/org/repo.git#secret", "", ""},
		{GitHostingGitLab, "../team/repo.git", "", ""},
		{GitHostingGitLab, "ext::anything://gitlab.com/team/repo.git", "", ""},
		{GitHostingGitLab, "git@-hostname.example:team/repo.git", "", ""},
		{GitHostingProvider("auto"), "https://gitlab.com/org/repo.git", "", ""},
	} {
		host, project, ok := gitHostingProject(tc.provider, tc.remote)
		if host != tc.host || project != tc.project || ok != (tc.host != "") {
			t.Errorf("resolve %q with %s = %q, %q, %v; want %q, %q", tc.remote, tc.provider, host, project, ok, tc.host, tc.project)
		}
	}
}

func gitHostingFixture(t *testing.T, name, script string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("scripted hosting CLI fixtures require POSIX sh")
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\nset -eu\n"+script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestGitHostingIgnoresGitEnvironmentRetargeting(t *testing.T) {
	root, other := t.TempDir(), t.TempDir()
	gitMust(t, root, "init", "-b", "main")
	gitMust(t, other, "init", "-b", "main")
	gitMust(t, root, "remote", "add", "origin", "https://github.com/right/project.git")
	gitMust(t, other, "remote", "add", "origin", "https://github.com/wrong/project.git")
	t.Setenv("GIT_DIR", filepath.Join(other, ".git"))
	t.Setenv("GIT_WORK_TREE", other)
	target, err := NewGitService(root).HostingTarget(t.Context(), "origin", GitHostingGitHub)
	if err != nil || target.Project != "right/project" {
		t.Fatalf("target = %+v, %v", target, err)
	}
}

func TestGitHostingReadsSelectedGitHubRemote(t *testing.T) {
	root := t.TempDir()
	gitMust(t, root, "init", "-b", "main")
	gitMust(t, root, "remote", "add", "origin", "https://github.com/unselected/project.git")
	gitMust(t, root, "remote", "add", "selected", "https://token:fixture-secret@github.com/Owner/Repo.git")
	gitMust(t, root, "remote", "set-url", "--push", "selected", "https://github.com/other/push.git")
	gitHostingFixture(t, "gh", `
[ "$1 $2 $3 $4 $5" = 'api --hostname github.com --method GET' ]
[ "$#" = 6 ]
[ "$GH_TOKEN" = fixture-token ]
[ "$GH_PROMPT_DISABLED" = 1 ]
[ "$GH_NO_UPDATE_NOTIFIER" = 1 ]
[ -z "${GH_REPO+x}" ]
[ ! -e .git ]
case "$6" in
  'repos/Owner/Repo/pulls?state=open&per_page=30&page=1')
    echo '[{"number":4,"title":"Open fixture","body":"omit in list","html_url":"https://github.com/Owner/Repo/pull/4","state":"open","draft":true,"updated_at":"2025-01-03T04:05:06Z","head":{"ref":"feature"},"base":{"ref":"main"},"user":{"login":"author"}}]';;
  'repos/Owner/Repo/pulls?state=open&per_page=1&page=2') echo '[]';;
  repos/Owner/Repo/pulls/4)
    echo '{"number":4,"title":"Merged fixture","body":"detail body","html_url":"https://github.com/Owner/Repo/pull/4","state":"closed","merged_at":"2025-01-03T04:05:06Z"}';;
  repos/Owner/Repo/pulls/5)
    echo '{"number":5,"title":"Wrong scope","html_url":"https://github.com/other/Repo/pull/5","state":"open"}';;
  *) echo 'fixture-secret' >&2; exit 1;;
esac
`)
	t.Setenv("GH_TOKEN", "fixture-token")
	t.Setenv("GH_REPO", "unselected/project")
	s := NewGitService(root)
	ctx := t.Context()
	target, err := s.HostingTarget(ctx, "selected", GitHostingGitHub)
	if err != nil || target != (GitHostingTarget{Remote: "selected", Provider: GitHostingGitHub, Host: "github.com", Project: "Owner/Repo"}) {
		t.Fatalf("target = %+v, %v", target, err)
	}
	rows, err := s.ListHostingReviews(ctx, GitHostingListRequest{Target: target})
	if err != nil || len(rows) != 1 || rows[0] != (GitHostingReview{
		Number: 4, Title: "Open fixture", URL: "https://github.com/Owner/Repo/pull/4", State: "open", Author: "author",
		Head: "feature", Base: "main", Draft: true, UpdatedAt: time.Date(2025, 1, 3, 4, 5, 6, 0, time.UTC),
	}) {
		t.Fatalf("list = %+v, %v", rows, err)
	}
	rows, err = s.ListHostingReviews(ctx, GitHostingListRequest{Target: target, Limit: 1, Page: 2})
	if err != nil || len(rows) != 0 {
		t.Fatalf("page two = %+v, %v", rows, err)
	}
	got, err := s.ViewHostingReview(ctx, GitHostingViewRequest{Target: target, Number: 4})
	if err != nil || got.Body != "detail body" || got.State != "merged" {
		t.Fatalf("view = %+v, %v", got, err)
	}
	if _, err := s.ViewHostingReview(ctx, GitHostingViewRequest{Target: target, Number: 5}); !errors.Is(err, errGitHostingResponse) {
		t.Fatalf("out-of-scope link error = %v", err)
	}
	if _, err := s.ViewHostingReview(ctx, GitHostingViewRequest{Target: target, Number: 6}); err == nil || strings.Contains(err.Error(), "fixture-secret") {
		t.Fatalf("CLI failure was not redacted: %v", err)
	}
	gitMust(t, root, "remote", "set-url", "selected", "https://github.com/Owner/Replacement.git")
	if _, err := s.ListHostingReviews(ctx, GitHostingListRequest{Target: target}); !errors.Is(err, ErrGitHostingTargetChanged) {
		t.Fatalf("stale target error = %v", err)
	}
}

func TestGitHostingReadsSelfManagedGitLab(t *testing.T) {
	root := t.TempDir()
	gitMust(t, root, "init", "-b", "main")
	gitMust(t, root, "remote", "add", "review", "git@gitlab.example.org:team/group/project.git")
	gitHostingFixture(t, "glab", `
[ "$1 $2 $3 $4 $5" = 'api --hostname gitlab.example.org --method GET' ]
[ "$#" = 6 ]
[ "$GITLAB_TOKEN" = fixture-token ]
[ "$GITLAB_HOST" = token-bound.example.org ]
[ -z "${GITLAB_API_HOST+x}" ]
[ -z "${GITLAB_REPO+x}" ]
[ "$NO_PROMPT" = 1 ]
[ "$GLAB_CHECK_UPDATE" = false ]
[ ! -e .git ]
row='{"id":9876,"iid":3,"title":"Review fixture","description":"MR detail","web_url":"https://gitlab.example.org/team/group/project/-/merge_requests/3","state":"opened","work_in_progress":true,"source_branch":"feature","target_branch":"main","author":{"username":"dev"}}'
case "$6" in
  'projects/team%2Fgroup%2Fproject/merge_requests?state=opened&per_page=30&page=1') printf '[%s]\n' "$row";;
  'projects/team%2Fgroup%2Fproject/merge_requests/3') printf '%s\n' "$row";;
  *) exit 1;;
esac
`)
	t.Setenv("GITLAB_TOKEN", "fixture-token")
	t.Setenv("GITLAB_HOST", "token-bound.example.org")
	t.Setenv("GITLAB_API_HOST", "unselected.example.org")
	t.Setenv("GITLAB_REPO", "unselected/project")
	s := NewGitService(root)
	ctx := t.Context()
	target, err := s.HostingTarget(ctx, "review", GitHostingGitLab)
	if err != nil || target != (GitHostingTarget{Remote: "review", Provider: GitHostingGitLab, Host: "gitlab.example.org", Project: "team/group/project"}) {
		t.Fatalf("target = %+v, %v", target, err)
	}
	rows, err := s.ListHostingReviews(ctx, GitHostingListRequest{Target: target})
	if err != nil || len(rows) != 1 || rows[0].Number != 3 || rows[0].Body != "" {
		t.Fatalf("list = %+v, %v", rows, err)
	}
	got, err := s.ViewHostingReview(ctx, GitHostingViewRequest{Target: target, Number: 3})
	if err != nil || got.Number != 3 || got.Body != "MR detail" || !got.Draft || got.Author != "dev" || got.Head != "feature" || got.Base != "main" || got.State != "open" {
		t.Fatalf("view = %+v, %v", got, err)
	}
}

func TestGitHostingBoundsAndCancellation(t *testing.T) {
	root := t.TempDir()
	gitMust(t, root, "init", "-b", "main")
	gitMust(t, root, "remote", "add", "origin", "https://github.com/owner/project.git")
	gitHostingFixture(t, "gh", `
case "$6" in
  repos/owner/project/pulls/1) head -c 4194305 /dev/zero;;
  repos/owner/project/pulls/2) exec sleep 15;;
  *) exit 1;;
esac
`)
	ctx := t.Context()
	s := NewGitService(root)
	target, err := s.HostingTarget(ctx, "origin", GitHostingGitHub)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ListHostingReviews(ctx, GitHostingListRequest{Target: target, Limit: 101}); err == nil {
		t.Fatal("accepted oversized page")
	}
	if _, err := s.ViewHostingReview(ctx, GitHostingViewRequest{Target: target, Number: 1}); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("oversized response error = %v", err)
	}
	deadline, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()
	if _, err := s.ViewHostingReview(deadline, GitHostingViewRequest{Target: target, Number: 2}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("deadline error = %v", err)
	}
}

func TestGitHostingMissingCLI(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("isolated PATH fixture uses a POSIX Git symlink")
	}
	root := t.TempDir()
	gitMust(t, root, "init", "-b", "main")
	gitMust(t, root, "remote", "add", "origin", "https://github.com/owner/project.git")
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.Symlink(gitPath, filepath.Join(bin, "git")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	s, ctx := NewGitService(root), t.Context()
	target, err := s.HostingTarget(ctx, "origin", GitHostingGitHub)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ListHostingReviews(ctx, GitHostingListRequest{Target: target}); err == nil || !strings.Contains(err.Error(), "Install gh") {
		t.Fatalf("missing CLI error = %v", err)
	}
}
