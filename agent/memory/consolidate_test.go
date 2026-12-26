package memory

import (
	"fmt"
	"testing"
)

func TestCleanupRechecksKeeperScope(t *testing.T) {
	st, ctx := openTestStore(t), t.Context()
	var records []Record
	for _, title := range []string{"Release channel", "Tag releases"} {
		r, e := st.Remember(ctx, Record{Title: title, Content: "Use a preview tag.", AppliesWhen: "Desktop builds"})
		if e != nil {
			t.Fatal(e)
		}
		records = append(records, r)
	}
	changed := records[1]
	changed.AppliesWhen = "Mobile builds"
	if _, e := st.Update(ctx, changed.ID, changed, ActorUser, "eval"); e != nil {
		t.Fatal(e)
	}
	n, e := st.Retire(ctx, records, []Retirement{{Keep: 1, Retire: []int{0}}}, "eval")
	if e != nil {
		t.Fatal(e)
	}
	if n != 0 {
		t.Fatal("desktop rule retired against now-mobile rule")
	}
}

func TestCleanupReplacementDoesNotCountAsAgreement(t *testing.T) {
	st, ctx := openTestStore(t), t.Context()
	var records []Record
	for i, r := range []Record{{Title: "Release tag", Content: "Use preview tags."}, {Title: "Release tag", Content: "Use stable tags instead of preview tags."}} {
		r.Evidence = []Evidence{statement("test", fmt.Sprint(i), r.Content)}
		saved, e := st.Remember(ctx, r)
		if e != nil {
			t.Fatal(e)
		}
		records = append(records, saved)
	}
	n, e := st.Retire(ctx, records, []Retirement{{Keep: 1, Retire: []int{0}, Why: "replaced"}}, "eval")
	if e != nil {
		t.Fatal(e)
	}
	if n != 1 {
		t.Fatal("replacement was not retired")
	}
	got, e := st.Get(ctx, records[1].ID)
	if e != nil {
		t.Fatal(e)
	}
	if Statements(got) != 1 {
		t.Errorf("%d human confirmations for %q, want one", Statements(got), got.Content)
	}
}

func TestCleanupCreditRequiresSameAssertionAndScope(t *testing.T) {
	for _, tc := range []struct {
		why, when string
		count     int
	}{{"same", "build", 2}, {"same", "mobile build", 1}, {"covered", "build", 1}, {"replaced", "build", 1}, {"", "build", 1}, {"later", "build", 1}, {"other reason", "build", 1}} {
		t.Run(tc.why+"/"+tc.when, func(t *testing.T) {
			st, ctx := openTestStore(t), t.Context()
			var rows []Record
			for i, scope := range []string{tc.when, "build"} {
				r, err := st.Remember(ctx, Record{Title: fmt.Sprintf("Release %d", i), Content: "Use preview tags.", AppliesWhen: scope, Evidence: []Evidence{statement("eval", fmt.Sprint(i), "Use preview tags.")}})
				if err != nil {
					t.Fatal(err)
				}
				rows = append(rows, r)
			}
			if n, err := st.Retire(ctx, rows, []Retirement{{Keep: 1, Retire: []int{0}, Why: tc.why}}, "eval"); err != nil || n != 1 {
				t.Fatalf("retired %d, want one: %v", n, err)
			}
			kept, err := st.Get(ctx, rows[1].ID)
			if err != nil || Statements(kept) != tc.count {
				t.Fatalf("support = %d, want %d; %v", Statements(kept), tc.count, err)
			}
		})
	}
}
