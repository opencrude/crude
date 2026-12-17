package mdsyntax

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// corpus joins the specification's examples into one large document.
func corpus(tb testing.TB, size int) string {
	var b strings.Builder
	examples := loadSpec(tb)
	for b.Len() < size {
		for _, e := range examples {
			b.WriteString(e.Markdown)
			b.WriteString("\n\n")
		}
	}
	return b.String()
}

func BenchmarkParse(b *testing.B) {
	src := corpus(b, 4<<20)
	b.SetBytes(int64(len(src)))
	b.ReportAllocs()
	for b.Loop() {
		Parse(src, Extended)
	}
}

// TestPathological checks inputs that make naive parsers quadratic.
func TestPathological(t *testing.T) {
	const n = 30000
	cases := map[string]string{
		"nested brackets":  strings.Repeat("[", n) + "a" + strings.Repeat("]", n),
		"nested emphasis":  strings.Repeat("*a ", n) + strings.Repeat(" a*", n),
		"unclosed emph":    strings.Repeat("a_", n),
		"unclosed links":   strings.Repeat("[a](b", n),
		"unclosed links 2": strings.Repeat("[a](<b", n),
		"backticks":        strings.Repeat("e`", n),
		"tick runs": func() string {
			var b strings.Builder
			for i := 1; i < 500; i++ {
				b.WriteString(strings.Repeat("`", i))
				b.WriteByte('a')
			}
			return b.String()
		}(),
		"nested quotes": strings.Repeat("> ", n) + "a",
		"nested lists": func() string {
			var b strings.Builder
			for i := range 2000 {
				b.WriteString(strings.Repeat(" ", i*2))
				b.WriteString("- a\n")
			}
			return b.String()
		}(),
		"definitions":   strings.Repeat("[a]: b\n", n) + strings.Repeat("[a] ", n),
		"html comments": strings.Repeat("<!-- ", n),
		"angle":         strings.Repeat("<a ", n),
		"dollars":       strings.Repeat("$a ", n),
		"table":         "|a|b|\n|-|-|\n" + strings.Repeat("|x|y|\n", n),
		"mixed delims":  strings.Repeat("*_~", n),
		"bang":          strings.Repeat("![", n),
		"emails":        strings.Repeat("a@b ", n),
	}
	for name, src := range cases {
		start := time.Now()
		doc := Parse(src, Extended)
		if d := time.Since(start); d > 2*time.Second {
			t.Errorf("%s: %v", name, d)
		}
		checkTree(t, doc, src)
	}
}

// BenchmarkParseDocs parses the repository's own Markdown documents.
func BenchmarkParseDocs(b *testing.B) {
	var docs strings.Builder
	_ = filepath.WalkDir("../..", func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(path, ".md") {
			if data, err := os.ReadFile(path); err == nil {
				docs.Write(data)
				docs.WriteString("\n\n")
			}
		}
		return nil
	})
	src := docs.String()
	b.SetBytes(int64(len(src)))
	b.ReportAllocs()
	for b.Loop() {
		Parse(src, Extended)
	}
}
