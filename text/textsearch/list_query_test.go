package textsearch

import "testing"

func TestAutomaticRegexPreservesLiteralAndExplicitSearch(t *testing.T) {
	for _, query := range []string{`^mod(ule|el)\d+$`, `model[1-3]$`, `^MODEL.*2$`, `model\d{1,3}`} {
		q := CompileListQuery(query)
		if !q.Match("Model2") || q.Match("model.go") {
			t.Errorf("pattern %q", query)
		}
	}
	for _, query := range []string{`main.go`, `C++`, `[draft`, `file(`, `C:\docs\test.go`, `\\server\share\docs`} {
		f := CompileFilter(query)
		if f.Regex() || !f.Match(query) {
			t.Errorf("expected literal %q", query)
		}
	}
	m, err := Compile("a.*b", Options{})
	if err != nil || len(m.FindAll("acb", 0)) != 0 {
		t.Fatal("explicitly literal search changed")
	}
	m, err = CompileAutomatic("a.*b")
	if err != nil || len(m.FindAll("acb", 0)) != 1 {
		t.Fatal("implicit search missed expression")
	}
}

// A spelling-tolerant query still lists the exact name first: "python" also
// matches "Cython", but Python must lead the language list.
func TestListQueryRankPutsTheExactNameFirst(t *testing.T) {
	q := CompileListQuery("python")
	for _, name := range []string{"Cython", "Python 2", "Python", "IPython"} {
		if !q.Match(name) {
			t.Fatalf("%q does not match", name)
		}
	}
	if q.Rank("Python") != 0 || q.Rank("Python 2") != 1 || q.Rank("IPython") != 3 || q.Rank("Cython") != 4 {
		t.Fatalf("ranks: %d %d %d %d", q.Rank("Python"), q.Rank("Python 2"), q.Rank("IPython"), q.Rank("Cython"))
	}
	if CompileListQuery("view").Rank("Markdown Preview", "") != 3 || CompileListQuery("pre").Rank("Markdown Preview") != 2 {
		t.Fatal("word prefix and substring ranks")
	}
}
