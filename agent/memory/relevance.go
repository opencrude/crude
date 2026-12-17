package memory

import (
	"context"
	"database/sql"
	"encoding/json"
	"math"
	"regexp"
	"slices"
	"strings"
)

// Treat an explicit version repeated in the title and the applicability
// clause as a qualification, not an ordinary search term. The identifier
// tokenizer splits v2.4 into parts, so compare the complete labels here.
var versionLabel = regexp.MustCompile(`\bv[0-9]+(?:\.[0-9]+)*\b`)

func versionApplies(record Record, versions []string) bool {
	if record.AppliesWhen == "" {
		return true
	}
	conditions := versionLabel.FindAllString(strings.ToLower(record.AppliesWhen), -1)
	if len(conditions) == 0 {
		return true
	}
	qualified := false
	for _, v := range versionLabel.FindAllString(strings.ToLower(record.Title), -1) {
		if slices.Contains(conditions, v) {
			qualified = true
			if slices.Contains(versions, v) {
				return true
			}
		}
	}
	return !qualified
}

// matchedWords keeps the index's actual word forms, not substring hits
// ("live" is not "delivery"). In degraded mode use exact normalized words.
func matchedWords(c ScoredRecord, query map[string]struct{}) map[string]struct{} {
	if c.matches == "" {
		words := tokenSet(c.Title + " " + c.AppliesWhen + " " + c.Content)
		for word := range words {
			if _, ok := query[word]; !ok {
				delete(words, word)
			}
		}
		return words
	}
	words := make(map[string]struct{})
	for rest := c.matches; rest != ""; {
		_, tail, found := strings.Cut(rest, "[")
		if !found {
			break
		}
		span, next, _ := strings.Cut(tail, "]")
		// An identifier phrase can span adjacent tokens in the normalized
		// column. FTS5 marks overlapping phrase and stem hits just once.
		for word := range strings.FieldsSeq(span) {
			addToken(words, word)
		}
		rest = next
	}
	return words
}

// selectRelevant separates evidence of applicability from ordering priors.
// Neither the best BM25 score in a bad result set nor importance, frequency,
// old files or freshness alone can establish relevance. The model pool can
// be wider than unattended injection, but still needs a current signal.
func (st *Store) selectRelevant(ctx context.Context, candidates []ScoredRecord, q RecallQuery) ([]ScoredRecord, error) {
	query, prior := tokenSet(q.Text), tokenSet(q.PriorTask)
	versions := versionLabel.FindAllString(strings.ToLower(q.Text), -1)
	if len(versions) == 0 {
		versions = versionLabel.FindAllString(strings.ToLower(q.PriorTask), -1)
	}
	// Nearby query words are stronger evidence than words scattered across
	// unrelated clauses. Count each spelling once per record.
	positions := map[string][]int{}
	for i, word := range rawTokenRe.FindAllString(strings.ToLower(q.Text), -1) {
		word = strings.Trim(word, "._/-:")
		positions[word] = append(positions[word], i)
	}
	weights, err := st.wordWeights(ctx, query)
	if err != nil {
		return nil, err
	}
	out := candidates[:0]
	for _, c := range candidates {
		words := matchedWords(c, query)
		c.matches = ""
		if memoryPointer.MatchString(c.Content) {
			continue
		}
		if c.Pinned {
			out = append(out, c)
			continue
		}
		if !versionApplies(c.Record, versions) {
			continue
		}
		title, when := tokenSet(c.Title), tokenSet(c.AppliesWhen)
		var anchor, body, key float64
		var subjectHit, pair, priorHit, trigger bool
		var anchors int
		near := map[int]bool{}
		for _, word := range longestTokens(words, maxQueryTokens) {
			_, subject := title[word]
			_, condition := when[word]
			weight, exact := weights[word]
			if !exact {
				weight = .15
			}
			if count := len(positions[word]); count > 1 {
				weight *= 1 + .5*float64(min(count-1, 2))
			}
			// An identifier part, such as a file extension, can help order
			// a match but is not a standalone subject in the human input.
			if exact && len(positions[word]) > 0 && (subject || condition) && weights[word] >= .4 {
				anchors++
				subjectHit = subjectHit || subject
				if subject && condition {
					key = max(key, weight)
				}
				for _, pos := range positions[word] {
					for offset := -3; offset <= 3; offset++ {
						pair = pair || near[pos+offset]
					}
				}
				for _, pos := range positions[word] {
					near[pos] = true
				}
			}
			switch {
			case subject && condition:
				anchor += weight * 2
				trigger = true
			case subject:
				anchor += weight
			case condition:
				anchor += weight * .8
			default:
				body += weight
			}
		}
		for word := range prior {
			if _, shared := query[word]; shared {
				continue
			}
			_, subject := title[word]
			_, condition := when[word]
			if subject || condition {
				priorHit = true
				break
			}
		}
		scoped := inScope(c.Record, q.ActivePaths)
		if anchor == 0 && !scoped && !(q.Ranking && (body >= .8 || Statements(c.Record) > 1 && body > 0)) {
			continue
		}
		strength := anchor + min(body*.4, .65)
		// A repeated workflow whose title AND trigger match an action
		// deserves a place in the small model pool even for inflections
		// ("edit_file" vs "edits"). Never use this for direct injection.
		if q.Ranking && !q.Automatic && trigger {
			strength += 2 * salience(c.Record)
		}
		if scoped {
			strength += 1
		}
		if q.Automatic {
			// A narrow query can be decisive on a single distinctive subject.
			// Longer prompts require corroboration, not many weak OR hits.
			// A single word of steering (even one repeated for emphasis)
			// needs a trigger or context, not a match in any long title.
			focused := len(query) <= 2 && strength >= 1 &&
				(len(prior) == 0 || anchors >= 2 || trigger || priorHit || scoped)
			clarified := priorHit && len(query) <= 5 && strength >= 1.3
			// On a broad request, a pair of words needs corroboration
			// from the applicability clause or another distinctive term.
			broad := len(query) > 10
			corroborated := len(when) == 0 || key > 0 || anchors >= 3
			central := key >= .85 && (!broad || anchors >= 2 && key > 1)
			grounded := subjectHit && (pair && (!broad || corroborated) || central)
			// A terse title can name just the hardware or component. Let
			// the assertion itself confirm a substantial part of the task.
			if subjectHit && body >= 2 && body >= .35*float64(len(query)) {
				grounded = true
				strength += .5
			}
			threshold := 1.5 + .55*math.Log1p(float64(min(len(query), maxQueryTokens))/10)
			if len(words) == 0 || !(focused || clarified || (grounded || scoped) && strength >= threshold) {
				continue
			}
		}
		c.Score = strength + .4*c.Score
		if priorHit {
			c.Score += 1.2
		}
		out = append(out, c)
	}
	return out, nil
}

// A match on a ubiquitous workspace word must not compete with an exact
// technical term. Probe bounded posting lists, never scan the corpus.
func (st *Store) wordWeights(ctx context.Context, query map[string]struct{}) (map[string]float64, error) {
	terms := longestTokens(query, maxQueryTokens)
	weights := map[string]float64{}
	for _, term := range terms {
		weights[term] = 1
	}
	if !st.ftsOK || len(terms) == 0 {
		return weights, nil
	}
	raw, err := json.Marshal(terms)
	if err != nil {
		return nil, err
	}
	rows, err := st.db.QueryContext(ctx, `SELECT j.value, (SELECT count(*) FROM (SELECT 1 FROM workspace_memories_fts WHERE workspace_memories_fts MATCH '"'||j.value||'"' LIMIT 64)) FROM json_each(?) j`, string(raw))
	if err != nil && ctx.Err() == nil {
		// The index can become unavailable after Attach. Preserve the same
		// exact-word degraded path as gatherCandidates.
		_ = st.SetMeta(ctx, MetaFTSFault, "term frequency: "+err.Error())
		return weights, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var term string
		var hits int
		if err := rows.Scan(&term, &hits); err != nil {
			return nil, err
		}
		weights[term] = math.Min(1, math.Sqrt(6/float64(max(1, hits))))
	}
	return weights, rows.Err()
}

// screenCandidates runs after excluding retained revisions. A satisfied
// request is not a reason to fill the rest of the budget with weaker hits.
func (st *Store) screenCandidates(ctx context.Context, candidates []ScoredRecord, q RecallQuery, known map[string][]Record) ([]ScoredRecord, error) {
	var best float64
	out := candidates[:0]
	for _, c := range candidates {
		// Compare marginal hits to the best one, but do not let an
		// especially strong match on one subtask crowd out another.
		// Three points correspond to three independent rare title terms.
		if q.Automatic && !c.Pinned && c.Score < min(.75*best, 3) {
			break
		}
		key := assertionText(c.Content)
		if slices.ContainsFunc(known[key], func(other Record) bool { return sameApplicability(c.Record, other) }) {
			continue
		}
		known[key] = append(known[key], c.Record)
		blocked, err := st.Contradicted(ctx, c.ID, c.Revision)
		if err != nil {
			return nil, err
		}
		if blocked {
			continue
		}
		if !c.Pinned && best == 0 {
			best = c.Score
		}
		out = append(out, c)
		if len(out) >= q.Limit && q.BudgetTokens == 0 {
			break
		}
	}
	return out, nil
}

// Contradicted reports a veto on one exact revision. Explicit search can
// still return it for inspection, but must label that result.
func (st *Store) Contradicted(ctx context.Context, id string, revision int64) (bool, error) {
	return disputed(ctx, st.db, id, revision)
}

func disputed(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, id string, revision int64) (bool, error) {
	var disputed bool
	err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM memory_feedback
		WHERE memory_id=? AND revision=? AND kind=? AND json_array_length(evidence)>0)`,
		id, revision, FeedbackContradicted).Scan(&disputed)
	return disputed, err
}
