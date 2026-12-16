package textsearch

import (
	"slices"
	"strings"
	"testing"
)

func TestFuzzyRequiresCompleteQueryAndUsefulEvidence(t *testing.T) {
	for _, tc := range []struct {
		value, query string
		want         bool
	}{
		{"main.go", "mg", true}, {"HandleWorkspaceEvent", "hwe", true},
		{"workspace_registry.md", "wsreg", true}, {"tui/editor/render.go", "ter", true},
		{"file_picker.go", "flpkr", true}, {"reconnect", "reconnct", true},
		{"agents.go", "agent", true}, {"subagent.go", "agent", true},
		{"casegen_test.go", "agent", false}, {"usage_integrity_test.go", "agent", false},
		{"pipeline_agreement_test.go", "agent", false}, {"control_argument_lines_test.go", "agent", false},
		{"active_thinking_benchmark_test.go", "agent", false}, {"accounts_regression_test.go", "agent", false},
		{"Über.txt", "üb", true}, {"界文件.go", "界文", true},
		{"main.go", "mystery", false}, {"one n", "needle", false},
		{"nobody is ever expected to deliver a lovely example", "needle", false},
		{"abcdefghijklmnopqrstuvwxyzz", "acegkqz", false},
		{"ab", "aa", false}, {"ababab", "abab", true},
		{"foo", "foo bar", false}, {"alpha beta", "ab", false},
		{strings.Repeat("x", 40000) + "target", "target", true},
	} {
		pos, _, ok := Fuzzy(tc.value, tc.query, false)
		if ok != tc.want {
			t.Errorf("%q / %q matched=%v positions=%v", tc.value, tc.query, ok, pos)
		}
		if ok && len(pos) != len([]rune(strings.Join(strings.Fields(tc.query), ""))) {
			t.Fatal("partial query accepted")
		}
	}
}

func TestCompiledFuzzyKeepsTermsAndDetachedSourcePositions(t *testing.T) {
	matcher := CompileFuzzy("beta alpha", false)
	for range 8 {
		t.Run("concurrent", func(t *testing.T) {
			t.Parallel()
			for range 100 {
				positions, _, ok := matcher.Match("Alpha beta")
				if !ok || !slices.Equal(positions, []int{0, 1, 2, 3, 4, 6, 7, 8, 9}) {
					t.Fatalf("positions=%v matched=%v", positions, ok)
				}
				positions[0] = 100 // Returned results never alias query or pooled scratch.
				if _, _, ok := matcher.Match("alpha gamma"); ok {
					t.Fatal("partial phrase accepted")
				}
			}
		})
	}
}

// A phrase is a set of terms. Each term must match inside one token: letters
// scattered across prose are not a suggestion (Find in Files showed "direction
// is" as a hit on "Apply direction at each screen root; ... logical start").
func TestFuzzyPhraseTermsMatchInsideTokens(t *testing.T) {
	for _, tc := range []struct {
		value, query string
		want         bool
	}{
		{"// Apply direction at each screen root; descendants use logical start/end layout.", "direction is", false},
		{"const direction = isRTL ? 'rtl' : 'ltr';", "direction is", true},
		{"const inputDirection = isRTL ? { textAlign: 'right' } : undefined;", "direction is", true},
		{"src/app/index.tsx", "app idx", true},
		{"alpha beta", "beta alpha", true},
		{"alpha beta", "alpha gamma", false},
	} {
		pos, _, ok := Fuzzy(tc.value, tc.query, false)
		if ok != tc.want {
			t.Errorf("%q / %q matched=%v positions=%v", tc.value, tc.query, ok, pos)
		}
	}
}

func TestListQuerySearchesIdentityFieldsWithoutWeakProseHits(t *testing.T) {
	for _, tc := range []struct {
		query, name, title, prose string
		want                      bool
	}{
		{"yagmur   supoprt", "Yagmur", "Multi-repository Git support", "", true},
		{"supporrt yagmur", "Yagmur", "Multi-repository Git support", "", true},
		{"multirepository", "Yagmur", "Multi-repository Git support", "", true},
		{"workspace regstry", "", `C:\src\Workspace Registry`, "", true},
		{"über", "ÜBER", "", "", true},
		{"review link", "Review API", "", "Checked a broken link", true},
		{"needle", "Review API", "", "nobody is ever expected to deliver a lovely example", false},
		{"aad", "Ada", "Review API", "", true},
		{"afa", "Ada", "Review API", "", false},
		{"42", "Project 41", "location-41", "", false},
		{"support alpha", "Yagmur", "Multi-repository Git support", "", false},
	} {
		if got := CompileListQuery(tc.query).MatchWithProse(tc.prose, tc.name, tc.title); got != tc.want {
			t.Errorf("query %q on %q, %q, %q: match=%t, want %t", tc.query, tc.name, tc.title, tc.prose, got, tc.want)
		}
	}
}
