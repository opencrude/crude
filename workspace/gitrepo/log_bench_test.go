package gitrepo

import (
	"bufio"
	"context"
	"strings"
	"testing"
)

func BenchmarkGitLogSparseSearch(b *testing.B) {
	const commit = "be891feea677ec5d2554f54cdfaaba11c7366559\x00\x00A. Reader\x002026-06-01T10:00:00Z\x00"
	candidates := strings.Repeat(commit+"Routine maintenance\x00\x00", 100_000) + commit + "Reconnect workspace\x00\x00"
	b.ReportAllocs()
	b.SetBytes(int64(len(candidates)))
	for b.Loop() {
		page, err := scanGitLog(context.Background(), bufio.NewScanner(strings.NewReader(candidates)), "", 50, 0, "reconnct", 0)
		if err != nil || len(page.Entries) != 1 || page.NextOffset != 100_001 {
			b.Fatalf("sparse walk lost the match: %+v, %v", page, err)
		}
	}
}
