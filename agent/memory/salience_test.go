package memory

import (
	"fmt"
	"strings"
	"testing"
)

func statement(session, message, text string) Evidence {
	return Evidence{SessionID: session, MessageID: message, Kind: EvidenceUser, Summary: text, Outcome: OutcomeUnmeasured}
}

func recalledTitles(t *testing.T, store *Store, query string, paths []string, limit int) []string {
	t.Helper()
	records, err := store.Recall(t.Context(), RecallQuery{Text: query, ActivePaths: paths, Limit: limit})
	if err != nil {
		t.Fatal(err)
	}
	var titles []string
	for _, record := range records {
		titles = append(titles, record.Title)
	}
	return titles
}

func TestStemmedRecallMatchesWordForms(t *testing.T) {
	store := openTestStore(t)
	for _, record := range []Record{
		{Kind: KindConvention, Title: "Batch repetitive edits", Content: "Editing many files is faster as one scripted change."},
		{Kind: KindFact, Title: "Deploy notes", Content: "Deploy from the release branch."},
	} {
		if _, err := store.Remember(t.Context(), record); err != nil {
			t.Fatal(err)
		}
	}
	// One literal match keeps full-text search from falling back to substring
	// scanning, so only stemming can find the inflected record.
	if titles := recalledTitles(t, store, "edit deploy", nil, 4); len(titles) != 2 {
		t.Fatalf("query word did not meet its inflected forms: %v", titles)
	}
}

// Context paths fill only the room the request leaves.
func TestMatchQueryKeepsRequestWordsBesideLongContext(t *testing.T) {
	var paths []string
	for i := range 80 {
		paths = append(paths, fmt.Sprintf("internal/very/long/generated/directory%03d/component_implementation_file.go", i))
	}
	query := BuildMatchQuery("edit python", paths...)
	for _, word := range []string{`"edit"`, `"python"`} {
		if !strings.Contains(query, word) {
			t.Fatalf("context displaced %s: %s", word, query)
		}
	}
	if terms := strings.Count(query, " OR ") + 1; terms > maxQueryTokens {
		t.Fatalf("query has %d terms", terms)
	}
}

// A restatement strengthens the record that holds the knowledge: one audited
// revision with the new statement, never a duplicate, and never twice for the
// same message.
func TestRestatementStrengthensExistingKnowledge(t *testing.T) {
	store := openTestStore(t)
	first := userEvidence(t, store, "earlier")
	record, err := store.Remember(t.Context(), Record{Kind: KindPreference, Title: "Make code edits with inline Python for speed",
		Content: "Edits are done with inline Python.", Source: SourceAuto, SourceSessionID: "earlier", Evidence: first})
	if err != nil {
		t.Fatal(err)
	}
	again := statement("later", "human-9", "i told you multiple times, use inline python for edits")
	if err := store.RecordTurn(t.Context(), TurnRecord{SessionID: "later", Turn: 1, UserText: again.Summary,
		Observations: []Observation{{Evidence: again, Turn: 1}}}); err != nil {
		t.Fatal(err)
	}
	result, err := ParseExtraction(`{"memories":[{"kind":"preference","title":"make code edits with inline python for speed","content":"Use inline Python.","evidence":[0]}],"restated":[{"id":"` + record.ID + `","evidence":[0]}]}`)
	if err != nil {
		t.Fatal(err)
	}
	observations := []Observation{{Evidence: again, Turn: 1}}
	generation, err := store.KnowledgeGeneration(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	batch := ExtractionBatch{SessionID: "later", ThroughTurn: 1, ExpectedGeneration: generation,
		Records:        GroundExtraction(result, observations, "later", "test"),
		Reinforcements: GroundRestatements(result, observations, "later")}
	commit, err := store.CommitExtraction(t.Context(), batch)
	if err != nil {
		t.Fatal(err)
	}
	if len(commit.Saved) != 0 || len(commit.Reinforced) != 1 {
		t.Fatalf("restatement saved %d duplicates and reinforced %d records", len(commit.Saved), len(commit.Reinforced))
	}
	got, err := store.Get(t.Context(), record.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Revision != record.Revision+1 || Statements(got) != 2 || got.Content != record.Content || got.UpdatedAt <= record.UpdatedAt {
		t.Fatalf("restatement did not strengthen the record: %+v", got)
	}
	if count, _ := store.CountByStatus(t.Context(), StatusActive); count != 1 {
		t.Fatalf("restatement created %d records", count)
	}
	revisions, err := store.Revisions(t.Context(), record.ID)
	if err != nil || len(revisions) != 2 {
		t.Fatalf("reinforcement is not an audited revision: %v %v", revisions, err)
	}
}

// An index whose definition changed is rebuilt from its source, so existing
// knowledge stays searchable with the new tokenizer.
func TestChangedIndexDefinitionIsRebuiltFromSource(t *testing.T) {
	db := openTestDB(t)
	store, err := Attach(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Remember(t.Context(), Record{Kind: KindFact, Title: "Deploys need the edits branch", Content: "Releases are cut after edits land."}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`DROP TABLE workspace_memories_fts`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE VIRTUAL TABLE workspace_memories_fts USING fts5(id UNINDEXED, title, content, entities, norm)`); err != nil {
		t.Fatal(err)
	}
	if store, err = Attach(db); err != nil {
		t.Fatal(err)
	}
	if !store.FTSEnabled() {
		t.Fatal("rebuild disabled full-text search")
	}
	if titles := recalledTitles(t, store, "edit", nil, 4); len(titles) != 1 {
		t.Fatalf("rebuilt index lost existing knowledge or its stemming: %v", titles)
	}
}
