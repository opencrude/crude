package memory

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestCatalogListsMemoriesAndReadsTheChoice(t *testing.T) {
	st, ctx := openTestStore(t), t.Context()
	remember := func(title, when string) Record {
		t.Helper()
		r, err := st.Remember(ctx, Record{Title: title, Content: "The whole text of " + title, AppliesWhen: when})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	first := remember("The test server\nhas key-only SSH", "Live network tests")
	second := remember("Text selection is gray", "")
	retired := remember("Text selection is blue", "")
	if err := st.Supersede(ctx, retired.ID, 1, second.ID, ActorUser, ""); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"mine", "older"} {
		if err := st.SaveSessionSummary(ctx, SessionSummary{SessionID: id, Title: "Work of " + id, Summary: "Done.", Outcome: "in-progress"}); err != nil {
			t.Fatal(err)
		}
	}
	list, err := st.Catalog(ctx, "mine")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(list.Text), "\n")
	if len(lines) != 3 || lines[0] != "[0] The test server has key-only SSH | when: Live network tests" || lines[1] != "[1] Text selection is gray" ||
		!strings.HasPrefix(lines[2], "[S0] Work of older (") || strings.Contains(list.Text, "whole text") {
		t.Fatalf("list:\n%s", list.Text)
	}
	before := list.Text[:strings.Index(list.Text, "[S0]")]
	remember("A newer one", "")
	if list, err = st.Catalog(ctx, "mine"); err != nil || !strings.HasPrefix(list.Text, before) || strings.Join(list.MemoryShards(), "") != before+"[2] A newer one\n" {
		t.Fatalf("a new memory changed the start of the list, so a provider cannot reuse it:\n%s", list.Text)
	}
	if numbers := list.Numbers(func(r Record) bool { return r.ID == second.ID }); len(numbers) != 1 || numbers[0] != "1" {
		t.Fatalf("numbers = %v", numbers)
	}
	for answer, want := range map[string]string{
		`[1, 0, "S0"]`: second.ID + " " + first.ID + " older",
		"The user wants [things].\n```json\n[0, 0, 99, -1, \"S7\", \"x\"]\n```": first.ID,
		`["1"]`: second.ID,
		`[]`:    "",
		"[1]\nThe choice [the newest fact] is above.": second.ID,
	} {
		records, sessions, err := list.Chosen(answer)
		if err != nil {
			t.Fatalf("%s: %v", answer, err)
		}
		var got []string
		for _, r := range records {
			got = append(got, r.ID)
		}
		for _, s := range sessions {
			got = append(got, s.SessionID)
		}
		if strings.Join(got, " ") != want {
			t.Errorf("%s chose %v, want %s", answer, got, want)
		}
	}
	if _, _, err := list.Chosen("I choose none."); err == nil {
		t.Fatal("an answer without a list was accepted")
	}
}

// A store of any size is listed whole, in parts that one request can read.
func TestCatalogListsEveryMemoryInParts(t *testing.T) {
	st, ctx := openTestStore(t), t.Context()
	for i := range 1100 {
		if _, err := st.Remember(ctx, Record{Title: fmt.Sprintf("Fact %d %s", i, strings.Repeat("w", 140)), Content: "y"}); err != nil {
			t.Fatal(err)
		}
	}
	list, err := st.Catalog(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	shards := list.Shards()
	if len(shards) < 2 || strings.Join(shards, "") != list.Text {
		t.Fatalf("%d parts of %d bytes", len(shards), len(list.Text))
	}
	seen := 0
	for _, shard := range shards {
		if len(shard) > shardBytes+shardBytes/4 || !strings.HasSuffix(shard, "\n") || !strings.HasPrefix(shard, "[") {
			t.Fatalf("a part breaks a line or is too long: %d bytes", len(shard))
		}
		seen += strings.Count(shard, "\n")
	}
	if seen != 1100 {
		t.Fatalf("%d of 1100 memories are listed", seen)
	}
}

// Cleanup writes no text of its own. It keeps the statements of the user, never
// takes a pinned record, and leaves what changed since the model read it.
func TestCleanupRetiresOnlyWhatAnotherRecordCovers(t *testing.T) {
	st, ctx := openTestStore(t), t.Context()
	var records []Record
	for i, r := range []Record{
		{Title: "Port 1080 has a proxy", Content: "SOCKS5 on 1080.", Evidence: []Evidence{statement("a", "1", "1080 is socks")}},
		{Title: "Use the SOCKS5 proxy", Content: "Port 1080 has a SOCKS5 proxy. Use it when a site is blocked.", Evidence: []Evidence{statement("b", "2", "use 1080")}},
		{Title: "Pinned proxy", Content: "1080.", Pinned: true},
		{Title: "Changed meanwhile", Content: "Proxy on 1080."},
		{Title: "Another subject", Content: "Gray selection."},
	} {
		saved, err := st.Remember(ctx, r)
		if err != nil {
			t.Fatal(i, err)
		}
		records = append(records, saved)
	}
	list, err := st.Catalog(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	groups, err := list.Groups("[[0, 1, 2, 3], [4], [1, 4], [77, 78]]")
	if err != nil || len(groups) != 1 || len(groups[0]) != 4 {
		t.Fatalf("groups = %v %v", groups, err)
	}
	rows, full := CleanupInput(groups)
	if len(rows) != 4 || !strings.Contains(rows[1], "when a site is blocked") || !strings.Contains(rows[1], `"n":1`) {
		t.Fatalf("rows = %v", rows)
	}
	if _, err := st.Update(ctx, records[3].ID, Record{Revision: 1, Content: "The proxy moved to 1081."}, ActorUser, "s"); err != nil {
		t.Fatal(err)
	}
	decisions, err := ParseRetirements("```json\n[{\"keep\": 1, \"retire\": [0, 1, 2, 3, 9], \"why\": \"same\"}, {\"keep\": 0, \"retire\": [1]}]\n```")
	if err != nil {
		t.Fatal(err)
	}
	retired, err := st.Retire(ctx, full, decisions, "cleanup")
	if err != nil || retired != 1 {
		t.Fatalf("retired %d %v, want only the covered record", retired, err)
	}
	gone, _ := st.Get(ctx, records[0].ID)
	stays, _ := st.Get(ctx, records[1].ID)
	if gone.Status != StatusSuperseded || gone.SupersededBy != stays.ID || stays.Status != StatusActive || stays.Content != records[1].Content || Statements(stays) != 2 {
		t.Fatalf("gone %+v\nstays %+v", gone, stays)
	}
	for _, i := range []int{2, 3, 4} {
		if r, _ := st.Get(ctx, records[i].ID); r.Status != StatusActive {
			t.Fatalf("%s was retired", r.Title)
		}
	}
}

// Memories saved within one tick of the clock keep the order they were saved in.
// Windows reads the clock about every 16 ms, and the ids are random.
func TestCatalogKeepsTheSavedOrderWithinOneTick(t *testing.T) {
	st, ctx := openTestStore(t), t.Context()
	var titles []string
	for i := range 8 {
		title := fmt.Sprintf("Memory %d", i)
		if _, err := st.Remember(ctx, Record{Title: title, Content: "Text of " + title}); err != nil {
			t.Fatal(err)
		}
		titles = append(titles, title)
	}
	if _, err := st.db.ExecContext(ctx, `UPDATE workspace_memories SET created_at=1`); err != nil {
		t.Fatal(err)
	}
	list, err := st.Catalog(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	for i, title := range titles {
		if !strings.Contains(list.Text, fmt.Sprintf("[%d] %s\n", i, title)) {
			t.Fatalf("%q is not number %d:\n%s", title, i, list.Text)
		}
	}
}

func TestCatalogAtKeepsHistoricalRevisionsAndDecisions(t *testing.T) {
	st, ctx := openTestStore(t), t.Context()
	save := func(title string) Record {
		t.Helper()
		r, err := st.Remember(ctx, Record{Title: title, Content: title + " was documented"})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	original := save("Original rule")
	retired := save("Still active")
	archived := save("Available before decay")
	prior := save("Prior statement")
	// Changes in one tick of a coarse clock get times after each other, so the
	// last one can be a little ahead of the clock.
	for time.Now().UnixNano() <= prior.UpdatedAt {
		time.Sleep(time.Millisecond)
	}
	cutoff := time.Now().UnixNano()
	// Feedback and summary timestamps have the host clock's resolution. Make
	// the later observation unambiguously later even on a coarse Windows clock.
	for time.Now().UnixNano() <= cutoff {
		time.Sleep(time.Millisecond)
	}
	if err := st.SetPinned(ctx, prior.ID, 1, true, ActorUser); err != nil {
		t.Fatal(err)
	}
	if err := st.Archive(ctx, []RevisionRef{{ID: archived.ID, Revision: 1}}, ActorConsolidation, "decayed"); err != nil {
		t.Fatal(err)
	}
	updated := original
	updated.Title = "Later decision"
	updated.Content = "Future revision"
	if _, err := st.Update(ctx, original.ID, updated, ActorUser, ""); err != nil {
		t.Fatal(err)
	}
	if err := st.Supersede(ctx, retired.ID, 1, original.ID, ActorUser, ""); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveSessionSummary(ctx, SessionSummary{SessionID: "future", Title: "Future session title", Summary: "not available at request time"}); err != nil {
		t.Fatal(err)
	}
	ref := RevisionRef{ID: prior.ID, Revision: 2}
	if err := st.Feedback(ctx, []Feedback{{RevisionRef: ref, Kind: FeedbackContradicted, Evidence: userEvidence(t, st, "late"), Actor: ActorUser}}); err != nil {
		t.Fatal(err)
	}
	list, err := st.CatalogAt(ctx, "", cutoff)
	if err != nil {
		t.Fatal(err)
	}
	if list.Text != "[0] Original rule\n[1] Still active\n[2] Available before decay\n[3] Prior statement\n" {
		t.Fatalf("history changed: %q", list.Text)
	}
	rs := list.Records()
	if rs[3].Pinned || rs[3].Revision != 1 {
		t.Fatal("a later pin changed the historical rule")
	}
	chosen, _, err := list.Chosen("[0]")
	if err != nil || len(chosen) != 1 || chosen[0].Revision != 1 || chosen[0].Content != original.Content || rs[0].Content != original.Content {
		t.Fatalf("wrong revision: %+v %v", chosen, err)
	}
	live, err := st.Catalog(ctx, "")
	if err != nil || !strings.HasPrefix(live.Text, "[0] Later decision\n[S0] Future session title") {
		t.Fatalf("live catalog changed: %s %v", live.Text, err)
	}
	now, err := st.CatalogAt(ctx, "", time.Now().UnixNano())
	if err != nil || live.Text != now.Text {
		t.Fatalf("late replay disagrees: %s %v", now.Text, err)
	}
	if err := st.Delete(ctx, prior.ID, 2); err != nil {
		t.Fatal(err)
	}
	past, err := st.CatalogAt(ctx, "", cutoff)
	if err != nil || strings.Contains(past.Text, prior.Title) {
		t.Fatalf("erased memory returned: %s %v", past.Text, err)
	}
}
