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

func nestedLists() string {
	var b strings.Builder
	for i := range 2000 {
		b.WriteString(strings.Repeat(" ", i*2))
		b.WriteString("- a\n")
	}
	return b.String()
}

func BenchmarkNestedLists(b *testing.B) {
	src := nestedLists()
	b.SetBytes(int64(len(src)))
	b.ReportAllocs()
	for b.Loop() {
		Parse(src, Extended)
	}
}

func TestNestedListsKeepEveryLevel(t *testing.T) {
	src := nestedLists() + "- sibling\n"
	doc := Parse(src, Extended)
	checkTree(t, doc, src)
	list := doc.Children[0]
	if len(list.Children) != 2 || src[list.Children[1].Start:list.Children[1].End] != "- sibling" {
		t.Fatal("outdenting did not return to the outer list")
	}
	for depth := range 2000 {
		item := list.Children[0]
		if list.Kind != List || !list.Tight || item.Kind != ListItem || src[item.Marker.Start:item.Marker.End] != "-" {
			t.Fatalf("wrong list or source marker at depth %d", depth)
		}
		if depth == 1999 {
			if len(item.Children) != 1 || src[item.Start:item.End] != "- a" {
				t.Fatal("lost the final item")
			}
			break
		}
		if len(item.Children) != 2 || item.Children[0].Kind != Paragraph {
			t.Fatalf("missing nested list at depth %d", depth)
		}
		list = item.Children[1]
	}
}

func BenchmarkUnclosedLinks(b *testing.B) {
	src := strings.Repeat("[a](<b", 30000)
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
		"spaced paths":     strings.Repeat("[a](b ", n),
		"spaced titles":    strings.Repeat("[a](b (c 'd ", n),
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
		"nested lists":  nestedLists(),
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
