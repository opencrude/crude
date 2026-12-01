package workspace

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestGitLineHistoryUsesExactLiteralRangeAndWorktree(t *testing.T) {
	outer := gitLogFixture(t)
	const name = "[target].txt"
	writeGitLineHistoryFile(t, outer, name, "before\nsecond\n", "outer history")
	root := filepath.Join(outer, "nested")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	gitLogRun(t, root, "init", "--initial-branch=main")
	gitLogRun(t, root, "config", "user.name", "Nested Owner")
	gitLogRun(t, root, "config", "user.email", "nested@example.test")
	initial := writeGitLineHistoryFile(t, root, name, "before\nsecond\n", "initial")
	second := writeGitLineHistoryFile(t, root, name, "before\nchanged\n", "touch second line")
	const text = "after\nchanged\n"
	head := writeGitLineHistoryFile(t, root, name, text, "touch first line")
	outerGit := NewGitService(outer)
	service, err := outerGit.Repository(root)
	if err != nil {
		t.Fatal(err)
	}
	query := GitLineHistoryQuery{Path: filepath.Join(root, name), Digest: GitLineHistoryDigest(text), First: 2, Last: 2}
	result, err := service.LineHistory(t.Context(), query)
	if err != nil || result.Head != head || result.Page.RepositoryRoot != root || result.Page.HasMore {
		t.Fatalf("line history = %+v, %v", result, err)
	}
	assertGitLogHashes(t, result.Page.Entries, second, initial)
	if _, err := outerGit.LineHistory(t.Context(), query); err == nil {
		t.Fatal("outer repository accepted a range owned by a nested worktree")
	}
	if err := os.WriteFile(query.Path, []byte("new zero line\n"+text), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := service.LineHistory(t.Context(), query); !errors.Is(err, ErrGitLineHistoryChanged) {
		t.Fatalf("moved working tree file: got %v, want changed file refusal", err)
	}
	query.Digest = GitLineHistoryDigest("new zero line\n" + text)
	query.First, query.Last = 3, 3
	if _, err := service.LineHistory(t.Context(), query); !errors.Is(err, ErrGitLineHistoryChanged) {
		t.Fatalf("moved saved editor range: got %v, want changed file refusal", err)
	}
}

func TestGitLineHistoryPagingAnchorsCommitAndAcceptsCRLF(t *testing.T) {
	root := gitLogFixture(t)
	const name = "story.txt"
	gitLogRun(t, root, "config", "core.autocrlf", "false")
	var hashes []string
	var text string
	for i := range 31 {
		text = fmt.Sprintf("revision %d\n", i)
		hashes = append(hashes, writeGitLineHistoryFile(t, root, name, text, text))
	}
	file := filepath.Join(root, name)
	if err := os.WriteFile(file, []byte("revision 30\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	service := NewGitService(root)
	query := GitLineHistoryQuery{Path: file, Digest: GitLineHistoryDigest("revision 30\r\n"), First: 1, Last: 1}
	result, err := service.LineHistory(t.Context(), query)
	if err != nil || len(result.Page.Entries) != 30 || !result.Page.HasMore || result.Page.Entries[0].Hash != hashes[30] {
		t.Fatalf("first page len=%d hasMore=%t err=%v", len(result.Page.Entries), result.Page.HasMore, err)
	}
	gitLogRun(t, root, "commit", "--allow-empty", "-m", "HEAD advances after first page")
	query.Head, query.Offset = result.Head, len(result.Page.Entries)
	result, err = service.LineHistory(t.Context(), query)
	if err != nil || result.Head != hashes[30] || result.Page.HasMore {
		t.Fatalf("second page = %+v, %v", result, err)
	}
	assertGitLogHashes(t, result.Page.Entries, hashes[0])
}

func writeGitLineHistoryFile(t *testing.T, root, name, text, subject string) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	gitLogRun(t, root, "--literal-pathspecs", "add", "--", name)
	gitLogRun(t, root, "commit", "-m", subject)
	return gitLogRun(t, root, "rev-parse", "HEAD")
}
