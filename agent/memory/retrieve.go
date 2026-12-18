package memory

import (
	"context"
	"crude/text/textsearch"
	"encoding/json"
	"fmt"
	"math"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Retrieval scoring weights exclude exposure and uncalibrated feedback.
// Relevance dominates; knowledge recency, importance and path overlap follow.
const (
	weightRelevance  = 0.50
	weightRecency    = 0.20
	weightImportance = 0.15
	weightPath       = 0.15
	pinnedBoost      = 0.25
	// weightSalience rewards knowledge the user stated again in later turns.
	// It grows with each statement, but cannot establish relevance.
	weightSalience = 0.25

	recencyHalfLifeDays = 14.0
	candidateLimit      = 64
	defaultRecallLimit  = 12
)

// Recall returns scored records for a query: FTS5/BM25 candidates fused
// with knowledge recency decay, importance, and path overlap,
// greedily packed under the query's token budget.
func (st *Store) Recall(ctx context.Context, q RecallQuery) ([]ScoredRecord, error) {
	if q.Limit <= 0 || q.Limit > 50 {
		q.Limit = defaultRecallLimit
	}
	statuses := []string{StatusActive}
	if q.IncludeArchived {
		statuses = append(statuses, StatusArchived)
	}

	candidates, err := st.gatherCandidates(ctx, q, statuses)
	if err != nil {
		return nil, err
	}
	if len(candidates) == 0 {
		return nil, nil
	}

	scoreCandidates(candidates, q)
	if q.Automatic || q.Ranking {
		candidates, err = st.selectRelevant(ctx, candidates, q)
		if err != nil {
			return nil, err
		}
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		if q.Automatic && candidates[i].Pinned != candidates[j].Pinned {
			return candidates[i].Pinned
		}
		if candidates[i].Score == candidates[j].Score {
			return candidates[i].ID < candidates[j].ID
		}
		return candidates[i].Score > candidates[j].Score
	})
	known := make(map[string][]Record)
	if len(q.Exclude) != 0 || q.WasShown != nil {
		absent := candidates[:0]
		for _, candidate := range candidates {
			ref := RevisionRef{ID: candidate.ID, Revision: candidate.Revision}
			shown := q.Exclude[ref]
			if !shown && q.WasShown != nil {
				shown, err = q.WasShown(ref)
				if err != nil {
					return nil, err
				}
			}
			if !shown {
				absent = append(absent, candidate)
			} else if q.Automatic || q.Ranking {
				// Excluding a known ID must not free a slot for its twin.
				key := assertionText(candidate.Content)
				known[key] = append(known[key], candidate.Record)
			}
		}
		candidates = absent
	}
	if q.Automatic || q.Ranking {
		candidates, err = st.screenCandidates(ctx, candidates, q, known)
		if err != nil {
			return nil, err
		}
	}
	return packBudget(candidates, q.Limit, q.BudgetTokens), nil
}

// inScope reports whether a context path lies inside one of the record's
// scopes. A scope ranks a record higher; it never hides it. A scope of the
// whole workspace (".") adds nothing over an unscoped record.
func inScope(record Record, paths []string) bool {
	for _, scope := range record.ScopePaths {
		scope = path.Clean(filepath.ToSlash(scope))
		if scope == "." || scope == "/" {
			continue
		}
		for _, p := range paths {
			p = path.Clean(filepath.ToSlash(p))
			if p == scope || strings.HasPrefix(p, scope+"/") {
				return true
			}
			if matched, err := path.Match(scope, p); err == nil && matched {
				return true
			}
		}
	}
	return false
}

// gatherCandidates merges FTS matches (or the scan fallback), pinned
// records and, for empty queries, recent records, all deduplicated by ID.
func (st *Store) gatherCandidates(
	ctx context.Context, q RecallQuery, statuses []string,
) ([]ScoredRecord, error) {
	byID := make(map[string]*ScoredRecord)
	merge := func(records []ScoredRecord) {
		for i := range records {
			record := records[i]
			if existing, ok := byID[record.ID]; ok {
				if record.Relevance > existing.Relevance {
					existing.Relevance = record.Relevance
				}
				continue
			}
			byID[record.ID] = &record
		}
	}

	queryText := strings.TrimSpace(q.Text)
	if queryText != "" {
		scan := !st.ftsOK
		if st.ftsOK {
			paths := q.ActivePaths
			if q.Automatic || q.IncludeArchived {
				paths = nil
			}
			match := BuildMatchQuery(queryText, paths...)
			if match != "" {
				matched, err := st.ftsCandidates(ctx, match, statuses, q.Automatic || q.Ranking)
				if err != nil {
					// FTS query failure degrades to scan; recall must
					// answer, never silently fail (observable via meta).
					_ = st.SetMeta(ctx, MetaFTSFault, "query: "+err.Error())
					scan = true
					matched = nil
				}
				merge(matched)
			}
		}
		if scan {
			scanned, err := st.scanCandidates(ctx, queryText, statuses)
			if err != nil {
				return nil, err
			}
			merge(scanned)
		}
	} else if !q.Automatic && !q.Ranking {
		recent, err := st.recentCandidates(ctx, statuses)
		if err != nil {
			return nil, err
		}
		merge(recent)
	}

	if !q.IncludeArchived || queryText == "" {
		pinned, err := st.pinnedCandidates(ctx)
		if err != nil {
			return nil, err
		}
		merge(pinned)
	}
	// A user who keeps repeating something wants it kept in mind even when
	// today's words differ from the words it was stored with.
	if !q.Automatic && !q.IncludeArchived {
		repeated, err := st.repeatedCandidates(ctx)
		if err != nil {
			return nil, err
		}
		merge(repeated)
	}

	out := make([]ScoredRecord, 0, len(byID))
	for _, record := range byID {
		out = append(out, *record)
	}
	return out, nil
}

func statusPlaceholders(statuses []string) (string, []any) {
	marks := make([]string, len(statuses))
	args := make([]any, len(statuses))
	for i, s := range statuses {
		marks[i] = "?"
		args[i] = s
	}
	return strings.Join(marks, ", "), args
}

// ftsCandidates runs the BM25 query. Column weights: id(unindexed)=0,
// title=4, content=1, entities=2, norm=2; titles and code entities are
// the highest-signal fields.
func (st *Store) ftsCandidates(
	ctx context.Context, match string, statuses []string, explain bool,
) ([]ScoredRecord, error) {
	marks, statusArgs := statusPlaceholders(statuses)
	matches := `''`
	if explain {
		// The normalized column cannot contain brackets. Let the index tell
		// us which word forms matched, using its own Porter tokenizer.
		matches = `highlight(workspace_memories_fts, 4, '[', ']')`
	}
	query := `
		SELECT ` + prefixedRecordColumns("m") + `,
		       bm25(workspace_memories_fts, 0, 4.0, 1.0, 2.0, 2.0) AS rank, ` + matches + `
		FROM workspace_memories_fts
		JOIN workspace_memories m ON m.id = workspace_memories_fts.id
		WHERE workspace_memories_fts MATCH ? AND m.status IN (` + marks + `)
		ORDER BY rank, m.id LIMIT ?`
	args := append([]any{match}, statusArgs...)
	args = append(args, candidateLimit)
	rows, err := st.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []ScoredRecord
	for rows.Next() {
		var terms string
		record, rank, err := scanRecordWithRank(rows, &terms)
		if err != nil {
			return nil, err
		}
		// bm25() is smaller-is-better (negative); flip to positive.
		out = append(out, ScoredRecord{Record: record, Relevance: -rank, matches: terms})
	}
	return out, rows.Err()
}

// scanCandidates is the FTS-less fallback over the most recent rows.
func (st *Store) scanCandidates(
	ctx context.Context, queryText string, statuses []string,
) ([]ScoredRecord, error) {
	marks, statusArgs := statusPlaceholders(statuses)
	rows, err := st.db.QueryContext(ctx, `
		SELECT `+recordSelectColumns+`
		FROM workspace_memories
		WHERE status IN (`+marks+`)
		ORDER BY pinned DESC, updated_at DESC
		LIMIT 512
	`, statusArgs...)
	if err != nil {
		return nil, fmt.Errorf("recall workspace memories: %w", err)
	}
	defer func() { _ = rows.Close() }()

	terms := tokenSet(queryText)
	var out []ScoredRecord
	for rows.Next() {
		record, err := scanRecord(rows)
		if err != nil {
			return nil, fmt.Errorf("scan workspace memory: %w", err)
		}
		score := 0.0
		title := tokenSet(record.Title)
		content := tokenSet(record.Content)
		entities := tokenSet(record.Entities + " " + record.AppliesWhen)
		for term := range terms {
			if _, ok := title[term]; ok {
				score += 8
			}
			if _, ok := entities[term]; ok {
				score += 4
			}
			if _, ok := content[term]; ok {
				score += 2
			}
		}
		if score > 0 {
			out = append(out, ScoredRecord{Record: record, Relevance: score})
		}
	}
	return out, rows.Err()
}

func (st *Store) recentCandidates(ctx context.Context, statuses []string) ([]ScoredRecord, error) {
	marks, statusArgs := statusPlaceholders(statuses)
	rows, err := st.db.QueryContext(ctx, `
		SELECT `+recordSelectColumns+`
		FROM workspace_memories
		WHERE status IN (`+marks+`)
		ORDER BY pinned DESC, updated_at DESC
		LIMIT 32
	`, statusArgs...)
	if err != nil {
		return nil, fmt.Errorf("recall recent memories: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []ScoredRecord
	for rows.Next() {
		record, err := scanRecord(rows)
		if err != nil {
			return nil, fmt.Errorf("scan workspace memory: %w", err)
		}
		out = append(out, ScoredRecord{Record: record})
	}
	return out, rows.Err()
}

func (st *Store) pinnedCandidates(ctx context.Context) ([]ScoredRecord, error) {
	rows, err := st.db.QueryContext(ctx, `
		SELECT `+recordSelectColumns+`
		FROM workspace_memories
		WHERE status = ? AND pinned = 1
		ORDER BY updated_at DESC
		LIMIT 16
	`, StatusActive)
	if err != nil {
		return nil, fmt.Errorf("recall pinned memories: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []ScoredRecord
	for rows.Next() {
		record, err := scanRecord(rows)
		if err != nil {
			return nil, fmt.Errorf("scan workspace memory: %w", err)
		}
		out = append(out, ScoredRecord{Record: record})
	}
	return out, rows.Err()
}

// repeatedCandidates are active records supported by at least two distinct
// human statements, most recently restated first.
func (st *Store) repeatedCandidates(ctx context.Context) ([]ScoredRecord, error) {
	rows, err := st.db.QueryContext(ctx, `
		SELECT `+recordSelectColumns+`
		FROM workspace_memories
		WHERE status = ? AND (
			SELECT COUNT(DISTINCT json_extract(value, '$.session_id') || '/' || json_extract(value, '$.message_id'))
			FROM json_each(workspace_memories.evidence)
			WHERE json_extract(value, '$.kind') = ?
		) >= 2
		ORDER BY updated_at DESC
		LIMIT 16
	`, StatusActive, EvidenceUser)
	if err != nil {
		return nil, fmt.Errorf("recall repeated memories: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []ScoredRecord
	for rows.Next() {
		record, err := scanRecord(rows)
		if err != nil {
			return nil, fmt.Errorf("scan workspace memory: %w", err)
		}
		out = append(out, ScoredRecord{Record: record})
	}
	return out, rows.Err()
}

// Statements counts the distinct human statements that support a record.
func Statements(record Record) int {
	seen := make(map[string]bool)
	for _, item := range record.Evidence {
		if item.Kind == EvidenceUser {
			seen[item.SessionID+"/"+item.MessageID] = true
		}
	}
	return len(seen)
}

// salience is 0 for knowledge said once and approaches 1 as it is restated.
func salience(record Record) float64 {
	if statements := Statements(record); statements > 1 {
		return 1 - 1/float64(statements)
	}
	return 0
}

func prefixedRecordColumns(alias string) string {
	cols := strings.Split(recordSelectColumns, ",")
	for i, col := range cols {
		cols[i] = alias + "." + strings.TrimSpace(col)
	}
	return strings.Join(cols, ", ")
}

func scanRecordWithRank(scanner interface{ Scan(...any) error }, terms *string) (Record, float64, error) {
	var record Record
	var scopeJSON, evidenceJSON string
	var rank float64
	err := scanner.Scan(
		&record.ID, &record.Kind, &record.Title, &record.Content,
		&record.SourceSessionID, &record.Pinned, &record.CreatedAt, &record.UpdatedAt,
		&record.Entities, &scopeJSON, &record.Importance, &record.Status,
		&record.SupersededBy, &record.Source, &record.Provenance,
		&record.UseCount, &record.LastUsedAt,
		&record.Revision, &record.AppliesWhen, &evidenceJSON, &record.Actor, &rank, terms,
	)
	if err != nil {
		return Record{}, 0, err
	}
	if scopeJSON != "" && scopeJSON != "[]" {
		if err := json.Unmarshal([]byte(scopeJSON), &record.ScopePaths); err != nil {
			return Record{}, 0, err
		}
	}
	if err := json.Unmarshal([]byte(evidenceJSON), &record.Evidence); err != nil {
		return Record{}, 0, err
	}
	return record, rank, nil
}

// scoreCandidates computes the fused score in place. Relevance is min-max
// normalized across the candidate set so BM25 and scan scores land in 0..1.
func scoreCandidates(candidates []ScoredRecord, q RecallQuery) {
	minRel, maxRel := math.Inf(1), math.Inf(-1)
	for i := range candidates {
		rel := candidates[i].Relevance
		if rel < minRel {
			minRel = rel
		}
		if rel > maxRel {
			maxRel = rel
		}
	}
	relSpan := maxRel - minRel

	contextPaths := append(append([]string(nil), q.ActivePaths...), q.TouchedPaths...)
	now := time.Now().UnixNano()
	for i := range candidates {
		c := &candidates[i]
		rel := 0.0
		if relSpan > 0 {
			rel = (c.Relevance - minRel) / relSpan
		} else if c.Relevance > 0 {
			rel = 1.0
		}

		ageDays := float64(now-c.UpdatedAt) / float64(24*time.Hour)
		if ageDays < 0 {
			ageDays = 0
		}
		recency := math.Exp(-ageDays / recencyHalfLifeDays)

		importance := float64(c.Importance) / 100.0

		pathScore := 0.0
		if inScope(c.Record, contextPaths) {
			pathScore = 1
		} else if len(contextPaths) > 0 {
			recordTokens := tokenSet(c.Title + " " + c.Entities + " " + strings.Join(c.ScopePaths, " "))
			pathScore = PathOverlap(recordTokens, contextPaths)
		}

		c.Score = weightRelevance*rel + weightRecency*recency +
			weightImportance*importance + weightPath*pathScore + weightSalience*salience(c.Record)
		if c.Pinned {
			c.Score += pinnedBoost
		}
	}
}

// packBudget greedily takes candidates in score order until either the
// count limit or the token budget is exhausted.
func packBudget(candidates []ScoredRecord, limit, budgetTokens int) []ScoredRecord {
	var out []ScoredRecord
	spent := 0
	for _, c := range candidates {
		if len(out) >= limit {
			break
		}
		cost := EstimateTokens(c.Title) + EstimateTokens(c.Content) + EstimateTokens(c.AppliesWhen) +
			EstimateTokens(c.SourceSessionID) + 40 + len(c.Evidence)*12
		if budgetTokens > 0 && spent+cost > budgetTokens {
			continue
		}
		spent += cost
		out = append(out, c)
	}
	return out
}

// List serves the memory browser: filtered, optionally text-matched rows.
func (st *Store) List(ctx context.Context, q ListQuery) ([]ScoredRecord, error) {
	if q.Limit <= 0 || q.Limit > 500 {
		q.Limit = 100
	}
	statuses := []string{StatusActive, StatusArchived}
	switch q.Status {
	case "":
	case "all":
		statuses = []string{StatusActive, StatusArchived, StatusSuperseded}
	default:
		statuses = []string{q.Status}
	}

	text := strings.TrimSpace(q.Text)
	filter := textsearch.CompileFilter(text)
	if text != "" && !filter.Regex() {
		recalled, err := st.Recall(ctx, RecallQuery{
			Text:            text,
			Limit:           q.Limit,
			IncludeArchived: true,
		})
		if err != nil {
			return nil, err
		}
		if q.Kind == "" {
			return recalled, nil
		}
		var filtered []ScoredRecord
		for _, r := range recalled {
			if r.Kind == q.Kind {
				filtered = append(filtered, r)
			}
		}
		return filtered, nil
	}

	marks, args := statusPlaceholders(statuses)
	query := `SELECT ` + recordSelectColumns + `
		FROM workspace_memories WHERE status IN (` + marks + `)`
	if q.Kind != "" {
		query += ` AND kind = ?`
		args = append(args, q.Kind)
	}
	query += ` ORDER BY pinned DESC, updated_at DESC`
	if !filter.Regex() {
		query += " LIMIT ?"
		args = append(args, q.Limit)
	}
	rows, err := st.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list workspace memories: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []ScoredRecord
	for rows.Next() {
		record, err := scanRecord(rows)
		if err != nil {
			return nil, fmt.Errorf("scan workspace memory: %w", err)
		}
		if !filter.Regex() || filter.Match(record.Title, record.Content, record.Entities, record.AppliesWhen) {
			out = append(out, ScoredRecord{Record: record})
			if len(out) == q.Limit {
				break
			}
		}
	}
	return out, rows.Err()
}
