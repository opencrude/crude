package localhistory

import (
	"bytes"
	"context"
	"errors"

	"crude/text/textdiff"
)

// turnReceipts follows committed before/after chains, never working files.
// A discontinuity means another writer intervened. Finish the previous diff
// there and start a separate one instead of crediting the gap to this agent.
func (s *Store) turnReceipts(ctx context.Context, q AgentReceiptQuery) (RunChangePage, error) {
	out := RunChangePage{RunID: q.RunID, Coverage: "Direct edits in this turn. Shell commands and external tools are not included."}
	if q.RunID != "" && q.MessageID != "" || q.SummaryOnly && (q.After != 0 || q.OperationID != "") {
		return out, errors.New("select one turn for review")
	}
	if err := s.beginOperation(); err != nil {
		return out, err
	}
	defer s.endOperation()
	query := `SELECT p.path,o.operation_id,o.created_at,p.before_entry,p.after_entry
 FROM history_agent_operations o JOIN history_agent_operation_paths p USING(operation_id)`
	if q.RunID != "" {
		query += ` JOIN history_agent_operation_runs r USING(operation_id)`
	}
	query += ` WHERE o.session_id=? AND o.agent_id=? AND o.status='committed'`
	args := []any{q.SessionID, q.AgentID}
	if q.RunID != "" {
		query += ` AND r.run_id=?`
		args = append(args, q.RunID)
	} else {
		query += ` AND o.message_id=?`
		args = append(args, q.MessageID)
	}
	if q.Path != "" {
		query += ` AND p.path=?`
		args = append(args, q.Path)
	}
	rows, err := s.db.QueryContext(ctx, query+` ORDER BY p.path,o.sequence,p.ordinal`, args...)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	var part RunChange
	var before, after *Entry
	var index int64
	var lastPath string
	// One preview uses the same first receipt and path as its list row.
	finish := func() bool {
		if part.OperationID == "" || entryPointersEqual(before, after) || q.OperationID != "" && q.OperationID != part.OperationID {
			return false
		}
		if !q.SummaryOnly && q.OperationID == "" {
			index++
			if index <= q.After {
				return false
			}
			if len(out.Changes) == 40 {
				out.After = index - 1
				return true
			}
			out.Changes = append(out.Changes, part)
			return false
		}
		if part.Path != lastPath {
			out.Files++
			lastPath = part.Path
		}
		if q.SummaryOnly && (tooLargeForStats(before) || tooLargeForStats(after)) {
			out.Partial = true
			return false
		}
		file := s.turnFile(part.Path, before, after)
		if !q.SummaryOnly {
			part.File = &file
			out.Changes = append(out.Changes, part)
			return true
		}
		if file.Note != "" || file.Binary || bytes.Count(file.Before, []byte{'\n'}) > 250000 || bytes.Count(file.After, []byte{'\n'}) > 250000 {
			out.Partial = true
			return false
		}
		for _, h := range textdiff.ReviewHunks(string(file.Before), string(file.After)) {
			out.Added += len(h.NewLines)
			out.Removed += len(h.OldLines)
		}
		return false
	}
	for rows.Next() {
		var c RunChange
		var a, b string
		if err := rows.Scan(&c.Path, &c.OperationID, &c.CreatedAt, &a, &b); err != nil {
			return out, err
		}
		prev, err := unmarshalOptionalEntry(a)
		if err != nil {
			return out, err
		}
		next, err := unmarshalOptionalEntry(b)
		if err != nil {
			return out, err
		}
		if c.Path != part.Path || !entryPointersEqual(after, prev) {
			if finish() {
				return out, ctx.Err()
			}
			part, before = c, prev
			part.State = "committed"
		}
		after = next
		part.CreatedAt = c.CreatedAt
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	finish()
	if q.OperationID != "" && len(out.Changes) == 0 {
		return out, errors.New("this turn's file change is no longer available")
	}
	return out, ctx.Err()
}

func tooLargeForStats(e *Entry) bool { return e != nil && e.Size > 8<<20 }

func (s *Store) turnFile(path string, before, after *Entry) EventFile {
	file := EventFile{Path: path}
	if before != nil {
		file.Before, file.BeforePresent, file.Note = s.eventVersion(*before, true)
	}
	if after != nil {
		var note string
		file.After, file.AfterPresent, note = s.eventVersion(*after, true)
		if note != "" {
			file.Note = note
		}
	}
	file.Binary = isBinary(file.Before) || isBinary(file.After)
	if file.Note == "" && before != nil && after != nil && before.Hash == after.Hash && before.Mode != after.Mode {
		file.Note = "File permissions changed."
	}
	return file
}
