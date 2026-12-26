package memory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Cleanup finds memories that say the same as another one, or that a later one
// replaced. A model reads the list of all titles and names groups; a second
// request reads the full text of those groups and decides. Crude writes no new
// text: one record stays, and the others point to it and stay in the history.
//
// The earlier job looked only at the 12 newest records and could only merge
// identical text. In a workspace with 486 records it could do almost nothing.
const (
	cleanupGroups     = 12
	cleanupGroupSize  = 6
	cleanupInputBytes = 48 << 10
)

// ConsolidationLockName is the cooperative lock for the background job.
const ConsolidationLockName = "consolidate"

// Retirement is one decision: Keep says everything that Retire says, or is the
// later rule on the same matter.
type Retirement struct {
	Keep   int    `json:"keep"`
	Retire []int  `json:"retire"`
	Why    string `json:"why"`
}

// Groups reads the answer to the first request: arrays of list numbers. It drops
// what is no group of different records.
func (c Catalog) Groups(answer string) ([][]Record, error) {
	start, end := strings.IndexByte(answer, '['), strings.LastIndexByte(answer, ']')
	if start < 0 || end < start {
		return nil, errors.New("memory: response contains no JSON array")
	}
	var numbers [][]int
	if err := json.Unmarshal([]byte(answer[start:end+1]), &numbers); err != nil {
		return nil, fmt.Errorf("memory: parse groups: %w", err)
	}
	used := make(map[int]bool)
	var groups [][]Record
	for _, members := range numbers {
		var group []Record
		for _, n := range members {
			if n >= 0 && n < len(c.records) && !used[n] && len(group) < cleanupGroupSize {
				used[n] = true
				group = append(group, c.records[n])
			}
		}
		if len(group) > 1 && len(groups) < cleanupGroups {
			groups = append(groups, group)
		}
	}
	return groups, nil
}

// Since lists the memories saved or changed at or after at with their text,
// under their list numbers. A clock can give a record saved just after at the
// same time.
func (c Catalog) Since(at int64) []string {
	var lines []string
	for i, r := range c.records {
		if r.UpdatedAt >= at {
			lines = append(lines, fmt.Sprintf("[%d] %s | %s", i, catalogLine(r), TruncateBytes(Redact(oneLine(r.Content)), 300)))
		}
	}
	return lines
}

// MergeGroups joins groups that share a record. Parts of a large list are
// searched one by one, and each can name other records for the same one.
func MergeGroups(groups [][]Record) [][]Record {
	var merged [][]Record
	at := map[string]int{}
	for _, group := range groups {
		target := -1
		for _, r := range group {
			if i, ok := at[r.ID]; ok {
				target = i
				break
			}
		}
		if target < 0 {
			target = len(merged)
			merged = append(merged, nil)
		}
		for _, r := range group {
			if _, ok := at[r.ID]; !ok && len(merged[target]) < cleanupGroupSize {
				at[r.ID] = target
				merged[target] = append(merged[target], r)
			}
		}
	}
	return slices.DeleteFunc(merged, func(g []Record) bool { return len(g) < 2 })
}

// CleanupInput numbers the full records of the groups for the second request.
func CleanupInput(groups [][]Record) (rows []string, records []Record) {
	spent := 0
	for number, group := range groups {
		var lines []string
		size := 0
		for i, r := range group {
			row, err := json.Marshal(map[string]any{"n": len(records) + i, "group": number, "kind": r.Kind, "title": r.Title, "text": r.Content,
				"when": r.AppliesWhen, "paths": r.ScopePaths, "said": max(1, Statements(r)), "last": dateOf(r.UpdatedAt), "pinned": r.Pinned})
			if err != nil {
				continue
			}
			lines, size = append(lines, string(row)), size+len(row)
		}
		if len(lines) != len(group) || spent+size > cleanupInputBytes {
			continue
		}
		spent += size
		rows, records = append(rows, lines...), append(records, group...)
	}
	return rows, records
}

// ParseRetirements reads the answer to the second request.
func ParseRetirements(answer string) ([]Retirement, error) {
	start, end := strings.IndexByte(answer, '['), strings.LastIndexByte(answer, ']')
	if start < 0 || end < start {
		return nil, errors.New("memory: response contains no JSON array")
	}
	var decisions []Retirement
	if err := json.Unmarshal([]byte(answer[start:end+1]), &decisions); err != nil {
		return nil, fmt.Errorf("memory: parse cleanup: %w", err)
	}
	return decisions, nil
}

// Retire applies the decisions. A pinned record never goes, a record that
// changed meanwhile is left alone. Only an explicit same-assertion decision
// may carry over support. A replaced rule is not evidence for its opposite.
func (st *Store) Retire(ctx context.Context, records []Record, decisions []Retirement, sessionID string) (retired int, err error) {
	gone := make(map[int]bool)
	for _, d := range decisions {
		if d.Keep < 0 || d.Keep >= len(records) || gone[d.Keep] {
			continue
		}
		for _, n := range d.Retire {
			if n < 0 || n >= len(records) || n == d.Keep || gone[n] || records[n].Pinned {
				continue
			}
			ok, err := st.replaceRecord(ctx, records[n], records[d.Keep], d.Why == "same", sessionID)
			if err != nil {
				return retired, err
			}
			if ok {
				gone[n] = true
				retired++
			}
		}
	}
	return retired, nil
}

func (st *Store) replaceRecord(ctx context.Context, old, stays Record, same bool, sessionID string) (bool, error) {
	tx, err := st.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	current, err := getExpectedTx(ctx, tx, old.ID, old.Revision)
	if errors.Is(err, ErrRevisionConflict) || errors.Is(err, ErrRetired) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	// The record that stays can have a new revision: an earlier decision gave it
	// more statements.
	kept, err := scanRecord(tx.QueryRowContext(ctx, `SELECT `+recordSelectColumns+` FROM workspace_memories WHERE id=? AND status=?`, stays.ID, StatusActive))
	if err != nil || kept.Title != stays.Title || kept.Content != stays.Content || !sameApplicability(kept, stays) || kept.Pinned != stays.Pinned || current.Status != StatusActive {
		return false, nil
	}
	if blocked, err := disputed(ctx, tx, kept.ID, kept.Revision); err != nil || blocked {
		return false, err
	}
	// The old record may be narrower or superseded by a correction. That
	// is enough to retire it but never enough to count it as support.
	if same && sameApplicability(current, kept) {
		blocked, err := disputed(ctx, tx, current.ID, current.Revision)
		if err != nil {
			return false, err
		}
		if !blocked && absorbStatements(&kept, current) {
			expected := kept.Revision
			kept.Revision++
			kept.Actor = ActorConsolidation
			kept.UpdatedAt = max(kept.UpdatedAt, current.UpdatedAt)
			if err := writeRecordTx(ctx, tx, kept, expected, "absorb", sessionID); err != nil {
				return false, err
			}
		}
	}
	if err := retireTx(ctx, tx, current, kept.ID, ActorConsolidation, sessionID); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

func absorbStatements(kept *Record, old Record) bool {
	before := len(kept.Evidence)
	for _, item := range old.Evidence {
		if item.Kind == EvidenceUser && len(kept.Evidence) < MaxEvidence && !slices.Contains(kept.Evidence, item) {
			kept.Evidence = append(kept.Evidence, item)
		}
	}
	return len(kept.Evidence) > before
}

func sameApplicability(first, second Record) bool {
	return first.Kind == second.Kind && first.AppliesWhen == second.AppliesWhen && slices.Equal(first.ScopePaths, second.ScopePaths)
}

func assertionText(text string) string {
	// Whitespace, case and trailing punctuation can all change an example.
	if strings.Contains(text, "```") {
		return text
	}
	return strings.TrimRight(strings.ToLower(strings.Join(strings.Fields(text), " ")), ".")
}
