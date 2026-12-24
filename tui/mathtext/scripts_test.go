package mathtext

import (
	"runtime"
	"strings"
	"testing"
)

func TestNestedAccentsMarkEachGraphemeOnce(t *testing.T) {
	const layers = 10
	src := strings.Repeat(`\overline{`, layers) + `\underline{\text{é A}}` + strings.Repeat(`}`, layers)
	marks := "\u0332" + strings.Repeat("\u0305", layers)
	want := "é" + marks + " A" + marks
	for _, display := range []bool{false, true} {
		rows, ok := ToUnicode(src, display)
		if !ok || len(rows) != 1 || rows[0] != want {
			t.Errorf("display=%t: got %d accent marks, want %d", display, strings.Count(strings.Join(rows, ""), "\u0305"), 2*layers)
		}
	}
}

func TestUnbracedCommandDepth(t *testing.T) {
	for _, cmd := range []string{`\frac1`, `\not`} {
		if _, ok := ToUnicode(strings.Repeat(cmd, maxMathDepth+1)+"=", false); ok {
			t.Errorf("%s bypassed the math depth limit", cmd)
		}
	}
}

func TestLongPrimeRun(t *testing.T) {
	const n = 1024
	src := "f" + strings.Repeat("'", n) + "^2"
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	rows, ok := ToUnicode(src, false)
	runtime.ReadMemStats(&after)
	if !ok || len(rows) != 1 || rows[0] != "f"+strings.Repeat("′", n)+"²" {
		t.Fatal("lost the primes or the following exponent")
	}
	// Copying all earlier prime nodes at each mark takes over 4 MiB.
	if used := after.TotalAlloc - before.TotalAlloc; used > 2<<20 {
		t.Errorf("allocated %d bytes for %d primes", used, n)
	}
}

func BenchmarkNestedAccents(b *testing.B) {
	src := strings.Repeat(`\overline{`, 12) + `xy` + strings.Repeat(`}`, 12)
	b.ReportAllocs()
	for b.Loop() {
		ToUnicode(src, true)
	}
}

func BenchmarkPrimeRun(b *testing.B) {
	src := "f" + strings.Repeat("'", 1024) + "^2"
	b.ReportAllocs()
	for b.Loop() {
		ToUnicode(src, false)
	}
}
