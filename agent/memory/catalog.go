package memory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
)

// A model chooses which memories a request needs, from a list with one line for
// each. Matching the words of the request with those of the memories found 2
// percent of what 48 real requests needed; reading the list found 57 percent, with
// the same share of misses among what it chose. Users write informally, with
// typing errors and in any language, and rarely in the words of a saved record.

const (
	// shardBytes is the size of one part of the list that one request reads.
	// A store of any size is read in parts, so no memory is left out.
	shardBytes      = 96 << 10
	catalogSessions = 80
	// MaxChosen bounds the memories of one choice.
	MaxChosen = 8
	// maxCandidates bounds the likely memories of one part of a large list.
	// With eight, general habits crowded out the one record about the exact
	// subject; the final choice reads them all with their text.
	maxCandidates = 24
	// MaxChosenSessions bounds the summaries of earlier sessions.
	MaxChosenSessions = 2
)

// Catalog is the list. Its text starts with the oldest record and grows at its
// end, so that a provider can reuse what it cached for the previous request.
type Catalog struct {
	Text     string
	records  []Record
	sessions []SessionSummary
	memories int // bytes of Text before the sessions
}

// Catalog lists the active memories and the latest sessions, but not session
// exclude. A contradicted memory is left out.
func (st *Store) Catalog(ctx context.Context, exclude string) (Catalog, error) {
	at := time.Now().UnixNano()
	// Memories saved within one tick of the clock (about 16 ms on Windows) keep
	// the order they were saved in; their ids are random.
	rows, err := st.db.QueryContext(ctx, `SELECT `+recordSelectColumns+` FROM workspace_memories m WHERE status=? AND created_at<=?
		AND NOT EXISTS(SELECT 1 FROM memory_feedback f WHERE f.memory_id=m.id AND f.revision=m.revision AND f.kind=?)
		ORDER BY created_at, m.rowid`, StatusActive, at, FeedbackContradicted)
	if err != nil {
		return Catalog{}, fmt.Errorf("list memories to choose from: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var list Catalog
	for rows.Next() {
		record, err := scanRecord(rows)
		if err != nil {
			return Catalog{}, err
		}
		list.add(record)
	}
	if err := rows.Err(); err != nil {
		return Catalog{}, err
	}
	return list.finish(ctx, st, exclude, math.MaxInt64)
}

// CatalogAt reconstructs a historical choice from the latest retained revision
// at or before at (Unix nanoseconds). Deleted records cannot be reconstructed.
// Session summaries are not versioned: omit any overwritten after the cutoff.
// Live requests use Catalog and never scan revision history.
func (st *Store) CatalogAt(ctx context.Context, exclude string, at int64) (Catalog, error) {
	// A pin, archive, or evidence merge preserves the statement's UpdatedAt.
	// Only the revision journal timestamps those changes. Match the exact op
	// and revision prefix written by writeRecordTx, never a feedback entry.
	rows, err := st.db.QueryContext(ctx, `SELECT r.record FROM workspace_memories m
  JOIN memory_revisions r ON r.memory_id=m.id AND r.revision=(
   SELECT max(v.revision) FROM memory_revisions v WHERE v.memory_id=m.id
    AND json_extract(v.record,'$.UpdatedAt')<=?
    AND (v.revision=1 OR EXISTS(SELECT 1 FROM memory_journal j
     WHERE j.memory_id=v.memory_id AND j.op=v.op AND j.at<=?
      AND j.detail LIKE 'revision:' || v.revision || ' %')))
  WHERE m.created_at<=? AND NOT EXISTS(SELECT 1 FROM memory_feedback f
   WHERE f.memory_id=r.memory_id AND f.revision=r.revision AND f.kind=? AND f.at<=?)
  ORDER BY m.created_at,m.rowid`, at, at, at, FeedbackContradicted, at)
	if err != nil {
		return Catalog{}, fmt.Errorf("replay memory catalog: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var list Catalog
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			return Catalog{}, err
		}
		var record Record
		if err := json.Unmarshal([]byte(data), &record); err != nil {
			return Catalog{}, err
		}
		if record.Status == StatusActive {
			list.add(record)
		}
	}
	if err := rows.Err(); err != nil {
		return Catalog{}, err
	}
	return list.finish(ctx, st, exclude, at)
}

func (c *Catalog) add(record Record) {
	if memoryPointer.MatchString(record.Content) || Redact(catalogLine(record)) != catalogLine(record) {
		return
	}
	c.records = append(c.records, record)
}

func (c Catalog) finish(ctx context.Context, st *Store, exclude string, through int64) (Catalog, error) {
	sessions, err := st.catalogSessions(ctx, exclude, through)
	if err != nil {
		return Catalog{}, err
	}
	c.sessions = sessions
	var text strings.Builder
	for i, record := range c.records {
		fmt.Fprintf(&text, "[%d] %s\n", i, catalogLine(record))
	}
	c.memories = text.Len()
	for i, session := range c.sessions {
		fmt.Fprintf(&text, "[S%d] %s\n", i, sessionLine(session))
	}
	c.Text = text.String()
	return c, nil
}

func (st *Store) catalogSessions(ctx context.Context, exclude string, through int64) ([]SessionSummary, error) {
	// A summary cannot say which of its sentences are still true. One whose
	// memories were contradicted later is left to an explicit search.
	rows, err := st.db.QueryContext(ctx, `SELECT session_id, title, summary, key_files, outcome, updated_at FROM memory_session_summaries s
		WHERE session_id != ? AND title != '' AND s.updated_at<=? AND NOT EXISTS(SELECT 1 FROM memory_feedback f JOIN memory_revisions r ON r.memory_id=f.memory_id AND r.revision=f.revision
			WHERE f.kind=? AND f.at<=? AND f.at>=s.updated_at AND json_extract(r.record,'$.SourceSessionID')=s.session_id)
		ORDER BY updated_at DESC LIMIT ?`, exclude, through, FeedbackContradicted, through, catalogSessions)
	if err != nil {
		return nil, fmt.Errorf("list sessions to choose from: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var sessions []SessionSummary
	for rows.Next() {
		var session SessionSummary
		var files string
		if err := rows.Scan(&session.SessionID, &session.Title, &session.Summary, &files, &session.Outcome, &session.UpdatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(files), &session.KeyFiles)
		sessions = append(sessions, session)
	}
	slices.Reverse(sessions) // the oldest first, as the memories
	return sessions, rows.Err()
}

func dateOf(at int64) string { return time.Unix(0, at).UTC().Format(time.DateOnly) }

func oneLine(text string) string { return strings.Join(strings.Fields(text), " ") }

func catalogLine(record Record) string {
	line := TruncateBytes(oneLine(record.Title), 160)
	if record.AppliesWhen != "" {
		line += " | when: " + TruncateBytes(oneLine(record.AppliesWhen), 120)
	}
	return line
}

// Records returns detached records in the exact order of the numbered list.
// A replay judge must not substitute current text for a historical revision.
func (c Catalog) Records() []Record {
	records := slices.Clone(c.records)
	for i := range records {
		records[i].ScopePaths = slices.Clone(records[i].ScopePaths)
		records[i].Evidence = slices.Clone(records[i].Evidence)
	}
	return records
}

// Lines are the list lines of the memories and of the sessions, in the order
// of their numbers, for a model that judges one at a time.
func (c Catalog) Lines() (memories, sessions []string) {
	for _, record := range c.records {
		memories = append(memories, catalogLine(record))
	}
	for _, session := range c.sessions {
		sessions = append(sessions, sessionLine(session))
	}
	return memories, sessions
}

func sessionLine(session SessionSummary) string {
	return fmt.Sprintf("%s (%s, %s)", TruncateBytes(Redact(oneLine(session.Title)), 120), dateOf(session.UpdatedAt), session.Outcome)
}

// Shards splits the list into parts of at most shardBytes, whole lines only.
// The oldest memories come first, so earlier parts stay the same between
// requests and a provider can reuse what it cached for them.
func (c Catalog) Shards() []string { return splitLines(c.Text) }

// MemoryShards are the parts of the list without the sessions.
func (c Catalog) MemoryShards() []string { return splitLines(c.Text[:c.memories]) }

func splitLines(text string) []string {
	var shards []string
	for len(text) > shardBytes {
		end := strings.LastIndexByte(text[:shardBytes], '\n') + 1
		if end == 0 {
			end = shardBytes
		}
		shards, text = append(shards, text[:end]), text[end:]
	}
	// A short rest joins the last part: a request of its own is not worth it.
	if n := len(shards); n > 0 && len(text) < shardBytes/4 {
		shards[n-1], text = shards[n-1]+text, ""
	}
	if text != "" {
		shards = append(shards, text)
	}
	return shards
}

// Details lists memories and sessions of the list in full, under their list
// numbers, for a second look at the likely ones.
func (c Catalog) Details(records []Record, sessions []SessionSummary) string {
	var text strings.Builder
	for i, record := range c.records {
		if !slices.ContainsFunc(records, func(r Record) bool { return r.ID == record.ID }) {
			continue
		}
		fmt.Fprintf(&text, "[%d] saved %s | %s", i, dateOf(record.UpdatedAt), catalogLine(record))
		if record.Content != record.Title {
			fmt.Fprintf(&text, " | %s", TruncateBytes(Redact(oneLine(record.Content)), 600))
		}
		text.WriteByte('\n')
	}
	for i, session := range c.sessions {
		if slices.ContainsFunc(sessions, func(s SessionSummary) bool { return s.SessionID == session.SessionID }) {
			fmt.Fprintf(&text, "[S%d] %s | %s\n", i, sessionLine(session), TruncateBytes(Redact(oneLine(session.Summary)), 400))
		}
	}
	return text.String()
}

// Given lists the memories that the agent has, under their list numbers.
func (c Catalog) Given(has func(Record) bool) string {
	var text strings.Builder
	for i, record := range c.records {
		if has(record) {
			fmt.Fprintf(&text, "[%d] saved %s | %s\n", i, dateOf(record.UpdatedAt), catalogLine(record))
		}
	}
	return text.String()
}

// Empty reports that there is nothing to choose.
func (c Catalog) Empty() bool { return len(c.records)+len(c.sessions) == 0 }

// Numbers are the list numbers of memories that the agent has already.
func (c Catalog) Numbers(has func(Record) bool) []string {
	var numbers []string
	for i, record := range c.records {
		if has(record) {
			numbers = append(numbers, strconv.Itoa(i))
		}
	}
	return numbers
}

// Chosen reads the answer: a JSON array with the numbers of memories (12) and
// sessions ("S3"). A number that is not in the list is ignored.
func (c Catalog) Chosen(answer string) (records []Record, sessions []SessionSummary, err error) {
	return c.read(answer, MaxChosen)
}

// Candidates reads the answer about one part of a large list.
func (c Catalog) Candidates(answer string) (records []Record, sessions []SessionSummary, err error) {
	return c.read(answer, maxCandidates)
}

func (c Catalog) read(answer string, limit int) (records []Record, sessions []SessionSummary, err error) {
	items, err := lastList(answer)
	if err != nil {
		return nil, nil, err
	}
	seen := make(map[string]bool)
	for _, item := range items {
		name := strings.ToUpper(strings.Trim(fmt.Sprint(item), "[] "))
		session, isSession := strings.CutPrefix(name, "S")
		n, err := strconv.Atoi(session)
		if err != nil || n < 0 || seen[name] {
			continue
		}
		seen[name] = true
		switch {
		case isSession && n < len(c.sessions) && len(sessions) < MaxChosenSessions:
			sessions = append(sessions, c.sessions[n])
		case !isSession && n < len(c.records) && len(records) < limit:
			records = append(records, c.records[n])
		}
	}
	return records, sessions, nil
}

// lastList reads the last JSON array of an answer that may also explain
// itself in words with brackets.
func lastList(answer string) ([]any, error) {
	for start := strings.LastIndexByte(answer, '['); start >= 0; start = strings.LastIndexByte(answer[:start], '[') {
		var items []any
		if json.NewDecoder(strings.NewReader(answer[start:])).Decode(&items) == nil {
			return items, nil
		}
	}
	return nil, errors.New("memory: the choice contains no JSON array")
}

// AlwaysGiven returns the pinned records: the user or an agent marked them for
// every context.
func (st *Store) AlwaysGiven(ctx context.Context) ([]ScoredRecord, error) {
	return st.pinnedCandidates(ctx)
}
