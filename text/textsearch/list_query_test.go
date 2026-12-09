package textsearch

import "testing"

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
