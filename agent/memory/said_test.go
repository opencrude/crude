package memory

import "testing"

// Only what the user said may replace a choice of the code.
func TestSaidNeedsTheUsersOwnWords(t *testing.T) {
	user := Evidence{SessionID: "s", MessageID: "m", Kind: EvidenceUser}
	tool := Evidence{SessionID: "s", ToolCallID: "c", Kind: EvidenceTool}
	claim := Evidence{SessionID: "s", MessageID: "a", Kind: EvidenceAssistant}
	for name, tc := range map[string]struct {
		record Record
		want   bool
	}{
		"remembered by hand":   {Record{Source: SourceUser, Kind: KindFact}, true},
		"a fact they stated":   {Record{Kind: KindFact, Evidence: []Evidence{user}}, true},
		"a preference":         {Record{Kind: KindPreference, Evidence: []Evidence{user, tool}}, true},
		"a fact from a tool":   {Record{Kind: KindFact, Evidence: []Evidence{user, tool}}, false},
		"a claimed convention": {Record{Kind: KindConvention, Evidence: []Evidence{user, claim}}, false},
		"no user words":        {Record{Kind: KindPreference, Evidence: []Evidence{tool}}, false},
		"no evidence":          {Record{Kind: KindPreference}, false},
	} {
		if got := Said(tc.record); got != tc.want {
			t.Errorf("%s: Said = %v, want %v", name, got, tc.want)
		}
	}
}
