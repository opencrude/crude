package memory

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Some records say how the user wants every task done: batch the work, fix what
// you find. No word of a task leads to them, so search cannot. The curator
// chooses these standing records, and every session starts with them.
//
// The curator also writes each as one short instruction with its condition. A
// record grows with every correction; the two longest in a real workspace had
// more than 600 characters and mixed how to work with details of the product.

const (
	// MaxStanding bounds the standing records of a workspace.
	MaxStanding = 8

	maxRuleBytes         = 300
	metaStanding         = "standing_rules"
	standingInputRecords = 400
	standingInputBytes   = 128 << 10
)

type standingChoice struct {
	// Through is the time of the newest record that the curator has seen.
	Through int64          `json:"through"`
	Rules   []standingRule `json:"rules"`
}

type standingRule struct {
	ID   string `json:"id"`
	Rule string `json:"rule"`
}

func (st *Store) standingChoice(ctx context.Context) (choice standingChoice, err error) {
	raw, err := st.Meta(ctx, metaStanding)
	if err != nil || raw == "" {
		return choice, err
	}
	err = json.Unmarshal([]byte(raw), &choice)
	return choice, err
}

// Standing returns the records for every session, the most important first. A
// record that was forgotten or contradicted since the choice is left out.
func (st *Store) Standing(ctx context.Context) ([]ScoredRecord, error) {
	choice, err := st.standingChoice(ctx)
	if err != nil {
		return nil, fmt.Errorf("read standing memories: %w", err)
	}
	var records []ScoredRecord
	for _, rule := range choice.Rules {
		record, err := st.Get(ctx, rule.ID)
		if errors.Is(err, errNotFound) || err == nil && record.Status != StatusActive {
			continue
		}
		if err != nil {
			return nil, err
		}
		if blocked, err := st.Contradicted(ctx, record.ID, record.Revision); err != nil {
			return nil, err
		} else if !blocked {
			records = append(records, ScoredRecord{Record: record, Rule: rule.Rule})
		}
	}
	return records, nil
}

// StandingReview is what the curator needs to choose the standing records.
type StandingReview struct {
	Records []string // one JSON object each
	through int64
	ids     map[string]bool
}

// ReviewStanding returns the records to choose from, or false when nothing
// changed since the last choice. The first review has all preferences and
// conventions. A later one has the chosen records and those that changed, so
// its cost follows what the user said and not the size of the store.
func (st *Store) ReviewStanding(ctx context.Context) (StandingReview, bool, error) {
	review := StandingReview{ids: make(map[string]bool)}
	choice, err := st.standingChoice(ctx)
	if err != nil {
		return review, false, err
	}
	standing, err := st.Standing(ctx)
	if err != nil {
		return review, false, err
	}
	since := choice.Through
	if len(standing) < len(choice.Rules) {
		since = 0 // a chosen record went: another one can take its place
	}
	rows, err := st.db.QueryContext(ctx, `SELECT `+recordSelectColumns+` FROM workspace_memories
		WHERE status=? AND kind IN (?,?) AND updated_at>? ORDER BY updated_at DESC`, StatusActive, KindPreference, KindConvention, since)
	if err != nil {
		return review, false, fmt.Errorf("read memories to review: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var changed []Record
	for rows.Next() {
		record, err := scanRecord(rows)
		if err != nil {
			return review, false, err
		}
		changed = append(changed, record)
	}
	if err := rows.Err(); err != nil || len(changed) == 0 {
		return review, false, err
	}
	review.through = changed[0].UpdatedAt
	// What the user said most often comes first if not everything fits.
	slices.SortStableFunc(changed, func(a, b Record) int { return cmp.Compare(Statements(b), Statements(a)) })
	bytes := 0
	add := func(record Record) error {
		if review.ids[record.ID] || len(review.Records) == standingInputRecords {
			return nil
		}
		row, err := json.Marshal(map[string]any{"id": record.ID, "title": record.Title, "when": TruncateMiddle(record.AppliesWhen, 120),
			"text": TruncateMiddle(record.Content, 160), "said": max(1, Statements(record)), "last": time.Unix(0, record.UpdatedAt).UTC().Format(time.DateOnly)})
		if err != nil || bytes+len(row) > standingInputBytes || Redact(string(row)) != string(row) {
			return err
		}
		bytes += len(row)
		review.ids[record.ID] = true
		review.Records = append(review.Records, string(row))
		return nil
	}
	for _, record := range standing {
		if err := add(record.Record); err != nil {
			return review, false, err
		}
	}
	for _, record := range changed {
		if err := add(record); err != nil {
			return review, false, err
		}
	}
	return review, true, nil
}

// ChooseStanding saves the curator's answer: a JSON array with the ID of each
// chosen record and its rule in one sentence.
func (st *Store) ChooseStanding(ctx context.Context, review StandingReview, answer, sessionID string) ([]string, error) {
	start, end := strings.IndexByte(answer, '['), strings.LastIndexByte(answer, ']')
	if start < 0 || end < start {
		return nil, errors.New("memory: response contains no JSON array")
	}
	var proposed []standingRule
	if err := json.Unmarshal([]byte(answer[start:end+1]), &proposed); err != nil {
		return nil, fmt.Errorf("memory: parse standing memories: %w", err)
	}
	var ids []string
	choice := standingChoice{Through: review.through, Rules: []standingRule{}}
	for _, p := range proposed {
		p.Rule = oneLine(p.Rule)
		if review.ids[p.ID] && !slices.Contains(ids, p.ID) && len(ids) < MaxStanding && p.Rule != "" && len(p.Rule) <= maxRuleBytes && Redact(p.Rule) == p.Rule {
			ids, choice.Rules = append(ids, p.ID), append(choice.Rules, p)
		}
	}
	raw, err := json.Marshal(choice)
	if err != nil {
		return nil, err
	}
	if err := st.SetMeta(ctx, metaStanding, string(raw)); err != nil {
		return nil, err
	}
	st.journal(ctx, ActorConsolidation, "standing", "", sessionID, strings.Join(ids, ","))
	return ids, nil
}
