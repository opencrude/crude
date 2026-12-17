package memory

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestCuratorRetainsTheCitedExampleWithoutRewritingIt(t *testing.T) {
	const block = "```sh\nexport MODE=CaseSensitive\n  ./run --fast\n```"
	const rule = "For offline builds reuse this setup."
	result, err := ParseExtraction(`{"memories":[{"kind":"convention","title":"Offline builds","content":"Use the project setup.","example_from":0,"evidence":[0]}]}`)
	if err != nil {
		t.Fatal(err)
	}
	ground := func(text string) []Record {
		o := Observation{Evidence: statement("s", "m", text), Turn: 1}
		return GroundExtraction(result, []Observation{o}, "s", "test")
	}
	got := ground(rule + "\n" + block)
	if len(got) != 1 || !strings.HasSuffix(got[0].Content, block) {
		t.Fatalf("lost literal project example: %+v", got)
	}
	if assertionText(got[0].Content) == assertionText(strings.ToLower(got[0].Content)) {
		t.Fatal("consolidation treats case-sensitive syntax as equivalent")
	}
	for _, invalid := range []string{rule, block + "\n" + block, "```\n[redacted]\n```", "```\n[... 55 bytes omitted ...]\n```", "```\npartial"} {
		if got := ground(invalid); len(got) != 0 {
			t.Errorf("saved a broken or ambiguous example: %q", invalid)
		}
	}
	result.Memories[0].Evidence = []int{1}
	if got := GroundExtraction(result, []Observation{{Evidence: statement("s", "m", block)}, {Evidence: statement("s", "n", rule)}}, "s", "test"); len(got) != 0 {
		t.Fatal("copied an uncited observation")
	}
}

func TestSelectiveRecallRejectsFillerAndFindsTheAudit(t *testing.T) {
	st := openTestStore(t)
	ctx := t.Context()
	for i := range 40 {
		_, err := st.Remember(ctx, Record{Title: fmt.Sprintf("Certificate picker %d", i),
			Content: "Show a live countdown while the remote connection is available.", Importance: 100,
			Evidence: []Evidence{statement("a", "1", "Countdown"), statement("b", "2", "Countdown")}})
		if err != nil {
			t.Fatal(err)
		}
	}
	audit, err := st.Remember(ctx, Record{Title: "Memory ranker exposure audit lives in workspace.db",
		Content:     "Look in the memory_exposures table. It shows what the ranker loaded, not feedback.",
		AppliesWhen: "Auditing which memories were loaded by the memory ranker."})
	if err != nil {
		t.Fatal(err)
	}
	for _, indexed := range []bool{true, false} {
		st.ftsOK = indexed
		for _, text := range []string{"temp! we have temp", "the and if", "I want live feedback for caret movement", "Move this to the existing folder", ""} {
			got, err := st.Recall(ctx, RecallQuery{Automatic: true, Text: text, ActivePaths: []string{"certificate/picker.go"}})
			if err != nil || len(got) != 0 {
				t.Errorf("indexed=%v: %q got %d records, err=%v", indexed, text, len(got), err)
			}
		}
		got, err := st.Recall(ctx, RecallQuery{Automatic: true, Text: "What memory got retrieved between compactions? Report what memories got injected and how relevant they were."})
		if err != nil || len(got) != 1 || got[0].ID != audit.ID {
			t.Errorf("indexed=%v: audit missing, got %d, err=%v", indexed, len(got), err)
		}
	}
}

func TestSelectiveRecallKeepsTheSubjectBesideNumericSamples(t *testing.T) {
	st := openTestStore(t)
	want, err := st.Remember(t.Context(), Record{Title: "Jet fuel ledger", Content: "A negative quantity is a return.", AppliesWhen: "Jet fuel ledger exports"})
	if err != nil {
		t.Fatal(err)
	}
	var data strings.Builder
	data.WriteString("Check the jet fuel ledger export for refunds in this batch: ")
	for i := range 200 {
		fmt.Fprintf(&data, "%d ", 1200000000+i)
	}
	got, err := st.Recall(t.Context(), RecallQuery{Text: data.String(), Automatic: true})
	if err != nil || len(got) != 1 || got[0].ID != want.ID {
		t.Fatalf("bulk values displaced the subject: %v %v", got, err)
	}
}

func TestBriefCorrectionDoesNotRecallEveryUseOfAFolder(t *testing.T) {
	st := openTestStore(t)
	for _, record := range []Record{
		{Title: "Put website designs in a temp folder", AppliesWhen: "Making website sketches", Content: "Keep experiments outside the repository."},
		{Title: "Use temp profiles for a risky upgrade", AppliesWhen: "Testing a risky upgrade", Content: "Never change the live profile."},
	} {
		if _, err := st.Remember(t.Context(), record); err != nil {
			t.Fatal(err)
		}
	}
	q := RecallQuery{Text: "temp! we have temp", PriorTask: "Create a mixed-direction markup sample.", Automatic: true}
	if got, err := st.Recall(t.Context(), q); err != nil || len(got) != 0 {
		t.Fatalf("unrelated folder rules: %v %v", got, err)
	}
	q.PriorTask = "Create website sketches."
	if got, err := st.Recall(t.Context(), q); err != nil || len(got) != 1 || !strings.Contains(got[0].Title, "website") {
		t.Fatalf("expected just the relevant workflow: %v %v", got, err)
	}
}

func TestVersionSpecificWorkflowDoesNotCrossVersions(t *testing.T) {
	st := openTestStore(t)
	r, err := st.Remember(t.Context(), Record{
		Title: "Orchid v2.4 verified projection", Content: "Apply the stored projection once.",
		AppliesWhen: "Importing Orchid v2.4 billing reports",
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []RecallQuery{
		{Automatic: true, Text: "Audit Orchid v2.5 billing reports."},
		{Ranking: true, Text: "Audit Orchid v2.5 billing reports.", PriorTask: "Import Orchid v2.4 reports."},
		{Automatic: true, Text: "Any problems with orchid plants in a garden?"},
	} {
		if got, err := st.Recall(t.Context(), q); err != nil || len(got) > 0 {
			t.Errorf("%s: selected a version-specific rule: %v %v", q.Text, got, err)
		}
	}
	for _, q := range []RecallQuery{
		{Automatic: true, Text: "Audit Orchid v2.4 billing reports."},
		{Automatic: true, Text: "Orchid billing reports", PriorTask: "Import Orchid v2.4 reports."},
		{IncludeArchived: true, Text: "Orchid"},
	} {
		if got, err := st.Recall(t.Context(), q); err != nil || len(got) != 1 || got[0].ID != r.ID {
			t.Errorf("%s: applicable or explicitly requested rule missing: %v %v", q.Text, got, err)
		}
	}
}

func TestSelectiveRecallHandlesDuplicatesWithoutErasingEvidence(t *testing.T) {
	st := openTestStore(t)
	ctx := t.Context()
	base := Record{Title: "Inventory snapshot rule", Content: "Use a read-only snapshot."}
	first, err := st.Remember(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Remember(ctx, Record{Title: base.Title, Content: first.ID}); err == nil {
		t.Fatal("pointer saved as knowledge")
	}
	if _, err := st.Remember(ctx, base); err != nil {
		t.Fatal(err)
	}
	old, err := st.Remember(ctx, Record{Title: base.Title, Content: "Temporary assertion"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`UPDATE workspace_memories SET content=? WHERE id=?`, first.ID, old.ID); err != nil {
		t.Fatal(err)
	}
	for _, q := range []RecallQuery{{Automatic: true}, {Ranking: true}, {IncludeArchived: true}} {
		q.Text = base.Title
		got, err := st.Recall(ctx, q)
		want := 1
		if q.IncludeArchived {
			want = 3
		}
		if err != nil || len(got) != want || got[0].ID == old.ID && !q.IncludeArchived {
			t.Fatalf("want %d, got %d, error %v", want, len(got), err)
		}
		if !q.IncludeArchived {
			seen := RevisionRef{ID: got[0].ID, Revision: got[0].Revision}
			if q.Automatic {
				q.Exclude = map[RevisionRef]bool{seen: true}
			} else {
				q.WasShown = func(ref RevisionRef) (bool, error) { return ref == seen, nil }
			}
			if repeated, err := st.Recall(ctx, q); err != nil || len(repeated) != 0 {
				t.Fatalf("same assertion came back under another ID: %v %v", repeated, err)
			}
		}
	}
}

func TestCorrectionVetoIsGroundedAndRevisionSpecific(t *testing.T) {
	st := openTestStore(t)
	ctx := t.Context()
	r, err := st.Remember(ctx, Record{Title: "Copper invoice", Content: "Charge 19 cents.", SourceSessionID: "old"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveSessionSummary(ctx, SessionSummary{SessionID: "old", Title: r.Title, Summary: r.Content, Outcome: "in-progress"}); err != nil {
		t.Fatal(err)
	}
	const quote = "The Copper invoice fee is no longer 19 cents."
	o := Observation{Evidence: statement("s", "h", quote), Turn: 1}
	ref := RevisionRef{r.ID, r.Revision}
	index := 0
	proposal := Assessment{RevisionRef: ref, Kind: FeedbackContradicted, Observation: &index, Quote: quote}
	ground := func(a Assessment) []Feedback {
		return GroundFeedback(ExtractionResult{Feedback: []Assessment{a}}, []Observation{o}, "s", map[string]Record{r.ID: r})
	}
	for _, invalidate := range []func(*Assessment){
		func(a *Assessment) { a.Observation = nil }, func(a *Assessment) { a.Revision++ },
		func(a *Assessment) { a.ID = "absent" }, func(a *Assessment) { a.Quote = "The Copper invoice was fantastic." },
	} {
		bad := proposal
		invalidate(&bad)
		if len(ground(bad)) != 0 {
			t.Fatal("accepted unsupported assessment")
		}
	}
	if err := st.Feedback(ctx, ground(proposal)); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("unrecorded judgment: %v", err)
	}
	if err := st.RecordTurn(ctx, TurnRecord{SessionID: "s", Turn: 1, UserText: quote, Observations: []Observation{o}}); err != nil {
		t.Fatal(err)
	}
	if err := st.Feedback(ctx, ground(proposal)); err != nil {
		t.Fatal(err)
	}
	if summaries, err := st.RelatedSummaries(ctx, "later", r.Title); err != nil || len(summaries) != 0 {
		t.Fatalf("the old advice returned via history: %+v %v", summaries, err)
	}
	for _, kind := range []string{"automatic", "ranked"} {
		if err := st.Expose(ctx, []RevisionRef{ref}, "consumer", kind); !errors.Is(err, ErrRevisionConflict) {
			t.Fatal("late decision reintroduced contradicted advice")
		}
	}
	for _, q := range []RecallQuery{{Automatic: true}, {Ranking: true}} {
		q.Text = r.Title
		if hits, err := st.Recall(ctx, q); err != nil || len(hits) != 0 {
			t.Fatalf("contradicted revision still injected: %v %v", hits, err)
		}
	}
	if _, err := st.Update(ctx, r.ID, Record{Revision: 1, Content: "Charge 25 cents."}, ActorUser, "correction"); err != nil {
		t.Fatal(err)
	}
	if hits, err := st.Recall(ctx, RecallQuery{Text: r.Title, Automatic: true}); err != nil || len(hits) != 1 || hits[0].Revision != 2 {
		t.Fatal("correction not available", err)
	}
}

func TestUsingAProcedureIsNotNewSupport(t *testing.T) {
	st := openTestStore(t)
	ctx := t.Context()
	const title = "Settlement ledger rule"
	const rule = "For the settlement ledger subtract 17 cents per remaining order."
	r, err := st.Remember(ctx, Record{Title: title, Content: rule, Kind: KindConvention})
	if err != nil {
		t.Fatal(err)
	}
	for i, text := range []string{"Reconcile the settlement ledger. Find the net payable in cents.", "For the settlement ledger subtract 31 cents per remaining order.", rule} {
		turn := i + 1
		e := statement("work", fmt.Sprint(turn), text)
		if err := st.RecordTurn(ctx, TurnRecord{SessionID: "work", Turn: turn, UserText: text, Observations: []Observation{{Evidence: e, Turn: turn}}}); err != nil {
			t.Fatal(err)
		}
		generation, err := st.KnowledgeGeneration(ctx)
		if err != nil {
			t.Fatal(err)
		}
		batch := ExtractionBatch{SessionID: "work", ExpectedWatermark: i, ThroughTurn: turn, ExpectedGeneration: generation}
		if i == 1 {
			batch.Records = []Record{{Kind: r.Kind, Title: title, Content: text, Source: SourceAuto, SourceSessionID: "work", Evidence: []Evidence{e}}}
		} else {
			batch.Reinforcements = []Reinforcement{{ID: r.ID, Evidence: []Evidence{e}}}
		}
		got, err := st.CommitExtraction(ctx, batch)
		if err != nil || (len(got.Reinforced) == 1) != (i == 2) || (len(got.Saved) == 1) != (i == 1) {
			t.Fatalf("turn %d: saved=%d reinforced=%d err=%v", turn, len(got.Saved), len(got.Reinforced), err)
		}
	}
}

func TestRestatementMustPreserveConditionsAndPolarity(t *testing.T) {
	record := Record{Title: "Canary rollout", Content: "Use 3 canary replicas for the rollout.", AppliesWhen: "Cluster size is 8."}
	for _, s := range []string{
		"Use 5 canary replicas for the rollout. Cluster size is 8.",
		"Never use 3 canary replicas for the rollout. Cluster size is 8.",
		"Use 3 canary replicas for the rollout. Cluster size is 9.",
	} {
		if supportsRestatement(record, s) {
			t.Errorf("strengthened the old advice after %q", s)
		}
	}
	if !supportsRestatement(record, "Use 3 canary replicas for the rollout. Cluster size is 8.") {
		t.Fatal("missed a literal repetition with the same conditions")
	}
}

func TestCuratorCannotInventQuantitiesFromTheTranscript(t *testing.T) {
	const rule = "For warehouse imports v7, the approved manifest is 587309. Use it once per shipment."
	proof := []Observation{{Evidence: statement("s", "m", rule), Turn: 1}}
	for _, change := range []string{"", "The 58-stage migration is complete.", "Replace the manifest with 5873090.", "Retry after 7.5 minutes."} {
		proposal := ExtractionResult{Memories: []ExtractedMemory{{
			Kind: KindConvention, Title: "Warehouse imports v7", Content: rule + " " + change, Evidence: []int{0},
		}}}
		got := GroundExtraction(proposal, proof, "s", "test")
		if (len(got) == 1) != (change == "") {
			t.Errorf("extra claim %q produced %d records", change, len(got))
		}
	}
}

func TestSharedFileNamePartsCannotQualifyUnrelatedAdvice(t *testing.T) {
	st := openTestStore(t)
	for _, title := range []string{"Freight batch traversal workflow", "Retry scheduler batch rules"} {
		if _, err := st.Remember(t.Context(), Record{Title: title, Content: "Follow each Next file link with read_file.", AppliesWhen: "Reading batch data files"}); err != nil {
			t.Fatal(err)
		}
	}
	hits, err := st.Recall(t.Context(), RecallQuery{Text: "Review a production calculation for a regression. Start with batch16.txt using read_file. Follow each Next file link. Read only those files.", Automatic: true})
	if err != nil || len(hits) != 0 {
		t.Fatalf("filename and generic handling instructions admitted %d hits: %v", len(hits), err)
	}
}

func TestStrongComplementaryProceduresSurviveOneDominantMatch(t *testing.T) {
	st := openTestStore(t)
	for _, record := range []Record{
		{Title: "Reconcile versioned telemetry readings", AppliesWhen: "Reconcile versioned telemetry readings", Content: "Resolve revisions before aggregation."},
		{Title: "Outage grouping", AppliesWhen: "Grouping outages by duration", Content: "Combine touching intervals."},
	} {
		if _, err := st.Remember(t.Context(), record); err != nil {
			t.Fatal(err)
		}
	}
	got, err := st.Recall(t.Context(), RecallQuery{Text: "Reconcile versioned telemetry readings. After validating the telemetry readings, handle outage grouping by duration.", Automatic: true})
	if err != nil || len(got) != 2 {
		t.Fatalf("the second procedure is needed too: got %d err=%v", len(got), err)
	}
}
