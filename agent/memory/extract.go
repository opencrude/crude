package memory

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	rootprompt "crude/agent/prompt"
)

// ExtractedMemory is one candidate memory proposed by the extraction model.
type ExtractedMemory struct {
	Kind        string   `json:"kind"`
	Title       string   `json:"title"`
	Content     string   `json:"content"`
	Importance  int      `json:"importance"`
	Paths       []string `json:"paths"`
	AppliesWhen string   `json:"applies_when"`
	Evidence    []int    `json:"evidence"`
	ExampleFrom *int     `json:"example_from,omitempty"`
}

// ExtractedSummary is the rolling session summary proposed by the
// extraction model.
type ExtractedSummary struct {
	Title    string   `json:"title"`
	Summary  string   `json:"summary"`
	Outcome  string   `json:"outcome"`
	KeyFiles []string `json:"key_files"`
}

// Restatement cites new turns that state an existing memory again.
type Restatement struct {
	ID       string `json:"id"`
	Evidence []int  `json:"evidence"`
}

// Assessment cites an explicit human judgment about a presented revision.
type Assessment struct {
	RevisionRef
	Kind        string `json:"kind"`
	Observation *int   `json:"observation"`
	Quote       string `json:"quote"`
}

// GroundFeedback accepts only literal human evidence for an exact, complete
// assertion that was in the curator request. Save the observation, not the
// model's paraphrase. No feedback is inferred from exposure or tool success.
func GroundFeedback(result ExtractionResult, observations []Observation, sessionID string, presented map[string]Record) []Feedback {
	var out []Feedback
	seen := map[string]bool{}
	for _, a := range result.Feedback {
		r, ok := presented[a.ID]
		if !ok || r.Revision != a.Revision || r.Pinned || seen[r.ID] || a.Observation == nil || *a.Observation < 0 || *a.Observation >= len(observations) {
			continue
		}
		o := observations[*a.Observation]
		if o.Kind != EvidenceUser || o.SessionID != sessionID || !strings.Contains(o.Summary, a.Quote) {
			continue
		}
		switch a.Kind {
		case FeedbackContradicted, FeedbackUseful, FeedbackNotApplicable, FeedbackMisleading:
		default:
			continue
		}
		words := tokenSet(a.Quote)
		if overlapCount(words, tokenSet(r.Title+" "+r.Content+" "+r.AppliesWhen)) < 2 {
			continue
		}
		seen[r.ID] = true
		out = append(out, Feedback{ID: r.ID, Revision: r.Revision, Kind: a.Kind, SessionID: sessionID, Actor: ActorAuto, Evidence: []Evidence{o.Evidence}})
		if len(out) == 5 {
			break
		}
	}
	return out
}

func overlapCount(a, b map[string]struct{}) int {
	n := 0
	for word := range a {
		if _, ok := b[word]; ok {
			n++
		}
	}
	return n
}

// Retrieval discards single digits and stopwords. Conditions and negation are
// not stopwords when checking whether a new statement confirms an assertion.
var assertionValue = regexp.MustCompile(`[-+]?[0-9]+(?:\.[0-9]+)*%?`)
var negativeAssertion = regexp.MustCompile(`(?i)\b(?:no|not|never|avoid|without|don'?t|can'?t|shouldn'?t|mustn'?t)\b`)

// Correct references do not make a generated quantity true. Keep only
// numeric literals actually present in the cited material, not substrings
// of identifiers, the agent's estimate, or an observation's turn number.
func supportedQuantities(candidate ExtractedMemory, observations []Observation) bool {
	values := assertionValue.FindAllString(candidate.Title+" "+candidate.Content+" "+candidate.AppliesWhen, -1)
	if len(values) == 0 {
		return true
	}
	source := make(map[string]bool)
	for _, index := range candidate.Evidence {
		o := observations[index]
		for _, field := range []string{o.Summary, o.Method, o.Conditions, strings.Join(o.Paths, " ")} {
			for _, value := range assertionValue.FindAllString(field, -1) {
				source[value] = true
			}
		}
	}
	for _, value := range values {
		if !source[value] {
			return false
		}
	}
	return true
}

func supportsRestatement(record Record, statement string) bool {
	rule := record.Content + " " + record.AppliesWhen
	if !slices.Equal(assertionValue.FindAllString(rule, -1), assertionValue.FindAllString(statement, -1)) ||
		negativeAssertion.MatchString(rule) != negativeAssertion.MatchString(statement) {
		return false
	}
	if strings.Contains(record.Content, "```") {
		return strings.Contains(statement, record.Content)
	}
	if assertionText(record.Content) == assertionText(statement) {
		return true
	}
	title := tokenSet(record.Title)
	named := false
	for _, token := range rawTokenRe.FindAllString(strings.ToLower(statement), -1) {
		if _, ok := title[strings.Trim(token, "._/-:")]; ok {
			named = true
			break
		}
	}
	if !named {
		return false
	}
	claim, words := tokenSet(record.Content), tokenSet(statement)
	return len(claim) > 0 && overlapCount(claim, words) >= min(len(claim), max(2, (len(claim)+2)/3))
}

// ExtractionResult is the parsed output of one extraction call.
type ExtractionResult struct {
	Memories []ExtractedMemory `json:"memories"`
	Restated []Restatement     `json:"restated"`
	Feedback []Assessment      `json:"feedback"`
	Summary  *ExtractedSummary `json:"summary"`
}

// Reinforcement is grounded support for knowledge the store already holds.
type Reinforcement struct {
	ID       string
	Evidence []Evidence
}

// extractionInputBytes bounds the turns and evidence of one curator request,
// as the earlier fixed transcript and evidence limits did together.
const extractionInputBytes = 40 << 10

// ExtractionWindow is the part of a session's pending turns that one curator
// request covers: their rendered transcript, their evidence and the last turn.
type ExtractionWindow struct {
	Transcript   string
	Observations []Observation
	ThroughTurn  int
}

// PlanExtractionWindow takes pending turns, oldest first, while their
// transcript and evidence fit one request, and always at least one turn. The
// other turns wait for the next request, so a full window never cuts its
// newest turn. A first turn that does not fit alone keeps its transcript and
// the evidence SelectObservations prefers.
func PlanExtractionWindow(turns []HistoryHit, observations []Observation) ExtractionWindow {
	byTurn := make(map[int][]Observation)
	for _, observation := range observations {
		byTurn[observation.Turn] = append(byTurn[observation.Turn], observation)
	}
	var window ExtractionWindow
	var transcript strings.Builder
	spent := 0
	for index, turn := range turns {
		text := TruncateMiddle(rootprompt.MemoryExtractionTurn(rootprompt.MemoryTurn{SessionID: turn.SessionID, Turn: turn.Turn,
			User: Redact(turn.UserText), Tools: Redact(turn.ToolNames), Files: Redact(turn.Files), Report: Redact(turn.AssistantText)}), extractionInputBytes/2)
		evidence := byTurn[turn.Turn]
		cost := len(text) + observationBytes(evidence)
		if index > 0 && spent+cost > extractionInputBytes {
			break
		}
		if cost > extractionInputBytes {
			evidence = SelectObservations(evidence, len(evidence), extractionInputBytes-len(text))
			cost = len(text) + observationBytes(evidence)
		}
		spent += cost
		transcript.WriteString(text)
		window.Observations = append(window.Observations, evidence...)
		window.ThroughTurn = turn.Turn
	}
	window.Transcript = transcript.String()
	return window
}

func observationBytes(observations []Observation) int {
	total := 0
	for _, observation := range observations {
		if payload, err := json.Marshal(observation); err == nil {
			total += len(payload)
		}
	}
	return total
}

// CompleteLesson adds a failure of the previous two turns that an attempt in this
// window repaired. It never replays earlier human input or moves the watermark,
// and only uses the room that the window has left.
func (st *Store) CompleteLesson(ctx context.Context, sessionID string, watermark int, window *ExtractionWindow) error {
	if watermark == 0 || len(window.Observations) == 0 {
		return nil
	}
	previous, err := st.ObservationsForSession(ctx, sessionID, max(0, watermark-2), watermark)
	if err != nil {
		return err
	}
	repairs := repairedFailures(slices.Concat(previous, window.Observations))
	var earlier []Observation
	room := extractionInputBytes - observationBytes(window.Observations) - len(window.Transcript)
	for i, failure := range slices.Backward(previous) {
		found, ok := repairs[i]
		if !ok || found.success < len(previous) {
			continue
		}
		parts := []Observation{failure}
		if found.change >= 0 && found.change < len(previous) {
			parts = append(parts, previous[found.change])
		}
		if room -= observationBytes(parts); room < 0 || len(earlier) >= 6 {
			break
		}
		earlier = append(parts, earlier...)
	}
	window.Observations = append(earlier, window.Observations...)
	return nil
}

// MaxExistingBytes is the room for saved memories that the new turns may repeat
// or correct. What the curator does not see, it saves a second time.
const MaxExistingBytes = 16 << 10

const (
	earlierTurns     = 3
	earlierTurnBytes = 2 << 10
)

// EarlierTurns finds turns of the session that were processed already and that the
// user may refer to now. A complaint often comes long after its cause: "why did
// you leave that test failing".
func (st *Store) EarlierTurns(ctx context.Context, sessionID string, watermark int, window ExtractionWindow) (string, error) {
	var said []string
	for _, o := range window.Observations {
		if o.Kind == EvidenceUser {
			said = append(said, o.Summary)
		}
	}
	match := BuildMatchQuery(strings.Join(said, "\n"))
	if watermark == 0 || match == "" || !st.ftsOK {
		return "", nil
	}
	rows, err := st.db.QueryContext(ctx, `SELECT t.session_id, t.turn, t.user_text, t.assistant_text, t.tool_names, t.files, t.created_at
		FROM memory_history_fts JOIN memory_history_turns t ON t.id = memory_history_fts.rid
		WHERE memory_history_fts MATCH ? AND t.session_id=? AND t.turn<=? ORDER BY bm25(memory_history_fts, 0, 2.0, 1.0, 1.5, 2.0, 1.5) LIMIT ?`,
		match, sessionID, watermark, earlierTurns)
	if err != nil {
		return "", fmt.Errorf("memory: find earlier turns: %w", err)
	}
	defer func() { _ = rows.Close() }()
	hits, err := scanHistoryHits(rows)
	if err != nil {
		return "", err
	}
	slices.SortFunc(hits, func(a, b HistoryHit) int { return a.Turn - b.Turn })
	var text strings.Builder
	for _, hit := range hits {
		text.WriteString(TruncateMiddle(rootprompt.MemoryExtractionTurn(rootprompt.MemoryTurn{SessionID: hit.SessionID, Turn: hit.Turn,
			User: Redact(hit.UserText), Report: Redact(hit.AssistantText)}), earlierTurnBytes))
		text.WriteByte('\n')
	}
	return text.String(), nil
}

// PrepareExtractionInput builds one curator request from the previous summary,
// the existing assertions and a planned window.
func PrepareExtractionInput(previousSummary, existingRecords string, window ExtractionWindow) rootprompt.MemoryExtractionInput {
	input := rootprompt.MemoryExtractionInput{
		PreviousSummary: TruncateMiddle(Redact(previousSummary), maxTurnTextBytes),
		ExistingRecords: TruncateBytes(Redact(existingRecords), MaxExistingBytes),
		Transcript:      window.Transcript,
	}
	for _, observation := range window.Observations {
		payload, err := json.Marshal(observation)
		if err != nil {
			continue
		}
		input.Observations = append(input.Observations, string(payload))
	}
	return input
}

// A curator can cite a short, reusable example instead of retyping fragile
// syntax. Accept only one intact literal block from a cited human statement.
// Never copy assistant answers, tool output, partial or redacted snippets.
func citedExample(o Observation) string {
	const fence = "```"
	if o.Kind != EvidenceUser || len(o.Summary) > MaxEvidenceSummaryBytes ||
		strings.Contains(o.Summary, "bytes omitted ...]") || strings.Contains(o.Summary, "[redacted") ||
		strings.Count(o.Summary, fence) != 2 {
		return ""
	}
	before, tail, _ := strings.Cut(o.Summary, fence)
	if before != "" && !strings.HasSuffix(before, "\n") {
		return ""
	}
	block, after, ok := strings.Cut(tail, "\n"+fence)
	_, body, hasBody := strings.Cut(block, "\n")
	if !ok || !hasBody || strings.TrimSpace(body) == "" || after != "" && !strings.HasPrefix(after, "\n") {
		return ""
	}
	return fence + block + "\n" + fence
}

func GroundExtraction(result ExtractionResult, observations []Observation, sessionID, provenance string) []Record {
	var records []Record
	examples := make(map[int]bool)
	for _, candidate := range result.Memories {
		var evidence []Evidence
		valid := len(candidate.Evidence) > 0 && len(candidate.Evidence) <= MaxEvidence
		var cited []evidenceObservation
		var changedPaths []string
		seen := make(map[int]bool)
		for _, index := range candidate.Evidence {
			if index < 0 || index >= len(observations) || seen[index] {
				valid = false
				break
			}
			seen[index] = true
			observation := observations[index]
			if observation.SessionID != sessionID {
				valid = false
				break
			}
			if candidate.Kind == KindLesson {
				cited = append(cited, evidenceObservation{Observation: observation, Position: index})
				if observation.Kind == EvidenceChange && observation.Outcome == OutcomeSucceeded {
					changedPaths = append(changedPaths, observation.Paths...)
				}
			} else if !scopeSupported(candidate.Paths, observation.Paths, observation.Kind) {
				valid = false
				break
			}
			evidence = append(evidence, observation.Evidence)
		}
		if candidate.Kind == KindLesson {
			valid = valid && supportedLessonObservations(cited)
			// A command names no path. A scope that no change proves is dropped,
			// not the lesson.
			if !scopeSupported(candidate.Paths, changedPaths, EvidenceChange) {
				candidate.Paths = nil
			}
		}
		if !valid || !supportsKnowledge(candidate.Kind, evidence) || !supportedQuantities(candidate, observations) {
			continue
		}
		if from := candidate.ExampleFrom; from != nil {
			if candidate.Kind != KindConvention || !seen[*from] || examples[*from] {
				continue
			}
			block := citedExample(observations[*from])
			if block == "" {
				continue
			}
			if !strings.Contains(candidate.Content, block) {
				candidate.Content += "\n" + block
			}
		}
		record := Record{Kind: candidate.Kind, Title: candidate.Title, Content: candidate.Content,
			Importance: candidate.Importance, ScopePaths: candidate.Paths, AppliesWhen: candidate.AppliesWhen,
			Evidence: evidence, Source: SourceAuto, SourceSessionID: sessionID, Provenance: provenance}
		if err := validateKindDefaults(&record); err != nil {
			continue
		}
		if from := candidate.ExampleFrom; from != nil {
			examples[*from] = true
		}
		records = append(records, record)
	}
	return records
}

// GroundRestatements keeps only restatements cited by this window's own
// observations. Repetition strengthens a memory; it never invents one.
func GroundRestatements(result ExtractionResult, observations []Observation, sessionID string) []Reinforcement {
	var out []Reinforcement
	for _, restated := range result.Restated {
		if restated.ID == "" || len(restated.Evidence) == 0 || len(restated.Evidence) > MaxEvidence {
			continue
		}
		reinforcement := Reinforcement{ID: restated.ID}
		for _, index := range restated.Evidence {
			if index < 0 || index >= len(observations) || observations[index].SessionID != sessionID || observations[index].Kind != EvidenceUser {
				reinforcement.Evidence = nil
				break
			}
			reinforcement.Evidence = append(reinforcement.Evidence, observations[index].Evidence)
		}
		if len(reinforcement.Evidence) > 0 {
			out = append(out, reinforcement)
		}
	}
	return out
}

func scopeSupported(paths, observedPaths []string, kind string) bool {
	if len(paths) == 0 || kind == EvidenceUser {
		return true
	}
	for _, path := range paths {
		// Native patch paths use the host separator. A curator can cite
		// the same scope with forward slashes, as in a tool argument.
		path = filepath.ToSlash(path)
		matched := false
		for _, observed := range observedPaths {
			observed = filepath.ToSlash(observed)
			if observed == path || strings.HasPrefix(observed, strings.TrimSuffix(path, "/")+"/") {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

type ExtractionBatch struct {
	SessionID          string
	ExpectedWatermark  int
	ThroughTurn        int
	ExpectedGeneration int64
	Records            []Record
	Reinforcements     []Reinforcement
	Feedback           []Feedback
	Summary            *SessionSummary
}

// ExtractionCommit reports what one curator window changed.
type ExtractionCommit struct {
	Saved      []Record
	Reinforced []Record
}

func (st *Store) KnowledgeGeneration(ctx context.Context) (int64, error) {
	raw, err := st.Meta(ctx, "knowledge_generation")
	if err != nil || raw == "" {
		return 0, err
	}
	return strconv.ParseInt(raw, 10, 64)
}

// CommitExtraction applies one curator window and advances its watermark together.
func (st *Store) CommitExtraction(ctx context.Context, batch ExtractionBatch) (ExtractionCommit, error) {
	var commit ExtractionCommit
	if batch.SessionID == "" || batch.ThroughTurn <= batch.ExpectedWatermark || len(batch.Records) > 5 || len(batch.Reinforcements) > 5 || len(batch.Feedback) > 5 {
		return commit, fmt.Errorf("memory: invalid extraction batch")
	}
	tx, err := st.db.BeginTx(ctx, nil)
	if err != nil {
		return commit, err
	}
	defer func() { _ = tx.Rollback() }()
	for key, expected := range map[string]int64{"extract:" + batch.SessionID: int64(batch.ExpectedWatermark), "knowledge_generation": batch.ExpectedGeneration} {
		var raw string
		err := tx.QueryRowContext(ctx, `SELECT value FROM memory_meta WHERE key=?`, key).Scan(&raw)
		if err != nil && err != sql.ErrNoRows {
			return commit, err
		}
		current := int64(0)
		if raw != "" {
			current, err = strconv.ParseInt(raw, 10, 64)
			if err != nil {
				return commit, err
			}
		}
		if current != expected {
			return commit, fmt.Errorf("%w: extraction %s changed", ErrRevisionConflict, key)
		}
	}
	if err := feedbackTx(ctx, tx, batch.Feedback); err != nil {
		return commit, err
	}
	reinforce := func(id string, evidence []Evidence) error {
		record, changed, err := reinforceTx(ctx, tx, id, evidence, batch.SessionID)
		if err == nil && changed {
			commit.Reinforced = append(commit.Reinforced, record)
		}
		return err
	}
	// A proposal is not evidence that an assertion was repeated. Resolve
	// support after feedback so a veto cannot also suppress its replacement.
	for _, reinforcement := range batch.Reinforcements {
		if err := reinforce(reinforcement.ID, reinforcement.Evidence); err != nil {
			return commit, err
		}
	}
	for _, record := range batch.Records {
		if record.Source != SourceAuto || record.SourceSessionID != batch.SessionID {
			return commit, fmt.Errorf("memory: extraction source mismatch")
		}
		if err := validateKindDefaults(&record); err != nil {
			return commit, err
		}
		// A title is not an assertion. Never let a correction reinforce the
		// very advice it contradicts. Match explicit restatements by ID.
		existing, err := scanRecord(tx.QueryRowContext(ctx, `SELECT `+recordSelectColumns+` FROM workspace_memories
			WHERE kind=? AND (content=? OR lower(trim(title))=lower(trim(?))) ORDER BY status=? DESC, content=? DESC, id LIMIT 1`,
			record.Kind, record.Content, record.Title, StatusActive, record.Content))
		if err == nil && sameApplicability(existing, record) && assertionText(existing.Content) == assertionText(record.Content) {
			if err := reinforce(existing.ID, record.Evidence); err != nil {
				return commit, err
			}
			continue
		}
		if err == nil && sameApplicability(existing, record) && slices.ContainsFunc(commit.Reinforced, func(r Record) bool {
			return r.ID == existing.ID && slices.ContainsFunc(record.Evidence, func(e Evidence) bool {
				return e.Kind == EvidenceUser && slices.Contains(r.Evidence, e)
			})
		}) {
			continue
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return commit, err
		}
		record, err = rememberTx(ctx, tx, record)
		if err != nil {
			return commit, err
		}
		commit.Saved = append(commit.Saved, record)
	}
	if batch.Summary != nil {
		if batch.Summary.SessionID != batch.SessionID {
			return commit, fmt.Errorf("memory: extraction summary source mismatch")
		}
		if err := saveSessionSummaryTx(ctx, tx, *batch.Summary); err != nil {
			return commit, err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO memory_meta(key, value, updated_at) VALUES (?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at`,
		"extract:"+batch.SessionID, strconv.Itoa(batch.ThroughTurn), time.Now().UnixNano()); err != nil {
		return commit, err
	}
	if err := tx.Commit(); err != nil {
		return commit, err
	}
	return commit, nil
}

// reinforceTx adds new support to an active record stated again. It keeps the
// record's text and authority; only its evidence and freshness change, as an
// audited revision. Retired records and already cited evidence change nothing.
func reinforceTx(ctx context.Context, tx *sql.Tx, id string, evidence []Evidence, sessionID string) (Record, bool, error) {
	record, err := scanRecord(tx.QueryRowContext(ctx, `SELECT `+recordSelectColumns+` FROM workspace_memories m WHERE id=? AND status=?
		AND NOT EXISTS(SELECT 1 FROM memory_feedback f WHERE f.memory_id=m.id AND f.revision=m.revision AND f.kind=?)`, id, StatusActive, FeedbackContradicted))
	if errors.Is(err, sql.ErrNoRows) {
		return Record{}, false, nil
	}
	if err != nil {
		return Record{}, false, err
	}
	grounded, err := groundedEvidenceTx(ctx, tx, evidence)
	if err != nil {
		return Record{}, false, err
	}
	added := false
	for _, observation := range grounded {
		item := observation.Evidence
		if item.Kind != EvidenceUser || item.SessionID != sessionID || !supportsRestatement(record, item.Summary) {
			continue
		}
		if !slices.ContainsFunc(record.Evidence, func(known Evidence) bool {
			return known.SessionID == item.SessionID && known.MessageID == item.MessageID && known.ToolCallID == item.ToolCallID
		}) {
			record.Evidence = append(record.Evidence, item)
			added = true
		}
	}
	if !added {
		return record, false, nil
	}
	if excess := len(record.Evidence) - MaxEvidence; excess > 0 {
		record.Evidence = record.Evidence[excess:]
	}
	expected := record.Revision
	record.Revision++
	changed, err := changeTime(ctx, tx)
	if err != nil {
		return Record{}, false, err
	}
	record.UpdatedAt = changed
	record.Actor = ActorAuto
	if err := writeRecordTx(ctx, tx, record, expected, "reinforce", sessionID); err != nil {
		return Record{}, false, err
	}
	return record, true, nil
}

// ParseExtraction parses a (possibly noisy) model response into an
// ExtractionResult. It tolerates markdown fences and leading/trailing prose
// but rejects structurally invalid output.
func ParseExtraction(raw string) (ExtractionResult, error) {
	payload, err := extractJSONObject(raw)
	if err != nil {
		return ExtractionResult{}, err
	}
	var result ExtractionResult
	if err := json.Unmarshal([]byte(payload), &result); err != nil {
		return ExtractionResult{}, fmt.Errorf("memory: parse extraction: %w", err)
	}
	valid := result.Memories[:0]
	for _, m := range result.Memories {
		m.Title = strings.TrimSpace(m.Title)
		m.Content = strings.TrimSpace(m.Content)
		if m.Title == "" || m.Content == "" {
			continue
		}
		switch m.Kind {
		case KindFact, KindDecision, KindConvention, KindPreference, KindLesson, KindReference:
		default:
			m.Kind = KindFact
		}
		if m.Importance <= 0 || m.Importance > 100 {
			m.Importance = DefaultImportance
		}
		valid = append(valid, m)
	}
	if len(valid) > 5 {
		valid = valid[:5]
	}
	result.Memories = valid
	if len(result.Restated) > 5 {
		result.Restated = result.Restated[:5]
	}
	if result.Summary != nil {
		result.Summary.Summary = strings.TrimSpace(result.Summary.Summary)
		if result.Summary.Summary == "" {
			result.Summary = nil
		}
	}
	return result, nil
}

// extractJSONObject isolates the outermost JSON object in a model response.
func extractJSONObject(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	start := strings.IndexByte(raw, '{')
	end := strings.LastIndexByte(raw, '}')
	if start < 0 || end <= start {
		return "", fmt.Errorf("memory: response contains no JSON object")
	}
	return raw[start : end+1], nil
}
