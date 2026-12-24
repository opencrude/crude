package mathtext

import (
	"strings"
	"testing"
)

func sparseMatrix(rows, cols int) string {
	return `\begin{matrix}` + strings.Repeat(`a&`, cols-1) + `a` + strings.Repeat(`\\b`, rows-1) + `\end{matrix}`
}

func TestSparseMatrixDisplayBounds(t *testing.T) {
	if rows, ok := ToUnicode(sparseMatrix(maxMathRows, 3), true); !ok || len(rows) != maxMathRows {
		t.Fatalf("at limit: %d rows, ok=%t", len(rows), ok)
	}
	src := sparseMatrix(maxMathRows+1, 64)
	if rows, ok := ToUnicode(src, false); !ok || len(rows) != 1 || !strings.Contains(rows[0], "b") {
		t.Fatal("inline math lost the sparse rows")
	}
	if _, ok := ToUnicode(src, true); ok {
		t.Fatal("display accepted too many rows")
	}
	// Row count alone proves this cannot fit. Never allocate the missing cells.
	small := testing.AllocsPerRun(1, func() { ToUnicode(sparseMatrix(maxMathRows+1, 64), true) })
	large := testing.AllocsPerRun(1, func() { ToUnicode(sparseMatrix(4*maxMathRows, 64), true) })
	if large > small*3 {
		t.Fatalf("missing cells materialized: %.0f vs %.0f allocations", large, small)
	}
}

func BenchmarkSparseDisplayGrid(b *testing.B) {
	src := sparseMatrix(256, 256)
	b.ReportAllocs()
	for b.Loop() {
		ToUnicode(src, true)
	}
}
