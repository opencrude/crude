package sessiondb

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"time"

	"crude/agent/provider"
)

type ContextState struct {
	AgentID    string
	Revision   uint64
	Generation uint64
	Reason     string
	Messages   []provider.ChatMessage
	// ArchiveHead is set only on the result of a publication advancing it.
	ArchiveHead *ArchiveHead
}

type ContextReplacement struct {
	Generation uint64
	Reason     string
	Messages   []provider.ChatMessage
}

type ContextMessageDelta struct {
	Message   provider.ChatMessage
	Meta      DisplayMeta
	Turn      int
	CreatedAt int64
	AgentID   string
}

type ContextMutation struct {
	Replace *ContextReplacement
	Append  []ContextMessageDelta
}

type ContextPublication struct {
	SessionID        string
	AgentID          string
	RuntimeAgentID   string
	ExpectedRevision uint64
	Mutation         ContextMutation
	TranscriptAppend []ContextMessageDelta
	Recovery         *RecoveryCheckpoint
	Admissions       []CollaborationAdmission
	Compaction       *CompactionRecord
	ArchivePrevious  bool
	ArchiveAdvance   *ArchiveAdvance
	// SealRecovery marks the supplied Recovery as a suffix of the archive
	// advanced by this exact transaction.
	SealRecovery bool
	// RuntimeState commits owner state (such as dequeueing an input) in the same
	// transaction as its context and recovery checkpoint, before execution.
	RuntimeState *RuntimeStateUpdate
}

type ContextRevisionConflictError struct {
	SessionID, AgentID string
	Expected, Actual   uint64
}

type ContextMessageConflictError struct{ InternalID, Location string }

func (e *ContextMessageConflictError) Error() string {
	return fmt.Sprintf("sessiondb: context message %q conflicts with immutable %s", e.InternalID, e.Location)
}

func (e *ContextRevisionConflictError) Error() string {
	return fmt.Sprintf("sessiondb: context revision conflict for %s/%s: expected %d, actual %d", e.SessionID, e.AgentID, e.Expected, e.Actual)
}

// PublishContext is the single SQLite transaction owner for current context,
// recovery, local collaboration receipts, and compaction publication.
func PublishContext(db *sql.DB, p ContextPublication) (ContextState, error) {
	start := time.Now()
	defer sessionWrites.Since("publish context", start)
	if db == nil || p.SessionID == "" || p.AgentID == "" {
		return ContextState{}, errors.New("sessiondb: invalid context publication")
	}
	if p.ArchiveAdvance != nil && p.AgentID != p.SessionID {
		return ContextState{}, errors.New("sessiondb: only the root can advance its archive")
	}
	if p.SealRecovery && (p.ArchiveAdvance == nil || p.Recovery == nil) {
		return ContextState{}, errors.New("sessiondb: sealing recovery requires both its checkpoint and archive advance")
	}
	if p.Mutation.Replace != nil && len(p.Mutation.Append) != 0 {
		return ContextState{}, errors.New("sessiondb: context publication cannot append and replace together")
	}
	tx, err := db.Begin()
	began := time.Now()
	publicationStages.Observe("Start transaction", began.Sub(start))
	if err != nil {
		return ContextState{}, err
	}
	defer func() { _ = tx.Rollback() }()
	cacheKey := contextCacheKey{db, p.SessionID, p.AgentID}
	current, stored, exists, err := loadContextStateTx(tx, cacheKey)
	if err != nil {
		return ContextState{}, err
	}
	actual := uint64(0)
	if exists {
		actual = current.Revision
	}
	if actual != p.ExpectedRevision {
		return ContextState{}, &ContextRevisionConflictError{p.SessionID, p.AgentID, p.ExpectedRevision, actual}
	}
	if err := validateRelatedPublication(p); err != nil {
		return ContextState{}, err
	}
	if p.ArchivePrevious && exists {
		if err := registerImmutableMessagesTx(tx, p.SessionID, p.AgentID, current.Messages, "archive"); err != nil {
			return ContextState{}, err
		}
		raw, err := loadContextEncodingTx(tx, cacheKey)
		if err != nil {
			return ContextState{}, err
		}
		var archivedReason string
		var archivedRaw []byte
		err = tx.QueryRow(`SELECT reason,messages_json FROM agent_context_generations WHERE session_id=? AND agent_id=? AND generation=?`, p.SessionID, p.AgentID, current.Generation).Scan(&archivedReason, &archivedRaw)
		if err == nil {
			if archivedReason != current.Reason || !reflect.DeepEqual(archivedRaw, raw) {
				return ContextState{}, errors.New("sessiondb: context archive identity conflict")
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return ContextState{}, err
		} else if _, err := tx.Exec(`INSERT INTO agent_context_generations(session_id,agent_id,generation,reason,messages_json,created_at) VALUES(?,?,?,?,?,?)`, p.SessionID, p.AgentID, current.Generation, current.Reason, raw, time.Now().UnixNano()); err != nil {
			return ContextState{}, err
		}
	}
	next := current
	next.AgentID = p.AgentID
	transcriptChanged := false
	for _, delta := range p.TranscriptAppend {
		appended, appendErr := appendTranscriptMessageTx(tx, p.SessionID, p.AgentID, delta)
		if appendErr != nil {
			return ContextState{}, appendErr
		}
		transcriptChanged = transcriptChanged || appended
	}
	semanticChanged := false
	// shared is how many leading messages next keeps from the current context.
	shared := len(current.Messages)
	var spare []provider.ChatMessage
	defer func() { clear(spare) }() // discard references written by a rolled-back append
	appendBase := func() []provider.ChatMessage {
		base := takeContextSpace(cacheKey, current)
		spare = base[len(base):cap(base)]
		return base
	}
	if p.Mutation.Replace != nil {
		replacement := p.Mutation.Replace
		if replacement.Generation == 0 || replacement.Reason == "" {
			return ContextState{}, errors.New("sessiondb: invalid context replacement")
		}
		// A recovery checkpoint republishes its whole active context each
		// round. The committed prefix was validated when it was committed and
		// its identities are immutable, so only the new messages are checked.
		shared = commonMessagePrefix(current.Messages, replacement.Messages)
		if err := validateReplacementMessagesTx(tx, p.SessionID, p.AgentID, replacement.Messages, shared); err != nil {
			return ContextState{}, err
		}
		next.Generation, next.Reason = replacement.Generation, replacement.Reason
		if shared == len(current.Messages) && len(replacement.Messages) > shared {
			next.Messages = append(appendBase(), replacement.Messages[shared:]...)
		} else {
			next.Messages = append([]provider.ChatMessage(nil), replacement.Messages...)
		}
		semanticChanged = !exists || current.Generation != next.Generation || current.Reason != next.Reason ||
			shared != len(current.Messages) || len(next.Messages) != len(current.Messages)
	} else {
		if !exists {
			next.Generation, next.Reason = 1, "append"
		}
		if len(p.Mutation.Append) > 0 {
			next.Messages = appendBase()
		}
		for _, delta := range p.Mutation.Append {
			appended, appendErr := appendContextMessageTx(tx, p.SessionID, &next, delta)
			if appendErr != nil {
				return ContextState{}, appendErr
			}
			semanticChanged = semanticChanged || appended
		}
	}
	next.Revision = actual + 1
	if !semanticChanged && !transcriptChanged && !p.ArchivePrevious && p.Recovery == nil && len(p.Admissions) == 0 && p.Compaction == nil && p.RuntimeState == nil && p.ArchiveAdvance == nil {
		current.Messages = append([]provider.ChatMessage(nil), current.Messages...)
		return current, nil
	}
	// Related receipts and recovery still advance the exact publication
	// revision when the messages did not change; nothing of them is rewritten.
	write, err := planListWrite(stored, exists, shared, next.Messages)
	if err != nil {
		return ContextState{}, err
	}
	updatedAt := time.Now().UnixNano()
	var result sql.Result
	switch {
	case !exists:
		result, err = tx.Exec(`INSERT INTO agent_context_state(session_id,agent_id,revision,generation,reason,messages_json,updated_at) VALUES(?,?,?,?,?,?,?) ON CONFLICT(session_id,agent_id) DO NOTHING`, p.SessionID, p.AgentID, next.Revision, next.Generation, next.Reason, write.base, updatedAt)
	case write.rewrite:
		result, err = tx.Exec(`UPDATE agent_context_state SET revision=?,generation=?,reason=?,messages_json=?,updated_at=? WHERE session_id=? AND agent_id=? AND revision=?`, next.Revision, next.Generation, next.Reason, write.base, updatedAt, p.SessionID, p.AgentID, actual)
	default:
		result, err = tx.Exec(`UPDATE agent_context_state SET revision=?,generation=?,reason=?,updated_at=? WHERE session_id=? AND agent_id=? AND revision=?`, next.Revision, next.Generation, next.Reason, updatedAt, p.SessionID, p.AgentID, actual)
	}
	if err != nil {
		return ContextState{}, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return ContextState{}, err
	}
	if affected != 1 {
		return ContextState{}, &ContextRevisionConflictError{p.SessionID, p.AgentID, p.ExpectedRevision, actual}
	}
	if err := writeContextTailTx(tx, cacheKey, stored, write); err != nil {
		return ContextState{}, err
	}
	if p.ArchiveAdvance != nil {
		head, err := advanceArchiveTx(tx, p.SessionID, next.Revision, p.ArchiveAdvance)
		if err != nil {
			return ContextState{}, err
		}
		next.ArchiveHead = &head
	}
	var recorded func()
	if p.Recovery != nil {
		checkpoint := *p.Recovery
		checkpoint.ContextOwnerID, checkpoint.ContextRevision = p.AgentID, next.Revision
		checkpoint.ContextGeneration, checkpoint.ContextReason = next.Generation, next.Reason
		checkpoint.ActiveContext = slices.Clip(next.Messages)
		if p.SealRecovery {
			checkpoint.ArchivePrefix = next.ArchiveHead
		}
		archive := checkpoint.Archive
		if len(archive) != 0 && len(archive) == len(next.Messages) &&
			((p.Mutation.Replace != nil && sameMessageArray(archive, p.Mutation.Replace.Messages)) ||
				commonMessagePrefix(archive, next.Messages) == len(archive)) {
			// Both lists have the same messages. Retain one immutable copy.
			checkpoint.Archive = checkpoint.ActiveContext
		}
		if recorded, err = saveRecoveryCheckpointTx(tx, db, p.SessionID, checkpoint, true); err != nil {
			return ContextState{}, err
		}
	}
	if err := saveAdmissionsTx(tx, p.SessionID, p.RuntimeAgentID, p.Admissions); err != nil {
		return ContextState{}, err
	}
	if p.Compaction != nil {
		if err := saveCompactionRecordTx(tx, *p.Compaction); err != nil {
			return ContextState{}, err
		}
	}
	if p.RuntimeState != nil {
		if err := saveRuntimeStateTx(tx, *p.RuntimeState); err != nil {
			return ContextState{}, err
		}
	}
	commitStart := time.Now()
	publicationStages.Observe("Prepare and write", commitStart.Sub(began))
	err = tx.Commit()
	publicationStages.Since("Commit", commitStart)
	if err != nil {
		return ContextState{}, err
	}
	spare = nil // the committed cache now owns the extended array
	rememberContext(cacheKey, contextCacheEntry{revision: next.Revision, updatedAt: updatedAt, list: write.result})
	if recorded != nil {
		recorded()
	}
	next.Messages = append([]provider.ChatMessage(nil), next.Messages...)
	return next, nil
}

func appendTranscriptMessageTx(tx *sql.Tx, sessionID, contextOwnerID string, delta ContextMessageDelta) (bool, error) {
	if delta.Message.InternalID == "" || delta.CreatedAt == 0 {
		return false, errors.New("sessiondb: transcript append requires message id and timestamp")
	}
	if delta.Meta.ContextOnly {
		return false, errors.New("sessiondb: transcript append cannot be context-only")
	}
	if err := registerImmutableMessageTx(tx, sessionID, contextOwnerID, delta.Message, "transcript"); err != nil {
		return false, err
	}
	desired := canonicalPersistedMessage(persistedMessage(delta))
	existing, exists, err := loadPersistedMessageByInternalID(tx, delta.Message.InternalID)
	if err != nil {
		return false, err
	}
	if exists {
		if !persistedMessageEqual(existing, transcriptPersistedProjection(desired)) {
			return false, fmt.Errorf("%w: got=%#v want=%#v", &ContextMessageConflictError{delta.Message.InternalID, "transcript"}, existing, desired)
		}
		return false, nil
	}
	if err := appendMessageWithMetaTx(tx, sessionID, delta); err != nil {
		return false, err
	}
	return true, nil
}

// validateReplacementMessagesTx checks every message of a replacement for
// duplicates and its first committed messages no further: they are the current
// context's own, already registered and checked against the transcript.
func validateReplacementMessagesTx(tx *sql.Tx, sessionID, agentID string, messages []provider.ChatMessage, committed int) error {
	seen := make(map[string]*provider.ChatMessage, len(messages))
	for i := range messages {
		message := &messages[i]
		if message.InternalID == "" {
			continue
		}
		if existing, ok := seen[message.InternalID]; ok {
			if !sameMessage(existing, message) {
				return &ContextMessageConflictError{message.InternalID, "replacement"}
			}
			return &ContextMessageConflictError{message.InternalID, "duplicate replacement"}
		}
		seen[message.InternalID] = message
		if i < committed {
			continue
		}
		if err := registerImmutableMessageTx(tx, sessionID, agentID, *message, "replacement"); err != nil {
			return err
		}
		transcript, exists, err := loadPersistedMessageByInternalID(tx, message.InternalID)
		if err != nil {
			return err
		}
		canonicalMessage := canonicalPersistedMessage(persistedMessage{Message: *message}).Message
		transcriptProjection := transcriptPersistedProjection(persistedMessage{Message: canonicalMessage}).Message
		if exists && !persistedMessageEqual(persistedMessage{Message: transcript.Message}, persistedMessage{Message: transcriptProjection}) {
			return &ContextMessageConflictError{message.InternalID, "transcript"}
		}
	}
	return nil
}

func SaveContextState(db *sql.DB, sessionID, agentID string, state ContextState) error {
	_, err := PublishContext(db, ContextPublication{SessionID: sessionID, AgentID: agentID, ExpectedRevision: state.Revision, Mutation: ContextMutation{Replace: &ContextReplacement{Generation: state.Generation, Reason: state.Reason, Messages: state.Messages}}})
	return err
}

func LoadContextState(db *sql.DB, sessionID, agentID string) (ContextState, bool, error) {
	tx, err := db.Begin()
	if err != nil {
		return ContextState{}, false, err
	}
	defer func() { _ = tx.Rollback() }()
	state, _, exists, err := loadContextStateTx(tx, contextCacheKey{db, sessionID, agentID})
	if err != nil || !exists {
		return ContextState{}, false, err
	}
	state.Messages = append([]provider.ChatMessage(nil), state.Messages...)
	return state, true, tx.Commit()
}

// loadContextStateTx reads the current context and how it is stored. Its
// messages are shared with the context cache and clipped; callers copy before
// writing elements.
func loadContextStateTx(tx *sql.Tx, key contextCacheKey) (ContextState, storedList, bool, error) {
	state := ContextState{AgentID: key.agentID}
	var updatedAt int64
	err := tx.QueryRow(`SELECT revision,generation,reason,updated_at FROM agent_context_state WHERE session_id=? AND agent_id=?`, key.sessionID, key.agentID).Scan(&state.Revision, &state.Generation, &state.Reason, &updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return ContextState{}, storedList{}, false, nil
	}
	if err != nil {
		return ContextState{}, storedList{}, false, err
	}
	entry, ok := contextCache.get(key)
	if !ok || entry.revision != state.Revision || entry.updatedAt != updatedAt {
		var base []byte
		if err := tx.QueryRow(`SELECT messages_json FROM agent_context_state WHERE session_id=? AND agent_id=?`, key.sessionID, key.agentID).Scan(&base); err != nil {
			return ContextState{}, storedList{}, false, err
		}
		tail, err := loadContextTailTx(tx, key)
		if err != nil {
			return ContextState{}, storedList{}, false, err
		}
		list, err := decodeMessageList(base, tail)
		if err != nil {
			return ContextState{}, storedList{}, false, err
		}
		entry = contextCacheEntry{revision: state.Revision, updatedAt: updatedAt, list: list}
		rememberContext(key, entry)
	}
	messages := entry.list.messages
	state.Messages = slices.Clip(messages)
	return state, storedList{messages: state.Messages, base: entry.list.base}, true, nil
}

func appendContextMessageTx(tx *sql.Tx, sessionID string, state *ContextState, delta ContextMessageDelta) (bool, error) {
	if delta.Message.InternalID == "" || delta.CreatedAt == 0 {
		return false, errors.New("sessiondb: context append requires message id and timestamp")
	}
	desired := canonicalPersistedMessage(persistedMessage(delta))
	if err := registerImmutableMessageTx(tx, sessionID, state.AgentID, delta.Message, "context"); err != nil {
		return false, err
	}
	inContext := false
	for i := range state.Messages {
		existing := &state.Messages[i]
		if existing.InternalID != delta.Message.InternalID {
			continue
		}
		if !sameMessage(existing, &delta.Message) {
			return false, &ContextMessageConflictError{delta.Message.InternalID, "context"}
		}
		inContext = true
		break
	}
	transcript, inTranscript, err := loadPersistedMessageByInternalID(tx, delta.Message.InternalID)
	if err != nil {
		return false, err
	}
	if delta.Meta.ContextOnly {
		if inTranscript {
			return false, &ContextMessageConflictError{delta.Message.InternalID, "transcript for context-only message"}
		}
	} else if inTranscript && !persistedMessageEqual(transcript, transcriptPersistedProjection(desired)) {
		return false, fmt.Errorf("%w: got=%#v want=%#v", &ContextMessageConflictError{delta.Message.InternalID, "transcript"}, transcript, desired)
	}
	if inContext {
		if !delta.Meta.ContextOnly && !inTranscript {
			return false, &ContextMessageConflictError{delta.Message.InternalID, "missing transcript"}
		}
		return false, nil
	}
	if !delta.Meta.ContextOnly && !inTranscript {
		if err := appendMessageWithMetaTx(tx, sessionID, delta); err != nil {
			return false, err
		}
	}
	state.Messages = append(state.Messages, delta.Message)
	return true, nil
}

type immutableMessageIdentity struct {
	Message             provider.ChatMessage `json:"message"`
	NilReferenceLabels  bool                 `json:"nil_reference_labels"`
	NilToolCalls        bool                 `json:"nil_tool_calls"`
	NilReasoningDetails bool                 `json:"nil_reasoning_details"`
	NilProviderItems    bool                 `json:"nil_provider_items"`
}

func immutableMessagePayload(message provider.ChatMessage) ([]byte, error) {
	message = canonicalPersistedMessage(persistedMessage{Message: message}).Message
	identity := immutableMessageIdentity{
		Message: message, NilReferenceLabels: message.ReferenceLabels == nil, NilToolCalls: message.ToolCalls == nil,
		NilReasoningDetails: message.ReasoningDetails == nil, NilProviderItems: message.ProviderItems == nil,
	}
	return json.Marshal(identity)
}

// MessageIdentities are the immutable identities one agent registered in a
// session. They stay encoded until a caller asks for one message.
type MessageIdentities struct {
	payloads map[string][]byte
}

// LoadMessageIdentities reads the identities agentID registered in sessionID.
func LoadMessageIdentities(db *sql.DB, sessionID, agentID string) (MessageIdentities, error) {
	rows, err := db.Query(`SELECT internal_id,message_json FROM immutable_message_identities WHERE session_id=? AND agent_id=?`, sessionID, agentID)
	if err != nil {
		return MessageIdentities{}, err
	}
	defer rows.Close()
	identities := MessageIdentities{payloads: make(map[string][]byte)}
	for rows.Next() {
		var id string
		var raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			return MessageIdentities{}, err
		}
		identities.payloads[id] = raw
	}
	return identities, rows.Err()
}

func loadSelectedMessageIdentities(db *sql.DB, sessionID string, ids []string) (MessageIdentities, error) {
	identities := MessageIdentities{payloads: make(map[string][]byte, len(ids))}
	for _, id := range ids {
		if _, exists := identities.payloads[id]; exists {
			continue
		}
		var raw []byte
		err := db.QueryRow(`SELECT message_json FROM immutable_message_identities WHERE internal_id=? AND session_id=? AND agent_id=?`,
			id, sessionID, sessionID).Scan(&raw)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return MessageIdentities{}, err
		}
		identities.payloads[id] = raw
	}
	return identities, nil
}

// Message decodes the registered message of id.
func (m MessageIdentities) Message(id string) (provider.ChatMessage, error) {
	var identity immutableMessageIdentity
	if err := json.Unmarshal(m.payloads[id], &identity); err != nil {
		return provider.ChatMessage{}, err
	}
	return identity.Message, nil
}

// Verify compares each message that has a registered identity with it, in
// parallel, using the same encoding the registry stores. It reports which
// messages are registered and fails on the first that differs.
func (m MessageIdentities) Verify(messages []provider.ChatMessage, location string) ([]bool, error) {
	registered := make([]bool, len(messages))
	failures := make([]error, len(messages))
	decodeParallel(len(messages), func(i int) {
		stored, ok := m.payloads[messages[i].InternalID]
		if messages[i].InternalID == "" || !ok {
			return
		}
		registered[i] = true
		payload, err := immutableMessagePayload(messages[i])
		if err != nil {
			failures[i] = err
		} else if !bytes.Equal(payload, stored) {
			failures[i] = &ContextMessageConflictError{messages[i].InternalID, location}
		}
	})
	for _, err := range failures {
		if err != nil {
			return nil, err
		}
	}
	return registered, nil
}

func registerImmutableMessagesTx(tx *sql.Tx, sessionID, agentID string, messages []provider.ChatMessage, location string) error {
	for _, message := range messages {
		if message.InternalID == "" {
			continue
		}
		if err := registerImmutableMessageTx(tx, sessionID, agentID, message, location); err != nil {
			return err
		}
	}
	return nil
}

func registerImmutableMessageTx(tx *sql.Tx, sessionID, agentID string, message provider.ChatMessage, location string) error {
	if message.InternalID == "" {
		return nil
	}
	payload, err := immutableMessagePayload(message)
	if err != nil {
		return err
	}
	var storedSessionID, storedAgentID string
	var storedPayload []byte
	err = tx.QueryRow(`SELECT session_id,agent_id,message_json FROM immutable_message_identities WHERE internal_id=?`, message.InternalID).Scan(&storedSessionID, &storedAgentID, &storedPayload)
	if errors.Is(err, sql.ErrNoRows) {
		_, err = tx.Exec(`INSERT INTO immutable_message_identities(internal_id,session_id,agent_id,message_json,created_at) VALUES(?,?,?,?,?)`, message.InternalID, sessionID, agentID, payload, time.Now().UnixNano())
		return err
	}
	if err != nil {
		return err
	}
	if storedSessionID != sessionID || storedAgentID != agentID || !reflect.DeepEqual(storedPayload, payload) {
		return &ContextMessageConflictError{message.InternalID, location}
	}
	return nil
}

func validateRelatedPublication(p ContextPublication) error {
	hasRuntimeRecord := p.Recovery != nil || len(p.Admissions) != 0 || p.Compaction != nil
	if hasRuntimeRecord && p.RuntimeAgentID == "" {
		return errors.New("sessiondb: related publication requires runtime agent")
	}
	if p.Recovery != nil {
		checkpoint := p.Recovery
		if checkpoint.Status.ID == "" || checkpoint.Status.AgentID == "" || checkpoint.Status.Generation == 0 {
			return errors.New("sessiondb: recovery publication identity conflict")
		}
		if checkpoint.Status.AgentID != p.RuntimeAgentID {
			return errors.New("sessiondb: recovery runtime agent conflict")
		}
		if checkpoint.ContextOwnerID != "" && checkpoint.ContextOwnerID != p.AgentID {
			return errors.New("sessiondb: recovery context owner conflict")
		}
	}
	for _, admission := range p.Admissions {
		if admission.SessionID != p.SessionID || admission.AgentID != p.RuntimeAgentID {
			return errors.New("sessiondb: collaboration admission owner conflict")
		}
	}
	if p.Compaction != nil && (p.Compaction.SessionID != p.SessionID || p.Compaction.AgentID != p.RuntimeAgentID) {
		return errors.New("sessiondb: compaction owner conflict")
	}
	return nil
}
