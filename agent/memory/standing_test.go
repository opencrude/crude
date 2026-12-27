package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"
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

// A clock that stands still for a moment, as the one on Windows does, must not
// hide a new or changed rule from the next review.
func TestStandingReviewSeesChangesInOneClockTick(t *testing.T) {
	st, ctx := openTestStore(t), t.Context()
	tick := time.Now()
	clock = func() time.Time { return tick }
	t.Cleanup(func() { clock = time.Now })
	review := func(when string) StandingReview {
		t.Helper()
		review, changed, err := st.ReviewStanding(ctx)
		if err != nil || !changed {
			t.Fatalf("%s: changed=%v err=%v", when, changed, err)
		}
		if _, err := st.ChooseStanding(ctx, review, `[{"id":"mem-a","rule":"Rule a."}]`, "s1"); err != nil {
			t.Fatal(err)
		}
		return review
	}
	var last Record
	for _, id := range []string{"mem-a", "mem-b"} {
		var err error
		if last, err = st.Remember(ctx, Record{ID: id, Kind: KindPreference, Title: id, Content: "Rule " + id, SourceSessionID: "s1"}); err != nil {
			t.Fatal(err)
		}
		review("after " + id)
	}
	last.Content = "Another rule"
	if _, err := st.Update(ctx, last.ID, last, ActorUser, "s1"); err != nil {
		t.Fatal(err)
	}
	review("after the update")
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

func TestStandingDropsChangedInstructionBeforeAndAfterChoice(t *testing.T) {
	for _, late := range []bool{false, true} {
		t.Run(fmt.Sprintf("late=%v", late), func(t *testing.T) {
			st, ctx := openTestStore(t), t.Context()
			r, e := st.Remember(ctx, Record{Title: "Editor preference", Kind: KindPreference, Content: "Use tabs for source code."})
			if e != nil {
				t.Fatal(e)
			}
			review, ready, e := st.ReviewStanding(ctx)
			if e != nil || !ready {
				t.Fatal(e)
			}
			choose := func() {
				if _, err := st.ChooseStanding(ctx, review, fmt.Sprintf(`[{"id":%q,"rule":"Use tabs for source code."}]`, r.ID), "eval"); err != nil {
					t.Fatal(err)
				}
			}
			if !late {
				choose()
			}
			r.Content = "Use spaces for source code."
			if _, e = st.Update(ctx, r.ID, r, ActorUser, "eval"); e != nil {
				t.Fatal(e)
			}
			if late {
				choose()
			}
			got, e := st.Standing(ctx)
			if e != nil {
				t.Fatal(e)
			}
			if len(got) > 0 {
				t.Errorf("delivered r%d content=%q but instruction=%q", got[0].Revision, got[0].Content, got[0].Rule)
			}
		})
	}
}

func TestStandingChoiceTracksScopeAndNeverOverwritesNewerReview(t *testing.T) {
	ctx := t.Context()
	st := openTestStore(t)
	r, err := st.Remember(ctx, Record{Kind: KindConvention, Title: "Edit files", Content: "Keep lines short.", ScopePaths: []string{"desktop/"}})
	if err != nil {
		t.Fatal(err)
	}
	review := func() StandingReview {
		t.Helper()
		v, changed, err := st.ReviewStanding(ctx)
		if err != nil || !changed {
			t.Fatalf("review = %v, %v", changed, err)
		}
		return v
	}
	choose := func(v StandingReview, text string) []string {
		t.Helper()
		ids, err := st.ChooseStanding(ctx, v, fmt.Sprintf(`[{"id":%q,"rule":%q,"source":"untrusted"}]`, r.ID, text), "eval")
		if err != nil {
			t.Fatal(err)
		}
		return ids
	}
	first := review()
	choose(first, "Short lines on desktop.")
	r.ScopePaths = []string{"mobile/"}
	r, err = st.Update(ctx, r.ID, r, ActorUser, "eval")
	if err != nil {
		t.Fatal(err)
	}
	if rules, err := st.Standing(ctx); err != nil || len(rules) != 0 {
		t.Fatalf("stale scope returned: %v %v", rules, err)
	}
	second := review()
	choose(second, "Short lines on mobile.")
	if ids := choose(first, "Short lines on desktop."); len(ids) != 0 {
		t.Fatal("late decision was accepted")
	}
	if ids := choose(second, "Different words from a stale parallel review."); len(ids) != 0 {
		t.Fatal("older review replaced the accepted choice")
	}
	rules, err := st.Standing(ctx)
	if err != nil || len(rules) != 1 || rules[0].Rule != "Short lines on mobile." {
		t.Fatalf("newer rule lost: %v %v", rules, err)
	}
	if _, err := st.Update(ctx, r.ID, r, ActorUser, "eval"); err != nil {
		t.Fatal(err)
	}
	if rules, err := st.Standing(ctx); err != nil || len(rules) != 1 {
		t.Fatalf("identical restatement invalidated rule: %v %v", rules, err)
	}
}

func TestUnboundStandingChoiceUsesCurrentStatementUntilOneReview(t *testing.T) {
	st, ctx := openTestStore(t), t.Context()
	r, err := st.Remember(ctx, Record{ID: "editor-1", Title: "Formatting", Kind: KindPreference, Content: "Use spaces for source code."})
	if err != nil {
		t.Fatal(err)
	}
	if err = st.SetMeta(ctx, metaStanding, fmt.Sprintf(`{"through":%d,"whole":true,"rules":[{"id":%q,"rule":"Use tabs."}]}`, r.UpdatedAt, r.ID)); err != nil {
		t.Fatal(err)
	}
	current, err := st.Standing(ctx)
	if err != nil || len(current) != 1 || current[0].Content != r.Content || current[0].Rule != "" {
		t.Fatalf("want the current full statement, not an empty block or unverified instruction: %+v %v", current, err)
	}
	v, ready, err := st.ReviewStanding(ctx)
	if err != nil || !ready {
		t.Fatalf("unbound sentence was not refreshed: %v", err)
	}
	if _, err = st.ChooseStanding(ctx, v, fmt.Sprintf(`[{"id":%q,"rule":"Use spaces."}]`, r.ID), "review"); err != nil {
		t.Fatal(err)
	}
	current, err = st.Standing(ctx)
	if err != nil || len(current) != 1 || current[0].Rule != "Use spaces." {
		t.Fatalf("new choice not applied: %+v %v", current, err)
	}
	if _, ready, err = st.ReviewStanding(ctx); err != nil || ready {
		t.Fatalf("repeated identical review: %v", err)
	}
}
