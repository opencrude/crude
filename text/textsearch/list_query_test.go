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

func TestAutomaticCasePreference(t *testing.T) {
	for _, tc := range []struct{ query, first, second string }{
		{"agent", "agent", "Agent"}, {"Agent", "Agent", "agent"},
		{"Äpfel", "Äpfel", "äpfel"}, {`^ag.nt$`, "agent", "Agent"},
	} {
		list := CompileListQuery(tc.query)
		if !list.Match(tc.first) || !list.Match(tc.second) || list.Rank(tc.first) >= list.Rank(tc.second) {
			t.Errorf("list %q must prefer %q without excluding %q", tc.query, tc.first, tc.second)
		}
		for _, explicit := range []bool{false, true} {
			path := CompilePathFilter(tc.query)
			if explicit {
				m, err := Compile(tc.query, Options{Regex: list.filter.Regex()})
				if err != nil {
					t.Fatal(err)
				}
				path = NewPathQuery(tc.query, m)
			}
			_, a, okA := path.MatchPath(tc.first)
			_, b, okB := path.MatchPath(tc.second)
			if !okA || !okB || explicit && a != b || !explicit && a <= b {
				t.Errorf("path %q explicit=%v: %q=%d/%v, %q=%d/%v", tc.query, explicit, tc.first, a, okA, tc.second, b, okB)
			}
		}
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
	for _, pair := range [][2]string{{"Python", "python 2"}, {"Python 2", "IPython"}, {"IPython", "Cython"}} {
		if q.Rank(pair[0]) >= q.Rank(pair[1]) {
			t.Fatalf("%q should come before %q", pair[0], pair[1])
		}
	}
	if CompileListQuery("view").Rank("Markdown Preview", "") <= CompileListQuery("pre").Rank("Markdown Preview") {
		t.Fatal("word prefix and substring ranks")
	}
}
