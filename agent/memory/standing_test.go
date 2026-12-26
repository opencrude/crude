package memory

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
)

// reviewIDs returns the record IDs of a standing review in order.
func reviewIDs(t *testing.T, review StandingReview) []string {
	t.Helper()
	var ids []string
	for _, row := range review.Records {
		var record struct{ ID string }
		if err := json.Unmarshal([]byte(row), &record); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, record.ID)
	}
	return ids
}

// A rule that the curator left out once must be shown again at the next
// review. Before, a later review had only the chosen and the changed records:
// a real workspace went from 8 standing rules to 2 of 246 preferences in a
// day, and "use inline Python for bulk edits" never reached a session again.
func TestStandingReviewShowsEveryRuleAgain(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	remember := func(id, content string) {
		t.Helper()
		if _, err := st.Remember(ctx, Record{ID: id, Kind: KindPreference, Title: id, Content: content, SourceSessionID: "s1"}); err != nil {
			t.Fatal(err)
		}
	}
	remember("mem-batch", "Batch related changes into a few large passes.")
	remember("mem-python", "Use inline Python for bulk edits when it is faster.")
	remember("mem-fix", "Fix failing tests that you find, also old ones.")

	review, changed, err := st.ReviewStanding(ctx)
	if err != nil || !changed {
		t.Fatalf("first review: changed=%v err=%v", changed, err)
	}
	if got := reviewIDs(t, review); len(got) != 3 {
		t.Fatalf("first review = %q, want all three", got)
	}
	if _, err := st.ChooseStanding(ctx, review, `[{"id":"mem-batch","rule":"Batch related changes."}]`, "s1"); err != nil {
		t.Fatal(err)
	}
	if _, changed, err := st.ReviewStanding(ctx); err != nil || changed {
		t.Fatalf("nothing changed, but a review would run: changed=%v err=%v", changed, err)
	}

	remember("mem-short", "Keep answers short.")
	review, changed, err = st.ReviewStanding(ctx)
	if err != nil || !changed {
		t.Fatalf("second review: changed=%v err=%v", changed, err)
	}
	got := reviewIDs(t, review)
	if len(got) != 4 || got[0] != "mem-batch" || got[1] != "mem-short" {
		t.Fatalf("second review = %q, want the chosen, the changed, then the rest", got)
	}
	for _, id := range []string{"mem-python", "mem-fix"} {
		if !slices.Contains(got, id) {
			t.Fatalf("second review %q lost %s, which the curator left out once", got, id)
		}
	}
	ids, err := st.ChooseStanding(ctx, review, `[{"id":"mem-batch","rule":"Batch related changes."},{"id":"mem-python","rule":"Use inline Python for bulk edits when faster."}]`, "s1")
	if err != nil || !slices.Equal(ids, []string{"mem-batch", "mem-python"}) {
		t.Fatalf("a rule shown again can be chosen again: %q %v", ids, err)
	}
	standing, err := st.Standing(ctx)
	if err != nil || len(standing) != 2 || standing[1].Rule != "Use inline Python for bulk edits when faster." {
		t.Fatalf("standing = %+v %v", standing, err)
	}
}

// A choice saved before every review read all records saw only some of them,
// so the next review reads them all once, even though none changed.
func TestStandingChoiceFromPartialReviewIsReviewedAgain(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	for _, id := range []string{"mem-a", "mem-b"} {
		if _, err := st.Remember(ctx, Record{ID: id, Kind: KindConvention, Title: id, Content: "Rule " + id, SourceSessionID: "s1"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.SetMeta(ctx, metaStanding, `{"through":9223372036854775807,"rules":[{"id":"mem-a","rule":"Rule a."}]}`); err != nil {
		t.Fatal(err)
	}
	review, changed, err := st.ReviewStanding(ctx)
	if err != nil || !changed {
		t.Fatalf("a partial choice must be reviewed again: changed=%v err=%v", changed, err)
	}
	if got := reviewIDs(t, review); !slices.Equal(got, []string{"mem-a", "mem-b"}) {
		t.Fatalf("review = %q", got)
	}
}
