package workspace

import (
	"os"
	"testing"
)

// BenchmarkGitDenseStagedReview measures the actual commit review beside
// thousands of unchanged gitlinks. Stage README in the disposable fixture.
func BenchmarkGitDenseStagedReview(b *testing.B) {
	root := os.Getenv("CRUDE_GIT_SCALE_ROOT")
	if root == "" {
		b.Skip("set CRUDE_GIT_SCALE_ROOT to the prepared fixture")
	}
	service := NewGitService(root)
	b.ReportAllocs()
	for b.Loop() {
		review, err := service.ReviewCommit(b.Context())
		if err != nil || len(review.Comparisons) != 1 || review.Comparisons[0].Path != "README" {
			b.Fatalf("expected exactly the staged README: %v", err)
		}
	}
}

// BenchmarkGitCommonLocalBranches measures the header's branch-name read,
// not the subsequent status and index review before a group checkout.
func BenchmarkGitCommonLocalBranches(b *testing.B) {
	root := os.Getenv("CRUDE_GIT_SCALE_ROOT")
	if root == "" {
		b.Skip("set CRUDE_GIT_SCALE_ROOT to the prepared fixture")
	}
	s := NewGitService(root)
	roots, err := s.Repositories(b.Context())
	if err != nil || len(roots) != 2001 {
		b.Fatalf("expected 2,001 worktrees: %v", err)
	}
	for b.Loop() {
		names, err := s.CommonLocalBranches(b.Context(), roots)
		if err != nil || len(names) != 1 || names[0] != "main" {
			b.Fatalf("unexpected common branches %v: %v", names, err)
		}
	}
}
