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
	if err := st.Expose(ctx, []RevisionRef{ref}, "consumer", "automatic"); !errors.Is(err, ErrRevisionConflict) {
		t.Fatal("late decision reintroduced contradicted advice")
	}
	if list, err := st.Catalog(ctx, "later"); err != nil || !list.Empty() {
		t.Fatalf("contradicted advice or the session it came from can still be chosen: %q %v", list.Text, err)
	}
	if _, err := st.Update(ctx, r.ID, Record{Revision: 1, Content: "Charge 25 cents."}, ActorUser, "correction"); err != nil {
		t.Fatal(err)
	}
	if list, err := st.Catalog(ctx, "later"); err != nil || !strings.Contains(list.Text, "Copper invoice") {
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
