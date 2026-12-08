package langserver

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// A user names the changed file, or a directory of it, as a whole word. A
// directory name that most candidates contain says nothing about use.
func TestDependentScanFindsUsersByWholeNames(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	caller := write("caller.go", "package app\n\nimport \"crude/tui/rendering\"\n\nvar w = rendering.VisibleWidth(\"x\")\n")
	longer := write("longer.go", "package app\n\n// renderings and renderingX are other words.\nvar src = 1\n")
	scoped := write("scoped.ts", "import { model } from \"@crude-fallback/model\";\n")
	stem := write("stem.c", "#include \"ansi.h\"\nint src;\n")
	plain := write("plain.go", "package src\n")
	sc := dependentScan{
		names:      []string{"ansi", "rendering", "crude-fallback", "src"},
		stem:       []bool{true, false, false, false},
		candidates: []string{caller, longer, scoped, stem, plain},
	}
	got := sc.users(make([]byte, dependentScanBytes), true)
	want := []string{caller, scoped, stem}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("users = %v, want %v", got, want)
	}
	// For files that show problems any name counts: a mistake costs a grey
	// row that is checked again at once.
	if got := sc.users(make([]byte, dependentScanBytes), false); len(got) != 5 || got[1] != longer || got[4] != plain {
		t.Fatalf("users without the generic filter = %v", got)
	}
	sc.every = true
	if got := sc.users(make([]byte, dependentScanBytes), true); len(got) != len(sc.candidates) {
		t.Fatalf("a scan of too many changes returned %d of %d candidates", len(got), len(sc.candidates))
	}
}

// One scan over a large project: each candidate's head is read once,
// whatever the number of changed names. Matching one regular expression per
// name kept 517 cleared errors counted for seconds after a repair.
func BenchmarkDependentScan(b *testing.B) {
	sc := benchScan(b)
	buf := make([]byte, dependentScanBytes)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		sc.users(buf, true)
	}
}

// benchScan is 1,024 source files and the names of 200 changed files.
func benchScan(b *testing.B) dependentScan {
	dir := b.TempDir()
	var head strings.Builder
	for head.Len() < dependentScanBytes {
		head.WriteString("import \"crude/internal/text\"\nfunc helper(value int) int { return value * 2 } // ordinary source text\n")
	}
	sc := dependentScan{}
	for i := range 1024 {
		path := filepath.Join(dir, "file"+strconv.Itoa(i)+".go")
		if err := os.WriteFile(path, []byte(head.String()), 0o600); err != nil {
			b.Fatal(err)
		}
		sc.candidates = append(sc.candidates, path)
	}
	for i := range 200 {
		sc.names = append(sc.names, "changed"+strconv.Itoa(i))
		sc.stem = append(sc.stem, i%2 == 0)
	}
	sc.names = append(sc.names, "text", "crude-fallback")
	sc.stem = append(sc.stem, false, false)
	return sc
}
